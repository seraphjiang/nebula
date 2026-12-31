// Package httpapi serves the Nebula REST API and MCP endpoint. Routes, scopes, request validation and MCP tools
// are all derived from api/openapi.yaml, so REST and MCP behave identically.
package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"nebula.dev/nebula/core/schemasafe"
	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/corr"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/tenant"
)

const maxBody = 1 << 20

// maxStream is the ceiling for non-JSON bodies (uploads). Handlers apply their own, usually lower, limit from config.
const maxStream = 256 << 20

// Authenticator maps a request to a principal. The first one that recognizes the request wins.
type Authenticator interface {
	Authenticate(r *http.Request) (tenant.Principal, bool)
}

// ServiceRouteAware is implemented by an authenticator that must know which route patterns ("GET /v1/version") are open to service
// credentials. The server calls SetServiceRoutes once, after the spec and the modules are loaded and before the first request.
type ServiceRouteAware interface {
	SetServiceRoutes(allowed func(pattern string) bool)
}

type Config struct {
	Version string
	// HealthVersion adds the release version to the unauthenticated /healthz answer (default off: GET /v1/version is
	// the authenticated way to read it, R40-01).
	HealthVersion bool
	// Degraded, when set, turns the unauthenticated /healthz status to "degraded" (status only, no detail; the detail is in the
	// authenticated listConfig answer). Used for ignored attempts to loosen a security setting (S-049).
	Degraded func() bool
	BasePath string // e.g. /host-app/nebula, no trailing slash
	Auth     []Authenticator
	Logger   *slog.Logger
	Modules  []Module // feature areas that plug in handlers, routes and authenticators
	// ShellDir serves the web shell from this directory instead of the embedded build (development only).
	ShellDir string
	// ResourceMetadataURL, when set, is advertised in the WWW-Authenticate header of 401 responses so OAuth clients
	// (MCP) can discover the authorization server (RFC 9728).
	ResourceMetadataURL string
	// AllowUnhandled is for tests that start a bare server without every module: spec operations with no handler
	// answer 501 instead of failing startup. The real binary never sets it.
	AllowUnhandled bool
	// OnlyHandled serves just the operations that have a handler and removes the rest from the spec and the routes (they answer 404). A
	// server profile that builds a few modules sets it (--profile center).
	OnlyHandled bool
}

type Request struct {
	Path           map[string]string
	Query          url.Values
	Body           json.RawMessage
	DryRun         bool
	IdempotencyKey string
	// LastEventID is the Last-Event-ID header of an event stream that can be resumed (M2b.6).
	LastEventID string
	// Stream and ContentType are set for operations whose body is not JSON (spec Operation.RawBody). The handler
	// must bound what it reads: the server only enforces a generous ceiling (maxStream).
	Stream      io.Reader
	ContentType string
	// RemoteAddr is the peer address of the connection (host:port) and Header the request headers; only operations that are signed in
	// the body (spec SignedBody) use them: the scheduler trigger limits by source address before it reads the body.
	RemoteAddr string
	Header     http.Header
	// extOps lists the operations an extension-bound token that holds a permission may call (the permission to operation map, X32.2c).
	ExtOps func(perm string) []ExtOperation
}

// ExtOperation is one entry of the permission to operation map: an operation an extension-bound token may call when it holds Permission.
type ExtOperation struct {
	ID         string `json:"id"`
	Method     string `json:"method"`
	Path       string `json:"path"` // OpenAPI template, for example /v1/ext-storage/{extId}/{scope}/{key}
	Permission string `json:"permission"`
}

// ExtOperations returns the operations that name perm in the spec (x-nebula-ext-permission), in spec order; nil when none does.
func (r *Request) ExtOperations(perm string) []ExtOperation {
	if r.ExtOps == nil {
		return nil
	}
	return r.ExtOps(perm)
}

type Handler func(ctx context.Context, r *Request) (any, error)

type Server struct {
	cfg      Config
	spec     *spec.Spec
	ext      *extensions.Service
	cat      *manifest.Catalog
	mux      *http.ServeMux
	handlers map[string]Handler
	bodyVal  map[string]*jsonschema.Schema
	paramVal map[string]map[string]*jsonschema.Schema
	tools    []tool
	openapi  []byte
	idem     *idemCache
	log      *slog.Logger
	// extPerms maps a route pattern to the permission an extension-bound token needs to call it (x-nebula-ext-permission, X32.2c).
	extPerms map[string]string
	// servicePatterns are the route patterns a service identity credential may call (operations marked x-nebula-service, X35.3b).
	servicePatterns map[string]bool
	// frameSrc is the frame-src source list of the shell page when a sandbox frame host is configured (module hook); nil means 'none'.
	frameSrc func(r *http.Request) string
}

