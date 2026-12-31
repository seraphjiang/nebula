package sbx

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

// KVPermission is the grant an extension needs before the shell may mint a token that reaches its own storage. A visualization pack asks
// for nothing but viz:render by default, so a pack gets no token and no storage unless an admin approved kv.
const KVPermission = "kv"

// Guard says what the tenant granted an extension and whether it loads for the caller (extensions.Service).
type Guard interface {
	CallerGrants(ctx context.Context, id string) (granted []string, loaded bool)
}

// Recorder is the audit log.
type Recorder interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Config is the frame host setup.
type Config struct {
	// BasePath of the server (no trailing slash).
	BasePath string
	// Origin is the scheme://host[:port] the frame document is loaded from (viz.sandbox_origin). Empty means the shell's own origin, which is
	// a different origin for the document (opaque, by the sandbox) but the same site: no process isolation guarantee. Production uses a
	// separate registrable domain.
	Origin string
	// ShellOrigin is the origin allowed to frame the document when Origin is set (frame-ancestors). Ignored when Origin is empty.
	ShellOrigin string
	// Off turns the runtime off (viz.sandbox=false): no frame document, no token authenticator, no shell frame-src, and mintExtensionToken answers 404.
	Off bool
}

// Info is what the shell needs to create frames (VisualizationList.sandbox).
type Info struct {
	FrameURL string `json:"frameUrl"`
	Rev      string `json:"rev"`
	// SeparateSite says the frame host is configured as another origin than the shell; false means development mode.
	SeparateSite bool `json:"separateSite"`
}

// Service ties the frame document and the token minter to the HTTP layer.
type Service struct {
	cfg    Config
	frame  *Frame
	minter *Minter
	guard  Guard
	audit  Recorder
}

// New returns a service. guard may be nil only in tests of the frame document.
func New(cfg Config, key []byte, g Guard, a Recorder) *Service {
	return &Service{cfg: cfg, frame: NewFrame(), minter: NewMinter(key), guard: g, audit: a}
}

func (s *Service) Frame() *Frame   { return s.frame }
func (s *Service) Minter() *Minter { return s.minter }

// Info returns the frame location. The URL is a path relative to the shell when the frame host is the shell's origin.
func (s *Service) Info() *Info {
	return &Info{FrameURL: s.cfg.Origin + s.cfg.BasePath + s.frame.Path(), Rev: s.frame.Rev, SeparateSite: s.cfg.Origin != ""}
}

func (s *Service) ancestors(*http.Request) string {
	if s.cfg.Origin != "" && s.cfg.ShellOrigin != "" {
		return s.cfg.ShellOrigin
	}
	return "'self'"
}

// Module is the sbx part of the HTTP API: the frame document, the token authenticator, the mint handler and the shell CSP hook.
func (s *Service) Module() httpapi.Module {
	if s.cfg.Off {
		return httpapi.Module{Name: "sbx", Handlers: map[string]httpapi.Handler{"mintExtensionToken": func(context.Context, *httpapi.Request) (any, error) {
			return nil, apierr.NotFound("the sandbox runtime is off on this server", "viz.sandbox is false")
		}}}
	}
	return httpapi.Module{
		Name:           "sbx",
		Handlers:       map[string]httpapi.Handler{"mintExtensionToken": s.mint},
		Authenticators: []httpapi.Authenticator{s.minter},
		Routes: func(mux *http.ServeMux, _ string) {
			mux.HandleFunc("GET "+FramePath+"{rev}/frame.html", s.frame.Handler(s.ancestors))
		},
		FrameSrc: func(r *http.Request) string {
			if s.cfg.Origin != "" {
				return s.cfg.Origin + s.cfg.BasePath + FramePath
			}
			return Origin(r) + s.cfg.BasePath + FramePath
		},
	}
}

type mintBody struct {
	Scopes []string `json:"scopes"`
	// Permissions are the extension permissions the token should hold (X32.2c); each must be granted to the extension and name at least one
	// operation in the spec. Omitted: kv, which is what storage tokens always asked for.
	Permissions []string `json:"permissions"`
	// AllGranted asks for every permission granted to the extension that opens at least one operation (the page proxy of a framed extension
	// does not know the map in advance). It excludes Permissions, and fails when the grants open nothing.
	AllGranted bool `json:"allGranted"`
}

