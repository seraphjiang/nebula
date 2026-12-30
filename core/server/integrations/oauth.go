package integrations

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/tenant"
)

// Integration is the stored, secret free shape of an outbound OAuth integration.
type Integration struct {
	Name         string    `json:"name"`
	Flow         string    `json:"flow"`
	AuthURL      string    `json:"authUrl,omitempty"`
	TokenURL     string    `json:"tokenUrl"`
	ClientID     string    `json:"clientId"`
	Scopes       []string  `json:"scopes"`
	Enabled      bool      `json:"enabled"`
	AllowedRoles []string  `json:"allowedRoles"`
	AllowedUsers []string  `json:"allowedUsers"`
	Connected    bool      `json:"connected"`
	TokenExpires string    `json:"tokenExpires,omitempty"`
	SecretStored bool      `json:"clientSecretStored"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// Token is what a server side feature gets for a named integration. It is never part of an API answer.
type Token struct {
	AccessToken string
	TokenType   string
	ExpiresAt   time.Time
}

const (
	FlowCode        = "authorization_code"
	FlowClientCreds = "client_credentials"
	refreshSkew     = 60 * time.Second
	maxTokenBody    = 64 << 10
)

func secretName(name, kind string) string { return "integrations/" + name + "/" + kind }

func jsonList(v []string) string {
	if v == nil {
		v = []string{}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func (s *Service) getIntegration(ctx context.Context, tenantID, name string) (*Integration, error) {
	var in Integration
	var sc, ar, au, up string
	var en, cn int
	err := s.db.sql.QueryRowContext(ctx, `SELECT name,flow,auth_url,token_url,client_id,scopes,enabled,allowed_roles,allowed_users,connected,token_expires,updated_at FROM integrations WHERE tenant=? AND name=?`,
		tenantID, name).Scan(&in.Name, &in.Flow, &in.AuthURL, &in.TokenURL, &in.ClientID, &sc, &en, &ar, &au, &cn, &in.TokenExpires, &up)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errGone
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(sc), &in.Scopes)
	_ = json.Unmarshal([]byte(ar), &in.AllowedRoles)
	_ = json.Unmarshal([]byte(au), &in.AllowedUsers)
	in.Enabled, in.Connected, in.UpdatedAt = en == 1, cn == 1, parseTS(up)
	return &in, nil
}

func notFound() error {
	return apierr.NotFound("no such integration", "List integrations with listIntegrations.")
}

func (s *Service) listIntegrations(ctx context.Context, tenantID string) ([]Integration, error) {
	rows, err := s.db.sql.QueryContext(ctx, `SELECT name FROM integrations WHERE tenant=? ORDER BY name`, tenantID)
	if err != nil {
		return nil, err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, n)
	}
	rows.Close()
	out := []Integration{}
	for _, n := range names {
		in, err := s.getIntegration(ctx, tenantID, n)
		if err != nil {
			continue
		}
		if v, verr := s.vault(); verr == nil {
			if m, gerr := v.Get(tenant.WithPrincipal(ctx, tenant.Principal{TenantID: tenantID}), secretName(n, "client")); gerr == nil && m["clientSecret"] != "" {
				in.SecretStored = true
			}
		}
		out = append(out, *in)
	}
	return out, nil
}

type integrationInput struct {
	Flow         string   `json:"flow"`
	AuthURL      string   `json:"authUrl"`
	TokenURL     string   `json:"tokenUrl"`
	ClientID     string   `json:"clientId"`
	ClientSecret string   `json:"clientSecret"`
	Scopes       []string `json:"scopes"`
	Enabled      *bool    `json:"enabled"`
	AllowedRoles []string `json:"allowedRoles"`
	AllowedUsers []string `json:"allowedUsers"`
}

func validList(what string, v []string, max, maxLen int) error {
	if len(v) > max {
		return apierr.Validation(what+" has too many entries", fmt.Sprintf("At most %d.", max))
	}
	for _, x := range v {
		if x == "" || len(x) > maxLen || strings.ContainsAny(x, " \t\r\n\x00") {
			return apierr.Validation(what+" holds an invalid entry", "Entries are 1 to "+strconv.Itoa(maxLen)+" characters without spaces.")
		}
	}
	return nil
}

func (s *Service) putIntegration(ctx context.Context, name string, body json.RawMessage, dryRun bool) (*Integration, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if !nameRe.MatchString(name) {
		return nil, apierr.Validation("invalid integration name", "Use lower case letters, digits and dashes, at most 31 characters.")
	}
	var in integrationInput
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, apierr.Validation("the request body does not match the schema", err.Error())
	}
	refuse := func(field, why string) error {
		s.audit(ctx, p.TenantID, p.UserID, "integration.put", name, "denied", map[string]any{"field": field})
		return apierr.Validation(field+" "+why, "")
	}
	if in.Flow != FlowCode && in.Flow != FlowClientCreds {
		return nil, refuse("flow", "must be authorization_code or client_credentials")
	}
	if err := s.checkURL(in.TokenURL); err != nil {
		return nil, refuse("tokenUrl", err.Error())
	}
	if in.Flow == FlowCode {
		if err := s.checkURL(in.AuthURL); err != nil {
			return nil, refuse("authUrl", err.Error())
		}
	} else {
		in.AuthURL = ""
	}
	if in.ClientID == "" || len(in.ClientID) > 256 || len(in.ClientSecret) > 4096 {
		return nil, refuse("clientId", "is required (at most 256 characters)")
	}
	if err := validList("scopes", in.Scopes, 30, 200); err != nil {
		return nil, err
	}
	if err := validList("allowedRoles", in.AllowedRoles, 50, 100); err != nil {
		return nil, err
	}
	if err := validList("allowedUsers", in.AllowedUsers, 100, 200); err != nil {
		return nil, err
	}
	defer s.lock(p.TenantID + "\x00" + name)() // waits for a refresh in flight, so it cannot store a token after this change
	old, oerr := s.getIntegration(ctx, p.TenantID, name)
	if oerr != nil && !errors.Is(oerr, errGone) {
		return nil, oerr
	}
	enabled := false // default deny: a new integration is unusable until an admin enables it
	if old != nil {
		enabled = old.Enabled
	}
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	now := s.o.Now()
	res := &Integration{Name: name, Flow: in.Flow, AuthURL: in.AuthURL, TokenURL: in.TokenURL, ClientID: in.ClientID, Scopes: in.Scopes, Enabled: enabled,
		AllowedRoles: in.AllowedRoles, AllowedUsers: in.AllowedUsers, UpdatedAt: now, SecretStored: in.ClientSecret != ""}
	if res.Scopes == nil {
		res.Scopes = []string{}
	}
	if dryRun {
		return res, nil
	}
	v, err := s.vault()
	if err != nil {
		return nil, err
	}
	vctx := tenant.WithPrincipal(ctx, p)
	// A change of where tokens come from or who they belong to drops the stored tokens: a refresh token must never be sent to another endpoint or client.
	reset := old == nil || old.Flow != in.Flow || old.TokenURL != in.TokenURL || old.ClientID != in.ClientID || old.AuthURL != in.AuthURL || !slices.Equal(old.Scopes, res.Scopes) || in.ClientSecret != ""
	if in.ClientSecret != "" {
		if err := v.Put(vctx, secretName(name, "client"), map[string]string{"clientSecret": in.ClientSecret}); err != nil {
			return nil, err
		}
	} else if old != nil {
		if m, gerr := v.Get(vctx, secretName(name, "client")); gerr == nil && m["clientSecret"] != "" {
			res.SecretStored = true
		}
	}
	if reset {
		_, _ = s.db.sql.ExecContext(ctx, `DELETE FROM oauth_states WHERE tenant=? AND name=?`, p.TenantID, name) // an open authorization must not deliver its code to the new endpoint
	}
	if old != nil && !reset {
		res.Connected, res.TokenExpires = old.Connected, old.TokenExpires
	} else {
		_ = v.Delete(vctx, secretName(name, "token"))
	}
	_, err = s.db.sql.ExecContext(ctx, `INSERT INTO integrations(tenant,name,flow,auth_url,token_url,client_id,scopes,enabled,allowed_roles,allowed_users,connected,token_expires,updated_by,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(tenant,name) DO UPDATE SET flow=excluded.flow,auth_url=excluded.auth_url,token_url=excluded.token_url,client_id=excluded.client_id,scopes=excluded.scopes,enabled=excluded.enabled,allowed_roles=excluded.allowed_roles,allowed_users=excluded.allowed_users,connected=excluded.connected,token_expires=excluded.token_expires,updated_by=excluded.updated_by,updated_at=excluded.updated_at`,
		p.TenantID, name, res.Flow, res.AuthURL, res.TokenURL, res.ClientID, jsonList(res.Scopes), b2i(res.Enabled), jsonList(res.AllowedRoles), jsonList(res.AllowedUsers), b2i(res.Connected), res.TokenExpires, p.UserID, ts(now))
	if err != nil {
		return nil, err
	}
	s.audit(ctx, p.TenantID, p.UserID, "integration.put", name, "ok", map[string]any{"flow": res.Flow, "tokenUrl": res.TokenURL, "enabled": res.Enabled,
		"allowedRoles": res.AllowedRoles, "allowedUsers": len(res.AllowedUsers), "secretChanged": in.ClientSecret != "", "tokensReset": reset && old != nil})
	return res, nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// revokeIntegration removes the stored tokens and disables the integration (the configuration stays); deleteIntegration removes everything.
func (s *Service) revokeIntegration(ctx context.Context, name string, remove bool) error {
	p, err := principal(ctx)
	if err != nil {
		return err
	}
	defer s.lock(p.TenantID + "\x00" + name)()
	if _, err := s.getIntegration(ctx, p.TenantID, name); err != nil {
		if errors.Is(err, errGone) {
			return notFound()
		}
		return err
	}
	v, err := s.vault()
	if err != nil {
		return err
	}
	vctx := tenant.WithPrincipal(ctx, p)
	_ = v.Delete(vctx, secretName(name, "token"))
	action := "integration.revoke"
	if remove {
		_ = v.Delete(vctx, secretName(name, "client"))
		_, err = s.db.sql.ExecContext(ctx, `DELETE FROM integrations WHERE tenant=? AND name=?`, p.TenantID, name)
		action = "integration.delete"
	} else {
		_, err = s.db.sql.ExecContext(ctx, `UPDATE integrations SET connected=0, enabled=0, token_expires='', updated_at=? WHERE tenant=? AND name=?`, ts(s.o.Now()), p.TenantID, name)
	}
	if err != nil {
		return err
	}
	_, _ = s.db.sql.ExecContext(ctx, `DELETE FROM oauth_states WHERE tenant=? AND name=?`, p.TenantID, name) // an open authorization cannot complete after a revoke
	s.audit(ctx, p.TenantID, p.UserID, action, name, "ok", nil)
	return nil
}

// ---- authorization code with PKCE ----

func (s *Service) callbackURL() string {
	base := ""
	if s.o.RedirectBase != nil {
		base = strings.TrimRight(s.o.RedirectBase(), "/")
	}
	if base == "" {
		return ""
	}
	if u, err := url.Parse(base); err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname()))) {
		return "" // the code travels in this URL: https unless the server is on this machine (R113-09)
	}
	return base + s.o.BasePath + "/integrations/oauth/callback"
}

func isLoopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func randB64(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Authorize starts the authorization code flow for the signed-in administrator and returns the provider URL to open.
func (s *Service) Authorize(ctx context.Context, name string) (map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	in, err := s.getIntegration(ctx, p.TenantID, name)
	if err != nil {
		if errors.Is(err, errGone) {
			return nil, notFound()
		}
		return nil, err
	}
	refuse := func(e error, why string) (map[string]any, error) {
		s.audit(ctx, p.TenantID, p.UserID, "integration.authorize", name, "denied", map[string]any{"reason": why})
		return nil, e
	}
	if in.Flow != FlowCode {
		return refuse(apierr.Validation("this integration uses client credentials and needs no authorization", ""), "wrong_flow")
	}
	redirect := s.callbackURL()
	if redirect == "" {
		return refuse(apierr.New(http.StatusConflict, "integrations_not_configured", "the public address of this server is not set or not https", "Ask the operator to set integrations.redirect_base to an https URL (http only for localhost)."), "no_redirect_base")
	}
	now := s.o.Now()
	_, _ = s.db.sql.ExecContext(ctx, `DELETE FROM oauth_states WHERE expires_at<?`, ts(now.Add(-time.Hour)))
	var open int
	_ = s.db.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM oauth_states WHERE tenant=? AND used=0 AND expires_at>?`, p.TenantID, ts(now)).Scan(&open)
	if open >= 20 {
		return refuse(apierr.New(http.StatusTooManyRequests, "too_many_authorizations", "too many authorizations are open", "Finish or wait for the open ones to expire."), "too_many")
	}
	state, verifier := randB64(32), randB64(48)
	sum := sha256.Sum256([]byte(verifier))
	exp := now.Add(s.o.StateTTL)
	if _, err := s.db.sql.ExecContext(ctx, `INSERT INTO oauth_states(state_hash,tenant,user_id,name,verifier,redirect_uri,expires_at) VALUES(?,?,?,?,?,?,?)`,
		hashOf(state), p.TenantID, p.UserID, name, verifier, redirect, ts(exp)); err != nil {
		return nil, err
	}
	u, _ := url.Parse(in.AuthURL)
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", in.ClientID)
	q.Set("redirect_uri", redirect)
	q.Set("state", state)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(sum[:]))
	q.Set("code_challenge_method", "S256")
	if len(in.Scopes) > 0 {
		q.Set("scope", strings.Join(in.Scopes, " "))
	}
	u.RawQuery = q.Encode()
	s.audit(ctx, p.TenantID, p.UserID, "integration.authorize", name, "ok", map[string]any{"expires": ts(exp)})
	return map[string]any{"authorizeUrl": u.String(), "expiresAt": exp}, nil
}

var stateRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

type stateRow struct {
	tenant, user, name, verifier, redirect string
}

// consumeState validates and burns a state: it exists, was not used, did not expire. It is burned even when the exchange later fails.
func (s *Service) consumeState(ctx context.Context, state string) (*stateRow, string, error) {
	if !stateRe.MatchString(state) { // not a state this server issued: no database work for it (R113-06)
		return nil, "", errors.New("bad_state")
	}
	tx, err := s.db.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	var r stateRow
	var used int
	var exp string
	err = tx.QueryRowContext(ctx, `SELECT tenant,user_id,name,verifier,redirect_uri,expires_at,used FROM oauth_states WHERE state_hash=?`, hashOf(state)).
		Scan(&r.tenant, &r.user, &r.name, &r.verifier, &r.redirect, &exp, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", errors.New("unknown_state")
	}
	if err != nil {
		return nil, "", err
	}
	if used == 1 {
		return &r, "replayed_state", errors.New("replayed_state")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE oauth_states SET used=1 WHERE state_hash=? AND used=0`, hashOf(state)); err != nil {
		return nil, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, "", err
	}
	if !s.o.Now().Before(parseTS(exp)) {
		return &r, "expired_state", errors.New("expired_state")
	}
	return &r, "", nil
}

// Callback completes an authorization. It has no signed-in person: the state is the only input that is trusted, and it names the tenant and the
// administrator who started it. The tenant never comes from the request.
func (s *Service) Callback(ctx context.Context, state, code, providerError string) (name string, err error) {
	r, why, err := s.consumeState(ctx, state)
	if err != nil {
		if r != nil { // known state, refused: an audit row in its tenant
			s.audit(ctx, r.tenant, r.user, "integration.callback", r.name, "denied", map[string]any{"reason": why})
		} else if err.Error() == "unknown_state" {
			s.log.Warn("integrations: callback with an unknown state")
		}
		return "", errors.New("invalid state")
	}
	if r.tenant == "" || r.name == "" { // the state is the only trusted input: a row that names no tenant or integration is never acted on
		s.log.Warn("integrations: callback state without a tenant or integration")
		return "", errors.New("invalid state")
	}
	name = r.name
	tctx := tenant.WithPrincipal(ctx, tenant.Principal{TenantID: r.tenant, UserID: r.user})
	fail := func(reason string, e error) (string, error) {
		s.audit(ctx, r.tenant, r.user, "integration.callback", name, "failed", map[string]any{"reason": reason})
		return name, e
	}
	defer s.lock(r.tenant + "\x00" + name)() // serialised with refresh, put, revoke and delete: no token is stored after one of them
	in, gerr := s.getIntegration(tctx, r.tenant, name)
	if gerr != nil {
		return fail("no_integration", errors.New("no such integration"))
	}
	if providerError != "" || code == "" || len(code) > 4096 {
		return fail("provider_refused", errors.New("the provider did not grant access"))
	}
	if r.redirect != s.callbackURL() || in.Flow != FlowCode { // exact match with what the operator configures now
		return fail("redirect_mismatch", errors.New("the redirect address changed"))
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {r.redirect}, "client_id": {in.ClientID}, "code_verifier": {r.verifier}}
	rec, terr := s.tokenRequest(tctx, in, form, nil)
	if terr != nil {
		return fail("token_exchange", errors.New("the token request failed"))
	}
	if err := s.storeToken(tctx, in, rec); err != nil {
		return fail("store", errors.New("the token could not be stored"))
	}
	s.audit(ctx, r.tenant, r.user, "integration.callback", name, "ok", map[string]any{"expires": rec["expires_at"]})
	return name, nil
}

// ---- token endpoint ----

// tokenRequest posts a grant to the integration's token endpoint through the guarded client. Only the status is ever reported, never the body.
func (s *Service) tokenRequest(ctx context.Context, in *Integration, form url.Values, prev map[string]string) (map[string]string, error) {
	if s.noEffects() {
		return nil, errors.New("no_effects")
	}
	if err := s.checkURL(in.TokenURL); err != nil {
		return nil, errors.New("token url refused")
	}
	if v, err := s.vault(); err == nil {
		if m, gerr := v.Get(ctx, secretName(in.Name, "client")); gerr == nil && m["clientSecret"] != "" {
			form.Set("client_secret", m["clientSecret"])
		}
	}
	if in.Flow == FlowClientCreds && len(in.Scopes) > 0 {
		form.Set("scope", strings.Join(in.Scopes, " "))
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, in.TokenURL, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := s.client().Do(req)
	if err != nil {
		return nil, errors.New("token request failed") // the transport error can hold the URL and form: not kept
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxTokenBody))
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("token endpoint answered HTTP %d", resp.StatusCode)
	}
	var tr struct {
		AccessToken  string          `json:"access_token"`
		RefreshToken string          `json:"refresh_token"`
		TokenType    string          `json:"token_type"`
		ExpiresIn    json.RawMessage `json:"expires_in"`
		Scope        string          `json:"scope"`
	}
	if json.Unmarshal(raw, &tr) != nil || tr.AccessToken == "" {
		return nil, errors.New("token endpoint answered without a token")
	}
	exp := int64(3600)
	if n, perr := strconv.ParseInt(strings.Trim(string(tr.ExpiresIn), `" `), 10, 64); perr == nil && n > 0 {
		exp = min(n, 30*24*3600)
	}
	rec := map[string]string{"access_token": tr.AccessToken, "token_type": firstNonEmpty(tr.TokenType, "Bearer"), "scope": tr.Scope,
		"refresh_token": tr.RefreshToken, "expires_at": ts(s.o.Now().Add(time.Duration(exp) * time.Second))}
	if rec["refresh_token"] == "" && prev != nil {
		rec["refresh_token"] = prev["refresh_token"] // a provider that does not rotate keeps the old one
	}
	return rec, nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (s *Service) storeToken(ctx context.Context, in *Integration, rec map[string]string) error {
	v, err := s.vault()
	if err != nil {
		return err
	}
	if err := v.Put(ctx, secretName(in.Name, "token"), rec); err != nil {
		return err
	}
	p, _ := tenant.PrincipalFrom(ctx)
	_, err = s.db.sql.ExecContext(ctx, `UPDATE integrations SET connected=1, token_expires=?, updated_at=? WHERE tenant=? AND name=?`, rec["expires_at"], ts(s.o.Now()), p.TenantID, in.Name)
	return err
}

// Token returns an access token of a named integration for the caller in ctx (the signed-in person or the run principal of a server side feature).
// The integration must be enabled and the caller must hold one of its allowedRoles or be one of its allowedUsers: an administrator is not
// implied. Every refusal and every refresh is an audit row. The token is never put in a log, an audit row or an API answer.
func (s *Service) Token(ctx context.Context, name string) (*Token, error) {
	return s.token(ctx, name, true)
}

func (s *Service) token(ctx context.Context, name string, enforceUse bool) (*Token, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if !nameRe.MatchString(name) { // no lock entry and no query for a name that cannot exist (R114-03)
		return nil, notFound()
	}
	// load reads the integration and checks the grant. It runs once before the lock, so a person who is not granted never waits behind a refresh
	// in flight, and once under the lock, so a put, revoke or delete that ran meanwhile is seen.
	load := func() (*Integration, error) {
		in, err := s.getIntegration(ctx, p.TenantID, name)
		if err != nil {
			if errors.Is(err, errGone) {
				return nil, notFound()
			}
			return nil, err
		}
		if enforceUse {
			why := ""
			switch {
			case !in.Enabled:
				why = "disabled"
			case !slices.Contains(in.AllowedUsers, p.UserID) && !anyIn(p.Roles, in.AllowedRoles):
				why = "not_granted"
			}
			if why != "" {
				s.audit(ctx, p.TenantID, p.UserID, "integration.use", name, "denied", map[string]any{"reason": why})
				return nil, apierr.Forbidden("integration_not_allowed", "this integration is not available to you", "An administrator has to enable it and grant it to your role.")
			}
		}
		return in, nil
	}
	if _, err := load(); err != nil {
		return nil, err
	}
	defer s.lock(p.TenantID + "\x00" + name)()
	in, err := load()
	if err != nil {
		return nil, err
	}
	vctx := tenant.WithPrincipal(ctx, p)
	v, err := s.vault()
	if err != nil {
		return nil, err
	}
	rec, _ := v.Get(vctx, secretName(name, "token"))
	exp := parseTS(rec["expires_at"])
	if rec["access_token"] != "" && s.o.Now().Add(refreshSkew).Before(exp) {
		return &Token{AccessToken: rec["access_token"], TokenType: rec["token_type"], ExpiresAt: exp}, nil
	}
	if s.noEffects() { // a clone must not call the live provider (a rotating refresh token would be spent)
		s.audit(ctx, p.TenantID, p.UserID, "integration.refresh", name, "failed", map[string]any{"reason": "no_effects"})
		return nil, apierr.New(http.StatusConflict, "no_effects", "outbound requests are switched off on this server", "No token is requested while server.no_effects is set.")
	}
	var form url.Values
	switch {
	case in.Flow == FlowClientCreds:
		form = url.Values{"grant_type": {"client_credentials"}, "client_id": {in.ClientID}}
	case rec["refresh_token"] != "":
		form = url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rec["refresh_token"]}, "client_id": {in.ClientID}}
	default:
		s.audit(ctx, p.TenantID, p.UserID, "integration.refresh", name, "failed", map[string]any{"reason": "not_connected"})
		return nil, apierr.New(http.StatusConflict, "integration_not_connected", "the integration is not connected", "An administrator has to authorize it again.")
	}
	nrec, terr := s.tokenRequest(vctx, in, form, rec)
	if terr != nil {
		if in.Flow == FlowCode {
			_, _ = s.db.sql.ExecContext(ctx, `UPDATE integrations SET connected=0 WHERE tenant=? AND name=?`, p.TenantID, name)
		}
		s.audit(ctx, p.TenantID, p.UserID, "integration.refresh", name, "failed", map[string]any{"reason": terr.Error()})
		return nil, apierr.New(http.StatusBadGateway, "integration_token_unavailable", "no token could be obtained from the provider", "An administrator can test the integration or authorize it again.")
	}
	if err := s.storeToken(vctx, in, nrec); err != nil {
		return nil, err
	}
	s.audit(ctx, p.TenantID, p.UserID, "integration.refresh", name, "ok", map[string]any{"expires": nrec["expires_at"]})
	return &Token{AccessToken: nrec["access_token"], TokenType: nrec["token_type"], ExpiresAt: parseTS(nrec["expires_at"])}, nil
}

