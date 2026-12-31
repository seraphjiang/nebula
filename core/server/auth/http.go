package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

const (
	cookieSession = "nebula_session"
	cookieCSRF    = "nebula_csrf"
	cookieFlow    = "nebula_oidc_flow"
	headerCSRF    = "X-CSRF-Token"
)

// Module returns the httpapi.Module: operations, non-spec routes (login, logout, setup, OIDC) and authenticators.
func (s *Service) Module() httpapi.Module {
	hs := s.handlers()
	for id, h := range s.accessHandlers() {
		hs[id] = h
	}
	return httpapi.Module{
		Name:           "auth",
		Handlers:       hs,
		Routes:         s.routes,
		Authenticators: []httpapi.Authenticator{tokenAuthenticator{s}, sessionAuthenticator{s}},
	}
}

// ---- authenticators ----

type tokenAuthenticator struct{ s *Service }

func (a tokenAuthenticator) Authenticate(r *http.Request) (tenant.Principal, bool) {
	h := r.Header.Get("Authorization")
	if len(h) < 7 || !strings.EqualFold(h[:7], "bearer ") {
		return tenant.Principal{}, false
	}
	tok := strings.TrimSpace(h[7:])
	if !strings.HasPrefix(tok, tokenPrefix) || len(tok) > 200 {
		return tenant.Principal{}, false
	}
	return a.s.authToken(r.Context(), tok)
}

type sessionAuthenticator struct{ s *Service }

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

func (a sessionAuthenticator) Authenticate(r *http.Request) (tenant.Principal, bool) {
	p, _, ok := a.s.principalFromCookie(r, true)
	return p, ok
}

// principalFromCookie authenticates the session cookie. For anything but GET/HEAD/OPTIONS it also demands
// the CSRF header and a same-origin Origin, so a forged cross-site request is refused as unauthenticated.
func (s *Service) principalFromCookie(r *http.Request, enforceCSRF bool) (tenant.Principal, *sessionRow, bool) {
	c, err := r.Cookie(cookieSession)
	if err != nil || c.Value == "" || len(c.Value) > 128 {
		return tenant.Principal{}, nil, false
	}
	row, err := s.lookupSession(r.Context(), c.Value)
	if err != nil || row == nil {
		return tenant.Principal{}, nil, false
	}
	if enforceCSRF && !safeMethod(r.Method) {
		if !s.sameOrigin(r) || !eq(hashSecret(r.Header.Get(headerCSRF)), row.csrfHash) || r.Header.Get(headerCSRF) == "" {
			s.log.Warn("auth: cookie-authenticated write refused (csrf)", "method", r.Method, "path", r.URL.Path)
			return tenant.Principal{}, nil, false
		}
	}
	u, err := s.userByID(r.Context(), row.tenantID, row.userID)
	if err != nil || u == nil || u.Disabled {
		return tenant.Principal{}, nil, false
	}
	p, err := s.effective(r.Context(), u)
	if err != nil || len(p.Scopes) == 0 {
		return tenant.Principal{}, nil, false
	}
	return p, row, true
}

func (s *Service) sameOrigin(r *http.Request) bool {
	if sf := r.Header.Get("Sec-Fetch-Site"); sf == "cross-site" {
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return true // non-browser client or same-origin navigation; the CSRF token still applies
	}
	for _, t := range s.cfg.TrustedOrigins {
		if o == t {
			return true
		}
	}
	u, err := url.Parse(o)
	if err != nil {
		return false
	}
	if u.Host == r.Host {
		return true
	}
	if s.oidc != nil {
		if ru, err := url.Parse(s.oidc.cfg.RedirectURL); err == nil && ru.Host == u.Host {
			return true
		}
	}
	return false
}

// ---- cookies ----

func (s *Service) cookiePath() string {
	if s.cfg.BasePath == "" {
		return "/"
	}
	return s.cfg.BasePath + "/"
}

