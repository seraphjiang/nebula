package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testSI = "si_aaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestIdentityCLI(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path+" auth="+r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/service-identities":
			_, _ = w.Write([]byte(`{"items":[{"id":"` + testSI + `","name":"bot","state":"active","scopes":["read"],"expiresAt":"2027-01-01T00:00:00Z"}]}`))
		case strings.HasSuffix(r.URL.Path, "/revoke"):
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"code":"insufficient_scope","message":"this operation needs the 'write' scope","hint":"Use a token with write."}`))
		default:
			_, _ = w.Write([]byte(`{"id":"` + testSI + `","name":"bot","state":"disabled","scopes":["read"],"datasources":[]}`))
		}
	}))
	defer srv.Close()
	t.Setenv("NEBULA_TOKEN", "tok123")
	run := func(args ...string) (int, string, string) {
		var o, e bytes.Buffer
		c := runIdentity(append(args, "--server", srv.URL), &o, &e)
		return c, o.String(), e.String()
	}
	if c, o, _ := run("list"); c != 0 || !strings.Contains(o, "bot") || !strings.Contains(o, testSI) {
		t.Fatalf("%d %s", c, o)
	}
	if c, o, _ := run("show", testSI, "--json"); c != 0 || !strings.Contains(o, `"state": "disabled"`) {
		t.Fatalf("%d %s", c, o)
	}
	if c, _, _ := run("binding", "workflow", "nightly"); c != 0 {
		t.Fatal(c)
	}
	if c, _, _ := run("disable", testSI); c != 0 {
		t.Fatal(c)
	}
	// revoke is final: it needs --yes before anything is sent, and the server's refusal is shown
	n := len(got)
	if c, _, e := run("revoke", testSI); c != 2 || !strings.Contains(e, "--yes") || len(got) != n {
		t.Fatalf("%d %s %d", c, e, len(got))
	}
	if c, _, e := run("revoke", testSI, "--yes"); c != 1 || !strings.Contains(e, "insufficient_scope") {
		t.Fatalf("%d %s", c, e)
	}
	// bad input never reaches the server
	n = len(got)
	for _, a := range [][]string{{"show", "nope"}, {"disable", "../x"}, {"binding", "dashboard", "x"}, {"create"}, {}} {
		if c, _, _ := run(a...); c != 2 {
			t.Errorf("%v: %d", a, c)
		}
	}
	if len(got) != n {
		t.Fatalf("a bad command was sent: %v", got[n:])
	}
	for _, l := range got {
		if !strings.HasSuffix(l, "auth=Bearer tok123") {
			t.Errorf("%s", l)
		}
	}
	if !strings.Contains(strings.Join(got, "|"), "GET /v1/service-identity-bindings/workflow/nightly") || !strings.Contains(strings.Join(got, "|"), "POST /v1/service-identities/"+testSI+"/disable") {
		t.Fatalf("%v", got)
	}
}