func anyIn(have, want []string) bool {
	for _, h := range have {
		if slices.Contains(want, h) {
			return true
		}
	}
	return false
}

// testIntegration obtains a token as an administrator (no use grant needed) and reports only whether it worked.
func (s *Service) testIntegration(ctx context.Context, name string) (map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	tok, terr := s.token(ctx, name, false)
	out := map[string]any{"ok": terr == nil}
	if terr != nil {
		var ae *apierr.Error
		if errors.As(terr, &ae) && ae.Code == "not_found" {
			return nil, terr
		}
		out["reason"] = "no_token"
		if errors.As(terr, &ae) {
			out["reason"] = ae.Code
		}
	} else {
		out["expiresAt"] = tok.ExpiresAt
	}
	s.audit(ctx, p.TenantID, p.UserID, "integration.test", name, map[bool]string{true: "ok", false: "failed"}[terr == nil], nil)
	return out, nil
}

// EraseUser is the erasure hook of a removed person (S-029, R143-02): their open authorizations go, and their id leaves every allowed-users list.
// The integration itself (a workspace connection) stays; `updated_by` keeps only the opaque id.
func (s *Service) EraseUser(ctx context.Context, tenantID, userID string) error {
	if _, err := s.db.sql.ExecContext(ctx, `DELETE FROM oauth_states WHERE tenant=? AND user_id=?`, tenantID, userID); err != nil {
		return err
	}
	rows, err := s.db.sql.QueryContext(ctx, `SELECT name, allowed_users FROM integrations WHERE tenant=?`, tenantID)
	if err != nil {
		return err
	}
	type upd struct{ name, users string }
	var todo []upd
	for rows.Next() {
		var name, raw string
		if err := rows.Scan(&name, &raw); err != nil {
			rows.Close()
			return err
		}
		var us []string
		if json.Unmarshal([]byte(raw), &us) != nil {
			continue
		}
		kept := us[:0:0]
		for _, u := range us {
			if u != userID {
				kept = append(kept, u)
			}
		}
		if len(kept) != len(us) {
			b, _ := json.Marshal(kept)
			todo = append(todo, upd{name, string(b)})
		}
	}
	rows.Close()
	for _, u := range todo {
		if _, err := s.db.sql.ExecContext(ctx, `UPDATE integrations SET allowed_users=? WHERE tenant=? AND name=?`, u.users, tenantID, u.name); err != nil {
			return err
		}
	}
	return nil
}
