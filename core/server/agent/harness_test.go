package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

type env struct {
	t    *testing.T
	ts   *httptest.Server
	svc  *Service
	fake *Scripted
}

type opt func(*Config)

func newEnv(t *testing.T, fake *Scripted, opts ...opt) *env {
	t.Helper()
	extDir := t.TempDir()
	d := filepath.Join(extDir, "plain")
	_ = os.MkdirAll(filepath.Join(d, "web"), 0o755)
	_ = os.WriteFile(filepath.Join(d, "nebula.json"), []byte(`{"id":"t.plain","name":"Plain","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"}}`), 0o644)
	_ = os.WriteFile(filepath.Join(d, "web", "index.js"), []byte("export default {}"), 0o644)
	cat, errs := manifest.Scan(extDir)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	ext := extensions.New(store.NewMemory(), cat, extensions.Config{AllowUnsigned: true})
	cfg := Config{ApprovalTTL: 5 * time.Second, KeepAlive: time.Hour}
	if fake != nil {
		cfg.Provider = fake
	}
	for _, o := range opts {
		o(&cfg)
	}
	svc, err := New(t.TempDir(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	pr := func(tn, u string, scopes ...string) tenant.Principal {
		return tenant.Principal{TenantID: tn, UserID: u, Roles: []string{"r"}, Scopes: scopes}
	}
	auth := httpapi.TokenAuth{
		"admin-a": pr("A", "adm", "admin"),
		"auto-a":  pr("A", "bot", "admin", httpapi.ApproveAuto),
		"user-a":  pr("A", "u1", "read", "query", "agent"),
		"user2-a": pr("A", "u2", "read", "agent"),
		"ro-a":    pr("A", "ro", "read"),
		"admin-b": pr("B", "adm", "admin"),
		"mcp-a":   pr("A", "m1", "read", "agent", "mcp:call"),
		"mcp-b":   pr("B", "m2", "read", "agent", "mcp:call"),
	}
	srv, err := httpapi.New(httpapi.Config{Version: "test", AllowUnhandled: true, Auth: []httpapi.Authenticator{auth}, Modules: []httpapi.Module{svc.Module()}}, sp, ext, cat)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return &env{t: t, ts: ts, svc: svc, fake: fake}
}

type resp struct {
	Status int
	Raw    []byte
	JSON   map[string]any
}

func (e *env) do(method, path, token string, body any) resp {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer r.Body.Close()
	raw, _ := io.ReadAll(r.Body)
	out := resp{Status: r.StatusCode, Raw: raw}
	_ = json.Unmarshal(raw, &out.JSON)
	return out
}

func (e *env) want(r resp, status int, code string) resp {
	e.t.Helper()
	if r.Status != status {
		e.t.Fatalf("status %d want %d: %s", r.Status, status, r.Raw)
	}
	if code != "" && r.JSON["code"] != code {
		e.t.Fatalf("code %v want %s: %s", r.JSON["code"], code, r.Raw)
	}
	return r
}

func (e *env) newSession(token string) string {
	e.t.Helper()
	r := e.want(e.do("POST", "/v1/agent/sessions", token, map[string]any{"context": map[string]any{"view": "dashboard"}}), 201, "")
	return r.JSON["id"].(string)
}

// stream is a live SSE response.
type stream struct {
	t      *testing.T
	body   io.ReadCloser
	br     *bufio.Reader
	cancel context.CancelFunc
	Status int
	Events []map[string]any
}

func (e *env) send(token, sid, text string) *stream {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	raw, _ := json.Marshal(map[string]any{"text": text})
	req, _ := http.NewRequestWithContext(ctx, "POST", e.ts.URL+"/v1/agent/sessions/"+sid+"/messages", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { cancel(); r.Body.Close() })
	return &stream{t: e.t, body: r.Body, br: bufio.NewReader(r.Body), cancel: cancel, Status: r.StatusCode}
}

// next returns the next event or nil at end of stream.
func (s *stream) next() map[string]any {
	s.t.Helper()
	var data string
	for {
		line, err := s.br.ReadString('\n')
		if err != nil {
			return nil
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if data != "" {
				var m map[string]any
				if err := json.Unmarshal([]byte(data), &m); err != nil {
					s.t.Fatalf("bad event %q", data)
				}
				s.Events = append(s.Events, m)
				return m
			}
			continue
		}
		if strings.HasPrefix(line, "data: ") {
			data += strings.TrimPrefix(line, "data: ")
		}
	}
}

func (s *stream) until(typ string) map[string]any {
	s.t.Helper()
	for {
		m := s.next()
		if m == nil {
			s.t.Fatalf("stream ended before a %q event; got %s", typ, s.types())
		}
		if m["type"] == typ {
			return m
		}
	}
}

func (s *stream) all() []map[string]any {
	for s.next() != nil {
	}
	return s.Events
}

func (s *stream) types() string {
	var t []string
	for _, e := range s.Events {
		t = append(t, e["type"].(string))
	}
	return strings.Join(t, ",")
}

func find(evs []map[string]any, typ string) []map[string]any {
	var out []map[string]any
	for _, e := range evs {
		if e["type"] == typ {
			out = append(out, e)
		}
	}
	return out
}

func call(id, name string, in any) ToolCall {
	b, _ := json.Marshal(in)
	return ToolCall{ID: id, Name: name, Input: b}
}

func (e *env) resolve(token, sid, aid, decision, scope string) resp {
	body := map[string]any{"decision": decision}
	if scope != "" {
		body["scope"] = scope
	}
	return e.do("POST", "/v1/agent/sessions/"+sid+"/approvals/"+aid, token, body)
}

func (e *env) extensionIDs(token string) []string {
	e.t.Helper()
	r := e.want(e.do("GET", "/v1/extensions", token, nil), 200, "")
	var ids []string
	for _, x := range r.JSON["items"].([]any) {
		ids = append(ids, x.(map[string]any)["id"].(string))
	}
	return ids
}

func tenantCtx(tn, u string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: u, Scopes: []string{"agent"}})
}
