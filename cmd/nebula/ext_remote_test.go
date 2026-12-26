package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/extsrc/exttest"
)

func TestExtInstallFileUploadsReviewsAndInstalls(t *testing.T) {
	var gotAuth, gotSig string
	var installBody map[string]any
	var uploaded int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/v1/extensions/upload":
			if err := r.ParseMultipartForm(8 << 20); err != nil {
				t.Errorf("multipart: %v", err)
			}
			f, _, err := r.FormFile("package")
			if err != nil {
				t.Errorf("package part: %v", err)
			} else if b, _ := io.ReadAll(f); len(b) < 10 {
				t.Error("empty package")
			}
			gotSig = r.FormValue("signature")
			uploaded++
			w.WriteHeader(201)
			io.WriteString(w, `{"id":"acme.cli","version":"1.0.0","digest":"abcdef0123456789abcdef","permissions":["kv"],"signed":true,"warnings":["depends on 1 other extension(s): install them first"],"dependencies":[{"id":"nebula.migrate","range":"^1"}]}`)
		case "/v1/store/extensions/acme.cli/install":
			json.NewDecoder(r.Body).Decode(&installBody)
			w.WriteHeader(201)
			io.WriteString(w, `{"active":{"version":"1.0.0","status":"active"}}`)
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"code":"not_found","message":"no","hint":""}`)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	a := exttest.Package(t, "acme.cli", "1.0.0", []string{"kv"})
	file := filepath.Join(dir, "x.nebulaext")
	os.WriteFile(file, a, 0o644)
	os.WriteFile(file+".minisig", []byte("SIGTEXT"), 0o644)
	t.Setenv("NEBULA_TOKEN", "tok-123")

	var out bytes.Buffer
	if err := runExt([]string{"install", "--file", file, "--server", srv.URL, "--grant", "kv"}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if gotAuth != "Bearer tok-123" || gotSig != "SIGTEXT" || uploaded != 1 {
		t.Fatalf("auth %q sig %q uploads %d", gotAuth, gotSig, uploaded)
	}
	if installBody["registry"] != "upload" || installBody["version"] != "1.0.0" || installBody["grantPermissions"].([]any)[0] != "kv" {
		t.Fatalf("install request: %+v", installBody)
	}
	for _, want := range []string{"acme.cli@1.0.0", "permissions=[kv]", "depends on nebula.migrate", "warning:", "installed acme.cli@1.0.0 from upload"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	// the token never comes from argv, and a missing token is a clear error
	t.Setenv("NEBULA_TOKEN", "")
	if err := runExt([]string{"upload", file, "--server", srv.URL}, &out); err == nil || !strings.Contains(err.Error(), "NEBULA_TOKEN") {
		t.Fatalf("missing token: %v", err)
	}
	// a broken package is rejected locally before anything is sent
	t.Setenv("NEBULA_TOKEN", "tok")
	bad := filepath.Join(dir, "bad.nebulaext")
	os.WriteFile(bad, []byte("junk"), 0o644)
	uploaded = 0
	if err := runExt([]string{"upload", bad, "--server", srv.URL}, &out); err == nil || uploaded != 0 {
		t.Fatalf("junk must fail locally: %v (%d uploads)", err, uploaded)
	}
	// server errors are shown with their code and hint
	if err := runExt([]string{"install", "--registry", "nope", "acme.zzz", "--server", srv.URL}, &out); err == nil || !strings.Contains(err.Error(), "not_found") {
		t.Fatalf("server error: %v", err)
	}
}
