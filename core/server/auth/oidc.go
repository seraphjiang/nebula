package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
)

// OIDCConfig configures login against one OpenID Connect issuer (authorization code flow with PKCE).
type OIDCConfig struct {
	Issuer       string // discovery is read from <issuer>/.well-known/openid-configuration
	ClientID     string
	ClientSecret string // empty for a public client (PKCE only)
	RedirectURL  string // absolute URL of <public base>/auth/oidc/callback, registered at the issuer
	Scopes       []string
	GroupsClaim  string // default "groups"
	// TenantClaim, when set, picks the tenant from that ID token claim. A login without it is refused. If
	// TenantMap is non-empty the claim value must be a key of it; otherwise it must be a plain tenant slug.
	TenantClaim string
	TenantMap   map[string]string
	// EmailDomainTenants maps the email domain to a tenant when there is no TenantClaim.
	EmailDomainTenants map[string]string
	DefaultRole        string // role for users who arrive without a mapped group (default "viewer"; "-" for none)
	HTTPClient         *http.Client
}

type oidcDiscovery struct {
	Issuer   string `json:"issuer"`
	AuthURL  string `json:"authorization_endpoint"`
	TokenURL string `json:"token_endpoint"`
	JWKSURI  string `json:"jwks_uri"`
}

type oidcClient struct {
	cfg    OIDCConfig
	client *http.Client
	now    func() time.Time
	mu     sync.Mutex
	disc   *oidcDiscovery
	keys   *jwks
	at     time.Time
}

func newOIDCClient(c OIDCConfig, now func() time.Time) (*oidcClient, error) {
	u, err := url.Parse(c.Issuer)
	if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackURL(u))) {
		return nil, errors.New("oidc: issuer must be an https URL (http only on loopback)")
	}
	if c.ClientID == "" || c.RedirectURL == "" {
		return nil, errors.New("oidc: client id and redirect URL are required")
	}
	if ru, err := url.Parse(c.RedirectURL); err != nil || !ru.IsAbs() {
		return nil, errors.New("oidc: redirect URL must be absolute")
	}
	if len(c.Scopes) == 0 {
		c.Scopes = []string{"openid", "email", "profile"}
	}
	if !slices.Contains(c.Scopes, "openid") {
		c.Scopes = append([]string{"openid"}, c.Scopes...)
	}
	if c.GroupsClaim == "" {
		c.GroupsClaim = "groups"
	}
	if c.DefaultRole == "" {
		c.DefaultRole = "viewer"
	}
	hc := c.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	// never follow redirects when talking to the issuer's back channel
	cp := *hc
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &oidcClient{cfg: c, client: &cp, now: now}, nil
}

func (o *oidcClient) discovery(ctx context.Context) (*oidcDiscovery, *jwks, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.disc != nil && o.now().Sub(o.at) < time.Hour {
		return o.disc, o.keys, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(o.cfg.Issuer, "/")+"/.well-known/openid-configuration", nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("oidc discovery: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, nil, fmt.Errorf("oidc discovery: status %d", resp.StatusCode)
	}
	var d oidcDiscovery
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&d); err != nil {
		return nil, nil, fmt.Errorf("oidc discovery: %w", err)
	}
	if d.Issuer != o.cfg.Issuer { // mix-up defence: the document must name exactly the issuer we configured
		return nil, nil, fmt.Errorf("oidc discovery: issuer %q does not match the configured issuer", d.Issuer)
	}
	for _, e := range []string{d.AuthURL, d.TokenURL, d.JWKSURI} {
		u, err := url.Parse(e)
		if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackURL(u))) {
			return nil, nil, errors.New("oidc discovery: endpoints must be https")
		}
	}
	o.disc, o.at = &d, o.now()
	if o.keys == nil || o.keys.url != d.JWKSURI {
		o.keys = &jwks{url: d.JWKSURI, client: o.client, now: o.now}
	}
	return o.disc, o.keys, nil
}

