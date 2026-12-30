package main

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/tenant"
	"nebula.dev/nebula/core/server/vault"
)

func auditActions(r authzResp) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, it := range items(r) {
		a, _ := it["action"].(string)
		out[a] = it
	}
	return out
}

// R142-01 through the real binary: datasource create, update, delete, query and a token allowlist denial are rows of /v1/audit, visible to the
// tenant admin and to nobody else, carrying the digest of a query and never its text or a credential.
func TestDatasourceAuditRowsReachTheAuditLog(t *testing.T) {
	s := startAuthzServer(t)
	adminA, viewerA, adminB := s.Login("admin", "ta"), s.Login("viewer", "ta"), s.Login("admin", "tb")
	r := s.Do("POST", "/v1/datasources", adminA, map[string]any{"name": "aud-ds", "type": "static", "config": map[string]any{}})
	s.mustStatus(t, "create", r, 201)
	id, _ := r.JSON["id"].(string)
	r2 := s.Do("POST", "/v1/datasources", adminA, map[string]any{"name": "aud-other", "type": "static", "config": map[string]any{}})
	s.mustStatus(t, "create other", r2, 201)
	other, _ := r2.JSON["id"].(string)
	s.mustStatus(t, "update", s.Do("PATCH", "/v1/datasources/"+id, adminA, map[string]any{"name": "aud-ds2"}), 200)
	const secretQuery = "generate-SECRET-MARKER-9f3"
	s.mustStatus(t, "query", s.Do("POST", "/v1/datasources/"+id+"/query", adminA, map[string]any{"query": map[string]any{"mode": "generate", "rows": 1}}), 200)
	s.mustStatus(t, "bad query", s.Do("POST", "/v1/datasources/"+id+"/query", adminA, map[string]any{"query": map[string]any{"mode": "generate", "rows": 1, "note": secretQuery}}), 422)
	// a token whose allowlist does not include the datasource is refused, and the refusal is a row
	tokR := s.Do("POST", "/v1/tokens", adminA, map[string]any{"scopes": []string{"read", "query"}, "label": "aud", "datasources": []string{other}})
	s.mustStatus(t, "token", tokR, 201)
	tok, _ := tokR.JSON["token"].(string)
	s.mustStatus(t, "denied query", s.Do("POST", "/v1/datasources/"+id+"/query", tok, map[string]any{"query": map[string]any{"mode": "generate", "rows": 1}}), 403, 404)
	s.mustStatus(t, "delete", s.Do("DELETE", "/v1/datasources/"+id, adminA, nil), 204)

	ar := s.Do("GET", "/v1/audit?limit=200", adminA, nil)
	s.mustStatus(t, "audit", ar, 200)
	got := auditActions(ar)
	for _, a := range []string{"datasource.create", "datasource.update", "datasource.delete", "datasource.query"} {
		it, ok := got[a]
		if !ok {
			t.Fatalf("no %s row: %s", a, ar.Raw)
		}
		if it["actor"] == "" || it["actor"] == nil {
			t.Errorf("%s has no actor", a)
		}
	}
	failed := false
	for _, it := range items(ar) {
		if it["action"] == "datasource.query" && it["outcome"] == "failed" {
			failed = true
		}
	}
	if !failed {
		t.Error("the invalid query left no failed row")
	}
	if q := got["datasource.query"]; q != nil {
		d, _ := q["detail"].(map[string]any)
		if d["queryHash"] == nil || d["queryLen"] == nil || d["source"] == nil || d["datasourceId"] != id {
			t.Errorf("query row detail: %v", d)
		}
	}
	if den, ok := got["datasource.query.denied"]; !ok {
		t.Errorf("no denied row: %s", ar.Raw)
	} else if den["outcome"] != "denied" {
		t.Errorf("denied row outcome %v", den["outcome"])
	} else if d, _ := den["detail"].(map[string]any); d["tokenId"] == nil {
		t.Errorf("denied row has no token id: %v", d)
	}
	if strings.Contains(string(ar.Raw), "SECRET-MARKER") {
		t.Error("the audit log carries query text")
	}
	if r := s.Do("GET", "/v1/audit?limit=200", adminB, nil); r.Status == 200 && strings.Contains(string(r.Raw), "datasource.") {
		t.Errorf("another tenant sees datasource rows: %s", r.Raw)
	}
	if r := s.Do("GET", "/v1/audit", viewerA, nil); r.Status == 200 {
		t.Errorf("a viewer reads the audit log: %s", r.Raw)
	}
}

