package cx

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"nebula.dev/nebula/core/server/connector/netguard"
)

// NetPolicy is the per datasource part of the SSRF policy. What may be reached at all is decided by the operator
// (netguard.Platform, from platform configuration); a datasource can only narrow it with allowedAddressRanges.
// The check runs at dial time on the IP actually being connected to, so DNS rebinding and hostnames that resolve to
// internal addresses are covered. Cloud metadata addresses are never allowed.
type NetPolicy struct {
	// Narrow limits the datasource to these ranges (config.allowedAddressRanges). Empty: no extra restriction.
	Narrow []netip.Prefix
	// AllowLoopback is a unit test switch (httptest servers) and is never set from configuration.
	AllowLoopback bool
	// NoLocal refuses loopback, unspecified, multicast and link-local addresses at dial time, whatever the operator allowed (connectors.allowed_address_ranges):
	// a request that carries the server's own AWS identity must never reach the server itself, whatever name a resolver hands out (p73a, R159-01).
	// AllowLoopback (tests) still opens loopback.
	NoLocal bool
	// Resolve, when set, answers host with the address to dial instead of asking DNS (tests only; never set from configuration). The dial-time check
	// still runs on the address it returns, so a test can stand for a name that resolves to loopback.
	Resolve func(host string) (addr string, ok bool)
}

// ParseRanges parses CIDRs (or bare IPs) from config.
func ParseRanges(in []string) ([]netip.Prefix, error) {
	out, err := netguard.ParseRanges(in)
	if err != nil {
		return nil, Errf(KindBadRequest, "allowedAddressRanges: %v", err)
	}
	return out, nil
}

// Check reports whether connecting to ip is allowed.
func (p NetPolicy) Check(ip netip.Addr) error {
	if p.NoLocal && !p.AllowLoopback {
		if netguard.IsLocal(ip) {
			slog.Warn("destination address blocked", "reason", "the server's own AWS identity is never sent to a local address")
			return Errf(KindBlocked, "%s", netguard.BlockedSentence)
		}
	}
	if err := netguard.Check(ip, netguard.Platform(), p.Narrow, p.AllowLoopback); err != nil {
		return Errf(KindBlocked, "%s", netguard.BlockedSentence) // the detail was logged by netguard
	}
	return nil
}

// TLSOptions configure the outbound TLS client. Key material comes from Secrets.
type TLSOptions struct {
	CAPEM        string
	ServerName   string
	InsecureSkip bool
	CertPEM      string
	KeyPEM       string
}

// NewClient builds a one-shot client: no proxy from the environment, no redirects, dial-time SSRF check.
func NewClient(p NetPolicy, t TLSOptions) (*http.Client, error) {
	if t.InsecureSkip && !netguard.Platform().AllowInsecureTLS {
		return nil, Errf(KindBadRequest, "tlsInsecureSkipVerify is disabled by the operator (connectors.allow_insecure_tls); install the CA in tlsCaPem instead")
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: t.ServerName, InsecureSkipVerify: t.InsecureSkip} //nolint:gosec // explicit operator opt-in
	if t.CAPEM != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(t.CAPEM)) {
			return nil, Errf(KindBadRequest, "tlsCaPem contains no valid certificate")
		}
		cfg.RootCAs = pool
	}
	if (t.CertPEM == "") != (t.KeyPEM == "") {
		return nil, Errf(KindBadRequest, "mTLS needs both tlsClientCert and tlsClientKey secrets")
	}
	if t.CertPEM != "" {
		c, err := tls.X509KeyPair([]byte(t.CertPEM), []byte(t.KeyPEM))
		if err != nil {
			return nil, Errf(KindBadRequest, "invalid mTLS client certificate or key")
		}
		cfg.Certificates = []tls.Certificate{c}
	}
	d := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip, err := netip.ParseAddr(host)
		if err != nil {
			return err
		}
		return p.Check(ip)
	}}
	dial := d.DialContext
	if p.Resolve != nil {
		dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if h, _, err := net.SplitHostPort(addr); err == nil {
				if to, ok := p.Resolve(h); ok {
					addr = to
				}
			}
			return d.DialContext(ctx, network, addr)
		}
	}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           dial,
		TLSClientConfig:       cfg,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 0, // bounded by the request context
		DisableKeepAlives:     true,
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

// ParseBaseURL validates a datasource base URL (http/https, host, no credentials or query).
func ParseBaseURL(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, Errf(KindBadRequest, "baseUrl must be an absolute http(s) URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, Errf(KindBadRequest, "baseUrl must not contain credentials, query or fragment; use the secrets")
	}
	return u, nil
}

// Response is a fully read upstream response.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// Do sends req and reads at most maxBytes of body. Transport problems are mapped to cx errors.
// Non-2xx statuses are NOT errors here; use StatusError.
func Do(client *http.Client, req *http.Request, maxBytes int64) (*Response, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, mapTransport(req.Context(), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, Errf(KindUpstream, "upstream redirected (status %d); redirects are not followed, fix baseUrl", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		if ce := req.Context().Err(); ce != nil {
			return nil, mapTransport(req.Context(), ce)
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, Errf(KindTruncated, "response body ended early")
		}
		return nil, mapTransport(req.Context(), err)
	}
	if int64(len(body)) > maxBytes {
		return nil, Errf(KindTooLarge, "response exceeds %d bytes; narrow the query", maxBytes)
	}
	return &Response{Status: resp.StatusCode, Header: resp.Header, Body: body}, nil
}

func mapTransport(ctx context.Context, err error) error {
	var ce *Error
	if errors.As(err, &ce) {
		return ce
	}
	if errors.Is(err, netguard.ErrBlocked) {
		slog.Warn("datasource transport error", "class", string(netguard.DialBlocked), "detail", err.Error())
		return Errf(KindBlocked, "%s", netguard.BlockedSentence)
	}
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return Errf(KindTimeout, "request to datasource timed out")
	case errors.Is(err, context.Canceled):
		return err
	}
	// one plain sentence for the administrator; the raw error (resolver, address, port) is for the operator's log (R160-02)
	plain, class := netguard.PlainDialError(err)
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err // drops the URL (may hold query text)
	}
	slog.Warn("datasource transport error", "class", string(class), "detail", err.Error())
	return Errf(KindUpstream, "%s", plain)
}

// DecodeJSON decodes a complete JSON document; incomplete input maps to KindTruncated.
func DecodeJSON(body []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(v); err != nil {
		var se *json.SyntaxError
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || (errors.As(err, &se) && strings.Contains(se.Error(), "end of JSON")) {
			return Errf(KindTruncated, "response is truncated JSON")
		}
		return Errf(KindUpstream, "response is not valid JSON")
	}
	return nil
}

// Timeout derives the per-call context from a configured number of seconds.
func Timeout(ctx context.Context, seconds, def, max int) (context.Context, context.CancelFunc) {
	if seconds <= 0 {
		seconds = def
	}
	if seconds > max {
		seconds = max
	}
	return context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
}