func (s *Service) setCookie(w http.ResponseWriter, name, val string, maxAge int, httpOnly bool) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: val, Path: s.cookiePath(), MaxAge: maxAge, HttpOnly: httpOnly,
		Secure: !s.cfg.InsecureCookies, SameSite: http.SameSiteLaxMode})
}

func (s *Service) startSession(w http.ResponseWriter, r *http.Request, u *User) (Session, error) {
	// fixation: whatever session cookie the browser sent is revoked, and the new id is always server-generated
	if c, err := r.Cookie(cookieSession); err == nil {
		s.DeleteSession(r.Context(), c.Value)
	}
	sess, err := s.NewSession(r.Context(), u.tenantID, u.ID)
	if err != nil {
		return sess, err
	}
	maxAge := int(sess.ExpiresAt.Sub(s.now()).Seconds())
	s.setCookie(w, cookieSession, sess.ID, maxAge, true)
	s.setCookie(w, cookieCSRF, sess.CSRF, maxAge, false) // readable by the page's JS so it can echo it in X-CSRF-Token
	return sess, nil
}

func (s *Service) clearSession(w http.ResponseWriter) {
	s.setCookie(w, cookieSession, "", -1, true)
	s.setCookie(w, cookieCSRF, "", -1, false)
}

// ---- plain routes ----

func (s *Service) routes(mux *http.ServeMux, base string) {
	mux.HandleFunc("GET /auth/status", s.hStatus)
	mux.HandleFunc("POST /auth/setup", s.hSetup)
	mux.HandleFunc("POST /auth/login", s.hLogin)
	mux.HandleFunc("POST /auth/logout", s.hLogout)
	if s.oidc != nil {
		mux.HandleFunc("GET /auth/oidc/login", s.hOIDCLogin)
		mux.HandleFunc("GET /auth/oidc/callback", s.hOIDCCallback)
	}
	s.oauthRoutes(mux)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func writeErr(w http.ResponseWriter, err error) {
	e := apierr.From(err)
	if e.Status == http.StatusInternalServerError {
		// the server logs details elsewhere; nothing internal reaches the client
		e = apierr.Internal()
	}
	writeJSON(w, e.Status, e)
}

// readJSON accepts only application/json, which a cross-site HTML form cannot send without a CORS preflight.
func readJSON(r *http.Request, v any) error {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if !strings.HasPrefix(ct, "application/json") {
		return apierr.New(http.StatusUnsupportedMediaType, "unsupported_media_type", "send Content-Type: application/json", "")
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil || json.Unmarshal(b, v) != nil {
		return apierr.Validation("the request body is not valid JSON", "")
	}
	return nil
}

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func (s *Service) hStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"setupRequired": s.SetupRequired(), "localLogin": true, "oidc": s.oidc != nil})
}

func (s *Service) hSetup(w http.ResponseWriter, r *http.Request) {
	if ok, wait := s.allowIPWait(clientIP(r)); !ok {
		w.Header().Set("Retry-After", retrySeconds(wait))
		writeErr(w, apierr.New(http.StatusTooManyRequests, "rate_limited", "too many attempts", "Wait a minute."))
		return
	}
	var b struct{ Token, Username, Password string }
	if err := readJSON(r, &b); err != nil {
		writeErr(w, err)
		return
	}
	u, err := s.Setup(r.Context(), b.Token, b.Username, b.Password)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.log.Info("auth: first admin created", "user", u.Username)
	writeJSON(w, 201, map[string]any{"id": u.ID, "username": u.Username, "roles": u.Roles})
}