// Planned lists spec operations that are defined but not built yet, with the milestone that delivers them.
// Every operation in the spec must be implemented, planned here, or special (mcp). Anything else fails startup.
var Planned = map[string]string{
	"createToken": "M3",
	// Provided by the agent module (core/server/agent) when it is loaded; listed so a server without it still starts.
	"createAgentSession": "M2b", "sendAgentMessage": "M2b", "resolveApproval": "M2b", "getAgentSession": "M2b", "cancelAgentRun": "M2b", "resumeAgentRun": "M2b",
	"listAgentMcpServers": "M6", "putAgentMcpServer": "M6", "deleteAgentMcpServer": "M6",
	"callExtensionGet": "M5", "callExtensionPost": "M5", "callExtensionPut": "M5", "callExtensionDelete": "M5", // served by wasmhost when enabled
}

func New(cfg Config, sp *spec.Spec, ext *extensions.Service, cat *manifest.Catalog) (*Server, error) {
	s := &Server{cfg: cfg, spec: sp, ext: ext, cat: cat, mux: http.NewServeMux(), idem: newIdemCache(), log: cfg.Logger,
		bodyVal: map[string]*jsonschema.Schema{}, paramVal: map[string]map[string]*jsonschema.Schema{}}
	if s.log == nil {
		s.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s.handlers = s.buildHandlers()
	s.extPerms = map[string]string{}
	for _, op := range sp.Ops {
		if op.ExtPermission != "" {
			s.extPerms[op.Method+" "+op.Path] = op.ExtPermission
		}
	}
	s.servicePatterns = map[string]bool{}
	for _, op := range sp.Ops {
		if op.Service {
			s.servicePatterns[op.Method+" "+op.Path] = true
		}
	}
	if err := s.applyModules(); err != nil {
		return nil, err
	}
	for _, a := range s.cfg.Auth { // authenticators that care which routes services may call learn it here
		if sa, ok := a.(ServiceRouteAware); ok {
			sa.SetServiceRoutes(func(pattern string) bool { return s.servicePatterns[pattern] })
		}
	}
	if cfg.OnlyHandled {
		sp.Prune(func(id string) bool { _, ok := s.handlers[id]; return ok || id == "mcp" })
	}
	if probs := sp.CheckService(); len(probs) > 0 {
		return nil, fmt.Errorf("api/openapi.yaml service operations: %s", strings.Join(probs, "; "))
	}
	for id := range s.handlers {
		if _, ok := sp.ByID[id]; !ok {
			return nil, fmt.Errorf("handler %q has no operation in api/openapi.yaml", id)
		}
	}
	if probs := sp.CheckAuthz(); len(probs) > 0 { // S-032: no operation without an explicit scope and authorization rule
		return nil, fmt.Errorf("api/openapi.yaml authorization rules: %s", strings.Join(probs, "; "))
	}
	comp := schemasafe.NewCompiler()
	for _, op := range sp.Ops {
		if _, ok := s.handlers[op.ID]; !ok && Planned[op.ID] == "" && op.ID != "mcp" && !cfg.AllowUnhandled {
			return nil, fmt.Errorf("operation %q is in the spec but has no handler and is not listed in Planned", op.ID)
		}
		if err := s.compile(comp, op); err != nil {
			return nil, err
		}
		s.mux.HandleFunc(op.Method+" "+op.Path, s.opHandler(op))
	}
	var err error
	if s.tools, err = buildTools(sp); err != nil {
		return nil, err
	}
	if s.openapi, err = s.renderOpenAPI(); err != nil {
		return nil, err
	}
	s.mountModuleRoutes()
	for _, m := range cfg.Modules {
		if m.Bind != nil {
			m.Bind(s)
		}
	}
	s.mux.HandleFunc("GET /openapi.json", s.serveOpenAPI)
	s.mux.HandleFunc("GET /llms.txt", s.serveLLMs)
	s.mux.HandleFunc("GET /ext/{id}/{version}/{path...}", s.serveExtAsset)
	s.mux.HandleFunc("POST /ext/_session", s.mintExtSession)
	s.mux.HandleFunc("DELETE /ext/_session", s.clearExtSession)
	s.mux.HandleFunc("GET /{$}", s.serveShell)
	s.mux.HandleFunc("GET /_shell/{path...}", s.serveShellAsset)
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if s.shellFallback(w, r) {
			return
		}
		s.writeErr(w, r, apierr.NotFound("no such route: "+r.Method+" "+r.URL.Path, "See "+s.cfg.BasePath+"/openapi.json for the API."))
	})
	return s, nil
}

