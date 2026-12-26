package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeOS() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/_cat/indices") {
			w.Write([]byte(`[]`))
			return
		}
		http.NotFound(w, r)
	}))
}

func writeJob(t *testing.T, url string) string {
	p := filepath.Join(t.TempDir(), "job.yaml")
	body := fmt.Sprintf("name: cli\nsource: {type: opensearch, config: {baseUrl: %q}}\nsink: {type: opensearch, config: {baseUrl: %q}}\nselection: {from: \"-1h\", to: now}\nrun: {checkpoint: %q}\n", url, url, filepath.Join(filepath.Dir(p), "cp.json"))
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMigrateTypesListsBuiltins(t *testing.T) {
	var out, errb bytes.Buffer
	if code := runMigrate([]string{"types"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	for _, want := range []string{"source splunk", "source clickhouse", "source prometheus", "source opensearch", "sink   clickhouse", "sink   opensearch"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %s", want, out.String())
		}
	}
}

// The connector guard applies to migration: loopback is refused by default and opened only by operator configuration.
func TestMigratePlanHonoursOperatorNetworkPolicy(t *testing.T) {
	srv := fakeOS()
	defer srv.Close()
	job := writeJob(t, srv.URL)
	t.Setenv("NEBULA_CONNECTORS_ALLOWED_RANGES", "")
	var out, errb bytes.Buffer
	if code := runMigrate([]string{"plan", "-f", job}, &out, &errb); code == 0 || !strings.Contains(errb.String(), "blocked") {
		t.Fatalf("loopback reached without operator allowance: %d %s %s", code, out.String(), errb.String())
	}
	t.Setenv("NEBULA_CONNECTORS_ALLOWED_RANGES", "127.0.0.1/32")
	out.Reset()
	errb.Reset()
	if code := runMigrate([]string{"plan", "-f", job, "--json"}, &out, &errb); code != 0 || !strings.Contains(out.String(), `"streams"`) {
		t.Fatalf("%d %s %s", code, out.String(), errb.String())
	}
	// a job cannot widen the policy: allowedAddressRanges only narrows
	p := filepath.Join(t.TempDir(), "narrow.yaml")
	_ = os.WriteFile(p, []byte(strings.Replace(mustRead(t, job), "source: {type: opensearch,", "source: {type: opensearch, allowedAddressRanges: [\"10.0.0.0/8\"],", 1)), 0o600)
	out.Reset()
	errb.Reset()
	if code := runMigrate([]string{"plan", "-f", p}, &out, &errb); code == 0 || !strings.Contains(errb.String(), "allowedAddressRanges") {
		t.Fatalf("narrowing ignored: %d %s", code, errb.String())
	}
}

func mustRead(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMigrateRejectsLiteralSecretsAndUnknownCommands(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bad.yaml")
	_ = os.WriteFile(p, []byte("source: {type: clickhouse, config: {url: \"http://x\", password: hunter2}}\nsink: {type: opensearch, config: {baseUrl: \"http://y\"}}\n"), 0o600)
	var out, errb bytes.Buffer
	if code := runMigrate([]string{"plan", "-f", p}, &out, &errb); code == 0 || !strings.Contains(errb.String(), "literal secret") || strings.Contains(errb.String(), "hunter2") {
		t.Fatalf("%d %s", code, errb.String())
	}
	if code := runMigrate([]string{"explode"}, &out, &errb); code != 2 {
		t.Fatalf("unknown command: %d", code)
	}
}
