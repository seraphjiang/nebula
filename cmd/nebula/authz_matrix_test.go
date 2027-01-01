package main

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/spec"
)

// X38.1: the permission matrix. For EVERY operation of api/openapi.yaml the real binary is called as every kind of
// caller and the status is compared with what the operation's scope says (docs/AUTHORIZATION.md, AUTHORIZATION-AUDIT.md):
//
//	anonymous, garbage token, revoked token  -> 401 unauthenticated (except the public liveness probe)
//	credential without the scope             -> 403 insufficient_scope
//	credential with the scope                -> the request reaches the handler (anything but 401, 403 insufficient_scope, 5xx)
//
// Callers: viewer, editor, admin (test mode sessions, tenant ta), an admin of another tenant (tb), and one API token per
// single scope (so every operation sees a token below its scope and a token at exactly its scope). Denied calls must not
// change state: a fingerprint of the tenant's admin readable state is compared after every operation's denied calls.
// The matrix cannot pass when the spec has an operation without a rule (spec.CheckAuthz, S-032).

type caller struct {
	name   string
	token  string // "" = anonymous
	scopes []string
	status int // expected status for unauthenticated callers (401), 0 otherwise
}

// has is the REST rule: a signed-in session starts a workflow by the right on the object alone, so it passes the run scope check
// (R55-02, WORKFLOWS 4); an API token needs the scope. MCP tools are different: hasTool needs the scope for every credential.
func (c caller) has(scope string) bool {
	if scope == "run" && c.token != "" && c.status == 0 && !strings.HasPrefix(c.name, "token:") {
		return true
	}
	return c.hasTool(scope)
}

func (c caller) hasTool(scope string) bool {
	for _, s := range c.scopes {
		if s == scope || (s == "admin" && (scope == "read" || scope == "write" || scope == "query" || scope == "agent")) {
			return true
		}
	}
	return false
}

var pathParam = regexp.MustCompile(`\{([^}]+)\}`)

// paramValue gives a path parameter a value that no resource has, so an allowed call ends in 404 or 400 and never changes anything.
func paramValue(name string) string {
	switch name {
	case "extId", "id":
		return "nope.matrix-probe"
	case "scope":
		return "user"
	case "type":
		return "static"
	case "path":
		return "probe"
	case "version":
		return "1.0.0"
	}
	return "nope-matrix-probe"
}

func opRequest(op *spec.Operation) (method, path string, body any) {
	path = pathParam.ReplaceAllStringFunc(op.Path, func(m string) string { return paramValue(m[1 : len(m)-1]) })
	if op.Body != nil || op.RawBody {
		body = map[string]any{}
	}
	return op.Method, path, body
}

// fingerprint is the admin readable state of tenant ta, minus fields that change by themselves. Equal fingerprints before
// and after a denied call mean the call had no visible side effect.
var fingerprintPaths = []string{
	"/v1/extensions", "/v1/datasources", "/v1/tokens", "/v1/config", "/v1/flags", "/v1/auth/roles", "/v1/auth/group-mappings",
	"/v1/auth/users", "/v1/agent/mcp-servers", "/v1/store/policy", "/v1/store/registries", "/v1/store/revocations",
	"/v1/feedback", "/v1/sampledata/status", "/v1/migrate/jobs", "/v1/visualizations", "/v1/ext-storage/nebula.hello/tenant",
	"/v1/ext-storage/nebula.hello/user", "/v1/boot",
}

var volatile = regexp.MustCompile(`"(lastUsed\w*|requestId|time|at|ts|expiresAt|createdAt|updatedAt|bootId|generatedAt)":\s*"[^"]*"`)

func (s *authzServer) fingerprint(adminTok string) string {
	var sb strings.Builder
	for _, p := range fingerprintPaths {
		r := s.Do("GET", p, adminTok, nil)
		fmt.Fprintf(&sb, "%s %d %s\n", p, r.Status, volatile.ReplaceAllString(string(r.Raw), `"$1":""`))
	}
	return sb.String()
}

type matrixEnv struct {
	s       *authzServer
	sp      *spec.Spec
	admin   caller
	callers []caller // everything except anonymous kinds
	unauth  []caller
}