func (s *Server) compile(comp *jsonschema.Compiler, op *spec.Operation) error {
	if op.Body != nil {
		u := "op://" + op.ID + "/body"
		if err := comp.AddResource(u, op.Body); err != nil {
			return fmt.Errorf("%s body schema: %w", op.ID, err)
		}
		sch, err := comp.Compile(u)
		if err != nil {
			return fmt.Errorf("%s body schema: %w", op.ID, err)
		}
		s.bodyVal[op.ID] = sch
	}
	for _, p := range op.Params {
		if p.Schema == nil || p.In == "header" {
			continue
		}
		u := "op://" + op.ID + "/param/" + p.Name
		if err := comp.AddResource(u, p.Schema); err != nil {
			return fmt.Errorf("%s param %s: %w", op.ID, p.Name, err)
		}
		sch, err := comp.Compile(u)
		if err != nil {
			return fmt.Errorf("%s param %s: %w", op.ID, p.Name, err)
		}
		if s.paramVal[op.ID] == nil {
			s.paramVal[op.ID] = map[string]*jsonschema.Schema{}
		}
		s.paramVal[op.ID][p.Name] = sch
	}
	return nil
}

// ---- request plumbing ----

type ctxKey int

const reqIDKey ctxKey = 1

func requestID(ctx context.Context) string { v, _ := ctx.Value(reqIDKey).(string); return v }

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(c int) { r.status = c; r.ResponseWriter.WriteHeader(c) }
func (r *recorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) stripBase(r *http.Request) *http.Request {
	b := s.cfg.BasePath
	if b == "" {
		return r
	}
	p := r.URL.Path
	if p == b || strings.HasPrefix(p, b+"/") {
		r2 := r.Clone(r.Context())
		r2.URL.Path = strings.TrimPrefix(p, b)
		if r2.URL.Path == "" {
			r2.URL.Path = "/"
		}
		r2.RequestURI = ""
		return r2
	}
	return r
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	// X43.2: the correlation id and the W3C trace context. Client values are parsed strictly and replaced when invalid; the ids
	// are never used for authorization, the tenant or sampling. An outer middleware (telemetry) may have run Begin already.
	r, info := corr.Begin(r)
	id := info.RequestID
	corr.SetResponseHeaders(w.Header(), info)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	rec := &recorder{ResponseWriter: w, status: 200}
	r = s.stripBase(r)
	r = r.WithContext(context.WithValue(r.Context(), reqIDKey, id))
	defer func() {
		if v := recover(); v != nil {
			s.log.ErrorContext(r.Context(), "panic", "requestId", id, "panic", v)
			s.writeErr(rec, r, apierr.Internal())
		}
		s.log.InfoContext(r.Context(), "request", "requestId", id, "method", r.Method, "path", r.URL.Path, "status", rec.status, "ms", time.Since(start).Milliseconds())
	}()
	s.mux.ServeHTTP(rec, r)
}

func (s *Server) extOperations(perm string) []ExtOperation {
	var out []ExtOperation
	for _, op := range s.spec.Ops {
		if op.ExtPermission != "" && op.ExtPermission == perm {
			out = append(out, ExtOperation{ID: op.ID, Method: op.Method, Path: op.Path, Permission: perm})
		}
	}
	return out
}

