package main

import (
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/query"
)

// Every built-in connector is a registered datasource type behind the same interface, and every query language it
// declares exists in the language registry and has a route, so a type cannot advertise a language it cannot run.
func TestBuiltInTypesDeclareLanguagesThatHaveRoutes(t *testing.T) {
	want := map[string]string{"opensearch": "ppl,sql", "prometheus": "promql", "clickhouse": "sql", "s3": "", "cloudwatch": "", "datadog": "", "static": ""}
	r := query.NewRouter(nil)
	routed := map[string]bool{}
	for _, li := range r.Languages() {
		for _, typ := range li.DatasourceTypes {
			routed[typ+"/"+li.ID] = true
		}
	}
	got := map[string]bool{}
	for _, d := range connector.Default.Descriptors() {
		got[d.ID] = true
		if d.Source != connector.SourceBuiltin || !d.TestConnection || len(d.ConfigSchema) < 3 || len(d.CredentialSchema) < 3 {
			t.Errorf("%s: incomplete descriptor %+v", d.ID, d)
		}
		if w, ok := want[d.ID]; ok && strings.Join(d.QueryLanguages, ",") != w {
			t.Errorf("%s languages %v, want %q", d.ID, d.QueryLanguages, w)
		}
		for _, l := range d.QueryLanguages {
			if _, ok := query.Default.Get(l); !ok {
				t.Errorf("%s declares unknown language %s", d.ID, l)
			}
			if !routed[d.ID+"/"+l] {
				t.Errorf("%s declares %s but has no route", d.ID, l)
			}
		}
	}
	for id := range want {
		if !got[id] {
			t.Errorf("built-in type %s is not registered", id)
		}
	}
}
