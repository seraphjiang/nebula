package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

// OAuthConfig turns on the OAuth 2.1 authorization server that MCP clients use to obtain a token
// (authorization code with PKCE, dynamic client registration; MCP authorization specification).
// The access token is an ordinary scoped Nebula token, so it is listed, capped and revoked like any other.
type OAuthConfig struct {
	// Issuer is the public base URL of this deployment including the base path, for example
	// https://<public-host>/<proxy-prefix>. It is what clients see in the metadata; it is never taken from the request.
	Issuer string
	// TokenTTL is read for every token issued, so it can follow a hot reloaded setting. Default 1h.
	TokenTTL func() time.Duration
	// MaxClients caps registered clients (registration is open by design). Default 1000.
	MaxClients int
	// AllowedSchemes lists private-use URI schemes (native apps, for example "<app-scheme>") that may be used as
	// redirect URIs besides https and loopback http.
	AllowedSchemes []string
}

func (c *OAuthConfig) check() error {
	u, err := url.Parse(c.Issuer)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackURL(u))) {
		return errors.New("oauth: the issuer must be the public https base URL (http only on loopback), without query or fragment")
	}
	c.Issuer = strings.TrimRight(c.Issuer, "/")
	if c.MaxClients <= 0 {
		c.MaxClients = 1000
	}
	for _, sc := range c.AllowedSchemes {
		if !schemeRe.MatchString(sc) || deniedSchemes[sc] {
			return fmt.Errorf("oauth: scheme %q cannot be allowed", sc)
		}
	}
	return nil
}

func (c *OAuthConfig) ttl() time.Duration {
	if c.TokenTTL != nil {
		if d := c.TokenTTL(); d > 0 {
			return d
		}
	}
	return time.Hour
}

const (
	oauthCodeTTL     = time.Minute
	oauthFormTTL     = 10 * time.Minute
	oauthMaxForms    = 2000
	oauthMaxRedirect = 10
)

var (
	schemeRe    = regexp.MustCompile(`^[a-z][a-z0-9+.-]{0,63}$`)
	challengeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	verifierRe  = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
	// schemes a redirect can never use: they execute or read content instead of handing a code to an app
	deniedSchemes = map[string]bool{"javascript": true, "data": true, "file": true, "vbscript": true, "about": true, "blob": true, "ftp": true, "http": true, "https": true}
)

// AddAuthenticator lets the consent screen recognise users that another authenticator vouches for (the trusted
// proxy), not only cookie sessions.
func (s *Service) AddAuthenticator(a httpapi.Authenticator) { s.extraAuth = append(s.extraAuth, a) }

// ResourceMetadataURL is where clients find the protected resource metadata ("" when OAuth is off).
func (s *Service) ResourceMetadataURL() string {
	if s.cfg.OAuth == nil {
		return ""
	}
	return s.cfg.OAuth.Issuer + "/.well-known/oauth-protected-resource"
}

func (s *Service) oauthRoutes(mux *http.ServeMux) {
	if s.cfg.OAuth == nil {
		return
	}
	// RFC 8414 / RFC 9728: the well-known path is also tried with the issuer path appended
	for _, p := range []string{"/.well-known/oauth-authorization-server", "/.well-known/oauth-authorization-server/{rest...}"} {
		mux.HandleFunc("GET "+p, s.hOAuthServerMeta)
	}
	for _, p := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/{rest...}"} {
		mux.HandleFunc("GET "+p, s.hOAuthResourceMeta)
	}
	mux.HandleFunc("POST /oauth/register", s.hOAuthRegister)
	mux.HandleFunc("GET /oauth/authorize", s.hOAuthAuthorize)
	mux.HandleFunc("POST /oauth/authorize", s.hOAuthConsent)
	mux.HandleFunc("POST /oauth/login", s.hOAuthLogin)
	mux.HandleFunc("POST /oauth/token", s.hOAuthToken)
}