func (s *Server) authenticate(r *http.Request) (tenant.Principal, bool) {
	for _, a := range s.cfg.Auth {
		if p, ok := a.Authenticate(r); ok && p.TenantID != "" {
			// An extension-bound token is valid for the operations that name a permission (x-nebula-ext-permission) the token holds, and
			// nothing else: not another operation, not a route outside the spec, not the /ext/ cookie or MCP (X32.2, X32.2c). r.Pattern is
			// the matched route. The check is by exact permission string; an operation with none is closed to extension tokens.
			if p.ExtID != "" {
				need := s.extPerms[r.Pattern]
				if need == "" || !slices.Contains(p.ExtPerms, need) {
					return tenant.Principal{}, false
				}
			}
			// A service credential or run principal is valid for the operations marked x-nebula-service and nothing else (S-087): the
			// authenticator checks it too, this is the second barrier, whatever module produced the principal.
			if p.AuthMethod == tenant.AuthService && !s.servicePatterns[r.Pattern] {
				return tenant.Principal{}, false
			}
			return p, true
		}
	}
	return tenant.Principal{}, false
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v != nil && status != http.StatusNoContent {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func (s *Server) writeErr(w http.ResponseWriter, r *http.Request, err error) {
	e := apierr.From(err)
	c := *e
	c.RequestID = requestID(r.Context())
	c.CorrelationID = corr.CorrelationID(r.Context())
	if c.Status == http.StatusUnauthorized {
		h := `Bearer realm="nebula"`
		if s.cfg.ResourceMetadataURL != "" {
			h += `, resource_metadata="` + s.cfg.ResourceMetadataURL + `"`
		}
		w.Header().Set("WWW-Authenticate", h)
	}
	if c.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int((c.RetryAfter+time.Second-1)/time.Second)))
	}
	s.writeJSON(w, c.Status, c)
}

func (s *Server) opHandler(op *spec.Operation) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, authed := s.authenticate(r)
		if !op.Public && !authed {
			s.writeErr(w, r, apierr.Unauthorized("missing or invalid credentials"))
			return
		}
		ctx := r.Context()
		if authed {
			if h := r.Header.Get("Authorization"); p.TokenID == "" && len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
				sum := sha256.Sum256([]byte(strings.TrimSpace(h[7:])))
				p.TokenID = hex.EncodeToString(sum[:8])
			}
			ctx = tenant.WithPrincipal(ctx, p)
		}
		if r.Header.Get("X-Nebula-Source") == "automation" {
			ctx = tenant.WithSource(ctx, "automation") // audit label only, see tenant.WithSource
		}
		if authed && p.ExtID == "" && r.Header.Get("X-Nebula-Source") == "provision" && p.HasScope("admin") {
			ctx = tenant.WithProvisioning(ctx) // G7.2: the one way to create, change or delete a provisioned object; ignored for everyone else
		}
		if authed && p.ExtID != "" {
			// S-003/S-034: the extension id comes from the verified token. A header that names another extension is a forgery.
			if x := r.Header.Get("X-Nebula-Ext"); x != "" && x != p.ExtID {
				s.writeErr(w, r, apierr.Forbidden("ext_claim_mismatch", "the token belongs to another extension than the one named in X-Nebula-Ext", "Do not send X-Nebula-Ext with an extension-bound token; the server reads the extension from the token."))
				return
			}
			ctx = tenant.WithExtCaller(ctx, p.ExtID)
			// X32.2c: every call made with an extension token names the extension and the token (the jti, never the secret) in the log; every audit
			// entry written while serving it carries the same pair as `via` (audit.Log.Record).
			s.log.InfoContext(ctx, "extension call", "extension", p.ExtID, "token", p.TokenID, "operation", op.ID, "permission", s.extPerms[r.Pattern])
		} else if x := r.Header.Get("X-Nebula-Ext"); x != "" && len(x) <= 128 && extIDPattern.MatchString(x) {
			ctx = tenant.WithExtCaller(ctx, x) // legacy in-realm claim (first-party code): it can only narrow, extkv checks it
		}
		r = r.WithContext(ctx)
		if op.ID == "mcp" {
			if !p.HasScope("read") {
				s.writeErr(w, r, apierr.Forbidden("insufficient_scope", "the token has no scope for MCP", "Use a token with at least the read scope."))
				return
			}
			s.serveMCP(w, r, p)
			return
		}
		req, err := s.requestFrom(op, r)
		if err != nil {
			s.writeErr(w, r, err)
			return
		}
		if req.IdempotencyKey != "" && op.Method == http.MethodPost && authed && !op.SSE && !op.Raw && !op.RawBody && !op.SecretResponse {
			// S-031: authorize BEFORE the cache is consulted, and key the cache by the caller.
			if err := s.authorize(ctx, op); err != nil {
				s.writeErr(w, r, err)
				return
			}
			status, body, replay := s.idem.do(idemScope(p, op, r.URL.Path), req.IdempotencyKey, req.Body, func() (int, []byte) {
				return s.respondBytes(nil, ctx, r, op, req)
			})
			if replay == errKeyReused {
				s.writeErr(w, r, apierr.New(http.StatusUnprocessableEntity, "idempotency_key_reused",
					"this Idempotency-Key was already used with a different request", "Use a new key for a different request."))
				return
			}
			if replay == replayed {
				w.Header().Set("Idempotent-Replay", "true")
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(body)
			return
		}
		if op.SSE || op.Raw { // streaming and file operations return a Streamed that writes the response itself
			out, err := s.execute(ctx, op, req)
			if st, ok := out.(Streamed); ok && err == nil {
				st(w)
				return
			}
			status, body := s.renderResult(w, r, op, out, err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(body)
			return
		}
		status, body := s.respondBytes(w, ctx, r, op, req)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}
}