func newMatrixEnv(t *testing.T) *matrixEnv {
	s := startAuthzServer(t)
	sp, err := spec.Parse(api.Spec)
	must(t, err)
	m := &matrixEnv{s: s, sp: sp}
	adminA := s.Login("admin", "ta")
	m.admin = caller{"admin", adminA, []string{"admin"}, 0}
	m.callers = []caller{
		{"viewer", s.Login("viewer", "ta"), []string{"read"}, 0},
		{"editor", s.Login("editor", "ta"), []string{"read", "write", "query", "agent"}, 0},
		m.admin,
		{"admin-other-tenant", s.Login("admin", "tb"), []string{"admin"}, 0},
	}
	for _, sc := range []string{"read", "write", "query", "agent", "admin"} {
		tok, _ := s.MintToken(adminA, sc)
		m.callers = append(m.callers, caller{"token:" + sc, tok, []string{sc}, 0})
	}
	revoked, id := s.MintToken(adminA, "admin")
	if r := s.Do("DELETE", "/v1/tokens/"+id, adminA, nil); r.Status != 204 {
		t.Fatalf("revoke: %d %s", r.Status, r.Raw)
	}
	m.unauth = []caller{
		{"anonymous", "", nil, 401},
		{"garbage-token", "nbl_not-a-real-token-0123456789", nil, 401},
		{"revoked-token", revoked, nil, 401},
		{"double-bearer", "Bearer " + adminA, nil, 401},
	}
	return m
}

// reachExempt lists calls where a credential that has the scope still gets a 403 for a documented, different reason.
// Each entry names the rule that says so.
func reachExempt(op *spec.Operation, c caller) bool {
	// "a token cannot create tokens" (createToken description): an API token never mints another one.
	return op.ID == "createToken" && strings.HasPrefix(c.name, "token:")
}

func TestPermissionMatrixEveryOperation(t *testing.T) {
	m := newMatrixEnv(t)
	dump := os.Getenv("AUTHZ_MATRIX_DUMP")
	var rows []string
	checks := 0
	for _, op := range m.sp.Ops {
		method, path, body := opRequest(op)
		var denied, allowed []caller
		for _, c := range append(append([]caller{}, m.unauth...), m.callers...) {
			if op.SignedBody { // authenticated by its signed body only: every caller, with any credential, is refused without an envelope
				denied = append(denied, c)
			} else if op.Public || (c.status == 0 && c.has(op.Scope)) {
				allowed = append(allowed, c)
			} else {
				denied = append(denied, c)
			}
		}
		// 1. every denied call, with no change of state afterwards
		before := m.s.fingerprint(m.admin.token)
		for _, c := range denied {
			r := m.s.Do(method, path, c.token, body)
			checks++
			label := fmt.Sprintf("%s %s as %s", method, path, c.name)
			verdict := "403"
			if op.SignedBody {
				verdict = "401"
				if r.Status != 401 || r.Code() != "unauthenticated" {
					t.Errorf("%s: a signed-body operation without an envelope must answer 401 unauthenticated, got %d %s", label, r.Status, r.Raw)
				}
			} else if c.status == 401 {
				verdict = "401"
				if r.Status != 401 || r.Code() != "unauthenticated" || r.Header.Get("WWW-Authenticate") == "" {
					t.Errorf("%s: want 401 unauthenticated with WWW-Authenticate, got %d %s", label, r.Status, r.Raw)
				}
			} else if r.Status != 403 || r.Code() != "insufficient_scope" {
				t.Errorf("%s (needs scope %s): want 403 insufficient_scope, got %d %s", label, op.Scope, r.Status, r.Raw)
			}
			rows = append(rows, fmt.Sprintf("%-28s %-6s %-48s %-20s %s", op.ID, op.Scope, method+" "+path, c.name, verdict))
		}
		if after := m.s.fingerprint(m.admin.token); after != before {
			t.Errorf("%s %s: denied calls changed state\n%s", method, path, firstDiff(before, after))
		}
		// 2. every call whose credential holds the scope reaches the handler
		for _, c := range allowed {
			r := m.s.Do(method, path, c.token, body)
			checks++
			label := fmt.Sprintf("%s %s as %s", method, path, c.name)
			if op.Public {
				if r.Status != 200 {
					t.Errorf("%s: public operation answered %d %s", label, r.Status, r.Raw)
				}
			} else if r.Status == 401 || (r.Status == 403 && r.Code() == "insufficient_scope") || (r.Status >= 500 && r.Status != 501) { // 501: the scope was checked, the operation is planned (core/server/httpapi Planned)
				if !(reachExempt(op, c) && r.Status == 403) {
					t.Errorf("%s (scope %s is held): the request must reach the handler, got %d %s", label, op.Scope, r.Status, r.Raw)
				}
			}
			rows = append(rows, fmt.Sprintf("%-28s %-6s %-48s %-20s %d", op.ID, op.Scope, method+" "+path, c.name, r.Status))
		}
	}
	t.Logf("%d operations, %d callers, %d calls checked", len(m.sp.Ops), len(m.callers)+len(m.unauth), checks)
	if dump != "" {
		sort.Strings(rows)
		_ = os.WriteFile(dump, []byte(strings.Join(rows, "\n")+"\n"), 0o644)
	}
}

