package sampledata

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/datasource"
)

// X25.p25-1: an index create that the store answers with 404 (a collection name or data access policy that does not fit) is reported as the step that
// failed and the likely cause, not as "That item could not be found", which the shared plain-text rules of the screens make of any 404 or "not found".
func TestAnIndexCreateRefusedAsMissingNamesTheStep(t *testing.T) {
	f := &fakeOS{indices: map[string]*idx{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" {
			http.Error(w, `{"error":{"type":"resource_not_found_exception","reason":"no such collection"}}`, 404)
			return
		}
		f.ServeHTTP(w, r)
	}))
	defer srv.Close()
	old := netguard.Platform()
	netguard.SetPlatform(netguard.Policy{Allowed: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}, BlockPrivate: true})
	defer netguard.SetPlatform(old)
	ds := fakeDS{m: map[string]*datasource.Resolved{"t1/os": {ID: "os", Name: "os", Type: "opensearch", Config: json.RawMessage(`{"baseUrl":"` + srv.URL + `"}`)}}}
	svc, err := Open("", Options{Datasources: ds, Audit: &recAudit{}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	admin := as("t1", "admin")
	if _, err := svc.Install(admin, Request{DatasourceID: "os", Datasets: []string{"logs"}, Preset: "small", Confirm: true}); err != nil {
		t.Fatal(err)
	}
	in := wait(t, &env{svc: svc}, admin, "os", "failed")
	if !strings.HasPrefix(in.Error, "creating the index otel-logs") || !strings.Contains(in.Error, "failed: the store says the index or collection does not exist") {
		t.Fatalf("the failure does not name the step: %q", in.Error)
	}
	// the words the screens' plain-text rules rewrite into "That item could not be found", or that show a status code or JSON, are absent
	if regexp.MustCompile(`(?i)\b404\b|not found|\bHTTP \d{3}\b|[{}]|forbidden|not allowed|permission denied|timed? ?out`).MatchString(in.Error) {
		t.Fatalf("the sentence would be rewritten by the plain-text rules: %q", in.Error)
	}
}
