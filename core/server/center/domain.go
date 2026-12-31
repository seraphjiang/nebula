package center

import (
	"context"
	"errors"
	"io"
	"nebula.dev/nebula/core/server/connector/netguard"
	"net/http"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
)

// Domain verification of a namespace (EXTENSION-CENTER 4.3). The publisher proves control of the domain the namespace is named after by
// publishing a challenge, either as a TXT record at _nebula-center.<domain> or as the body of
// https://<domain>/.well-known/nebula-center.txt. The center reads it itself, through a guarded client: the address it connects to is checked
// when the connection is made (so a name that resolves to a loopback, link-local, metadata or private address is refused whatever the DNS said
// earlier, which also stops rebinding), redirects are never followed, no proxy is used, the port is 443, and the answer is capped.

// DomainFile is the well-known path.
const DomainFile = "/.well-known/nebula-center.txt"

func challengeValue(publisher, prefix, challenge string) string {
	return "nebula-center-verify=" + publisher + ":" + prefix + ":" + challenge
}

func reverseDomain(d string) string {
	parts := strings.Split(d, ".")
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, ".")
}

// validDomain accepts a plain registered looking host name: lowercase labels, at least two, a letter in the last one (no IP address in any
// notation), no port, user, path or trailing dot, nothing longer than DNS allows.
func validDomain(d string) error {
	bad := apierr.Validation("domain must be a plain host name such as acme.com", "")
	if len(d) < 4 || len(d) > 253 {
		return bad
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 || len(labels) > 10 {
		return bad
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return bad
		}
		for _, c := range l {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return bad
			}
		}
	}
	last := labels[len(labels)-1]
	hasLetter := false
	for _, c := range last {
		if c >= 'a' && c <= 'z' {
			hasLetter = true
		}
	}
	if !hasLetter || len(last) < 2 {
		return bad
	}
	if strings.HasSuffix(d, ".local") || strings.HasSuffix(d, ".internal") || strings.HasSuffix(d, ".localhost") || strings.HasSuffix(d, ".lan") {
		return bad
	}
	return nil
}

// CheckNamespace checks the domain proof of a pending claim of the caller and verifies the namespace when it holds. At most one check every 30
// seconds per claim.
func (s *Service) CheckNamespace(ctx context.Context, req ClaimRequest) (*Publisher, error) {
	p, err := s.person(ctx)
	if err != nil {
		return nil, err
	}
	pub, err := s.publisherOf(ctx, p)
	if err != nil {
		return nil, err
	}
	method := ""
	err = func() error {
		if pub.Status == "suspended" {
			return apierr.Forbidden("publisher_suspended", "this publisher is suspended", "")
		}
		var domain, challenge, state string
		var last int64
		if err := s.db.QueryRowContext(ctx, `SELECT domain, challenge, state, last_check FROM namespaces WHERE tenant=? AND prefix=? AND publisher_id=?`, p.TenantID, req.Prefix, pub.ID).
			Scan(&domain, &challenge, &state, &last); err != nil {
			return apierr.NotFound("no such claim of yours", "")
		}
		if domain == "" {
			return apierr.Conflict("not_a_domain_claim", "this claim has no domain; an administrator verifies it", "")
		}
		if state == "verified" {
			return nil
		}
		if now := s.now(); now.Unix()-last < 30 {
			return apierr.RateLimited("this claim was checked a moment ago", "Wait 30 seconds.", 30*time.Second)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE namespaces SET last_check=? WHERE tenant=? AND prefix=?`, s.now().Unix(), p.TenantID, req.Prefix); err != nil {
			return err
		}
		want := challengeValue(pub.ID, req.Prefix, challenge)
		method = s.proveDomain(ctx, domain, want)
		if method == "" {
			return apierr.Conflict("domain_not_proven", "the challenge was not found at _nebula-center."+domain+" (TXT) or at https://"+domain+DomainFile, "Publish "+want+" at one of them and check again.")
		}
		// a verified claim of the same prefix or an overlapping one by someone else wins over this one
		var clash int
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM namespaces WHERE tenant=? AND publisher_id<>? AND state='verified' AND (? LIKE prefix||'%' OR prefix LIKE ?||'%')`, p.TenantID, pub.ID, req.Prefix, req.Prefix).Scan(&clash)
		if clash > 0 {
			return apierr.Conflict("namespace_taken", "this namespace overlaps one verified for another publisher", "")
		}
		_, err := s.db.ExecContext(ctx, `UPDATE namespaces SET state='verified', method=?, note=?, verified_by='system', verified_at=? WHERE tenant=? AND prefix=?`,
			method, "domain "+domain, s.now().Unix(), p.TenantID, req.Prefix)
		return err
	}()
	if aerr := s.record(ctx, "center.namespace.check", req.Prefix, err, map[string]any{"publisher": pub.ID, "method": method}); aerr != nil {
		return nil, aerr
	}
	return s.loadPublisher(ctx, p.TenantID, pub.ID, true)
}

// proveDomain returns "dns" or "wellknown" when the value is published, "" otherwise.
func (s *Service) proveDomain(ctx context.Context, domain, want string) string {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if txts, err := s.o.LookupTXT(cctx, "_nebula-center."+domain); err == nil {
		for _, t := range txts {
			if strings.TrimSpace(t) == want {
				return "dns"
			}
		}
	}
	body, err := fetchWellKnown(cctx, s.o.HTTP, "https://"+domain+DomainFile)
	if err == nil {
		for _, ln := range strings.Split(string(body), "\n") {
			if strings.TrimSpace(ln) == want {
				return "wellknown"
			}
		}
	}
	return ""
}

var errTooBig = errors.New("answer too large")

// fetchWellKnown reads at most 4 KiB with the guarded client. Any status but 200 (a redirect included, the client never follows one) fails.
func fetchWellKnown(ctx context.Context, c *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "nebula-center-verify")
	res, err := c.Do(req)
	if err != nil {
		return nil, netguard.PlainErr(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, errors.New("status " + res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	if err != nil {
		return nil, err
	}
	if len(b) > 4096 {
		return nil, errTooBig
	}
	return b, nil
}