func (s *Service) hLogin(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) { // login CSRF: do not let another site sign the victim into the attacker's account
		writeErr(w, apierr.Forbidden("csrf", "cross-site login refused", ""))
		return
	}
	if ok, wait := s.allowIPWait(clientIP(r)); !ok {
		w.Header().Set("Retry-After", retrySeconds(wait))
		writeErr(w, apierr.New(http.StatusTooManyRequests, "rate_limited", "too many login attempts", "Wait a minute."))
		return
	}
	var b struct{ Username, Password string }
	if err := readJSON(r, &b); err != nil {
		writeErr(w, err)
		return
	}
	tid := s.TenantForHost(r.Host)
	u, err := s.Login(r.Context(), tid, b.Username, b.Password)
	var le lockedError
	switch {
	case errors.As(err, &le):
		w.Header().Set("Retry-After", retrySeconds(le.until.Sub(s.now())))
		s.log.Warn("auth: login blocked by lockout", "tenant", tid, "ip", clientIP(r))
		writeErr(w, apierr.New(http.StatusTooManyRequests, "locked", "too many failed logins; try again later", "The lock lasts 15 minutes. If you cannot wait, ask an administrator to unlock the account; the only administrator runs \"nebula auth unlock <username>\" on the server."))
		return
	case errors.Is(err, errBadLogin):
		s.log.Warn("auth: login failed", "tenant", tid, "ip", clientIP(r))
		writeErr(w, apierr.New(http.StatusUnauthorized, "invalid_credentials", "invalid username or password", ""))
		return
	case err != nil:
		s.log.Error("auth: login", "err", err)
		writeErr(w, apierr.Internal())
		return
	}
	sess, err := s.startSession(w, r, u)
	if err != nil {
		s.log.Error("auth: session", "err", err)
		writeErr(w, apierr.Internal())
		return
	}
	p, _ := s.effective(r.Context(), u)
	writeJSON(w, 200, map[string]any{"user": map[string]any{"id": u.ID, "username": u.Username, "tenant": u.tenantID},
		"roles": p.Roles, "scopes": p.Scopes, "csrfToken": sess.CSRF, "expiresAt": sess.ExpiresAt.UTC()})
}

func (s *Service) hLogout(w http.ResponseWriter, r *http.Request) {
	// goes through the same CSRF gate as every cookie-authenticated write
	if _, row, ok := s.principalFromCookie(r, true); !ok || row == nil {
		writeErr(w, apierr.Unauthorized("no valid session"))
		return
	}
	c, _ := r.Cookie(cookieSession)
	s.DeleteSession(r.Context(), c.Value)
	s.clearSession(w)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func safeReturnTo(v, base string) string {
	def := base + "/"
	if v == "" || !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") || strings.ContainsAny(v, "\\\r\n") {
		return def
	}
	if base != "" && v != base && !strings.HasPrefix(v, base+"/") {
		return base + v
	}
	return v
}

func (s *Service) hOIDCLogin(w http.ResponseWriter, r *http.Request) {
	if ok, wait := s.allowIPWait(clientIP(r)); !ok {
		w.Header().Set("Retry-After", retrySeconds(wait))
		writeErr(w, apierr.New(http.StatusTooManyRequests, "rate_limited", "too many attempts", "Wait a minute."))
		return
	}
	authURL, flow, err := s.oidcBegin(r.Context(), safeReturnTo(r.URL.Query().Get("return_to"), s.cfg.BasePath))
	if err != nil {
		s.log.Error("auth: oidc begin", "err", err)
		writeErr(w, apierr.New(http.StatusBadGateway, "oidc_unavailable", "the identity provider is not reachable", "Try again later."))
		return
	}
	s.setCookie(w, cookieFlow, flow, 600, true)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *Service) hOIDCCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	flowC, _ := r.Cookie(cookieFlow)
	flow := ""
	if flowC != nil {
		flow = flowC.Value
	}
	s.setCookie(w, cookieFlow, "", -1, true) // the flow cookie is single use
	if e := q.Get("error"); e != "" {
		s.log.Warn("oidc: issuer returned an error", "error", e)
		writeErr(w, apierr.Forbidden("oidc_login_failed", "the identity provider refused the login", "Start again at /auth/oidc/login."))
		return
	}
	u, returnTo, err := s.oidcFinish(r.Context(), flow, q.Get("state"), q.Get("code"), r.Host)
	if err != nil {
		var oe OIDCError
		if errors.As(err, &oe) {
			writeErr(w, apiErrFor(err))
		} else {
			s.log.Error("auth: oidc finish", "err", err)
			writeErr(w, apierr.Internal())
		}
		return
	}
	if _, err := s.startSession(w, r, u); err != nil {
		writeErr(w, apierr.Internal())
		return
	}
	http.Redirect(w, r, returnTo, http.StatusFound)
}