func pkceChallenge(verifier string) string {
	h := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

// Begin stores a flow and returns the issuer URL to redirect to plus the id that must be bound to the
// browser in a cookie. State, nonce and verifier live only server-side; the cookie ties the callback to this browser.
func (s *Service) oidcBegin(ctx context.Context, returnTo string) (authURL, flowID string, err error) {
	d, _, err := s.oidc.discovery(ctx)
	if err != nil {
		return "", "", err
	}
	flowID, state, nonce, verifier := randToken(32), randToken(24), randToken(24), randToken(48)
	_, err = s.db.ExecContext(ctx, `INSERT INTO oidc_flows(hash,state,nonce,verifier,return_to,expires_at) VALUES(?,?,?,?,?,?)`,
		hashSecret(flowID), state, nonce, verifier, returnTo, s.now().Add(10*time.Minute).Unix())
	if err != nil {
		return "", "", err
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM oidc_flows WHERE expires_at < ?`, s.unix())
	u, _ := url.Parse(d.AuthURL)
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", s.oidc.cfg.ClientID)
	q.Set("redirect_uri", s.oidc.cfg.RedirectURL)
	q.Set("scope", strings.Join(s.oidc.cfg.Scopes, " "))
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", pkceChallenge(verifier))
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String(), flowID, nil
}

var tenantSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// OIDCError marks a failed login. The message is safe to show; details go to the log.
type OIDCError struct{ Msg string }

func (e OIDCError) Error() string { return e.Msg }

// oidcFinish validates the callback and returns the user plus where to send the browser.
func (s *Service) oidcFinish(ctx context.Context, flowID, state, code, host string) (*User, string, error) {
	fail := func(msg string, err error) (*User, string, error) {
		s.log.Warn("oidc login failed", "reason", msg, "err", fmt.Sprint(err))
		return nil, "", OIDCError{msg}
	}
	if flowID == "" || state == "" || code == "" {
		return fail("the login flow is missing or incomplete", nil)
	}
	// single use: the row is gone after this call whatever happens next (replay defence)
	var wantState, nonce, verifier, returnTo string
	var exp int64
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", err
	}
	err = tx.QueryRowContext(ctx, `SELECT state,nonce,verifier,return_to,expires_at FROM oidc_flows WHERE hash=?`, hashSecret(flowID)).Scan(&wantState, &nonce, &verifier, &returnTo, &exp)
	if err == nil {
		_, err = tx.ExecContext(ctx, `DELETE FROM oidc_flows WHERE hash=?`, hashSecret(flowID))
	}
	if cerr := tx.Commit(); err == nil {
		err = cerr
	}
	if errors.Is(err, sql.ErrNoRows) {
		return fail("unknown or already used login flow", nil)
	}
	if err != nil {
		return nil, "", err
	}
	if s.unix() >= exp {
		return fail("the login flow expired", nil)
	}
	if !eq(state, wantState) {
		return fail("state mismatch", nil)
	}
	d, keys, err := s.oidc.discovery(ctx)
	if err != nil {
		return fail("issuer discovery failed", err)
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {s.oidc.cfg.RedirectURL},
		"client_id": {s.oidc.cfg.ClientID}, "code_verifier": {verifier}}
	if s.oidc.cfg.ClientSecret != "" {
		form.Set("client_secret", s.oidc.cfg.ClientSecret)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, d.TokenURL, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.oidc.client.Do(req)
	if err != nil {
		return fail("token exchange failed", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != 200 {
		return fail("the issuer rejected the code exchange", fmt.Errorf("status %d", resp.StatusCode))
	}
	var tr struct {
		IDToken string `json:"id_token"`
	}
	if json.Unmarshal(body, &tr) != nil || tr.IDToken == "" {
		return fail("the issuer returned no id_token", nil)
	}
	c, err := keys.verifyJWT(ctx, tr.IDToken)
	if err != nil {
		return fail("id_token rejected", err)
	}
	if err := s.oidc.checkClaims(c, nonce); err != nil {
		return fail("id_token rejected", err)
	}
	u, err := s.oidcUser(ctx, c, host)
	if err != nil {
		var oe OIDCError
		if errors.As(err, &oe) {
			return fail(oe.Msg, nil)
		}
		return nil, "", err
	}
	return u, returnTo, nil
}

const skew = 60 * time.Second

func (o *oidcClient) checkClaims(c *idClaims, nonce string) error {
	now := float64(o.now().Unix())
	sk := skew.Seconds()
	switch {
	case c.Issuer != o.cfg.Issuer:
		return errors.New("issuer mismatch")
	case !slices.Contains(c.Aud, o.cfg.ClientID):
		return errors.New("audience mismatch")
	case len(c.Aud) > 1 && c.Azp != o.cfg.ClientID:
		return errors.New("authorized party mismatch")
	case c.Exp == 0 || now > c.Exp+sk:
		return errors.New("token expired")
	case c.Iat > now+sk || (c.Nbf != 0 && c.Nbf > now+sk):
		return errors.New("token not valid yet")
	case c.Sub == "" || len(c.Sub) > 255:
		return errors.New("missing subject")
	case c.Nonce == "" || !eq(c.Nonce, nonce):
		return errors.New("nonce mismatch")
	}
	return nil
}

func claimStrings(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func (s *Service) oidcTenant(c *idClaims, host string) (string, error) {
	cfg := s.oidc.cfg
	if cfg.TenantClaim != "" {
		v, _ := c.Raw[cfg.TenantClaim].(string)
		if v == "" {
			return "", OIDCError{"the identity token carries no tenant"}
		}
		if len(cfg.TenantMap) > 0 {
			t, ok := cfg.TenantMap[v]
			if !ok {
				return "", OIDCError{"the identity token names an unknown tenant"}
			}
			return t, nil
		}
		if !tenantSlug.MatchString(v) {
			return "", OIDCError{"the identity token names an invalid tenant"}
		}
		return v, nil
	}
	if email, _ := c.Raw["email"].(string); email != "" && len(cfg.EmailDomainTenants) > 0 {
		if i := strings.LastIndex(email, "@"); i > 0 {
			if t, ok := cfg.EmailDomainTenants[strings.ToLower(email[i+1:])]; ok {
				verified, _ := c.Raw["email_verified"].(bool)
				if !verified {
					return "", OIDCError{"the email address is not verified"}
				}
				return t, nil
			}
		}
	}
	return s.TenantForHost(host), nil
}

// oidcUser finds or provisions the user. Identity is (issuer, subject); an email address never links to an
// existing local account, which would allow takeover through an issuer that does not verify emails.
func (s *Service) oidcUser(ctx context.Context, c *idClaims, host string) (*User, error) {
	tid, err := s.oidcTenant(c, host)
	if err != nil {
		return nil, err
	}
	groups := claimStrings(c.Raw[s.oidc.cfg.GroupsClaim])
	if len(groups) > 200 {
		groups = groups[:200]
	}
	groups = uniq(groups)
	name, _ := c.Raw["email"].(string)
	if name == "" {
		name, _ = c.Raw["preferred_username"].(string)
	}
	if name == "" {
		name = c.Sub
	}
	name = strings.ToLower(name)
	var u *User
	u, err = scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE tenant_id=? AND ext_issuer=? AND ext_sub=?`, tid, c.Issuer, c.Sub), tid)
	if errors.Is(err, sql.ErrNoRows) {
		u, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	if u == nil {
		var roles []string
		if r := s.oidc.cfg.DefaultRole; r != "-" {
			roles = []string{r}
		}
		if !s.usernameAllowed(ctx, tid, name) { // well formed, not svc:, not a service identity's name (R75-02); fall back to the hashed name
			name = "oidc:" + hashSecret(c.Issuer + "|" + c.Sub)[:16]
		}
		if exists, _ := s.userByName(ctx, tid, name); exists != nil {
			name = name + "#" + newID("")[:6] // a local account already has this name: never merge
		}
		u = &User{ID: newID("u_"), Username: name, Roles: roles, Groups: groups, External: true, tenantID: tid}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO users(tenant_id,id,username,pw_hash,roles,groups,ext_issuer,ext_sub,created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
			tid, u.ID, name, "", jsonList(roles), jsonList(groups), c.Issuer, c.Sub, s.unix()); err != nil {
			return nil, err
		}
	} else if _, err := s.db.ExecContext(ctx, `UPDATE users SET groups=? WHERE tenant_id=? AND id=?`, jsonList(groups), tid, u.ID); err != nil {
		return nil, err
	} else {
		if !slices.Equal(u.Groups, groups) { // effective access moved: the policy epoch moves with it (R58-05); a failure is logged, the login stands
			defer func() { _ = s.changed(ctx, tid) }()
		}
		u.Groups = groups
	}
	if u.Disabled {
		return nil, OIDCError{"this account is disabled"}
	}
	s.noteIdPGroups(ctx, tid, groups)
	s.touchExternal(ctx, tid, u.ID)
	return u, nil
}

func apiErrFor(err error) error {
	var oe OIDCError
	if errors.As(err, &oe) {
		return apierr.Forbidden("oidc_login_failed", oe.Msg, "Start again at /auth/oidc/login.")
	}
	return err
}