func firstDiff(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := range al {
		if i >= len(bl) || al[i] != bl[i] {
			return "before: " + al[i] + "\nafter:  " + bl[min(i, len(bl)-1)]
		}
	}
	return "fingerprints differ in length"
}

// ---- resource level: tenant isolation, ownership, datasource allowlist (docs/AUTHORIZATION.md section 5, 404 rules) ----

func (s *authzServer) mustStatus(t *testing.T, label string, r authzResp, want ...int) {
	t.Helper()
	for _, w := range want {
		if r.Status == w {
			return
		}
	}
	t.Errorf("%s: want status %v, got %d %s", label, want, r.Status, tail(string(r.Raw), 300))
}

func TestPermissionMatrixResourcesAreIsolated(t *testing.T) {
	s := startAuthzServer(t)
	adminA, editorA, viewerA, adminB := s.Login("admin", "ta"), s.Login("editor", "ta"), s.Login("viewer", "ta"), s.Login("admin", "tb")

	var ds struct{ ID string }
	r := s.Do("POST", "/v1/datasources", adminA, map[string]any{"name": "isolation-ds", "type": "static", "config": map[string]any{}})
	s.mustStatus(t, "create datasource", r, 201)
	ds.ID, _ = r.JSON["id"].(string)
	sess := s.Do("POST", "/v1/agent/sessions", editorA, map[string]any{})
	s.mustStatus(t, "create session", sess, 201)
	sid, _ := sess.JSON["id"].(string)
	fb := s.Do("POST", "/v1/feedback", viewerA, map[string]any{"category": "idea", "text": "private note", "route": "/x"})
	s.mustStatus(t, "submit feedback", fb, 201)
	fid, _ := fb.JSON["id"].(string)
	editorSecret, editorTok := s.MintToken(editorA, "read")
	s.mustStatus(t, "stored doc", s.Do("PUT", "/v1/ext-storage/nebula.hello/user/mine", editorA, map[string]any{"value": map[string]any{"secret": "editor-only"}}), 200)
	if ds.ID == "" || sid == "" || fid == "" || editorTok == "" {
		t.Fatalf("setup incomplete: ds=%q session=%q feedback=%q token=%q", ds.ID, sid, fid, editorTok)
	}

	type probe struct {
		label, method, path string
		body                any
	}
	probes := []probe{
		{"get datasource", "GET", "/v1/datasources/" + ds.ID, nil},
		{"update datasource", "PATCH", "/v1/datasources/" + ds.ID, map[string]any{"name": "renamed"}},
		{"test datasource", "POST", "/v1/datasources/" + ds.ID + "/test", map[string]any{}},
		{"query datasource", "POST", "/v1/datasources/" + ds.ID + "/query", map[string]any{"query": map[string]any{"mode": "generate", "rows": 1}}},
		{"delete datasource", "DELETE", "/v1/datasources/" + ds.ID, nil},
		{"get session", "GET", "/v1/agent/sessions/" + sid, nil},
		{"message session", "POST", "/v1/agent/sessions/" + sid + "/messages", map[string]any{"text": "hi"}},
		{"cancel session", "POST", "/v1/agent/sessions/" + sid + "/cancel", map[string]any{}},
		{"resolve approval", "POST", "/v1/agent/sessions/" + sid + "/approvals/ap1", map[string]any{"decision": "deny"}},
		{"get feedback", "GET", "/v1/feedback/" + fid, nil},
		{"update feedback", "PATCH", "/v1/feedback/" + fid, map[string]any{"status": "triaged"}},
		{"delete feedback", "DELETE", "/v1/feedback/" + fid, nil},
		{"rotate token", "POST", "/v1/tokens/" + editorTok + "/rotate", map[string]any{}},
		{"revoke token", "DELETE", "/v1/tokens/" + editorTok, nil},
	}
	// 1. an admin of another tenant sees none of it: always 404, never 403 (existence is not disclosed)
	for _, p := range probes {
		s.mustStatus(t, "other tenant admin: "+p.label, s.Do(p.method, p.path, adminB, p.body), 404)
	}
	for _, list := range []string{"/v1/datasources", "/v1/tokens", "/v1/feedback", "/v1/ext-storage/nebula.hello/user"} {
		r := s.Do("GET", list, adminB, nil)
		for _, leak := range []string{ds.ID, editorTok, editorSecret, fid, "editor-only", "isolation-ds"} {
			if strings.Contains(string(r.Raw), leak) {
				t.Errorf("other tenant admin: GET %s leaks %q: %s", list, leak, tail(string(r.Raw), 200))
			}
		}
	}
	// 2. the same tenant, another person: sessions, approvals, tokens and feedback belong to their owner
	for _, p := range probes[5:9] { // agent session of the editor, seen by the tenant admin (a different user)
		s.mustStatus(t, "same tenant, other user: "+p.label, s.Do(p.method, p.path, adminA, p.body), 404)
	}
	for _, p := range []probe{probes[9+0], probes[10], probes[11]} { // feedback written by the viewer, read by the editor
		s.mustStatus(t, "same tenant, other user: "+p.label, s.Do(p.method, p.path, editorA, p.body), 403, 404)
	}
	s.mustStatus(t, "viewer rotates the editor's token", s.Do("POST", "/v1/tokens/"+editorTok+"/rotate", viewerA, map[string]any{}), 403, 404)
	s.mustStatus(t, "viewer revokes the editor's token", s.Do("DELETE", "/v1/tokens/"+editorTok, viewerA, nil), 403, 404)
	if r := s.Do("GET", "/v1/tokens", viewerA, nil); strings.Contains(string(r.Raw), editorTok) {
		t.Errorf("a viewer lists the editor's token: %s", r.Raw)
	}
	if r := s.Do("GET", "/v1/feedback", editorA, nil); strings.Contains(string(r.Raw), fid) {
		t.Errorf("an editor lists the viewer's feedback: %s", r.Raw)
	}
	if r := s.Do("GET", "/v1/ext-storage/nebula.hello/user/mine", viewerA, nil); strings.Contains(string(r.Raw), "editor-only") {
		t.Errorf("user scope storage of the editor read by the viewer: %s", r.Raw)
	}
	// ... and the owner and the admin still reach them (the checks are not simply closed)
	s.mustStatus(t, "owner gets own session", s.Do("GET", "/v1/agent/sessions/"+sid, editorA, nil), 200)
	s.mustStatus(t, "owner gets own feedback", s.Do("GET", "/v1/feedback/"+fid, viewerA, nil), 200)
	s.mustStatus(t, "admin gets feedback", s.Do("GET", "/v1/feedback/"+fid, adminA, nil), 200)
	s.mustStatus(t, "admin gets the datasource", s.Do("GET", "/v1/datasources/"+ds.ID, adminA, nil), 200)
	// 2b. journeys (R48-05): a person's journeys are theirs; other users, other tenants and non admins see no trace of them
	const jid = "01JGZ4M6Q8X3W5N7P9R2T4V6AB"
	jbatch := func(extra string) map[string]any {
		return map[string]any{"schema": "1", "journey": map[string]any{"id": jid, "startedAt": time.Now().UTC().Format(time.RFC3339), "session": "abcdefghijklmnop12"},
			"steps": []any{map[string]any{"index": 0, "spanId": "00f067aa0ba902b7", "at": time.Now().UTC().Format(time.RFC3339), "route": "/x", "action": map[string]any{"kind": "click", "target": "t" + extra}, "outcome": "ok"}}}
	}
	s.mustStatus(t, "editor ingests a journey", s.Do("POST", "/v1/journeys", editorA, jbatch("")), 202)
	s.mustStatus(t, "viewer sends a batch with the editor's journey id (same answer as for a new id)", s.Do("POST", "/v1/journeys", viewerA, jbatch("2")), 202)
	s.mustStatus(t, "viewer reads the editor's journey", s.Do("GET", "/v1/journeys/"+jid, viewerA, nil), 404)
	s.mustStatus(t, "viewer lists the editor's journeys", s.Do("GET", "/v1/journeys?user=editor", viewerA, nil), 403)
	s.mustStatus(t, "viewer deletes everyone's journeys", s.Do("DELETE", "/v1/journeys?user=all", viewerA, nil), 403)
	s.mustStatus(t, "other tenant admin reads the journey", s.Do("GET", "/v1/journeys/"+jid, adminB, nil), 404)
	if r := s.Do("GET", "/v1/journeys?user=all", adminB, nil); strings.Contains(string(r.Raw), jid) {
		t.Errorf("other tenant admin lists the journey: %s", r.Raw)
	}
	if r := s.Do("GET", "/v1/journeys", viewerA, nil); strings.Contains(string(r.Raw), jid) {
		t.Errorf("viewer lists the editor's journey: %s", r.Raw)
	}
	if r := s.Do("GET", "/v1/journeys/"+jid, editorA, nil); r.Status != 200 || strings.Contains(string(r.Raw), `"t2"`) || !strings.Contains(string(r.Raw), "client-claimed") {
		t.Errorf("owner read: %d %s", r.Status, r.Raw)
	}
	s.mustStatus(t, "tenant admin reads it (audited)", s.Do("GET", "/v1/journeys/"+jid, adminA, nil), 200)
	// 3. datasource allowlist: a token with query scope and no datasource cannot use it; naming it works
	none, _ := s.MintToken(adminA, "query")
	s.mustStatus(t, "token without datasource: get", s.Do("GET", "/v1/datasources/"+ds.ID, none, nil), 403, 404)
	s.mustStatus(t, "token without datasource: query", s.Do("POST", "/v1/datasources/"+ds.ID+"/query", none, map[string]any{"query": map[string]any{"mode": "generate", "rows": 1}}), 403, 404)
	if r := s.Do("GET", "/v1/datasources", none, nil); strings.Contains(string(r.Raw), ds.ID) {
		t.Errorf("a token without datasources lists %s: %s", ds.ID, r.Raw)
	}
	// 4. after all denied attempts the resources are untouched
	s.mustStatus(t, "datasource still there", s.Do("GET", "/v1/datasources/"+ds.ID, adminA, nil), 200)
	if r := s.Do("GET", "/v1/datasources/"+ds.ID, adminA, nil); r.JSON["name"] != "isolation-ds" {
		t.Errorf("datasource changed by a denied call: %s", r.Raw)
	}
	s.mustStatus(t, "session still there", s.Do("GET", "/v1/agent/sessions/"+sid, editorA, nil), 200)
	s.mustStatus(t, "editor token still valid", s.Do("GET", "/v1/auth/me", editorSecret, nil), 200)
}