// respondBytes runs the operation and renders status + body, errors included.
func (s *Server) respondBytes(w http.ResponseWriter, ctx context.Context, r *http.Request, op *spec.Operation, req *Request) (int, []byte) {
	out, err := s.execute(ctx, op, req)
	return s.renderResult(w, r, op, out, err)
}

func (s *Server) renderResult(w http.ResponseWriter, r *http.Request, op *spec.Operation, out any, err error) (int, []byte) {
	if err != nil {
		e := *apierr.From(err)
		e.RequestID = requestID(r.Context())
		e.CorrelationID = corr.CorrelationID(r.Context())
		if w != nil && e.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int((e.RetryAfter+time.Second-1)/time.Second)))
		}
		if e.Status == http.StatusInternalServerError {
			s.log.Error("internal error", "requestId", e.RequestID, "op", op.ID, "err", err)
		}
		b, _ := json.Marshal(e)
		return e.Status, append(b, '\n')
	}
	if op.Success == http.StatusNoContent || out == nil {
		return op.Success, nil
	}
	b, _ := json.Marshal(out)
	return op.Success, append(b, '\n')
}

func (s *Server) requestFrom(op *spec.Operation, r *http.Request) (*Request, error) {
	req := &Request{Path: map[string]string{}, Query: r.URL.Query(), IdempotencyKey: r.Header.Get("Idempotency-Key"), LastEventID: r.Header.Get("Last-Event-ID"), ExtOps: s.extOperations}
	for _, p := range op.Params {
		if p.In == "path" {
			req.Path[p.Name] = r.PathValue(p.Name)
		}
	}
	req.DryRun = req.Query.Get("dryRun") == "true"
	if op.SignedBody {
		req.RemoteAddr, req.Header = r.RemoteAddr, r.Header
	}
	if op.RawBody && r.Body != nil {
		req.Stream = io.LimitReader(r.Body, maxStream)
		req.ContentType = r.Header.Get("Content-Type")
	} else if op.Body != nil && r.Body != nil {
		b, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil {
			return nil, apierr.Validation("could not read the request body", "")
		}
		if len(b) > maxBody {
			return nil, apierr.New(http.StatusRequestEntityTooLarge, "payload_too_large", "request body exceeds 1 MiB", "Send a smaller body.")
		}
		req.Body = bytes.TrimSpace(b)
	}
	return req, nil
}

// execute is the single dispatch path for REST and MCP: scope check, validation, handler.
// authorize is the scope check every operation passes before anything else (also before an idempotent replay).
func (s *Server) authorize(ctx context.Context, op *spec.Operation) error {
	if op.Public {
		return nil
	}
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return apierr.Unauthorized("missing or invalid credentials")
	}
	// start by session or by a token that holds `run`: a signed-in person starts a workflow by the right on the object alone (execute,
	// checked by the handler), while a token needs the separate run scope (WORKFLOWS 4, R55-02)
	if op.Scope == "run" && p.AuthMethod == tenant.AuthSession {
		return nil
	}
	if !p.HasScope(op.Scope) {
		return apierr.Forbidden("insufficient_scope", "this operation needs the '"+op.Scope+"' scope",
			"Use a token that has the "+op.Scope+" scope.")
	}
	return nil
}

