package main

import (
	"strings"
	"testing"
	"time"
)

// The workflow API end to end through the real server: create, start by session, read, and the run scope for tokens (R55-02).
func TestWorkflowAPIEndToEnd(t *testing.T) {
	m := newMatrixEnv(t)
	ed := m.callers[1].token // editor of tenant ta
	other := m.callers[3].token
	def := `{"format":1,"id":"e2e","title":"E2E","run":{"as":{"kind":"user"},"maxRuntimeMs":30000},"steps":[{"id":"w","type":"wait","durationMs":100}]}`

	if r := m.s.Do("POST", "/v1/workflows/validate", ed, `{"format":1}`); r.Status != 200 || r.JSON["valid"] != false {
		t.Fatalf("validate: %d %s", r.Status, r.Raw)
	}
	if r := m.s.Do("POST", "/v1/workflows?dryRun=true", ed, def); r.Status != 200 {
		t.Fatalf("dry create: %d %s", r.Status, r.Raw)
	}
	if r := m.s.Do("GET", "/v1/workflows/e2e", ed, nil); r.Status != 404 {
		t.Fatalf("dry run stored something: %d", r.Status)
	}
	if r := m.s.Do("POST", "/v1/workflows", ed, def); r.Status != 200 {
		t.Fatalf("create: %d %s", r.Status, r.Raw)
	}
	// another tenant sees nothing of it
	if r := m.s.Do("GET", "/v1/workflows/e2e", other, nil); r.Status != 404 {
		t.Fatalf("cross tenant get: %d %s", r.Status, r.Raw)
	}
	if r := m.s.Do("POST", "/v1/workflows/e2e/runs", other, `{}`); r.Status != 404 {
		t.Fatalf("cross tenant start: %d %s", r.Status, r.Raw)
	}
	// a token with write and admin but not run cannot start
	tok, _ := m.s.MintToken(m.admin.token, "write")
	if r := m.s.Do("POST", "/v1/workflows/e2e/runs", tok, `{}`); r.Status != 403 || r.Code() != "insufficient_scope" {
		t.Fatalf("token without run: %d %s", r.Status, r.Raw)
	}
	// the owner starts by session
	r := m.s.Do("POST", "/v1/workflows/e2e/runs?wait=5", ed, `{}`)
	if r.Status != 202 || r.JSON["state"] != "succeeded" {
		t.Fatalf("start: %d %s", r.Status, r.Raw)
	}
	id, _ := r.JSON["id"].(string)
	var g authzResp
	for i := 0; i < 50; i++ {
		g = m.s.Do("GET", "/v1/workflow-runs/"+id, ed, nil)
		if g.Status == 200 && g.JSON["state"] == "succeeded" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if g.Status != 200 || g.JSON["state"] != "succeeded" {
		t.Fatalf("get run: %d %s", g.Status, g.Raw)
	}
	if x := m.s.Do("GET", "/v1/workflow-runs/"+id, other, nil); x.Status != 404 {
		t.Fatalf("cross tenant run: %d", x.Status)
	}
	// the viewer has no execute right
	if x := m.s.Do("POST", "/v1/workflows/e2e/runs", m.callers[0].token, `{}`); x.Status != 404 && x.Status != 403 {
		t.Fatalf("viewer start: %d %s", x.Status, x.Raw)
	}
	if strings.Contains(string(g.Raw), "bearer") {
		t.Fatal("secret in run")
	}
	if x := m.s.Do("DELETE", "/v1/workflows/e2e", ed, nil); x.Status != 204 {
		t.Fatalf("delete: %d %s", x.Status, x.Raw)
	}
}
