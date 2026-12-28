package svcid

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

// The issued credential (SERVICE-IDENTITIES 3, ADR 0009 choice 8):
//
//	nbsi_<kid>.<claims>.<secret>
//	kid     = "sc_" + 12 random base32 characters; names the credential row (not the identity); unique across all tenants
//	claims  = base64url(JSON{v,tid,sid,ver,scp,ds,iat,exp}); informative and narrowing only, never secret
//	secret  = 256 random bits, base64url
//	stored  = SHA-256("nbsi" | kid | claims | secret), never the secret
//
// There is no MAC key. Editing the claims changes the hash and fails the check. The tenant comes from the credential row found by kid; the
// tid claim is only a consistency check. The record decides on every use and the claims can only narrow it.
const credPrefix = "nbsi_"

const (
	maxDelayed      = 64          // failing requests held in a flood delay at once (R75-04): more are refused without waiting
	touchEvery      = time.Minute // use tracking writes at most once a minute per credential
	maxTokenLen     = 1024
	maxGrace        = 24 * time.Hour
	failWindowAlarm = 100
)

var kidRe = regexp.MustCompile(`^sc_[a-z2-7]{12}$`)
var b64Re = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type claimsDoc struct {
	V   int       `json:"v"`
	Tid string    `json:"tid"`
	Sid string    `json:"sid"`
	Ver int       `json:"ver"`
	Scp []string  `json:"scp"`
	Ds  *[]string `json:"ds"`
	Iat int64     `json:"iat"`
	Exp int64     `json:"exp"`
}

func credHash(kid, claims, secret string) []byte {
	h := sha256.Sum256([]byte("nbsi|" + kid + "|" + claims + "|" + secret))
	return h[:]
}

func parseToken(tok string) (kid, claims, secret string, ok bool) {
	if len(tok) > maxTokenLen || !strings.HasPrefix(tok, credPrefix) {
		return
	}
	parts := strings.Split(tok[len(credPrefix):], ".")
	if len(parts) != 3 || !kidRe.MatchString(parts[0]) || !b64Re.MatchString(parts[1]) || !b64Re.MatchString(parts[2]) || len(parts[2]) != 43 {
		return
	}
	return parts[0], parts[1], parts[2], true
}

// IssuedCredential is the one response that carries the secret (x-nebula-secret-response): shown once, never stored, never replayed from
// the idempotency cache, never audited or logged.
type IssuedCredential struct {
	Token              string     `json:"token"`
	Kid                string     `json:"kid"`
	Version            int        `json:"version"`
	ExpiresAt          time.Time  `json:"expiresAt"`
	PreviousValidUntil *time.Time `json:"previousValidUntil,omitempty"`
}

// IssueRequest asks for a credential. The first call issues version 1; later calls rotate. Now ends the previous version at once (the
// emergency path); otherwise it stays valid for the grace period (one day at most, none at hardened).
type IssueRequest struct {
	Now    bool `json:"now"`
	DryRun bool `json:"-"`
}

// Credential lists the credential rows of an identity (no secret, no hash).
func (s *Service) Credentials(ctx context.Context, id string) ([]*Credential, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Read, id); err != nil {
		return nil, err
	}
	cs, err := s.db.creds(ctx, p.TenantID, id)
	if err != nil {
		return nil, apierr.Internal()
	}
	return cs, nil
}