func oauthScopes() []string {
	var out []string
	for _, sc := range KnownScopes {
		if sc != httpapi.ApproveAuto && sc != "run" && !strings.HasPrefix(sc, "alerts:") && sc != "notify:send" && sc != "mcp:call" { // a human approval bypass and starting workflow runs are never handed out through a consent screen (R55-02)
			out = append(out, sc)
		}
	}
	return out
}

func (s *Service) hOAuthServerMeta(w http.ResponseWriter, r *http.Request) {
	is := s.cfg.OAuth.Issuer
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, 200, map[string]any{
		"issuer": is, "authorization_endpoint": is + "/oauth/authorize", "token_endpoint": is + "/oauth/token",
		"registration_endpoint":                          is + "/oauth/register",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"scopes_supported":                               oauthScopes(),
		"authorization_response_iss_parameter_supported": true,
	})
}

func (s *Service) hOAuthResourceMeta(w http.ResponseWriter, r *http.Request) {
	is := s.cfg.OAuth.Issuer
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, 200, map[string]any{"resource": is + "/mcp", "authorization_servers": []string{is},
		"bearer_methods_supported": []string{"header"}, "scopes_supported": oauthScopes(), "resource_name": "Nebula"})
}

// ---- errors ----

func oauthErr(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

// ---- redirect URIs ----

// validRedirectURI applies the rules for registered redirect URIs: https, loopback http (any port), or a private-use
// scheme the operator allowed. No fragments, no credentials, no wildcards.
func (c *OAuthConfig) validRedirectURI(raw string) error {
	if raw == "" || len(raw) > 2048 || strings.ContainsAny(raw, "*\\\r\n\t ") {
		return errors.New("not a valid redirect URI")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Fragment != "" || strings.Contains(raw, "#") || u.User != nil || u.Opaque != "" {
		return errors.New("a redirect URI must be absolute, without fragment or credentials")
	}
	switch {
	case u.Scheme == "https":
		if u.Hostname() == "" {
			return errors.New("https redirect URI needs a host")
		}
	case u.Scheme == "http":
		if !isLoopbackURL(u) {
			return errors.New("http redirect URIs are only allowed on loopback")
		}
	case slices.Contains(c.AllowedSchemes, u.Scheme):
	default:
		return fmt.Errorf("redirect URI scheme %q is not allowed", u.Scheme)
	}
	return nil
}

// redirectMatches compares exactly, except that a loopback http URI may differ in its port (RFC 8252).
func redirectMatches(registered []string, got string) bool {
	gu, gerr := url.Parse(got)
	for _, reg := range registered {
		if subtle.ConstantTimeCompare([]byte(reg), []byte(got)) == 1 {
			return true
		}
		ru, err := url.Parse(reg)
		if err != nil || gerr != nil || ru.Scheme != "http" || gu.Scheme != "http" || !isLoopbackURL(ru) || !isLoopbackURL(gu) {
			continue
		}
		if ru.Hostname() == gu.Hostname() && ru.EscapedPath() == gu.EscapedPath() && ru.RawQuery == gu.RawQuery {
			return true
		}
	}
	return false
}

// ---- dynamic client registration (RFC 7591) ----

type oauthClient struct {
	ID           string
	Name         string
	RedirectURIs []string
}

func (s *Service) oauthClientByID(ctx context.Context, id string) (*oauthClient, error) {
	var c oauthClient
	var uris string
	err := s.db.QueryRowContext(ctx, `SELECT id, name, redirect_uris FROM oauth_clients WHERE id=?`, id).Scan(&c.ID, &c.Name, &uris)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.RedirectURIs = parseList(uris)
	return &c, nil
}

func (s *Service) hOAuthRegister(w http.ResponseWriter, r *http.Request) {
	if ok, wait := s.allowIPWait(clientIP(r)); !ok {
		w.Header().Set("Retry-After", retrySeconds(wait))
		oauthErr(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many requests")
		return
	}
	var b struct {
		ClientName    string   `json:"client_name"`
		RedirectURIs  []string `json:"redirect_uris"`
		GrantTypes    []string `json:"grant_types"`
		ResponseTypes []string `json:"response_types"`
		AuthMethod    string   `json:"token_endpoint_auth_method"`
	}
	if err := readJSON(r, &b); err != nil {
		oauthErr(w, http.StatusBadRequest, "invalid_client_metadata", "send a JSON body with Content-Type: application/json")
		return
	}
	if len(b.RedirectURIs) == 0 || len(b.RedirectURIs) > oauthMaxRedirect {
		oauthErr(w, http.StatusBadRequest, "invalid_redirect_uri", fmt.Sprintf("send between 1 and %d redirect_uris", oauthMaxRedirect))
		return
	}
	for _, u := range b.RedirectURIs {
		if err := s.cfg.OAuth.validRedirectURI(u); err != nil {
			oauthErr(w, http.StatusBadRequest, "invalid_redirect_uri", err.Error())
			return
		}
	}
	if b.AuthMethod != "" && b.AuthMethod != "none" {
		oauthErr(w, http.StatusBadRequest, "invalid_client_metadata", "only public clients are supported: token_endpoint_auth_method must be none")
		return
	}
	for _, g := range b.GrantTypes {
		if g != "authorization_code" {
			oauthErr(w, http.StatusBadRequest, "invalid_client_metadata", "only the authorization_code grant is supported")
			return
		}
	}
	for _, g := range b.ResponseTypes {
		if g != "code" {
			oauthErr(w, http.StatusBadRequest, "invalid_client_metadata", "only the code response type is supported")
			return
		}
	}
	name := strings.TrimSpace(b.ClientName)
	if name == "" {
		name = "Unnamed client"
	}
	if r := []rune(name); len(r) > 100 {
		name = string(r[:100])
	}
	var n int
	if err := s.db.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM oauth_clients`).Scan(&n); err != nil {
		s.log.Error("oauth: count clients", "err", err)
		oauthErr(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	if n >= s.cfg.OAuth.MaxClients {
		oauthErr(w, http.StatusServiceUnavailable, "temporarily_unavailable", "the client registry is full; ask an operator")
		return
	}
	id := newID("oc_")
	uris := uniq(b.RedirectURIs)
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO oauth_clients(id,name,redirect_uris,created_at) VALUES(?,?,?,?)`, id, name, jsonList(uris), s.unix()); err != nil {
		s.log.Error("oauth: register", "err", err)
		oauthErr(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{"client_id": id, "client_name": name, "redirect_uris": uris, "grant_types": []string{"authorization_code"},
		"response_types": []string{"code"}, "token_endpoint_auth_method": "none", "client_id_issued_at": s.unix()})
}

// ---- authorization request ----

type authzReq struct {
	Client      *oauthClient
	RedirectURI string
	State       string
	Challenge   string
	Scopes      []string
	Resource    string
	RawQuery    string
}

// authzError is a problem with the request. Redirect says whether it may be reported to the client's redirect URI;
// problems with the client or redirect URI itself are only ever shown to the user.
type authzError struct {
	Code, Desc string
	Redirect   bool
}

func (e *authzError) Error() string { return e.Code + ": " + e.Desc }

func (s *Service) parseAuthz(ctx context.Context, q url.Values) (*authzReq, *authzError) {
	c, err := s.oauthClientByID(ctx, q.Get("client_id"))
	if err != nil {
		return nil, &authzError{"server_error", "the request could not be processed", false}
	}
	if c == nil {
		return nil, &authzError{"invalid_request", "unknown client", false}
	}
	ru := q.Get("redirect_uri")
	if ru == "" || !redirectMatches(c.RedirectURIs, ru) {
		return nil, &authzError{"invalid_request", "the redirect_uri is not registered for this client", false}
	}
	req := &authzReq{Client: c, RedirectURI: ru, State: q.Get("state"), RawQuery: q.Encode()}
	if len(req.State) > 512 {
		return nil, &authzError{"invalid_request", "state is too long", false}
	}
	bad := func(code, desc string) (*authzReq, *authzError) { return req, &authzError{code, desc, true} }
	if len(q["response_type"]) != 1 || q.Get("response_type") != "code" {
		return bad("unsupported_response_type", "only response_type=code is supported")
	}
	if len(q["code_challenge"]) != 1 || !challengeRe.MatchString(q.Get("code_challenge")) {
		return bad("invalid_request", "a PKCE code_challenge (S256) is required")
	}
	if q.Get("code_challenge_method") != "S256" {
		return bad("invalid_request", "code_challenge_method must be S256; plain is not supported")
	}
	req.Challenge = q.Get("code_challenge")
	if res := q.Get("resource"); res != "" {
		is := s.cfg.OAuth.Issuer
		if res != is && res != is+"/" && res != is+"/mcp" {
			return bad("invalid_target", "the resource is not served by this authorization server")
		}
		req.Resource = res
	}
	if sc := strings.Fields(q.Get("scope")); len(sc) > 0 {
		for _, x := range sc {
			if !slices.Contains(oauthScopes(), x) {
				return bad("invalid_scope", "unknown scope "+x)
			}
		}
		req.Scopes = uniq(sc)
	}
	return req, nil
}

// oauthPrincipal identifies the user at the consent screen: a cookie session, or the trusted proxy.
func (s *Service) oauthPrincipal(r *http.Request) (tenant.Principal, bool) {
	if p, _, ok := s.principalFromCookie(r, false); ok {
		return p, true
	}
	for _, a := range s.extraAuth {
		if p, ok := a.Authenticate(r); ok && p.TenantID != "" {
			return p, true
		}
	}
	return tenant.Principal{}, false
}

// grantable is what the consent screen offers: what was asked for, limited to what the user holds.
func grantable(req *authzReq, p tenant.Principal) []string {
	asked := req.Scopes
	if len(asked) == 0 {
		asked = []string{"read", "query"}
	}
	var out []string
	for _, sc := range asked {
		if p.HasScope(sc) {
			out = append(out, sc)
		}
	}
	return out
}

func pageHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
}

var pageTmpl = template.Must(template.New("p").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}}</title><style>body{font:16px/1.5 system-ui,sans-serif;max-width:30rem;margin:3rem auto;padding:0 1rem;color:#1b1f24;background:#fff}
@media(prefers-color-scheme:dark){body{color:#e6e8eb;background:#14171a}input,button{color:inherit;background:#22272c;border:1px solid #555}}
input{display:block;width:100%;box-sizing:border-box;margin:.25rem 0 1rem;padding:.5rem}button{padding:.5rem 1rem;margin-right:.5rem;cursor:pointer}
.err{color:#b3261e}code{background:rgba(127,127,127,.2);padding:0 .25rem}</style></head><body><h1>{{.Title}}</h1>
{{if .Error}}<p class="err" role="alert">{{.Error}}</p>{{end}}
{{if eq .Kind "error"}}<p>{{.Message}}</p>{{end}}
{{if eq .Kind "login"}}<form method="post" action="{{.Action}}"><input type="hidden" name="return" value="{{.Return}}">
<label>Username<input name="username" autocomplete="username" required></label><label>Password<input name="password" type="password" autocomplete="current-password" required></label>
<button type="submit">Sign in</button></form>{{if .SSO}}<p><a href="{{.SSO}}">Sign in with single sign-on</a></p>{{end}}{{end}}
{{if eq .Kind "consent"}}<p><strong>{{.Client}}</strong> asks to use Nebula as <strong>{{.User}}</strong> with these permissions:</p>
<ul>{{range .Scopes}}<li><code>{{.}}</code></li>{{end}}</ul><p>It will receive an access token that expires in {{.Expires}}. You can revoke it any time under your API tokens.</p>
<form method="post" action="{{.Action}}"><input type="hidden" name="form_token" value="{{.FormToken}}">
<button type="submit" name="decision" value="approve">Allow</button><button type="submit" name="decision" value="deny">Deny</button></form>{{end}}
</body></html>`))

type pageData struct {
	Title, Kind, Error, Message, Action, Return, SSO, Client, User, FormToken, Expires string
	Scopes                                                                             []string
}

func (s *Service) renderPage(w http.ResponseWriter, status int, d pageData) {
	pageHeaders(w)
	w.WriteHeader(status)
	_ = pageTmpl.Execute(w, d)
}

func (s *Service) authzErrorPage(w http.ResponseWriter, e *authzError) {
	s.renderPage(w, http.StatusBadRequest, pageData{Title: "Cannot authorize", Kind: "error", Message: e.Desc})
}

// redirectError reports an error to the client's redirect URI (never for a bad client or redirect URI).
func (s *Service) redirectError(w http.ResponseWriter, r *http.Request, req *authzReq, code, desc string) {
	u, err := url.Parse(req.RedirectURI)
	if err != nil {
		s.authzErrorPage(w, &authzError{Code: code, Desc: desc})
		return
	}
	q := u.Query()
	q.Set("error", code)
	q.Set("error_description", desc)
	if req.State != "" {
		q.Set("state", req.State)
	}
	q.Set("iss", s.cfg.OAuth.Issuer)
	u.RawQuery = q.Encode()
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (s *Service) hOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req, aerr := s.parseAuthz(r.Context(), q)
	if aerr != nil {
		if aerr.Redirect {
			s.redirectError(w, r, req, aerr.Code, aerr.Desc)
		} else {
			s.authzErrorPage(w, aerr)
		}
		return
	}
	p, ok := s.oauthPrincipal(r)
	if !ok {
		d := pageData{Title: "Sign in to continue", Kind: "login", Action: s.cfg.BasePath + "/oauth/login", Return: req.RawQuery}
		if s.oidc != nil {
			d.SSO = s.cfg.BasePath + "/auth/oidc/login?return_to=" + url.QueryEscape(s.cfg.BasePath+"/oauth/authorize?"+req.RawQuery)
		}
		s.renderPage(w, http.StatusOK, d)
		return
	}
	scopes := grantable(req, p)
	if len(scopes) == 0 {
		s.redirectError(w, r, req, "access_denied", "your account does not hold any of the requested permissions")
		return
	}
	tok := s.newOAuthForm(oauthForm{req: req, tenantID: p.TenantID, userID: p.UserID, scopes: scopes})
	s.renderPage(w, http.StatusOK, pageData{Title: "Authorize access", Kind: "consent", Action: s.cfg.BasePath + "/oauth/authorize", FormToken: tok,
		Client: req.Client.Name, User: displayName(p), Scopes: scopes, Expires: s.cfg.OAuth.ttl().Round(time.Minute).String()})
}

func displayName(p tenant.Principal) string {
	if p.Name != "" {
		return p.Name
	}
	return p.UserID
}

// ---- consent ----

type oauthForm struct {
	req      *authzReq
	tenantID string
	userID   string
	scopes   []string
	expires  time.Time
}

func (s *Service) newOAuthForm(f oauthForm) string {
	tok := randToken(24)
	f.expires = s.now().Add(oauthFormTTL)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.oauthForms) >= oauthMaxForms {
		for k, v := range s.oauthForms {
			if s.now().After(v.expires) {
				delete(s.oauthForms, k)
			}
		}
		if len(s.oauthForms) >= oauthMaxForms {
			for k := range s.oauthForms { // still full: drop an arbitrary entry rather than grow without bound
				delete(s.oauthForms, k)
				break
			}
		}
	}
	s.oauthForms[hashSecret(tok)] = f
	return tok
}

// takeOAuthForm returns and removes the form: a consent form works once.
func (s *Service) takeOAuthForm(tok string) (oauthForm, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := hashSecret(tok)
	f, ok := s.oauthForms[h]
	delete(s.oauthForms, h)
	if !ok || s.now().After(f.expires) {
		return oauthForm{}, false
	}
	return f, true
}

func (s *Service) hOAuthConsent(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.sameOrigin(r) {
		s.authzErrorPage(w, &authzError{Code: "invalid_request", Desc: "the form could not be verified; start again from the application"})
		return
	}
	f, ok := s.takeOAuthForm(r.PostForm.Get("form_token"))
	p, authed := s.oauthPrincipal(r)
	// the form is bound to the user it was shown to: a form token copied into another session is worthless
	if !ok || !authed || p.TenantID != f.tenantID || p.UserID != f.userID {
		s.authzErrorPage(w, &authzError{Code: "invalid_request", Desc: "this form expired or does not belong to your session; start again from the application"})
		return
	}
	if r.PostForm.Get("decision") != "approve" {
		s.redirectError(w, r, f.req, "access_denied", "the user denied the request")
		return
	}
	ds := p.Datasources
	if ds == nil {
		ds = []string{"*"}
	}
	code := "nbc_" + randToken(32)
	_, err := s.db.ExecContext(r.Context(), `INSERT INTO oauth_codes(hash,client_id,tenant_id,user_id,redirect_uri,challenge,scopes,datasources,resource,expires_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		hashSecret(code), f.req.Client.ID, f.tenantID, f.userID, f.req.RedirectURI, f.req.Challenge, jsonList(f.scopes), jsonList(ds), f.req.Resource, s.now().Add(oauthCodeTTL).Unix())
	if err != nil {
		s.log.Error("oauth: store code", "err", err)
		s.authzErrorPage(w, &authzError{Code: "server_error", Desc: "could not issue the authorization code"})
		return
	}
	u, _ := url.Parse(f.req.RedirectURI)
	q := u.Query()
	q.Set("code", code)
	if f.req.State != "" {
		q.Set("state", f.req.State)
	}
	q.Set("iss", s.cfg.OAuth.Issuer)
	u.RawQuery = q.Encode()
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// hOAuthLogin signs a local user in from the consent flow and sends them back to the authorization request.
func (s *Service) hOAuthLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !s.sameOrigin(r) {
		s.authzErrorPage(w, &authzError{Code: "invalid_request", Desc: "the form could not be verified"})
		return
	}
	query := r.PostForm.Get("return")
	q, err := url.ParseQuery(query)
	if err != nil {
		s.authzErrorPage(w, &authzError{Code: "invalid_request", Desc: "bad request"})
		return
	}
	// the request being resumed must itself be valid, so this form cannot be used to bounce users anywhere
	if _, aerr := s.parseAuthz(r.Context(), q); aerr != nil && !aerr.Redirect {
		s.authzErrorPage(w, aerr)
		return
	}
	again := func(msg string, status int) {
		d := pageData{Title: "Sign in to continue", Kind: "login", Action: s.cfg.BasePath + "/oauth/login", Return: query, Error: msg}
		s.renderPage(w, status, d)
	}
	if ok, wait := s.allowIPWait(clientIP(r)); !ok {
		w.Header().Set("Retry-After", retrySeconds(wait))
		again("Too many attempts. Wait a minute.", http.StatusTooManyRequests)
		return
	}
	tid := s.TenantForHost(r.Host)
	u, err := s.Login(r.Context(), tid, r.PostForm.Get("username"), r.PostForm.Get("password"))
	var le lockedError
	switch {
	case errors.As(err, &le):
		w.Header().Set("Retry-After", retrySeconds(le.until.Sub(s.now())))
		again("Too many failed attempts. Try again later.", http.StatusTooManyRequests)
		return
	case errors.Is(err, errBadLogin):
		again("Invalid username or password.", http.StatusUnauthorized)
		return
	case err != nil:
		s.log.Error("oauth: login", "err", err)
		again("Something went wrong. Try again.", http.StatusInternalServerError)
		return
	}
	if _, err := s.startSession(w, r, u); err != nil {
		s.log.Error("oauth: session", "err", err)
		again("Something went wrong. Try again.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, s.cfg.BasePath+"/oauth/authorize?"+q.Encode(), http.StatusSeeOther)
}

// ---- token endpoint ----

func (s *Service) hOAuthToken(w http.ResponseWriter, r *http.Request) {
	if ok, wait := s.allowIPWait(clientIP(r)); !ok {
		w.Header().Set("Retry-After", retrySeconds(wait))
		oauthErr(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many requests")
		return
	}
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/x-www-form-urlencoded") {
		oauthErr(w, http.StatusBadRequest, "invalid_request", "send application/x-www-form-urlencoded")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		oauthErr(w, http.StatusBadRequest, "invalid_request", "unreadable form")
		return
	}
	f := r.PostForm
	if f.Get("grant_type") != "authorization_code" {
		oauthErr(w, http.StatusBadRequest, "unsupported_grant_type", "only authorization_code is supported")
		return
	}
	code, verifier := f.Get("code"), f.Get("code_verifier")
	if code == "" || len(code) > 200 {
		oauthErr(w, http.StatusBadRequest, "invalid_request", "code is required")
		return
	}
	if !verifierRe.MatchString(verifier) {
		oauthErr(w, http.StatusBadRequest, "invalid_request", "a code_verifier of 43 to 128 characters is required")
		return
	}
	ctx := r.Context()
	var row struct {
		client, tenant, user, redirect, challenge, scopes, ds, token string
		exp                                                          int64
		used                                                         int
	}
	h := hashSecret(code)
	err := s.db.QueryRowContext(ctx, `SELECT client_id,tenant_id,user_id,redirect_uri,challenge,scopes,datasources,expires_at,used,token_id FROM oauth_codes WHERE hash=?`, h).
		Scan(&row.client, &row.tenant, &row.user, &row.redirect, &row.challenge, &row.scopes, &row.ds, &row.exp, &row.used, &row.token)
	if errors.Is(err, sql.ErrNoRows) {
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "the authorization code is invalid or expired")
		return
	}
	if err != nil {
		s.log.Error("oauth: code lookup", "err", err)
		oauthErr(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	if row.used != 0 {
		// replay: assume the code leaked and take back the token it produced
		if row.token != "" {
			_, _ = s.db.ExecContext(ctx, `UPDATE tokens SET revoked_at=? WHERE id=? AND revoked_at=0`, s.unix(), row.token)
			s.log.Warn("oauth: authorization code replayed; the token issued from it was revoked", "tenant", row.tenant)
		}
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "the authorization code was already used")
		return
	}
	// every other check burns the code first, so a wrong guess cannot be retried against the same code
	burn := func() bool {
		res, err := s.db.ExecContext(ctx, `UPDATE oauth_codes SET used=1 WHERE hash=? AND used=0`, h)
		if err != nil {
			return false
		}
		n, _ := res.RowsAffected()
		return n == 1
	}
	if !burn() { // lost a race with another redemption of the same code
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "the authorization code was already used")
		return
	}
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	switch {
	case s.unix() >= row.exp:
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "the authorization code is invalid or expired")
		return
	case f.Get("client_id") != row.client:
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "the code was issued to a different client")
		return
	case f.Get("redirect_uri") != row.redirect:
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "redirect_uri does not match the authorization request")
		return
	case subtle.ConstantTimeCompare([]byte(computed), []byte(row.challenge)) != 1:
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "the code_verifier does not match")
		return
	}
	u, err := s.userByID(ctx, row.tenant, row.user)
	if err != nil || u == nil || u.Disabled {
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "the user is no longer allowed to sign in")
		return
	}
	scopes, ds := parseList(row.scopes), parseList(row.ds)
	p := tenant.Principal{TenantID: row.tenant, UserID: row.user, Name: u.Username, Roles: []string{"oauth"}, Scopes: scopes, AuthMethod: tenant.AuthOAuth}
	if !slices.Contains(ds, "*") {
		p.Datasources = ds
	}
	label := "OAuth"
	if c, _ := s.oauthClientByID(ctx, row.client); c != nil {
		label = "OAuth: " + c.Name
	}
	ttl := s.cfg.OAuth.ttl()
	tk, err := s.CreateToken(ctx, p, scopes, ds, ttl, label)
	if err != nil {
		s.log.Error("oauth: mint token", "err", err)
		oauthErr(w, http.StatusBadRequest, "invalid_scope", "the permissions can no longer be granted")
		return
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE oauth_codes SET token_id=? WHERE hash=?`, tk.ID, h)
	oauthTokenHeaders(w)
	writeJSON(w, 200, map[string]any{"access_token": tk.Token, "token_type": "Bearer", "expires_in": int(ttl.Seconds()), "scope": strings.Join(tk.Scopes, " ")})
}

func oauthTokenHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
}
