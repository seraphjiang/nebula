package all

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/dashboards"
	"nebula.dev/nebula/core/migrate/translate"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func importFile(t *testing.T, importer, file string, opts map[string]string) (migrate.ImportResult, map[string]string) {
	t.Helper()
	im, ok := migrate.Default.Importer(importer, nil)
	if !ok {
		t.Fatalf("importer %s not registered", importer)
	}
	content, err := os.ReadFile(filepath.Join("..", "testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	if opts == nil {
		opts = map[string]string{}
	}
	opts["now"] = "2026-01-01T00:00:00Z"
	res, err := im.Import(context.Background(), migrate.ImportRequest{Content: content, Options: opts, Translate: translate.Default.Func()})
	if err != nil {
		t.Fatal(err)
	}
	return res, opts
}

func golden(t *testing.T, name string, res migrate.ImportResult) {
	t.Helper()
	var sb strings.Builder
	for _, d := range res.Dashboards {
		sb.Write(d)
		sb.WriteString("\n")
	}
	rep, _ := json.MarshalIndent(res.Report.Items, "", "  ")
	sb.WriteString("--- report\n")
	sb.Write(rep)
	sb.WriteString("\n")
	path := filepath.Join("..", "testdata", name+".golden")
	if *update {
		if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != sb.String() {
		t.Errorf("%s differs from the golden file (run with -update and review the diff)\n%s", name, firstDiff(string(want), sb.String()))
	}
}

func firstDiff(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < len(al) && i < len(bl); i++ {
		if al[i] != bl[i] {
			return "line " + string(rune('0'+i%10)) + "\n want: " + al[i] + "\n  got: " + bl[i]
		}
	}
	return "length differs"
}

// every dashboard must satisfy what the dashboards extension validates on import (models.ts importDashboard)
func checkDocument(t *testing.T, raw json.RawMessage) dashboards.Dashboard {
	t.Helper()
	var env struct {
		Kind          string               `json:"kind"`
		SchemaVersion int                  `json:"schemaVersion"`
		Dashboard     dashboards.Dashboard `json:"dashboard"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	if env.Kind != "nebula.dashboard" || env.SchemaVersion != 2 {
		t.Fatalf("envelope %s %d", env.Kind, env.SchemaVersion)
	}
	d := env.Dashboard
	if strings.TrimSpace(d.Name) == "" || d.TimeRange.From == "" || d.TimeRange.To == "" {
		t.Errorf("name or time range missing: %+v", d)
	}
	seen := map[string]bool{}
	for _, p := range d.Panels {
		if p.ID == "" || seen[p.ID] {
			t.Errorf("panel id %q empty or duplicate", p.ID)
		}
		seen[p.ID] = true
		if p.DatasourceID == "" && len(p.Query) == 0 && (p.Viz == "nebula.viz.markdown" || isAlias(p.Viz)) {
			continue // a text panel or a placeholder with nothing to query
		}
		if !strings.HasPrefix(p.DatasourceID, dashboards.Placeholder) {
			t.Errorf("panel %q datasource %q is not a placeholder", p.Title, p.DatasourceID)
		}
		if !strings.Contains(p.Viz, ".viz.") && !isAlias(p.Viz) {
			t.Errorf("panel %q viz %q is neither a type id nor a source alias", p.Title, p.Viz)
		}
		if p.W < 2 || p.H < 2 || p.X < 0 || p.X+p.W > 12 || p.Y < 0 {
			t.Errorf("panel %q outside the grid: %d %d %d %d", p.Title, p.X, p.Y, p.W, p.H)
		}
		if len(p.Query) == 0 {
			t.Errorf("panel %q has no query", p.Title)
		}
		if p.Migration == nil || (p.Migration.Status != "converted" && p.Migration.Status != "converted-with-warnings") {
			t.Errorf("panel %q has no migration status", p.Title)
		}
	}
	return d
}

func isAlias(v string) bool {
	for _, pre := range []string{"osd:", "grafana:", "splunk:"} {
		if strings.HasPrefix(v, pre) {
			return true
		}
	}
	return false
}

func panelByTitle(d dashboards.Dashboard, title string) *dashboards.Panel {
	for i := range d.Panels {
		if d.Panels[i].Title == title {
			return &d.Panels[i]
		}
	}
	return nil
}

func skipped(d dashboards.Dashboard, title string) *dashboards.Skipped {
	for i := range d.Migration.Skipped {
		if d.Migration.Skipped[i].Title == title {
			return &d.Migration.Skipped[i]
		}
	}
	return nil
}

func TestGrafana(t *testing.T) {
	res, _ := importFile(t, "grafana", "grafana-service-overview.json", map[string]string{"hint.index": "otel-logs-demo"})
	golden(t, "grafana-service-overview", res)
	d := checkDocument(t, res.Dashboards[0])
	if p := panelByTitle(d, "Request rate"); p == nil || p.Viz != "nebula.viz.timeseries" || p.Query["type"] != "range" {
		t.Errorf("request rate: %+v", p)
	} else if !strings.Contains(p.Query["expr"].(string), "[5m]") || len(p.Migration.ExtraQueries) != 1 {
		t.Errorf("macro or extra query: %v %v", p.Query, p.Migration.ExtraQueries)
	}
	if p := panelByTitle(d, "Error ratio"); p == nil || p.Query["type"] != "instant" || p.Viz != "nebula.viz.stat" {
		t.Errorf("error ratio: %+v", p)
	}
	if p := panelByTitle(d, "Notes"); p == nil || p.Viz != "nebula.viz.markdown" || !strings.Contains(p.Options["text"].(string), "Runbook") || len(p.Query) != 0 {
		t.Errorf("text panel is a markdown panel without a query: %+v", p)
	}
	if p := panelByTitle(d, "Errors by service (ClickHouse)"); p == nil || p.Viz != "nebula.viz.bar" || !strings.Contains(p.Query["sql"].(string), "{from:DateTime64(3)}") {
		t.Errorf("clickhouse: %+v", p)
	}
	if p := panelByTitle(d, "Recent errors (OpenSearch)"); p == nil || !strings.HasPrefix(p.Query["query"].(string), "source=otel-logs-demo | where ") {
		t.Errorf("logs: %+v", p)
	}
	for _, name := range []string{"Topology", "Loki logs", "Broken PromQL"} {
		if skipped(d, name) == nil {
			t.Errorf("%q should be skipped", name)
		}
	}
	if panelByTitle(d, "Up") == nil {
		t.Error("the panel inside the collapsed row is lost")
	}
	if len(d.Variables) != 2 || len(d.Datasources) < 3 {
		t.Errorf("variables %d datasources %d", len(d.Variables), len(d.Datasources))
	}
	sum := dashboards.Summarize(res.Report)
	if len(sum) != 1 || sum[0].State != "converted-with-warnings" {
		t.Errorf("summary %+v", sum)
	}
}

func TestOSD(t *testing.T) {
	res, _ := importFile(t, "opensearch-dashboards", "osd-web-logs.ndjson", map[string]string{"hint.index": "otel-logs-demo"})
	golden(t, "osd-web-logs", res)
	d := checkDocument(t, res.Dashboards[0])
	if d.TimeRange.From != "now-24h" {
		t.Errorf("time range %+v", d.TimeRange)
	}
	if p := panelByTitle(d, "Logs over time"); p == nil || !strings.Contains(p.Query["query"].(string), "stats count() as doc_count by span(") {
		t.Errorf("line: %+v", p)
	}
	if p := panelByTitle(d, "Average severity"); p == nil || p.Viz != "nebula.viz.stat" || !strings.Contains(p.Query["query"].(string), "avg(severity_number)") || !strings.Contains(p.Query["query"].(string), "not service") && !strings.Contains(p.Query["query"].(string), "service") {
		t.Errorf("metric: %+v", p)
	}
	if p := panelByTitle(d, "Services"); p == nil || p.Viz != "nebula.viz.table" {
		t.Errorf("table title override: %+v", d.Panels)
	}
	if p := panelByTitle(d, "Errors"); p == nil || !strings.Contains(p.Query["query"].(string), "fields @timestamp, service, body") && !strings.Contains(p.Query["query"].(string), "fields `@timestamp`, service, body") {
		t.Errorf("saved search: %+v", p)
	}
	if p := panelByTitle(d, "Words"); p == nil || p.Viz != "nebula.viz.tagcloud" {
		t.Errorf("tag cloud maps through its alias: %+v", p)
	}
	if p := panelByTitle(d, "Severity share"); p == nil || p.Viz != "nebula.viz.pie" {
		t.Errorf("pie: %+v", p)
	}
	if p := panelByTitle(d, "Help"); p == nil || p.Viz != "nebula.viz.markdown" || p.Options["text"] != "Contact the platform team." {
		t.Errorf("markdown panel: %+v", p)
	}
	for _, n := range []string{"Max by host", "Panel 9"} {
		if skipped(d, n) == nil {
			t.Errorf("%q should be skipped: %+v", n, d.Migration.Skipped)
		}
	}
}

func TestSplunkClassic(t *testing.T) {
	res, _ := importFile(t, "splunk-dashboard", "splunk-classic.xml", map[string]string{"hint.index": "otel-logs-demo"})
	golden(t, "splunk-classic", res)
	d := checkDocument(t, res.Dashboards[0])
	if p := panelByTitle(d, "Requests over time"); p == nil || p.Viz != "nebula.viz.timeseries" || !strings.Contains(p.Query["query"].(string), "stats count() as count by span(") || p.TimeRange == nil || p.TimeRange.From != "now-24h" {
		t.Errorf("chart with base search: %+v", p)
	}
	if p := panelByTitle(d, "Total errors"); p == nil || p.Viz != "nebula.viz.stat" || p.W != 6 {
		t.Errorf("single: %+v", p)
	}
	for _, n := range []string{"Geo", "Enriched"} {
		if skipped(d, n) == nil {
			t.Errorf("%q should be skipped", n)
		}
	}
	if !strings.Contains(d.Description, "web team") {
		t.Error("html lost")
	}
}

func TestSplunkStudio(t *testing.T) {
	res, _ := importFile(t, "splunk-dashboard", "splunk-studio.json", map[string]string{"hint.index": "otel-logs-demo"})
	golden(t, "splunk-studio", res)
	d := checkDocument(t, res.Dashboards[0])
	if p := panelByTitle(d, "Errors by service"); p == nil || !strings.Contains(p.Query["query"].(string), "stats count() as count by service") || !strings.Contains(p.Query["query"].(string), "severity_text = 'ERROR'") && !strings.Contains(p.Query["query"].(string), "level = 'ERROR'") {
		t.Errorf("chain: %+v", p)
	}
	if p := panelByTitle(d, "Errors (1h)"); p == nil || p.TimeRange == nil || p.TimeRange.From != "now-1h" {
		t.Errorf("own time range: %+v", p)
	}
	if p := panelByTitle(d, "Map"); p == nil || !isAlias(p.Viz) {
		t.Errorf("a map has no pack: placeholder panel expected: %+v", p)
	}
	for _, n := range []string{"By tier", "Saved", "viz_rect"} {
		if skipped(d, n) == nil {
			t.Errorf("%q should be skipped: %+v", n, d.Migration.Skipped)
		}
	}
}

func TestBadInput(t *testing.T) {
	for _, im := range []string{"grafana", "opensearch-dashboards", "splunk-dashboard"} {
		i, _ := migrate.Default.Importer(im, nil)
		for _, in := range []string{"", "not json", "{", "<a>", `{"x":1}`, "[]", "\x00\x01"} {
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("%s panicked on %q: %v", im, in, r)
					}
				}()
				i.Import(context.Background(), migrate.ImportRequest{Content: []byte(in), Translate: translate.Default.Func()})
			}()
		}
	}
}

// X28.8: a source type no installed pack knows becomes a placeholder panel (viz.type is the alias, the query stays, the report and
// dashboard.requires say what to install); a registry that knows the alias gives the registered id.
func TestUnknownTypesBecomePlaceholders(t *testing.T) {
	known := map[string]string{"osd:line": "acme.viz.lines", "osd:metric": "nebula.viz.stat", "osd:table": "nebula.viz.table"}
	im, _ := migrate.Default.Importer("opensearch-dashboards", nil)
	content, err := os.ReadFile(filepath.Join("..", "testdata", "osd-web-logs.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := im.Import(context.Background(), migrate.ImportRequest{Content: content, Options: map[string]string{"now": "2026-01-01T00:00:00Z", "hint.index": "otel-logs-demo"}, Translate: translate.Default.Func(),
		Viz: func(a string) (string, bool) { id, ok := known[a]; return id, ok }})
	if err != nil {
		t.Fatal(err)
	}
	d := checkDocument(t, res.Dashboards[0])
	if p := panelByTitle(d, "Logs over time"); p == nil || p.Viz != "acme.viz.lines" {
		t.Errorf("the registry decides the id of an alias: %+v", p)
	}
	p := panelByTitle(d, "Severity share")
	if p == nil || p.Viz != "osd:pie" || len(p.Query) == 0 || p.Migration.Status != "converted-with-warnings" || !strings.Contains(strings.Join(p.Migration.Notes, " "), `"osd:pie"`) {
		t.Fatalf("pie placeholder keeps its query and names the type: %+v", p)
	}
	var req []string
	for _, r := range d.Requires {
		req = append(req, r.ID)
	}
	if !strings.Contains(strings.Join(req, ","), "osd:pie") || !strings.Contains(strings.Join(req, ","), "nebula.viz.stat") {
		t.Errorf("requires lists every type incl. the placeholder alias: %v", req)
	}
}

func TestMarkdownCarriesNoHTML(t *testing.T) {
	doc := `{"id":"v","type":"visualization","attributes":{"title":"T","visState":"{\"type\":\"markdown\",\"aggs\":[],\"params\":{\"markdown\":\"hi <script>alert(1)</script><b>x</b>\"}}","kibanaSavedObjectMeta":{"searchSourceJSON":"{}"}},"references":[]}
{"id":"d","type":"dashboard","attributes":{"title":"D","panelsJSON":"[{\"panelRefName\":\"panel_0\",\"gridData\":{\"x\":0,\"y\":0,\"w\":24,\"h\":10}}]"},"references":[{"name":"panel_0","type":"visualization","id":"v"}]}
`
	im, _ := migrate.Default.Importer("opensearch-dashboards", nil)
	res, err := im.Import(context.Background(), migrate.ImportRequest{Content: []byte(doc), Options: map[string]string{"now": "2026-01-01T00:00:00Z"}, Translate: translate.Default.Func()})
	if err != nil {
		t.Fatal(err)
	}
	d := checkDocument(t, res.Dashboards[0])
	if len(d.Panels) != 1 || strings.ContainsAny(d.Panels[0].Options["text"].(string), "<>") {
		t.Errorf("html tags must be removed: %+v", d.Panels)
	}
}

// DefaultVizAliases must stay equal to what the wave 1 manifests declare, so the importers work the same without a registry.
func TestDefaultAliasesMatchManifests(t *testing.T) {
	got := map[string]string{}
	for _, pack := range []string{"viz-basic", "viz-text", "viz-controls"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "extensions", pack, "nebula.json"))
		if err != nil {
			t.Fatal(err)
		}
		var m struct {
			Contributes struct {
				Visualizations []struct {
					ID      string   `json:"id"`
					Aliases []string `json:"aliases"`
				} `json:"visualizations"`
			} `json:"contributes"`
		}
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		for _, v := range m.Contributes.Visualizations {
			for _, a := range v.Aliases {
				got[a] = v.ID
			}
		}
	}
	for a, id := range got {
		if dashboards.DefaultVizAliases[a] != id {
			t.Errorf("alias %s: manifests say %s, table says %q", a, id, dashboards.DefaultVizAliases[a])
		}
	}
	for a, id := range dashboards.DefaultVizAliases {
		if got[a] != id {
			t.Errorf("alias %s in the table is not declared by a pack (%q)", a, id)
		}
	}
}