// ---- spec operations ----

func decodeBody[T any](r *httpapi.Request) (T, error) {
	var v T
	if len(r.Body) == 0 {
		return v, nil
	}
	if err := json.Unmarshal(r.Body, &v); err != nil {
		return v, apierr.Validation("the request body does not match the schema", err.Error())
	}
	return v, nil
}

func me(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return p, apierr.Unauthorized("missing or invalid credentials")
	}
	return p, nil
}

func (s *Service) handlers() map[string]httpapi.Handler {
	return map[string]httpapi.Handler{
		"getMe": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			return map[string]any{"id": p.UserID, "name": p.Name, "tenant": p.TenantID, "roles": p.Roles, "scopes": p.Scopes, "datasources": p.Datasources}, nil
		},
		"createToken": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			b, err := decodeBody[struct {
				Scopes      []string `json:"scopes"`
				Datasources []string `json:"datasources"`
				TTLSeconds  int      `json:"ttlSeconds"`
				Label       string   `json:"label"`
			}](r)
			if err != nil {
				return nil, err
			}
			if r.DryRun { // validate without minting
				return nil, s.ValidateToken(ctx, p, b.Scopes, b.Datasources, time.Duration(b.TTLSeconds)*time.Second, b.Label)
			}
			return s.CreateToken(ctx, p, b.Scopes, b.Datasources, time.Duration(b.TTLSeconds)*time.Second, b.Label)
		},
		"listTokens": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			items, err := s.ListTokens(ctx, p, p.HasScope("admin") && r.Query.Get("all") == "true")
			return map[string]any{"items": items}, err
		},
		"rotateToken": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			if r.DryRun {
				return nil, nil
			}
			return s.RotateToken(ctx, p, r.Path["id"])
		},
		"revokeToken": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			return nil, s.RevokeToken(ctx, p, r.Path["id"])
		},
		"listRoles": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			items, err := s.ListRoles(ctx, p.TenantID)
			return map[string]any{"items": items}, err
		},
		"putRole": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			b, err := decodeBody[Role](r)
			if err != nil {
				return nil, err
			}
			b.Name = r.Path["name"]
			if err := s.requireSession(ctx, p, "access.role.put"); err != nil {
				return nil, err
			}
			if err := s.PutRoleBy(ctx, p, b, r.DryRun); err != nil {
				return nil, err
			}
			return b, nil
		},
		"deleteRole": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.requireSession(ctx, p, "access.role.delete"); err != nil {
				return nil, err
			}
			return nil, s.DeleteRoleBy(ctx, p, r.Path["name"], r.DryRun)
		},
		"listGroupMappings": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			items, err := s.ListGroupMappings(ctx, p.TenantID)
			return map[string]any{"items": items}, err
		},
		"putGroupMapping": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			b, err := decodeBody[GroupMapping](r)
			if err != nil {
				return nil, err
			}
			if err := s.requireSession(ctx, p, "access.binding.put"); err != nil {
				return nil, err
			}
			if r.DryRun {
				return b, nil
			}
			return b, s.PutGroupMappingBy(ctx, p, b.Group, b.Role)
		},
		"deleteGroupMapping": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.requireSession(ctx, p, "access.binding.delete"); err != nil {
				return nil, err
			}
			return nil, s.DeleteGroupMappingBy(ctx, p, r.Query.Get("group"), r.Query.Get("role"))
		},
		"listUsers": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			items, err := s.ListUsers(ctx, p.TenantID)
			if err != nil {
				return nil, err
			}
			ptrs := make([]*User, len(items))
			for i := range items {
				ptrs[i] = &items[i]
			}
			if err := s.MarkLocks(ctx, p, ptrs); err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"createUser": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			b, err := decodeBody[struct {
				Username string   `json:"username"`
				Password string   `json:"password"`
				Roles    []string `json:"roles"`
			}](r)
			if err != nil {
				return nil, err
			}
			if err := s.requireSession(ctx, p, "access.user.create"); err != nil {
				return nil, err
			}
			if err := s.CheckHold(ctx, p, b.Roles); err != nil { // nobody creates a person with a role they do not hold
				return nil, err
			}
			if r.DryRun {
				return nil, nil
			}
			return s.CreateUser(ctx, p.TenantID, b.Username, b.Password, b.Roles)
		},
		"updateUser": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			b, err := decodeBody[struct {
				Roles    *[]string `json:"roles"`
				Disabled *bool     `json:"disabled"`
				Password *string   `json:"password"`
				Unlock   bool      `json:"unlock"`
			}](r)
			if err != nil {
				return nil, err
			}
			if err := s.requireSession(ctx, p, "access.user.update"); err != nil {
				return nil, err
			}
			if b.Unlock { // a lock is cleared only with the administrator's own password (step-up) and the audit row of the unlock route (R158-03)
				return nil, apierr.Validation("unlock is not done here: use POST /v1/auth/users/{id}/unlock with your own password", "Send POST /v1/auth/users/{id}/unlock with `password`.")
			}
			if b.Roles != nil {
				if err := s.CheckHold(ctx, p, *b.Roles); err != nil {
					return nil, err
				}
			}
			if r.DryRun {
				return nil, nil
			}
			u, err := s.UpdateUserBy(ctx, p, r.Path["id"], UserPatch{Roles: b.Roles, Disabled: b.Disabled, Password: b.Password, Unlock: b.Unlock})
			if err != nil || u == nil {
				return u, err
			}
			if err := s.MarkLocks(ctx, p, []*User{u}); err != nil {
				return nil, err
			}
			return u, nil
		},
		"unlockUser": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			b, err := decodeBody[struct {
				Password string `json:"password"`
			}](r)
			if err != nil {
				return nil, err
			}
			if err := s.requireSession(ctx, p, "access.user.unlock"); err != nil { // a token or a service identity never clears a lock
				return nil, err
			}
			if b.Password == "" || len(b.Password) > maxPassword {
				return nil, apierr.Forbidden("step_up_required", "confirm your identity again with your own current password", "Send your password as `password`.")
			}
			if err := s.ConfirmPassword(ctx, p, b.Password); err != nil { // counted like a sign-in, dry or not
				return nil, err
			}
			return s.UnlockUser(ctx, p, r.Path["id"], r.DryRun)
		},
		"deleteUser": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			b, err := decodeBody[struct {
				Password  string `json:"password"`
				Successor string `json:"successor"`
			}](r)
			if err != nil {
				return nil, err
			}
			if err := s.requireSession(ctx, p, "access.user.delete"); err != nil {
				return nil, err
			}
			if b.Password == "" || len(b.Password) > maxPassword {
				return nil, apierr.Forbidden("step_up_required", "confirm your identity again with your own current password", "Send your password as `password`.")
			}
			if err := s.ConfirmPassword(ctx, p, b.Password); err != nil { // counted like a sign-in, dry or not
				return nil, err
			}
			counts, err := s.RemoveUser(ctx, p, r.Path["id"], b.Successor, r.DryRun)
			if err != nil {
				return nil, err
			}
			return map[string]any{"dryRun": r.DryRun, "counts": counts}, nil
		},
	}
}