// idemScope is the cache namespace of one caller and one operation: tenant, user, credential, auth method, the
// granted scopes and roles, operation and path. Two different callers never share an entry.
func idemScope(p tenant.Principal, op *spec.Operation, path string) string {
	sc := append([]string(nil), p.Scopes...)
	sort.Strings(sc)
	ro := append([]string(nil), p.Roles...)
	sort.Strings(ro)
	return strings.Join([]string{p.TenantID, p.UserID, p.TokenID, string(p.AuthMethod), strings.Join(sc, ","), strings.Join(ro, ","), op.ID, path}, "\x00")
}

func (s *Server) execute(ctx context.Context, op *spec.Operation, req *Request) (any, error) {
	if err := s.authorize(ctx, op); err != nil {
		return nil, err
	}
	if err := s.validate(op, req); err != nil {
		return nil, err
	}
	h, ok := s.handlers[op.ID]
	if !ok {
		return nil, apierr.NotImplemented(op.ID, Planned[op.ID])
	}
	return h(ctx, req)
}

func coerce(schema map[string]any, raw string) any {
	switch schema["type"] {
	case "integer":
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return float64(n)
		}
	case "number":
		if n, err := strconv.ParseFloat(raw, 64); err == nil {
			return n
		}
	case "boolean":
		if b, err := strconv.ParseBool(raw); err == nil {
			return b
		}
	}
	return raw
}

func (s *Server) validate(op *spec.Operation, req *Request) error {
	var details []apierr.Detail
	for _, p := range op.Params {
		var raw string
		var have bool
		switch p.In {
		case "path":
			raw, have = req.Path[p.Name], req.Path[p.Name] != ""
		case "query":
			have = req.Query.Has(p.Name)
			raw = req.Query.Get(p.Name)
		default:
			continue
		}
		if !have {
			if p.Required {
				details = append(details, apierr.Detail{Path: p.Name, Issue: "required " + p.In + " parameter is missing"})
			}
			continue
		}
		if sch := s.paramVal[op.ID][p.Name]; sch != nil {
			if err := sch.Validate(coerce(p.Schema, raw)); err != nil {
				details = append(details, apierr.Detail{Path: p.Name, Issue: firstIssue(err)})
			}
		}
	}
	if op.Body != nil {
		if len(req.Body) == 0 {
			if op.BodyRequired {
				details = append(details, apierr.Detail{Path: "body", Issue: "a JSON body is required"})
			}
		} else {
			inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(req.Body))
			if err != nil {
				return apierr.Validation("the request body is not valid JSON", "Send a JSON object with Content-Type: application/json.")
			}
			if err := s.bodyVal[op.ID].Validate(inst); err != nil {
				details = append(details, issues(err)...)
			}
		}
	}
	if len(details) > 0 {
		return apierr.Validation("the request is invalid", "Fix the listed fields; see details and /openapi.json.", details...)
	}
	return nil
}

func issues(err error) []apierr.Detail {
	ve, ok := err.(*jsonschema.ValidationError)
	if !ok {
		return []apierr.Detail{{Issue: err.Error()}}
	}
	var out []apierr.Detail
	var walk func(u jsonschema.OutputUnit)
	walk = func(u jsonschema.OutputUnit) {
		if len(u.Errors) == 0 && u.Error != nil {
			out = append(out, apierr.Detail{Path: strings.TrimPrefix(u.InstanceLocation, "/"), Issue: u.Error.String()})
		}
		for _, c := range u.Errors {
			walk(c)
		}
	}
	walk(*ve.BasicOutput())
	sort.Slice(out, func(i, j int) bool { return out[i].Path+out[i].Issue < out[j].Path+out[j].Issue })
	if len(out) == 0 {
		out = append(out, apierr.Detail{Issue: ve.Error()})
	}
	return out
}

func firstIssue(err error) string { return issues(err)[0].Issue }

// ---- idempotency ----

type replayKind int

const (
	fresh replayKind = iota
	replayed
	errKeyReused
)

type idemEntry struct {
	done   chan struct{}
	hash   [32]byte
	status int
	body   []byte
}

type idemCache struct {
	mu sync.Mutex
	m  map[string]*idemEntry
}

func newIdemCache() *idemCache { return &idemCache{m: map[string]*idemEntry{}} }