// Minted is the mintExtensionToken answer.
type Minted struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
	Extension string    `json:"extension"`
	Scopes    []string  `json:"scopes"`
	// Permissions the token holds and Operations those permissions open (the allow-list the shell's frame proxy uses; the server checks again).
	Permissions []string               `json:"permissions"`
	Operations  []httpapi.ExtOperation `json:"operations"`
}

func (s *Service) mint(ctx context.Context, r *httpapi.Request) (any, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return nil, apierr.Unauthorized("missing or invalid credentials")
	}
	if p.ExtID != "" { // belt and braces: an extension-bound token never reaches this operation (it names no x-nebula-ext-permission)
		return nil, apierr.Forbidden("ext_token_cannot_mint", "an extension-bound token cannot mint another token", "Ask the shell.")
	}
	id := r.Path["id"]
	if !extIDPattern.MatchString(id) {
		return nil, apierr.Validation("not an extension id", "")
	}
	var b mintBody
	if len(bytes.TrimSpace(r.Body)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(r.Body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&b); err != nil {
			return nil, apierr.Validation("the request body must be {\"scopes\": [\"read\", \"write\"]}", "")
		}
	}
	if len(b.Scopes) == 0 {
		b.Scopes = []string{"read"}
	}
	var want []string
	for _, sc := range b.Scopes {
		if !slices.Contains(AllowedScopes, sc) {
			return nil, apierr.Validation("scope "+sc+" cannot be put in an extension token", "Only read and write can be.")
		}
		if p.HasScope(sc) { // the token never holds more than the person's own session does
			want = append(want, sc)
		}
	}
	if len(want) == 0 {
		return nil, apierr.Forbidden("insufficient_scope", "the session has none of the requested scopes", "")
	}
	if s.guard == nil {
		return nil, apierr.NotFound("extension "+id+" is not installed", "")
	}
	granted, loaded := s.guard.CallerGrants(ctx, id)
	if !loaded {
		return nil, apierr.NotFound("extension "+id+" is not installed and approved for this tenant", "Install and approve it first.")
	}
	perms := b.Permissions
	if b.AllGranted {
		if len(perms) > 0 {
			return nil, apierr.Validation("give permissions or allGranted, not both", "")
		}
		for _, g := range granted {
			if permPattern.MatchString(g) && len(r.ExtOperations(g)) > 0 && !slices.Contains(perms, g) {
				perms = append(perms, g)
			}
		}
		if len(perms) == 0 {
			return nil, apierr.Forbidden("ext_token_not_granted", "none of the permissions granted to "+id+" opens an operation an extension token may call", "Declare kv or another mapped permission in its manifest and have an admin approve it.")
		}
		slices.Sort(perms)
	}
	if len(perms) == 0 {
		perms = []string{KVPermission}
	}
	if len(perms) > MaxPerms {
		return nil, apierr.Validation("a token holds at most 16 permissions", "")
	}
	var ops []httpapi.ExtOperation
	for _, perm := range perms {
		if !permPattern.MatchString(perm) {
			return nil, apierr.Validation("not an extension permission: "+perm, "")
		}
		if !slices.Contains(granted, perm) {
			return nil, apierr.Forbidden("ext_token_not_granted", "extension "+id+" has not been granted "+perm, "Declare the permission in its manifest and have an admin approve it.")
		}
		o := r.ExtOperations(perm)
		if len(o) == 0 { // a permission no operation names opens nothing: asking for it is a mistake, not a grant
			return nil, apierr.Validation("no operation can be called with the permission "+perm, "Only permissions named by x-nebula-ext-permission in the API spec can go in a token.")
		}
		ops = append(ops, o...)
	}
	tok, c, err := s.minter.Mint(Claims{Tenant: p.TenantID, User: p.UserID, Name: p.Name, Ext: id, Scopes: want, Perms: perms})
	if err != nil {
		return nil, err
	}
	if s.audit != nil {
		// R49-08: no record, no token. A mint that cannot be audited is refused (fail closed, like R47-04).
		if err := s.audit.Record(ctx, audit.Entry{Action: "ext.token.mint", Target: id, Outcome: "ok", Detail: map[string]any{"scopes": c.Scopes, "permissions": c.Perms, "jti": c.ID, "expires": time.Unix(c.Exp, 0).UTC().Format(time.RFC3339)}}); err != nil {
			return nil, apierr.Internal()
		}
	}
	return Minted{Token: tok, ExpiresAt: time.Unix(c.Exp, 0).UTC(), Extension: id, Scopes: c.Scopes, Permissions: c.Perms, Operations: ops}, nil
}