func TestDatasourceAuditFailsClosed(t *testing.T) {
	dir := t.TempDir()
	prov, err := vault.OpenLocalProvider(filepath.Join(dir, "vault.key"))
	if err != nil {
		t.Fatal(err)
	}
	vl, err := vault.Open("", prov)
	if err != nil {
		t.Fatal(err)
	}
	al, err := audit.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	var cur *audit.Log = al
	svc, err := datasource.Open("", datasource.Config{Registry: connector.Default, Secrets: vl, Log: quiet,
		Auditor: newAuditLogAuditor(quiet, func() *audit.Log { return cur })})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close(); vl.Close() })
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "t1", UserID: "u1", Scopes: []string{"admin"}})
	mk := func(name string) (*datasource.Datasource, error) {
		return svc.Create(ctx, datasource.CreateRequest{Name: name, Type: "static", Config: []byte(`{}`)}, false)
	}
	ds, err := mk("ok-one")
	if err != nil {
		t.Fatal(err)
	}
	if n := countAction(t, al, ctx, "datasource.create"); n != 1 {
		t.Fatalf("create rows: %d", n)
	}
	// a broken audit store refuses every change and leaves the data as it was
	al.Close()
	if _, err := mk("refused"); err == nil || !strings.Contains(err.Error(), "audit_unavailable") {
		t.Fatalf("create with a failing audit write: %v", err)
	}
	newName := "renamed"
	if _, err := svc.Update(ctx, ds.ID, datasource.UpdateRequest{Name: &newName}, false); err == nil || !strings.Contains(err.Error(), "audit_unavailable") {
		t.Fatalf("update with a failing audit write: %v", err)
	}
	if err := svc.Delete(ctx, ds.ID); err == nil || !strings.Contains(err.Error(), "audit_unavailable") {
		t.Fatalf("delete with a failing audit write: %v", err)
	}
	pg, err := svc.List(ctx, "", "", 50)
	if err != nil || len(pg.Items) != 1 || pg.Items[0].Name != "ok-one" {
		t.Fatalf("data changed after a refused write: %+v %v", pg, err)
	}
	// no audit log at all fails closed too
	cur = nil
	if _, err := mk("none"); err == nil {
		t.Fatal("create without an audit log")
	}
}