// IssueCredential issues or rotates the credential. Off unless the operator switched issued credentials on; needs write on the identity,
// the admin permission and the approval strength of a create (step-up at standard and strict, four eyes at hardened; both fail closed
// until X32.3 and X37.4). It never changes scopes: a scope change is an edit with its own approval.
func (s *Service) IssueCredential(ctx context.Context, id string, req IssueRequest) (*IssuedCredential, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.CredentialsEnabled == nil || !s.o.CredentialsEnabled(ctx) {
		return nil, apierr.Forbidden("credentials_disabled", "service identity credentials are switched off in this workspace", "Jobs use internal run principals. An operator can turn credentials on for an external caller.")
	}
	if err := s.need(ctx, p, authz.Write, id); err != nil {
		return nil, err
	}
	x, err := s.db.get(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if st := s.effectiveState(ctx, x, s.o.Now()); st != StateActive {
		return nil, apierr.Conflict("identity_"+st, "only an active identity can hold a credential", "")
	}
	if err := s.strong(ctx, p, "issue a credential"); err != nil {
		return nil, err
	}
	lvl := s.level(ctx, p.TenantID)
	now := s.o.Now().UTC()
	exp := now.Add(LevelLifetime[lvl])
	if exp.After(x.ExpiresAt) {
		exp = x.ExpiresAt
	}
	ver := x.CredentialVersion + 1
	var grace time.Time
	if ver > 1 {
		g := maxGrace
		if lvl == "hardened" || req.Now {
			g = 0
		}
		grace = now.Add(g)
	}
	if req.DryRun {
		return &IssuedCredential{Kid: "sc_dryrun", Version: ver, ExpiresAt: exp}, nil
	}
	secretB := make([]byte, 32)
	if _, err := rand.Read(secretB); err != nil {
		return nil, apierr.Internal()
	}
	secret := base64.RawURLEncoding.EncodeToString(secretB)
	ds := x.Datasources.Slice()
	cd, _ := json.Marshal(claimsDoc{V: 1, Tid: x.Tenant, Sid: x.ID, Ver: ver, Scp: append([]string{}, x.Scopes...), Ds: &ds, Iat: now.Unix(), Exp: exp.Unix()})
	claims := base64.RawURLEncoding.EncodeToString(cd)
	var kid string
	cred := &Credential{Version: ver, CreatedAt: now, ExpiresAt: exp, tenant: x.Tenant, identity: x.ID, claims: claims}
	out := &IssuedCredential{Version: ver, ExpiresAt: exp}
	if ver > 1 {
		out.PreviousValidUntil = &grace
	}
	for try := 0; ; try++ { // kid is unique across tenants: a collision (1 in 2^60) is drawn again
		kid = "sc_" + randBase32(8)[:12]
		if !s.db.kidExists(ctx, kid) {
			break
		}
		if try > 5 {
			return nil, apierr.Internal()
		}
	}
	cred.Kid, cred.hash = kid, credHash(kid, claims, secret)
	out.Kid, out.Token = kid, credPrefix+kid+"."+claims+"."+secret
	action := "serviceidentity.credential.issue"
	if ver > 1 {
		action = "serviceidentity.credential.rotate"
	}
	prev := any(nil)
	if ver > 1 {
		prev = grace.Format(time.RFC3339)
	}
	err = s.auditThen(ctx, audit.Entry{Action: action, Target: "serviceidentity/" + id, // the row names the kid only, never the claims or the secret
		Detail: map[string]any{"kid": kid, "version": ver, "expiresAt": exp.Format(time.RFC3339), "previousValidUntil": prev, "now": req.Now, "level": lvl}}, func() error {
		if err := s.db.insertCred(ctx, cred); err != nil {
			return err
		}
		if ver > 1 {
			if err := s.db.retirePrevious(ctx, x.Tenant, x.ID, x.CredentialVersion, grace, now); err != nil {
				return err
			}
		}
		x.CredentialMode, x.CredentialVersion = "issued", ver
		if err := s.db.update(ctx, x, now); err != nil {
			return err
		}
		return s.o.Authz.BumpEpoch(ctx, p.TenantID)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// ---- authentication ----

// Authenticator returns the httpapi authenticator for `nbsi_` bearer credentials. It only answers requests that carry such a credential;
// everything else is left to the other authenticators.
func (s *Service) Authenticator() *Authenticator { return &Authenticator{s: s} }

// Authenticator checks service credentials. It implements httpapi.Authenticator and httpapi.ServiceRouteAware.
type Authenticator struct {
	s      *Service
	routes func(pattern string) bool
}

// SetServiceRoutes receives the route allowlist (x-nebula-service). Until it is set every route is refused.
func (a *Authenticator) SetServiceRoutes(allowed func(pattern string) bool) { a.routes = allowed }

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) < 7 || !strings.EqualFold(h[:7], "bearer ") {
		return ""
	}
	return strings.TrimSpace(h[7:])
}

func uaClass(ua string) string {
	ua = strings.ToLower(strings.TrimSpace(ua))
	if i := strings.IndexAny(ua, "/ ;("); i >= 0 {
		ua = ua[:i]
	}
	if len(ua) > 20 {
		ua = ua[:20]
	}
	if ua == "" {
		return "none"
	}
	return ua
}

var dummyHash = credHash("sc_aaaaaaaaaaaa", "e30", "x")

// Authenticate implements httpapi.Authenticator. Every refusal answers the same (false: a 401 without detail); the reasons go to the
// audit log, rate limited, and never name the secret.
func (a *Authenticator) Authenticate(r *http.Request) (tenant.Principal, bool) {
	tok := bearer(r)
	if !strings.HasPrefix(tok, credPrefix) {
		return tenant.Principal{}, false
	}
	s := a.s
	ctx, now := r.Context(), s.o.Now()
	addr := s.src.Addr(r)
	bucket := Bucket(addr)
	// A source with 20 failures in 10 minutes is refused for 10 minutes. Behind a shared egress address (a NAT, a CI runner pool) that also
	// refuses a valid credential: the cost of cheap pre authentication limits, documented in SERVICE-IDENTITIES 8. The one way out is the
	// identity's allowed source list (R75-03): a correct secret from an address inside the list is served even while the address is
	// blocked. Everything else from a blocked address is refused and no longer counted or delayed.
	blocked := s.addrFails.blocked(bucket, now)
	if blocked && s.failRow.allow("blocked|"+bucket, now) {
		s.auditSystem(ctx, "", "serviceidentity.auth.fail", "source/"+bucket, "denied", map[string]any{"reason": "source_blocked"})
	}
	kid, claims, secret, ok := parseToken(tok)
	if !ok {
		a.fail(r, bucket, "", "", "malformed")
		return tenant.Principal{}, false
	}
	cred, err := s.db.credByKid(ctx, kid)
	if err != nil { // an unknown kid costs one indexed read and is answered like a bad secret
		_ = subtle.ConstantTimeCompare(dummyHash, credHash(kid, claims, secret))
		a.fail(r, bucket, "", "", "bad_secret")
		return tenant.Principal{}, false
	}
	if subtle.ConstantTimeCompare(cred.hash, credHash(kid, claims, secret)) != 1 {
		a.fail(r, bucket, kid, cred.tenant, "bad_secret")
		return tenant.Principal{}, false
	}
	// From here the secret is correct. Nothing below is charged to an address or a kid as a failure, and nothing is ever charged to
	// the identity named in the claims.
	cd, err := decodeClaims(claims)
	if err != nil || cd.Tid != cred.tenant || cd.Sid != cred.identity || cd.Ver != cred.Version || cd.Ds == nil {
		a.fail(r, bucket, kid, cred.tenant, "claims_mismatch") // consistency check, not a source of the tenant
		return tenant.Principal{}, false
	}
	x, err := s.db.get(ctx, cred.tenant, cred.identity)
	if err != nil {
		a.refused(r, cred, "identity_missing")
		return tenant.Principal{}, false
	}
	if reason := s.recordCheck(ctx, cred, x, addr, now); reason != "" {
		if reason == "source_not_allowed" {
			s.db.lockCred(ctx, kid, now)
			s.auditSystem(ctx, cred.tenant, "serviceidentity.credential.locked", "serviceidentity/"+x.ID, "denied", map[string]any{"kid": kid, "reason": reason})
		}
		a.refused(r, cred, reason)
		return tenant.Principal{}, false
	}
	if blocked && len(x.AllowedSources) == 0 { // recordCheck proved the address is inside the list when there is one
		return tenant.Principal{}, false
	}
	if a.routes == nil || !a.routes(r.Pattern) { // closed by default: the operation must be marked x-nebula-service
		if s.routeRow.allow("route|"+kid, now) {
			s.auditSystem(ctx, cred.tenant, "serviceidentity.auth.refused_route", "serviceidentity/"+x.ID, "denied", map[string]any{"kid": kid, "route": r.Pattern})
		}
		return tenant.Principal{}, false
	}
	ds, err := NewDatasourceSet(*cd.Ds...)
	if err != nil {
		return tenant.Principal{}, false
	}
	p, err := buildPrincipal(x, intersectScopes(intersectScopes(cd.Scp, x.Scopes), ServiceScopes), x.Datasources.Intersect(ds), kid)
	if err != nil {
		return tenant.Principal{}, false
	}
	s.touch(ctx, kid, bucket+" "+uaClass(r.UserAgent()), now)
	return p, true
}

func decodeClaims(c string) (*claimsDoc, error) {
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return nil, err
	}
	var d claimsDoc
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// recordCheck is the live check on every use: the record decides, never the claims.
func (s *Service) recordCheck(ctx context.Context, c *Credential, x *Identity, src netip.Addr, now time.Time) string {
	switch {
	case s.o.CredentialsEnabled == nil || !s.o.CredentialsEnabled(ctx):
		return "credentials_disabled"
	case c.RevokedAt != nil:
		return "credential_revoked"
	case c.LockedAt != nil:
		return "credential_locked"
	case !now.Before(c.ExpiresAt):
		return "credential_expired"
	case x.CredentialMode != "issued":
		return "credentials_off"
	}
	if st := s.effectiveState(ctx, x, now); st != StateActive {
		return "identity_" + st
	}
	switch {
	case c.Version > x.CredentialVersion:
		return "version_unknown"
	case c.Version < x.CredentialVersion && (c.PreviousValidUntil == nil || !now.Before(*c.PreviousValidUntil)):
		return "version_retired"
	}
	if len(x.AllowedSources) > 0 {
		in := false
		for _, cidr := range x.AllowedSources {
			if p, err := netip.ParsePrefix(cidr); err == nil && src.IsValid() && p.Contains(src) {
				in = true
			}
		}
		if !in {
			return "source_not_allowed"
		}
	}
	return ""
}

// fail counts a failed verification by source address and by kid, never by identity, delays the failing request when its kid is under a
// flood, and writes one aggregated audit row per kid or address per minute.
func (a *Authenticator) fail(r *http.Request, bucket, kid, tenantID, reason string) {
	s, ctx, now := a.s, r.Context(), a.s.o.Now()
	if s.addrFails.blocked(bucket, now) {
		return // already refused: neither counted again nor delayed
	}
	s.addrFails.add(bucket, now)
	flood := false
	if kid != "" {
		n, _ := s.kidFails.add(kid, now)
		flood = n >= failWindowAlarm
		if flood && s.alarmRow.allow("alarm|"+kid, now) {
			s.auditSystem(ctx, tenantID, "serviceidentity.auth.alarm", "credential/"+kid, "denied", map[string]any{"kid": kid, "failures": n})
		}
	}
	key := "fail|" + kid + "|" + bucket
	if s.failRow.allow(key, now) {
		d := map[string]any{"reason": reason, "source": bucket}
		if kid != "" {
			d["kid"] = kid // only the kid, never the claims or the secret
		}
		s.auditSystem(ctx, tenantID, "serviceidentity.auth.fail", "credential/"+kid, "denied", d)
	}
	if flood && s.delayed.Add(1) <= maxDelayed { // delay only the failing request; a request whose secret verifies never gets here
		s.o.Sleep(ctx, s.o.FailDelay)
	}
	if flood {
		s.delayed.Add(-1)
	}
}

// refused records that a correct secret was refused by the record check (disabled, revoked, expired, wrong source, retired version).
func (a *Authenticator) refused(r *http.Request, c *Credential, reason string) {
	s, now := a.s, a.s.o.Now()
	if s.routeRow.allow("refused|"+c.Kid+"|"+reason, now) {
		s.auditSystem(r.Context(), c.tenant, "serviceidentity.auth.refused", "serviceidentity/"+c.identity, "denied", map[string]any{"kid": c.Kid, "reason": reason})
	}
}

// touch records a use. The database is written at most once a minute per credential and carries the uses counted since (R75-04), so a busy
// caller costs no write per request. Pending counts are written when the service closes.
func (s *Service) touch(ctx context.Context, kid, from string, now time.Time) {
	s.touchMu.Lock()
	t := s.touches[kid]
	if t == nil {
		if len(s.touches) >= 50000 { // bounded: a full table writes through
			s.touchMu.Unlock()
			s.db.touchCred(ctx, kid, from, now, 1)
			return
		}
		t = &touchState{}
		s.touches[kid] = t
	}
	t.pending++
	t.from, t.at = from, now
	flush := t.last.IsZero() || now.Sub(t.last) >= touchEvery
	n := t.pending
	if flush {
		t.last, t.pending = now, 0
	}
	s.touchMu.Unlock()
	if flush {
		s.db.touchCred(ctx, kid, from, now, n)
	}
}

type touchState struct {
	last    time.Time
	at      time.Time
	from    string
	pending int
}

// flushTouches writes the uses not yet in the database.
func (s *Service) flushTouches() {
	s.touchMu.Lock()
	todo := map[string]touchState{}
	for k, t := range s.touches {
		if t.pending > 0 {
			todo[k] = *t
			t.pending = 0
		}
	}
	s.touchMu.Unlock()
	for k, t := range todo {
		s.db.touchCred(context.Background(), k, t.from, t.at, t.pending)
	}
}