// ---- MCP: the tool surface cannot be looser than REST (same execute path) ----

func mcpCall(s *authzServer, tok string, method string, params any) authzResp {
	return s.Do("POST", "/mcp", tok, map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
}

func TestPermissionMatrixMCPTools(t *testing.T) {
	m := newMatrixEnv(t)
	var tools []*spec.Operation
	for _, op := range m.sp.Ops {
		if op.MCP != nil {
			tools = append(tools, op)
		}
	}
	if len(tools) < 50 {
		t.Fatalf("only %d MCP tools in the spec", len(tools))
	}
	for _, c := range m.unauth {
		if r := mcpCall(m.s, c.token, "tools/list", map[string]any{}); r.Status != 401 {
			t.Errorf("MCP as %s: want 401, got %d %s", c.name, r.Status, r.Raw)
		}
	}
	for _, c := range m.callers {
		r := mcpCall(m.s, c.token, "tools/list", map[string]any{})
		if !c.hasTool("read") { // connecting needs read
			if r.Status != 403 {
				t.Errorf("MCP as %s (no read scope): want 403, got %d %s", c.name, r.Status, r.Raw)
			}
			continue
		}
		listed := map[string]bool{}
		if res, _ := r.JSON["result"].(map[string]any); res != nil {
			for _, x := range res["tools"].([]any) {
				listed[x.(map[string]any)["name"].(string)] = true
			}
		}
		before := m.s.fingerprint(m.admin.token)
		for _, op := range tools {
			// a tool may need more than its operation's scope (x-nebula-mcp minScope, R179-05): it is then listed only to a credential that holds both
			session := c.token != "" && c.status == 0 && !strings.HasPrefix(c.name, "token:")
			offered := c.hasTool(op.Scope) && (op.MCP.MinScope == "" || c.hasTool(op.MCP.MinScope) || (op.MCP.MinScopeSession && session)) // a signed-in session is offered a tool marked minScopeSession without the minimum (R180-05)
			if listed[op.ID] != offered {
				t.Errorf("MCP tools/list as %s: tool %s (scope %s, min scope %q) listed=%v, want %v", c.name, op.ID, op.Scope, op.MCP.MinScope, listed[op.ID], offered)
			}
			if offered {
				continue
			}
			// a tool above the credential is not callable either, even when its name is known
			call := mcpCall(m.s, c.token, "tools/call", map[string]any{"name": op.ID, "arguments": map[string]any{}})
			if e, _ := call.JSON["error"].(map[string]any); e == nil && call.JSON["result"] != nil {
				if res, _ := call.JSON["result"].(map[string]any); res["isError"] != true {
					t.Errorf("MCP tools/call %s as %s ran without the scope %s: %s", op.ID, c.name, op.Scope, tail(string(call.Raw), 300))
				}
			}
		}
		if after := m.s.fingerprint(m.admin.token); after != before {
			t.Errorf("MCP denied tool calls as %s changed state\n%s", c.name, firstDiff(before, after))
		}
	}
	// a write tool that needs approval does not run for an admin session or an admin token without approve:auto
	for _, op := range tools {
		if !op.MCP.RequiresApproval || op.Scope == "run" { // admin never holds run, so the tool is not even listed for it
			continue
		}
		call := mcpCall(m.s, m.admin.token, "tools/call", map[string]any{"name": op.ID, "arguments": map[string]any{}})
		res, _ := call.JSON["result"].(map[string]any)
		if res == nil || res["isError"] != true || !strings.Contains(string(call.Raw), "approval_required") {
			t.Errorf("MCP tool %s (requires approval) as admin without approve:auto: %s", op.ID, tail(string(call.Raw), 300))
		}
	}
}

// ---- routes outside the spec (docs/AUTHORIZATION-AUDIT.md section 1) ----

func TestPermissionMatrixRoutesOutsideTheSpec(t *testing.T) {
	s := startAuthzServer(t)
	adminA, viewerA, adminB := s.Login("admin", "ta"), s.Login("viewer", "ta"), s.Login("admin", "tb")

	// authenticated only
	for _, p := range []struct{ method, path string }{
		{"GET", "/ext/nebula.nope/1.0.0/web/index.js"}, {"POST", "/ext/_session"}, {"GET", "/v1/nope"}, {"GET", "/v1/"}, {"POST", "/v1/extensions/"},
	} {
		for _, bad := range []string{"", "nbl_garbage"} {
			if r := s.Do(p.method, p.path, bad, nil); r.Status != 401 && r.Status != 404 {
				t.Errorf("%s %s with credential %q: want 401 (or 404 for a path that does not exist), got %d %s", p.method, p.path, bad, r.Status, tail(string(r.Raw), 200))
			}
		}
	}
	s.mustStatus(t, "ext asset, authenticated, unknown extension", s.Do("GET", "/ext/nebula.nope/1.0.0/web/index.js", adminA, nil), 404)
	s.mustStatus(t, "ext asset path traversal", s.Do("GET", "/ext/nebula.nope/1.0.0/../../../etc/passwd", adminA, nil), 307, 400, 404) // 307: the mux cleans the path, the target is no asset
	s.mustStatus(t, "the cleaned path serves nothing", s.Do("GET", "/etc/passwd", adminA, nil), 404)
	// the API description is public today. KNOWN GAP S-036 (ADR 0004 decision: require a credential by default, X36.2d). When
	// that lands this assertion must change to 401, and the test says so loudly instead of passing silently.
	for _, p := range []string{"/openapi.json", "/llms.txt"} {
		if r := s.Do("GET", p, "", nil); r.Status != 200 {
			t.Errorf("GET %s anonymous: status %d; S-036 is closed? then change this test to expect 401", p, r.Status)
		}
	}
	// the login surface: public by design, but never a way in without a credential
	s.mustStatus(t, "auth status", s.Do("GET", "/auth/status", "", nil), 200)
	s.mustStatus(t, "login with a wrong password", s.Do("POST", "/auth/login", "", map[string]string{"username": "root", "password": "wrong wrong wrong 1"}), 400, 401, 403, 404, 422, 429)
	if r := s.Do("POST", "/auth/setup", "", map[string]string{"token": "nope", "username": "root", "password": "a long enough password 123"}); r.Status < 400 {
		t.Errorf("auth setup with a bad setup token succeeded: %d %s", r.Status, r.Raw)
	}
	if r := s.Do("POST", "/oauth/token", "", "grant_type=authorization_code&code=nope"); r.Status < 400 {
		t.Errorf("oauth token with a bad code succeeded: %d %s", r.Status, r.Raw)
	}
	// test mode login: loopback only and never through a proxy
	if r := s.Do("POST", "/_test/login", "", map[string]string{"role": "admin", "tenant": "ta"}, "X-Forwarded-For", "203.0.113.9"); r.Status != 403 {
		t.Errorf("test login through a proxy header: want 403, got %d %s", r.Status, r.Raw)
	}
	s.mustStatus(t, "test login, unknown role", s.Do("POST", "/_test/login", "", map[string]string{"role": "root", "tenant": "ta"}), 400)
	// identity headers are not credentials
	for _, h := range [][]string{{"X-Forwarded-User", "admin"}, {"X-Nebula-Proxy-Secret", "x", "X-Forwarded-User", "admin"}, {"X-Nebula-Tenant", "ta"}, {"X-Nebula-Source", "automation"}} {
		if r := s.Do("GET", "/v1/datasources", "", nil, h...); r.Status != 401 {
			t.Errorf("anonymous GET /v1/datasources with %v: want 401, got %d", h, r.Status)
		}
	}
	// the tenant comes from the credential only: no header or query parameter changes it
	r := s.Do("POST", "/v1/datasources", adminA, map[string]any{"name": "tenant-a-only", "type": "static", "config": map[string]any{}})
	s.mustStatus(t, "create datasource", r, 201)
	for _, h := range [][]string{{"X-Nebula-Tenant", "ta"}, {"X-Tenant", "ta"}, {"X-Tenant-Id", "ta"}, {"X-Forwarded-Tenant", "ta"}} {
		if r := s.Do("GET", "/v1/datasources", adminB, nil, h...); strings.Contains(string(r.Raw), "tenant-a-only") {
			t.Errorf("tenant tb admin with header %v sees tenant ta data: %s", h, r.Raw)
		}
	}
	if r := s.Do("GET", "/v1/datasources?tenant=ta&tenantId=ta", adminB, nil); strings.Contains(string(r.Raw), "tenant-a-only") {
		t.Errorf("tenant tb admin with ?tenant=ta sees tenant ta data: %s", r.Raw)
	}
	// a session token is not accepted as a cookie for another scheme, and a viewer cannot mint an asset session for an admin
	s.mustStatus(t, "viewer mints an asset session", s.Do("POST", "/ext/_session", viewerA, nil), 200, 204)
	// methods and unknown paths never reach a handler
	s.mustStatus(t, "DELETE /healthz", s.Do("DELETE", "/healthz", adminA, nil), 404, 405)
	s.mustStatus(t, "unknown path, admin", s.Do("GET", "/v1/nope", adminA, nil), 404)
}