func countAction(t *testing.T, l *audit.Log, ctx context.Context, action string) int {
	t.Helper()
	pg, err := l.Query(ctx, audit.Filter{Action: action, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return len(pg.Items)
}

// R142-02 through the real binary: agent security rows reach /v1/audit for the tenant administrator only and carry no key.
func TestAgentAuditRowsReachTheAuditLog(t *testing.T) {
	s := startAuthzServer(t)
	adminA, editorA, viewerA, adminB := s.Login("admin", "ta"), s.Login("editor", "ta"), s.Login("viewer", "ta"), s.Login("admin", "tb")
	const key = "sk-test-NEVER-IN-AUDIT-123456"
	s.mustStatus(t, "key set", s.Do("PUT", "/v1/agent/provider/key", adminA, map[string]any{"apiKey": key}), 200)
	s.mustStatus(t, "key set viewer", s.Do("PUT", "/v1/agent/provider/key", viewerA, map[string]any{"apiKey": key}), 403)
	s.mustStatus(t, "key set editor", s.Do("PUT", "/v1/agent/provider/key", editorA, map[string]any{"apiKey": key}), 403)
	ar := s.Do("GET", "/v1/audit?limit=200", adminA, nil)
	s.mustStatus(t, "audit", ar, 200)
	it, ok := auditActions(ar)["agent.provider_key_set"]
	if !ok {
		t.Fatalf("no agent.provider_key_set row: %s", ar.Raw)
	}
	if it["target"] == "" || it["target"] == nil {
		t.Errorf("row has no secret name: %v", it)
	}
	if strings.Contains(string(ar.Raw), key) {
		t.Fatal("the audit log carries the provider key")
	}
	if r := s.Do("GET", "/v1/audit?limit=200", adminB, nil); r.Status == 200 && strings.Contains(string(r.Raw), "agent.") {
		t.Errorf("another tenant sees agent rows: %s", r.Raw)
	}
	for _, tok := range []string{viewerA, editorA} {
		if r := s.Do("GET", "/v1/audit", tok, nil); r.Status == 200 {
			t.Errorf("a non-admin reads the audit log: %s", r.Raw)
		}
	}
	s.mustStatus(t, "key delete", s.Do("DELETE", "/v1/agent/provider/key", adminA, nil), 200, 204)
	if _, ok := auditActions(s.Do("GET", "/v1/audit?limit=200", adminA, nil))["agent.provider_key_deleted"]; !ok {
		t.Error("no agent.provider_key_deleted row")
	}
}

// R146-01: a token whose allowlist excludes a datasource gets 404 on the language path (POST /v1/query and the MCP tool) and leaves the same
// denied row as the native route, for the administrator of its tenant only, with the token id and no query text.
func TestHiddenDatasourceOnTheLanguagePathLeavesADeniedRow(t *testing.T) {
	s := startAuthzServer(t)
	adminA, adminB := s.Login("admin", "ta"), s.Login("admin", "tb")
	mk := func(name string) string {
		r := s.Do("POST", "/v1/datasources", adminA, map[string]any{"name": name, "type": "static", "config": map[string]any{}})
		s.mustStatus(t, "create", r, 201)
		id, _ := r.JSON["id"].(string)
		return id
	}
	hidden, visible := mk("hidden-ds"), mk("visible-ds")
	tr := s.Do("POST", "/v1/tokens", adminA, map[string]any{"scopes": []string{"read", "query"}, "label": "lang", "datasources": []string{visible}})
	s.mustStatus(t, "token", tr, 201)
	tok, _ := tr.JSON["token"].(string)
	const secretText = "source = hidden | where marker = 'LANG-SECRET-MARK'"
	s.mustStatus(t, "language query", s.Do("POST", "/v1/query", tok, map[string]any{"language": "ppl", "datasource": hidden, "text": secretText}), 404)
	mcp := s.Do("POST", "/mcp", tok, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "runQuery", "arguments": map[string]any{"language": "ppl", "datasource": hidden, "text": secretText}}})
	if mcp.Status != 200 || !strings.Contains(string(mcp.Raw), "isError") && !strings.Contains(string(mcp.Raw), "error") {
		t.Fatalf("mcp runQuery with a hidden datasource: %d %s", mcp.Status, mcp.Raw)
	}
	denied := 0
	ar := s.Do("GET", "/v1/audit?limit=200&action=datasource.query.denied", adminA, nil)
	s.mustStatus(t, "audit", ar, 200)
	for _, it := range items(ar) {
		d, _ := it["detail"].(map[string]any)
		if it["outcome"] == "denied" && it["target"] == hidden {
			denied++
			if d["tokenId"] == nil || d["tokenId"] == "" || d["authMethod"] != "token" {
				t.Errorf("denied row detail: %v", d)
			}
		}
	}
	if denied != 2 {
		t.Errorf("%d denied rows for the language path, want 2 (REST and MCP): %s", denied, ar.Raw)
	}
	if strings.Contains(string(ar.Raw), "LANG-SECRET-MARK") {
		t.Error("the audit log carries query text")
	}
	if r := s.Do("GET", "/v1/audit?limit=200", adminB, nil); r.Status == 200 && strings.Contains(string(r.Raw), hidden) {
		t.Errorf("another tenant sees the row: %s", r.Raw)
	}
	// the visible datasource is not a denial
	s.mustStatus(t, "visible datasource answers", s.Do("POST", "/v1/query", tok, map[string]any{"language": "ppl", "datasource": visible, "text": "source = x"}), 200, 400, 422, 502, 503)
	ar = s.Do("GET", "/v1/audit?limit=200&action=datasource.query.denied", adminA, nil)
	for _, it := range items(ar) {
		if it["target"] == visible {
			t.Errorf("a refusal was recorded for the datasource the token may use: %v", it)
		}
	}
}