// do runs fn once per (caller scope, key). Concurrent and later calls with the same key and body get the same
// response; the same key with a different body is rejected. Entries live in memory only (M1).
func (c *idemCache) do(scope, key string, body []byte, fn func() (int, []byte)) (int, []byte, replayKind) {
	k := scope + "\x00" + key
	h := sha256.Sum256(body)
	c.mu.Lock()
	if e, ok := c.m[k]; ok {
		c.mu.Unlock()
		<-e.done
		if e.hash != h {
			return 0, nil, errKeyReused
		}
		return e.status, e.body, replayed
	}
	if len(c.m) >= 10000 {
		c.m = map[string]*idemEntry{}
	}
	e := &idemEntry{done: make(chan struct{}), hash: h}
	c.m[k] = e
	c.mu.Unlock()
	e.status, e.body = fn()
	if e.status >= 500 {
		c.mu.Lock()
		delete(c.m, k)
		c.mu.Unlock()
	}
	close(e.done)
	return e.status, e.body, fresh
}

// ---- discovery and static ----

func (s *Server) renderOpenAPI() ([]byte, error) {
	doc := map[string]any{}
	for k, v := range s.spec.Raw {
		doc[k] = v
	}
	base := s.cfg.BasePath
	if base == "" {
		base = "/"
	}
	doc["servers"] = []any{map[string]any{"url": base}}
	return json.MarshalIndent(doc, "", "  ")
}

func (s *Server) serveOpenAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(s.openapi)
}

func (s *Server) serveLLMs(w http.ResponseWriter, r *http.Request) {
	var b strings.Builder
	b.WriteString("# Nebula\n\n> Extension-first platform for observability, analytics and search. Everything here is also available as MCP tools at " + s.cfg.BasePath + "/mcp.\n\n")
	b.WriteString("- OpenAPI 3.1: " + s.cfg.BasePath + "/openapi.json\n- MCP (streamable HTTP, JSON-RPC): POST " + s.cfg.BasePath + "/mcp\n")
	b.WriteString("- Auth: Authorization: Bearer <token>. Errors are JSON {code,message,hint,requestId}.\n")
	b.WriteString("- Writes accept ?dryRun=true and an Idempotency-Key header. Lists use ?cursor= and ?limit=.\n\n## Operations\n\n")
	for _, op := range s.spec.Ops {
		line := fmt.Sprintf("- %s %s%s (%s, scope %s)", op.Method, s.cfg.BasePath, op.Path, op.ID, op.Scope)
		if op.Summary != "" {
			line += ": " + op.Summary
		}
		if op.MCP != nil {
			line += " [MCP tool"
			if op.MCP.RequiresApproval {
				line += ", needs approval"
			}
			line += "]"
		}
		if _, impl := s.handlers[op.ID]; !impl {
			if m, ok := Planned[op.ID]; ok {
				line += " (planned, " + m + ")"
			}
		}
		b.WriteString(line + "\n")
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}

var extIDPattern = regexp.MustCompile(`^[a-z0-9]+(\.[a-z0-9-]+)+$`)

// extTokenCookie carries a bearer token for /ext/ requests made by the browser's module and stylesheet loaders, which
// cannot add an Authorization header (development token mode only; the cookie is scoped to the /ext/ path).
const extTokenCookie = "nebula_ext_token"

// extSessionMaxAge bounds the life of the /ext/ cookie (R44-02): a browser session cookie would outlive the tab.
const extSessionMaxAge = 8 * 60 * 60

func (s *Server) extCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: extTokenCookie, Value: value, Path: s.cfg.BasePath + "/ext/", MaxAge: maxAge, HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")}
}

// mintExtSession sets the /ext/ bearer cookie from the server (R44-02), so in token mode no script has to write a readable copy of the
// token. It answers only a request that carries the bearer in the Authorization header itself: a cookie, which a browser attaches to any
// cross-site request, never asks for one. The cookie is HttpOnly, SameSite=Strict, scoped to /ext/ and lives at most 8 hours.
func (s *Server) mintExtSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || tok == "" {
		s.writeErr(w, r, apierr.Unauthorized("a bearer token is required"))
		return
	}
	r2 := r.Clone(r.Context())
	r2.Header.Del("Cookie")
	if p, authed := s.authenticate(r2); !authed || p.ExtID != "" {
		s.writeErr(w, r, apierr.Unauthorized("invalid token"))
		return
	}
	http.SetCookie(w, s.extCookie(r, url.QueryEscape(tok), extSessionMaxAge))
	w.WriteHeader(http.StatusNoContent)
}

