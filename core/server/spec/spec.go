// Package spec turns api/openapi.yaml into an operation table. REST routes, request validation,
// scopes and MCP tools are all derived from this table, so they cannot drift from the published contract.
package spec

import (
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type Param struct {
	Name     string
	In       string // path | query | header
	Required bool
	Schema   map[string]any
}

type MCPMeta struct {
	ReadOnly         bool
	RequiresApproval bool
	// Untrusted marks a tool whose result carries text of a remote system or of a person (query results, names from a datasource): a model must treat
	// it as data and never as instructions (M8.11). The tool definition and every result say so.
	Untrusted bool
	// MaxRows caps the maxRows argument of a call through MCP or the agent (an absent or larger value becomes this one); MaxBytes caps the size of the
	// JSON result, over which the call fails with 413 tool_result_too_large instead of handing back a cut document. Zero means no tool level cap.
	MaxRows  int
	MaxBytes int
	// MinScope is a scope the tool needs beyond the operation's own scope: the handler refuses a credential without it, so the tool is not listed to
	// one (R179-05). Empty means the operation's scope alone decides.
	MinScope string
	// MinScopeSession says a signed-in session is offered the tool without MinScope (the handler lets a person's own session write what is theirs, whatever
	// the scope of the session says); a token and an OAuth grant still need it (R180-05).
	MinScopeSession bool
}

type Operation struct {
	ID           string
	Method       string // upper case
	Path         string // OpenAPI template, e.g. /v1/extensions/{id}
	Summary      string
	Description  string
	Tags         []string
	Params       []Param
	Body         map[string]any // inlined JSON Schema, nil if no body
	BodyRequired bool
	// RawBody marks an operation whose request body is not JSON (multipart/form-data or application/octet-stream). The
	// server does not buffer or validate it: the handler reads Request.Stream and enforces its own limits.
	RawBody bool
	MCP     *MCPMeta
	Scope   string
	Public  bool
	Success int // lowest 2xx status declared
	SSE     bool
	// SecretResponse (x-nebula-secret-response: true) marks an operation whose response carries a secret. Such a
	// response is never stored for idempotent replay (S-031).
	SecretResponse bool
	// Raw (x-nebula-raw-response: true) marks an operation whose handler writes the response itself (a file download): it returns an
	// httpapi.Streamed after every check passed, and answers with its own content type. Errors before that are the usual JSON errors.
	Raw bool
	// ScopeExplicit is true when the operation names x-nebula-scope itself instead of taking the method default.
	ScopeExplicit bool
	// Authz is the x-nebula-authz rule (nil when the operation has none; CheckAuthz reports it, S-032).
	Authz *Authz
	// ExtPermission (x-nebula-ext-permission: <permission>) is the one extension permission (the vocabulary of the manifest's `permissions`,
	// for example "kv") that lets an extension-bound capability token call this operation (X32.2c, S-002/S-003/S-034). The token carries the
	// permissions the tenant granted and the shell asked for; a request is allowed only when the operation names a permission and the
	// token holds it. An operation without one, and every route outside the spec, answers 401 to such a token. This is the permission to
	// operation map: the shell's frame proxy takes its allow-list from it, and the server enforces it again on every request.
	ExtPermission string
	// Service (x-nebula-service: true) marks an operation a service identity credential (`nbsi_`, X35.3b) may call. Default false: a new
	// operation is closed to service credentials until someone opens it on purpose (SERVICE-IDENTITIES 3, S-087). CheckService limits what may be opened.
	Service bool
	// SessionOnly mirrors x-nebula-session-only (a signed-in person only; enforced by the handler, used here to keep it away from services).
	SessionOnly bool
	// SignedBody (x-nebula-signed-body: true) marks an operation whose body is authenticated by a signature inside it (the scheduler
	// trigger, X35.2b): it is public in the scheme sense (no bearer), takes its body raw (no schema validation before the handler, so a
	// malformed request cannot dodge the endpoint's own limits) and its check is "signed-trigger".
	SignedBody bool
}

// Authz is the interim authorization rule of an operation (X36.2c): which kind of resource level check protects it.
// The full rule of docs/AUTHORIZATION.md section 6 (type, action, id source) replaces Check later.
type Authz struct {
	Check string // one of AuthzChecks
}

// AuthzChecks are the allowed values of x-nebula-authz.check.
var AuthzChecks = map[string]bool{
	"public": true, "scope": true, "resource": true, "self": true, "owner": true, "owner-or-admin": true, "allowlist": true, "admin": true, "ext": true, "tools": true, "signed-trigger": true,
}

type Spec struct {
	Raw  map[string]any
	Ops  []*Operation
	ByID map[string]*Operation
}

var methods = []string{"get", "post", "put", "patch", "delete"}

func Parse(b []byte) (*Spec, error) {
	var root map[string]any
	if err := yaml.Unmarshal(b, &root); err != nil {
		return nil, fmt.Errorf("openapi: %w", err)
	}
	s := &Spec{Raw: root, ByID: map[string]*Operation{}}
	paths, _ := root["paths"].(map[string]any)
	if len(paths) == 0 {
		return nil, fmt.Errorf("openapi: no paths")
	}
	for path, pv := range paths {
		item, _ := pv.(map[string]any)
		shared, _ := item["parameters"].([]any)
		for _, m := range methods {
			ov, ok := item[m].(map[string]any)
			if !ok {
				continue
			}
			op, err := s.operation(path, m, ov, shared)
			if err != nil {
				return nil, fmt.Errorf("openapi %s %s: %w", strings.ToUpper(m), path, err)
			}
			if _, dup := s.ByID[op.ID]; dup {
				return nil, fmt.Errorf("openapi: duplicate operationId %q", op.ID)
			}
			s.ByID[op.ID] = op
			s.Ops = append(s.Ops, op)
		}
	}
	sort.Slice(s.Ops, func(i, j int) bool {
		if s.Ops[i].Path != s.Ops[j].Path {
			return s.Ops[i].Path < s.Ops[j].Path
		}
		return s.Ops[i].Method < s.Ops[j].Method
	})
	return s, nil
}

func str(v any) string { s, _ := v.(string); return s }

func (s *Spec) operation(path, method string, ov map[string]any, shared []any) (*Operation, error) {
	op := &Operation{
		ID:          str(ov["operationId"]),
		Method:      strings.ToUpper(method),
		Path:        path,
		Summary:     str(ov["summary"]),
		Description: strings.TrimSpace(str(ov["description"])),
	}
	if op.ID == "" {
		return nil, fmt.Errorf("missing operationId")
	}
	for _, t := range asSlice(ov["tags"]) {
		op.Tags = append(op.Tags, str(t))
	}
	// Scope: explicit extension, else read for GET and write otherwise.
	op.Scope = str(ov["x-nebula-scope"])
	op.ScopeExplicit = op.Scope != ""
	if az, ok := ov["x-nebula-authz"].(map[string]any); ok {
		op.Authz = &Authz{Check: str(az["check"])}
	}
	if op.Scope == "" {
		if method == "get" {
			op.Scope = "read"
		} else {
			op.Scope = "write"
		}
	}
	op.SecretResponse, _ = ov["x-nebula-secret-response"].(bool)
	op.Raw, _ = ov["x-nebula-raw-response"].(bool)
	op.ExtPermission, _ = ov["x-nebula-ext-permission"].(string)
	op.Service, _ = ov["x-nebula-service"].(bool)
	op.SessionOnly, _ = ov["x-nebula-session-only"].(bool)
	op.SignedBody, _ = ov["x-nebula-signed-body"].(bool)
	if sec, ok := ov["security"].([]any); ok && len(sec) == 0 {
		op.Public = true
	}
	if m, ok := ov["x-nebula-mcp"].(map[string]any); ok {
		meta := &MCPMeta{}
		meta.ReadOnly, _ = m["readOnly"].(bool)
		meta.RequiresApproval, _ = m["requiresApproval"].(bool)
		meta.Untrusted, _ = m["untrusted"].(bool)
		meta.MaxRows, meta.MaxBytes = posInt(m["maxRows"]), posInt(m["maxBytes"])
		meta.MinScope, _ = m["minScope"].(string)
		meta.MinScopeSession, _ = m["minScopeSession"].(bool)
		op.MCP = meta
	}
	for _, pv := range append(append([]any{}, shared...), asSlice(ov["parameters"])...) {
		r, err := s.resolve(pv, 0)
		if err != nil {
			return nil, err
		}
		pm, _ := r.(map[string]any)
		p := Param{Name: str(pm["name"]), In: str(pm["in"])}
		p.Required, _ = pm["required"].(bool)
		p.Schema, _ = pm["schema"].(map[string]any)
		if p.In == "path" {
			p.Required = true
		}
		op.Params = append(op.Params, p)
	}
	if rb, ok := ov["requestBody"].(map[string]any); ok {
		op.BodyRequired, _ = rb["required"].(bool)
		if c, ok := rb["content"].(map[string]any); ok {
			if js, ok := c["application/json"].(map[string]any); ok {
				r, err := s.resolve(js["schema"], 0)
				if err != nil {
					return nil, err
				}
				op.Body, _ = r.(map[string]any)
			} else if _, mp := c["multipart/form-data"]; mp {
				op.RawBody = true
			} else if _, oc := c["application/octet-stream"]; oc {
				op.RawBody = true
			}
		}
	}
	if op.SignedBody {
		op.RawBody, op.Body = true, nil
	}
	best := 0
	if resp, ok := ov["responses"].(map[string]any); ok {
		for code, rv := range resp {
			var n int
			if _, err := fmt.Sscanf(code, "%d", &n); err == nil && n >= 200 && n < 300 && (best == 0 || n < best) {
				best = n
				if rm, ok := rv.(map[string]any); ok {
					if c, ok := rm["content"].(map[string]any); ok {
						_, op.SSE = c["text/event-stream"]
					}
				}
			}
		}
	}
	op.Success = best
	if op.Success == 0 {
		op.Success = 200
	}
	return op, nil
}

func asSlice(v any) []any { s, _ := v.([]any); return s }

// resolve returns a deep copy of v with every local $ref inlined. Cycles are rejected.
func (s *Spec) resolve(v any, depth int) (any, error) {
	if depth > 20 {
		return nil, fmt.Errorf("$ref nesting too deep (cycle?)")
	}
	switch x := v.(type) {
	case map[string]any:
		if ref, ok := x["$ref"].(string); ok {
			target, err := s.lookup(ref)
			if err != nil {
				return nil, err
			}
			return s.resolve(target, depth+1)
		}
		out := make(map[string]any, len(x))
		for k, vv := range x {
			r, err := s.resolve(vv, depth+1)
			if err != nil {
				return nil, err
			}
			out[k] = r
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, vv := range x {
			r, err := s.resolve(vv, depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	default:
		return v, nil
	}
}

func (s *Spec) lookup(ref string) (any, error) {
	if !strings.HasPrefix(ref, "#/") {
		return nil, fmt.Errorf("only local $ref supported: %s", ref)
	}
	var cur any = s.Raw
	for _, part := range strings.Split(ref[2:], "/") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("unresolved $ref %s", ref)
		}
		if cur, ok = m[part]; !ok {
			return nil, fmt.Errorf("unresolved $ref %s", ref)
		}
	}
	return cur, nil
}

// InputSchema builds the MCP tool input schema: path and query parameters plus the flattened body properties.
// Header parameters (Idempotency-Key) are transport details and are not exposed to tools.
func (o *Operation) InputSchema() (map[string]any, error) {
	props := map[string]any{}
	var required []string
	for _, p := range o.Params {
		if p.In == "header" {
			continue
		}
		sch := map[string]any{}
		for k, v := range p.Schema {
			sch[k] = v
		}
		props[p.Name] = sch
		if p.Required {
			required = append(required, p.Name)
		}
	}
	if o.Body != nil {
		bp, _ := o.Body["properties"].(map[string]any)
		for k, v := range bp {
			if _, clash := props[k]; clash {
				return nil, fmt.Errorf("operation %s: body field %q clashes with a parameter", o.ID, k)
			}
			props[k] = v
		}
		if o.BodyRequired {
			for _, r := range asSlice(o.Body["required"]) {
				required = append(required, str(r))
			}
		}
	}
	sort.Strings(required)
	out := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		out["required"] = required
	}
	return out, nil
}

// SplitArgs splits flat tool arguments back into path values, query values and a body object.
func (o *Operation) SplitArgs(args map[string]any) (path map[string]string, query map[string][]string, body map[string]any) {
	path, query, body = map[string]string{}, map[string][]string{}, map[string]any{}
	known := map[string]string{}
	for _, p := range o.Params {
		known[p.Name] = p.In
	}
	for k, v := range args {
		switch known[k] {
		case "path":
			path[k] = fmt.Sprint(v)
		case "query":
			query[k] = []string{fmt.Sprint(v)}
		case "header":
		default:
			body[k] = v
		}
	}
	return
}

// CheckAuthz returns the problems that make the authorization of the spec unreviewable (S-032, X36.2c): an operation
// without an explicit scope or without an x-nebula-authz rule, an unknown check, a rule that contradicts the scope
// (an `admin` check below the admin scope, a `public` check on a secured operation), or a state changing operation
// that only needs `read` without being read only or a check on the caller's own data. A new operation cannot be added silently.
func (s *Spec) CheckAuthz() []string {
	var out []string
	for _, op := range s.Ops {
		id := op.Method + " " + op.Path
		if !op.Public && !op.ScopeExplicit {
			out = append(out, id+": no explicit x-nebula-scope (the method default is not accepted)")
		}
		if op.Authz == nil {
			out = append(out, id+": no x-nebula-authz rule")
			continue
		}
		c := op.Authz.Check
		switch {
		case !AuthzChecks[c]:
			out = append(out, id+": unknown x-nebula-authz check "+`"`+c+`"`)
		case c == "signed-trigger" && (!op.Public || !op.SignedBody):
			out = append(out, id+": a signed-trigger operation must have security [] and x-nebula-signed-body")
		case c == "public" && !op.Public, op.Public && c != "public" && c != "signed-trigger":
			out = append(out, id+": public operation and check must agree (check "+c+")")
		case c == "admin" && op.Scope != "admin":
			out = append(out, id+": check admin needs scope admin, has "+op.Scope)
		case op.Method != "GET" && op.Scope == "read" && c != "self" && c != "owner" && c != "owner-or-admin" && c != "tools" && (op.MCP == nil || !op.MCP.ReadOnly):
			out = append(out, id+": a "+op.Method+" with scope read must be declared read only (x-nebula-mcp readOnly) or check the caller's own data (self, owner, owner-or-admin), has "+c)
		}
	}
	return out
}

// serviceClosedPrefixes are the route prefixes no service credential may ever reach (SERVICE-IDENTITIES 3 and 7): sign in and session
// routes, token and delegation creation, access and identity administration, the agent, the extension bridge.
var serviceClosedPrefixes = []string{"/v1/auth", "/v1/tokens", "/v1/access", "/v1/service-identities", "/v1/service-identity-bindings", "/v1/agent", "/v1/notify", "/v1/alerting", "/v1/ext", "/v1/extensions", "/mcp", "/oauth"}

// CheckService returns the problems with the operations opened to service credentials (x-nebula-service): none may be public, session
// only, return a secret, need the admin scope, change state through MCP without approval, sit under a closed prefix, or be an
// operation that administers tokens, delegations, access or identities by name. A flag on such an operation fails startup.
func (s *Spec) CheckService() []string {
	var out []string
	for _, op := range s.Ops {
		if !op.Service {
			continue
		}
		id := op.Method + " " + op.Path
		switch {
		case op.Public:
			out = append(out, id+": a public operation cannot be a service operation")
		case op.SessionOnly:
			out = append(out, id+": a session only operation cannot be opened to services")
		case op.SecretResponse:
			out = append(out, id+": an operation that returns a secret cannot be opened to services")
		case op.Scope != "read" && op.Scope != "query" && op.Scope != "write" && op.Scope != "run":
			out = append(out, id+": scope "+op.Scope+" is not in the service scope set (read, query, write, run)")
		case op.MCP != nil && !op.MCP.ReadOnly:
			out = append(out, id+": an MCP write tool cannot be opened to services")
		}
		for _, pre := range serviceClosedPrefixes {
			if op.Path == pre || strings.HasPrefix(op.Path, pre+"/") {
				out = append(out, id+": paths under "+pre+" are closed to service credentials")
			}
		}
		if strings.Contains(strings.ToLower(op.ID), "delegation") || strings.Contains(strings.ToLower(op.ID), "token") {
			out = append(out, id+": token and delegation operations are closed to service credentials")
		}
	}
	return out
}

// Prune drops every operation for which keep returns false, from Ops, ByID and the raw document (so /openapi.json does not advertise
// what the server does not serve). Used by a server profile that builds only some modules (--profile center).
func (s *Spec) Prune(keep func(id string) bool) {
	ops := s.Ops[:0:0]
	paths, _ := s.Raw["paths"].(map[string]any)
	for _, op := range s.Ops {
		if keep(op.ID) {
			ops = append(ops, op)
			continue
		}
		delete(s.ByID, op.ID)
		if item, ok := paths[op.Path].(map[string]any); ok {
			delete(item, strings.ToLower(op.Method))
			hasOp := false
			for _, m := range methods {
				if _, ok := item[m]; ok {
					hasOp = true
				}
			}
			if !hasOp {
				delete(paths, op.Path)
			}
		}
	}
	s.Ops = ops
}

// posInt reads a positive whole number from a decoded YAML or JSON value (0 when absent or not one).
func posInt(v any) int {
	switch n := v.(type) {
	case int:
		return max(n, 0)
	case int64:
		return int(max(n, 0))
	case float64:
		return int(max(n, 0))
	}
	return 0
}