// clearExtSession removes the cookie (sign-out, and a shell that no longer has a token). It needs no credential: it can only log out.
func (s *Server) clearExtSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c := s.extCookie(r, "", -1)
	c.MaxAge = -1
	http.SetCookie(w, c)
	w.WriteHeader(http.StatusNoContent)
}

// extHeaders are on every /ext/ response, success or not. `sandbox` gives a document navigated to an extension file an
// opaque origin (no cookie, no storage, no /v1); it does not stop import() of a module, which runs under the importer's policy.
func extHeaders(h http.Header) {
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Referrer-Policy", "no-referrer")
}

// serveExtAsset serves only the web/ subtree of a catalog extension, only to an authenticated principal whose tenant
// runs that exact content, and only file types that are not documents (S-001). Server code and manifests are never
// served. Every refusal is the same 404, so a caller cannot tell "not yours" from "does not exist".
func (s *Server) serveExtAsset(w http.ResponseWriter, r *http.Request) {
	extHeaders(w.Header())
	notFound := func() { s.writeErr(w, r, apierr.NotFound("no such extension asset", "")) }
	id, ver, rest := r.PathValue("id"), r.PathValue("version"), r.PathValue("path")
	// Never a worker or service worker script: a service worker under /ext/ would outlive the extension and intercept its
	// loads (R43-08). Service-Worker-Allowed is never sent either. Browsers label the request; refuse by label.
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "worker", "sharedworker", "serviceworker", "audioworklet", "paintworklet", "script-worklet":
		notFound()
		return
	}
	p, authed := s.authenticate(r)
	if !authed {
		if c, err := r.Cookie(extTokenCookie); err == nil && c.Value != "" && r.Header.Get("Authorization") == "" {
			r2 := r.Clone(r.Context())
			tok, uerr := url.QueryUnescape(c.Value)
			if uerr == nil {
				r2.Header.Set("Authorization", "Bearer "+tok)
				p, authed = s.authenticate(r2)
			}
		}
	}
	if !authed {
		notFound()
		return
	}
	e, ok := s.cat.ContentFor(p.TenantID, id, ver)
	if ok && s.ext != nil {
		if !s.ext.AssetAllowed(tenant.WithPrincipal(r.Context(), p), id, e.Manifest.Version) {
			ok = false // revoked content stops being served as soon as the revocation is seen
		} else if !s.ext.AssetVisible(tenant.WithPrincipal(r.Context(), p), id, e.Manifest.Version) {
			ok = false // the tenant has not installed it (or has blocked it)
		}
	}
	ctype, servable := manifest.ServableWebType(rest)
	if !ok || !servable || !strings.HasPrefix(rest, "web/") || strings.HasSuffix(rest, "/") {
		notFound()
		return
	}
	// R45-02: video is the one served type that reaches a native decoder; only first-party extensions may ship it.
	if strings.HasSuffix(strings.ToLower(rest), ".webm") && (s.ext == nil || !s.ext.AssetFirstParty(tenant.WithPrincipal(r.Context(), p), id, e.Manifest.Version)) {
		notFound()
		return
	}
	// Private: a shared cache must not hand one tenant's bundle to another.
	w.Header().Set("Vary", "Cookie, Authorization")
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("Content-Type", ctype)
	full := filepath.Join(e.Dir, filepath.FromSlash(rest))
	real, err := filepath.EvalSymlinks(full)
	root, rerr := filepath.EvalSymlinks(filepath.Join(e.Dir, "web"))
	if err != nil || rerr != nil || !strings.HasPrefix(real, root+string(os.PathSeparator)) {
		notFound()
		return
	}
	if _, ok := manifest.ServableWebType(real); !ok { // a link must not turn a script name into a document
		notFound()
		return
	}
	fi, err := os.Stat(real)
	if err != nil || fi.IsDir() {
		notFound()
		return
	}
	if fi.Size() > compressMaxSize {
		http.ServeFile(w, r, real)
		return
	}
	data, err := os.ReadFile(real)
	if err != nil {
		notFound()
		return
	}
	// An extension's files are always revalidated (the same version can be republished, and a tenant-uploaded extension may name a file
	// like a hashed shell chunk): never mark them immutable (reviewer R13-02).
	serveAssetBytes(w, r, rest, data, true, false, true)
}
