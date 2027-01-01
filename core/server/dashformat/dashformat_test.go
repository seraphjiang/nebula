package dashformat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"nebula.dev/nebula/schema"
)

func problems(raw []byte) string {
	var b []string
	for _, p := range Validate(raw) {
		b = append(b, p.String())
	}
	return strings.Join(b, "; ")
}

// A small valid dashboard; each hostile case changes it in one place.
func doc() map[string]any {
	return map[string]any{
		"id": "demo", "name": "Demo", "timeRange": map[string]any{"from": "now-6h", "to": "now"},
		"panels": []any{map[string]any{"id": "p1", "title": "Requests", "viz": map[string]any{"type": "nebula.viz.timeseries", "options": map[string]any{"unit": "reqps"}},
			"queries": []any{map[string]any{"ref": "A", "datasourceId": "prom", "language": "promql", "query": map[string]any{"expr": "up"}}},
			"x":       0, "y": 0, "w": 6, "h": 4}},
		"variables":     []any{map[string]any{"name": "env", "kind": "custom", "options": []any{"prod", "dev"}, "default": "prod"}},
		"requires":      []any{map[string]any{"id": "nebula.viz.timeseries"}},
		"schemaVersion": 2,
	}
}

func marshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func wrap(d map[string]any) map[string]any {
	return map[string]any{"kind": "nebula.dashboard", "schemaVersion": 2, "dashboard": d}
}

func TestAValidDashboardIsAcceptedBareOrInTheEnvelope(t *testing.T) {
	if p := problems(marshal(t, doc())); p != "" {
		t.Fatalf("bare: %s", p)
	}
	if p := problems(marshal(t, wrap(doc()))); p != "" {
		t.Fatalf("envelope: %s", p)
	}
}

// The contract: every golden dashboard (the importers' output, kept in core/migrate/dashboards/testdata) and every dashboard template that ships
// validates, so the schema and the producers cannot drift apart.
func TestEveryGoldenAndEveryShippedTemplateValidates(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	goldens, _ := filepath.Glob(filepath.Join(root, "core", "migrate", "dashboards", "testdata", "*.golden"))
	if len(goldens) < 4 {
		t.Fatalf("found %d importer goldens", len(goldens))
	}
	for _, f := range goldens {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		head, _, _ := bytes.Cut(b, []byte("--- report"))
		dec := json.NewDecoder(bytes.NewReader(head))
		n := 0
		for dec.More() {
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			n++
			if p := problems(raw); p != "" {
				t.Errorf("%s: %s", filepath.Base(f), p)
			}
		}
		if n == 0 {
			t.Errorf("%s holds no dashboard", f)
		}
	}
	templates, _ := filepath.Glob(filepath.Join(root, "extensions", "sample-data", "templates", "*.json"))
	if len(templates) < 7 {
		t.Fatalf("found %d templates", len(templates))
	}
	for _, f := range templates {
		b, _ := os.ReadFile(f)
		if p := problems(b); p != "" {
			t.Errorf("%s: %s", filepath.Base(f), p)
		}
	}
}

func TestTheSchemaIsClosedAndHasNoReferences(t *testing.T) {
	var s any
	if err := json.Unmarshal(schema.Dashboard, &s); err != nil {
		t.Fatal(err)
	}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				if k == "$ref" || k == "$dynamicRef" || k == "$defs" || k == "definitions" {
					t.Errorf("%s has the reference keyword %s", path, k)
				}
				walk(path+"/"+k, c)
			}
			if x["type"] == "object" {
				if _, has := x["properties"]; has && x["additionalProperties"] != false {
					t.Errorf("%s is an object with properties and is not closed", path)
				}
			}
		case []any:
			for i, c := range x {
				walk(fmt.Sprintf("%s/%d", path, i), c)
			}
		}
	}
	walk("", s)
}

func TestUnknownKeysAreRefusedAtEveryClosedObject(t *testing.T) {
	cases := map[string]func(d map[string]any){
		"dashboard": func(d map[string]any) { d["extra"] = 1 },
		"timeRange": func(d map[string]any) { d["timeRange"].(map[string]any)["x"] = 1 },
		"panel":     func(d map[string]any) { d["panels"].([]any)[0].(map[string]any)["extra"] = 1 },
		"viz":       func(d map[string]any) { d["panels"].([]any)[0].(map[string]any)["viz"].(map[string]any)["extra"] = 1 },
		"query": func(d map[string]any) {
			d["panels"].([]any)[0].(map[string]any)["queries"].([]any)[0].(map[string]any)["extra"] = 1
		},
		"variable": func(d map[string]any) { d["variables"].([]any)[0].(map[string]any)["extra"] = 1 },
		"requires": func(d map[string]any) { d["requires"].([]any)[0].(map[string]any)["extra"] = 1 },
		"panel migration": func(d map[string]any) {
			d["panels"].([]any)[0].(map[string]any)["migration"] = map[string]any{"source": "grafana", "status": "converted", "extra": 1}
		},
		"dash migration": func(d map[string]any) { d["migration"] = map[string]any{"source": "grafana", "extra": 1} },
		"datasources": func(d map[string]any) {
			d["datasources"] = []any{map[string]any{"name": "a", "kind": "k", "placeholder": "placeholder:a", "extra": 1}}
		},
	}
	for name, mut := range cases {
		d := doc()
		mut(d)
		if !strings.Contains(problems(marshal(t, d)), "not part of the format") {
			t.Errorf("%s: an unknown key was not refused: %q", name, problems(marshal(t, d)))
		}
	}
	e := wrap(doc())
	e["extra"] = 1
	if !strings.Contains(problems(marshal(t, e)), "not part of the format") {
		t.Error("an unknown key of the envelope was accepted")
	}
}

func TestEachRuleRefusesItsViolation(t *testing.T) {
	panel := func(d map[string]any) map[string]any { return d["panels"].([]any)[0].(map[string]any) }
	cases := map[string]struct {
		mut  func(d map[string]any)
		want string
	}{
		"no id":               {func(d map[string]any) { delete(d, "id") }, "missing"},
		"bad id":              {func(d map[string]any) { d["id"] = "../x" }, "required form"},
		"empty name":          {func(d map[string]any) { d["name"] = "" }, "characters"},
		"v1 document":         {func(d map[string]any) { d["schemaVersion"] = 1 }, "allowed values"},
		"v4 document":         {func(d map[string]any) { d["schemaVersion"] = 4 }, "allowed values"},
		"too many panels":     {func(d map[string]any) { d["panels"] = make([]any, 201) }, "items, at"},
		"too many tags":       {func(d map[string]any) { d["tags"] = make([]any, 51) }, "items, at"},
		"bad variable name":   {func(d map[string]any) { d["variables"].([]any)[0].(map[string]any)["name"] = "1x" }, "required form"},
		"unknown kind":        {func(d map[string]any) { d["variables"].([]any)[0].(map[string]any)["kind"] = "gauge" }, "allowed values"},
		"query var no source": {func(d map[string]any) { d["variables"].([]any)[0].(map[string]any)["kind"] = "query" }, "missing"},
		"too many options":    {func(d map[string]any) { d["variables"].([]any)[0].(map[string]any)["options"] = make([]any, 201) }, "items, at"},
		"viz type":            {func(d map[string]any) { panel(d)["viz"].(map[string]any)["type"] = "Bad Type" }, "required form"},
		"viz options array":   {func(d map[string]any) { panel(d)["viz"].(map[string]any)["options"] = []any{1} }, "wrong type"},
		"query ref":           {func(d map[string]any) { panel(d)["queries"].([]any)[0].(map[string]any)["ref"] = "" }, "characters"},
		"datasource id":       {func(d map[string]any) { panel(d)["queries"].([]any)[0].(map[string]any)["datasourceId"] = "a;b" }, "required form"},
		"too many queries":    {func(d map[string]any) { panel(d)["queries"] = make([]any, 21) }, "items, at"},
		"maxRows":             {func(d map[string]any) { panel(d)["queries"].([]any)[0].(map[string]any)["maxRows"] = 10000000 }, "allowed is"},
		"fractional x":        {func(d map[string]any) { panel(d)["x"] = 1.5 }, "wrong type"},
		"negative y":          {func(d map[string]any) { panel(d)["y"] = -1 }, "allowed is"},
		"w too wide":          {func(d map[string]any) { panel(d)["w"] = 13 }, "allowed is"},
		"zero height":         {func(d map[string]any) { panel(d)["h"] = 0 }, "allowed is"},
		"off the grid":        {func(d map[string]any) { panel(d)["x"] = 8; panel(d)["w"] = 6 }, "column grid"},
		"duplicate panel id": {func(d map[string]any) {
			d["panels"] = []any{panel(d), panel(d)}
		}, "another panel"},
		"duplicate variable": {func(d map[string]any) {
			d["variables"] = []any{d["variables"].([]any)[0], d["variables"].([]any)[0]}
		}, "another variable"},
		"title type":       {func(d map[string]any) { panel(d)["title"] = 5 }, "wrong type"},
		"time range":       {func(d map[string]any) { d["timeRange"] = map[string]any{"from": "now"} }, "missing"},
		"long description": {func(d map[string]any) { d["description"] = strings.Repeat("a", 2001) }, "characters"},
		"migration status": {func(d map[string]any) { panel(d)["migration"] = map[string]any{"source": "g", "status": "done"} }, "allowed values"},
	}
	for name, c := range cases {
		d := doc()
		c.mut(d)
		if p := problems(marshal(t, d)); !strings.Contains(p, c.want) {
			t.Errorf("%s: want %q in %q", name, c.want, p)
		}
	}
}

// Hostile documents: the limits and the keys that never appear.
func TestHostileDocumentsAreRefused(t *testing.T) {
	deep := func(n int) string { return strings.Repeat(`{"a":`, n) + `1` + strings.Repeat(`}`, n) }
	withOptions := func(opts string) []byte {
		return []byte(`{"id":"d","name":"D","timeRange":{"from":"now-1h","to":"now"},"schemaVersion":2,"panels":[{"id":"p","title":"T","x":0,"y":0,"w":4,"h":3,"queries":[],"viz":{"type":"nebula.viz.text","options":` + opts + `}}]}`)
	}
	cases := map[string]struct {
		raw  []byte
		want string
	}{
		"empty":                  {nil, "empty"},
		"not json":               {[]byte(`{"id":`), "not valid JSON"},
		"not an object":          {[]byte(`[1]`), "JSON object"},
		"trailing value":         {[]byte(`{} {}`), "one JSON object"},
		"invalid utf8":           {[]byte("{\"id\":\"a\xff\"}"), "UTF-8"},
		"too large":              {append([]byte(`{"id":"`), bytes.Repeat([]byte("a"), MaxDocBytes)...), "larger than"},
		"too deep in options":    {withOptions(deep(MaxDepth)), "deeper than"},
		"deep bomb":              {withOptions(deep(20000)), "deeper than"},
		"duplicate key":          {[]byte(`{"id":"a","id":"b"}`), "twice"},
		"duplicate nested":       {withOptions(`{"a":1,"a":2}`), "twice"},
		"proto key":              {withOptions(`{"__proto__":{"admin":true}}`), "prototype"},
		"constructor key":        {withOptions(`{"constructor":{"prototype":{"x":1}}}`), "prototype"},
		"prototype key in query": {[]byte(strings.Replace(string(withOptions(`{}`)), `"queries":[]`, `"queries":[{"ref":"A","datasourceId":"d","query":{"prototype":1}}]`, 1)), "prototype"},
		"proto at top":           {[]byte(`{"__proto__":{}}`), "prototype"},
		"constructor alone":      {withOptions(`{"constructor":1}`), "prototype"},
		"prototype alone":        {withOptions(`{"prototype":1}`), "prototype"},
		"anchor key":             {withOptions(`{"$anchor":"x"}`), "reference"},
		"recursiveRef key":       {withOptions(`{"$recursiveRef":"#"}`), "reference"},
		"ref in options":         {withOptions(`{"$ref":"https://evil.example/x.json"}`), "reference"},
		"ref nested in array":    {withOptions(`{"a":[{"$ref":"#/x"}]}`), "reference"},
		"dynamicRef":             {withOptions(`{"$dynamicRef":"#x"}`), "reference"},
		"schema key":             {withOptions(`{"$schema":"x"}`), "reference"},
		"defs key":               {withOptions(`{"$defs":{}}`), "reference"},
		"id key":                 {withOptions(`{"$id":"x"}`), "reference"},
		"ref at the dashboard":   {[]byte(`{"$ref":"#/x"}`), "reference"},
		"ref at the envelope":    {[]byte(`{"kind":"nebula.dashboard","schemaVersion":2,"$ref":"x","dashboard":{}}`), "reference"},
		"huge number of values":  {[]byte(`{"a":[` + strings.TrimSuffix(strings.Repeat("1,", MaxTokens+10), ",") + `]}`), "too many"},
	}
	for name, c := range cases {
		p := problems(c.raw)
		if p == "" || !strings.Contains(p, c.want) {
			t.Errorf("%s: want %q in %q", name, c.want, p)
		}
	}
}

// A problem names a place and a rule, never the value (a credential could be the value).
func TestProblemsNeverEchoValues(t *testing.T) {
	d := doc()
	d["name"] = 5
	d["id"] = "AKIAIOSFODNN7EXAMPLE and a\nnewline"
	d["description"] = strings.Repeat("secret-text-", 400)
	d["bogusKey-AKIAIOSFODNN7EXAMPLE"] = "password=hunter2"
	p := problems(marshal(t, d))
	if p == "" {
		t.Fatal("expected problems")
	}
	for _, leak := range []string{"hunter2", "secret-text", "newline"} {
		if strings.Contains(p, leak) {
			t.Errorf("the answer repeats a value: %s", p)
		}
	}
	if strings.ContainsAny(p, "\n\r") {
		t.Error("a control character reached the answer")
	}
	nl := doc()
	nl["a\nb\u0000c"] = 1
	if p := problems(marshal(t, nl)); strings.ContainsAny(p, "\n\x00") || !strings.Contains(p, "a?b?c") {
		t.Errorf("a control character in a key reached the answer: %q", p)
	}
	// the key text is shortened to one line
	long := doc()
	long[strings.Repeat("k", 500)] = 1
	if p := problems(marshal(t, long)); len(p) > 400 {
		t.Errorf("a long key was not shortened: %d bytes", len(p))
	}
}

func TestTheAnswerIsBounded(t *testing.T) {
	d := doc()
	panels := make([]any, 150)
	for i := range panels {
		panels[i] = map[string]any{"bad": i}
	}
	d["panels"] = panels
	if n := len(Validate(marshal(t, d))); n > MaxProblems {
		t.Errorf("%d problems returned", n)
	}
}

func TestTheAnswerOfTheRulesAfterTheSchemaIsBounded(t *testing.T) {
	d := doc()
	p := d["panels"].([]any)[0]
	panels := make([]any, 150)
	for i := range panels {
		panels[i] = p // the same valid panel: 149 duplicates of its id
	}
	d["panels"] = panels
	if n := len(Validate(marshal(t, d))); n == 0 || n > MaxProblems {
		t.Errorf("%d problems returned", n)
	}
}

type sharedCase struct {
	Name       string `json:"name"`
	Valid      bool   `json:"valid"`
	StrictOnly bool   `json:"strictOnly"`
	Set        []struct {
		Path  []any `json:"path"`
		Value any   `json:"value"`
	} `json:"set"`
	Fill []struct {
		Path  []any  `json:"path"`
		Unit  string `json:"unit"`
		Count int    `json:"count"`
	} `json:"fill"`
}

// setAt writes value at path of a decoded JSON document (a string step is a key, a number step an index).
func setAt(t *testing.T, doc any, path []any, value any) any {
	t.Helper()
	if len(path) == 0 {
		return value
	}
	switch k := path[0].(type) {
	case string:
		m := doc.(map[string]any)
		m[k] = setAt(t, m[k], path[1:], value)
		return m
	case float64:
		a := doc.([]any)
		i := int(k)
		if i == len(a) {
			a = append(a, nil)
		}
		a[i] = setAt(t, a[i], path[1:], value)
		return a
	}
	t.Fatalf("bad path step %v", path[0])
	return nil
}

// TestSharedCaseTable runs tests/unit/fixtures/dashboard-cases.json, the table the TypeScript reader reads too (R176-03).
func TestSharedCaseTable(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "tests", "unit", "fixtures", "dashboard-cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Base  json.RawMessage `json:"base"`
		Cases []sharedCase    `json:"cases"`
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Cases) < 20 {
		t.Fatalf("only %d cases", len(table.Cases))
	}
	for _, c := range table.Cases {
		var doc any
		if err := json.Unmarshal(table.Base, &doc); err != nil {
			t.Fatal(err)
		}
		for _, s := range c.Set {
			doc = setAt(t, doc, s.Path, s.Value)
		}
		for _, f := range c.Fill {
			doc = setAt(t, doc, f.Path, strings.Repeat(f.Unit, f.Count))
		}
		b, _ := json.Marshal(doc)
		ps := Validate(b)
		if (len(ps) == 0) != c.Valid {
			t.Errorf("%s: valid %v, want %v; %v", c.Name, len(ps) == 0, c.Valid, ps)
		}
	}
}

// R176-04: nothing a terminal acts on comes back in a problem, whichever character class it is from.
func TestProblemsNeverEchoTerminalActiveCharacters(t *testing.T) {
	active := func(s string) bool {
		for _, r := range s {
			if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
				return true
			}
		}
		return false
	}
	keys := []string{"\u009b31m\u202eevil\u200b", "a\u0085b", "x\u2028y", "x\u2029y", "\ufeffk", "a\u200db", "a\u2066b", "a\x1b[31mb", "\u061cz"}
	for _, k := range keys {
		kb, _ := json.Marshal(k)
		for name, doc := range map[string]string{
			"dashboard key": `{"id":"a","name":"A","timeRange":{"from":"now-1h","to":"now"},"panels":[],"schemaVersion":2,` + string(kb) + `:1}`,
			"duplicate key": `{"id":"a","name":"A","timeRange":{"from":"now-1h","to":"now"},"panels":[],"schemaVersion":2,` + string(kb) + `:1,` + string(kb) + `:2}`,
			"options key":   `{"id":"a","name":"A","timeRange":{"from":"now-1h","to":"now"},"panels":[{"id":"p","title":"T","viz":{"type":"nebula.viz.markdown","options":{` + string(kb) + `:{"constructor":1}}},"queries":[],"x":0,"y":0,"w":6,"h":4}],"schemaVersion":2}`,
		} {
			ps := Validate([]byte(doc))
			if len(ps) == 0 {
				t.Errorf("%s %q: accepted", name, k)
			}
			for _, p := range ps {
				if active(p.Path) || active(p.Issue) {
					t.Errorf("%s %q: terminal active character in %q", name, k, p.String())
				}
			}
		}
	}
	if got := Shown("a\u009b\u202e\u200b\u2028b", 40); got != "a????b" {
		t.Errorf("Shown: %q", got)
	}
	if got := Shown(strings.Repeat("x", 100), 10); len([]rune(got)) != 11 {
		t.Errorf("Shown does not cap: %q", got)
	}
}

// X25.p32-4: what a person reads in the output of `nebula dashboard validate`.
func TestProblemWithNoPlaceHasNoEmptyPath(t *testing.T) {
	if s := (Problem{Path: "", Issue: "the document is not valid JSON"}).String(); s != "the document is not valid JSON" {
		t.Fatalf("%q", s)
	}
	if s := (Problem{Path: "/name", Issue: "x"}).String(); s != "/name: x" {
		t.Fatalf("%q", s)
	}
	for _, raw := range []string{"", `{"name":`, "[1]"} {
		for _, p := range Validate([]byte(raw)) {
			if strings.HasPrefix(p.String(), ":") {
				t.Errorf("%q: %q starts with an empty place", raw, p.String())
			}
		}
	}
}

func TestAnEnumErrorListsTheAllowedValues(t *testing.T) {
	d := doc()
	d["variables"].([]any)[0].(map[string]any)["kind"] = "gauge"
	got := problems(marshal(t, d))
	if !strings.Contains(got, "allowed values: custom, text, query, datasource") {
		t.Fatalf("%s", got)
	}
	d = doc()
	d["schemaVersion"] = 4
	if got := problems(marshal(t, d)); !strings.Contains(got, "allowed values: 2, 3") {
		t.Fatalf("%s", got)
	}
}

func TestOneRunListsTheSchemaProblemsAndTheDuplicateId(t *testing.T) {
	d := doc()
	d["variables"].([]any)[0].(map[string]any)["kind"] = "gauge" // a schema problem
	p2 := map[string]any{}
	for k, v := range d["panels"].([]any)[0].(map[string]any) {
		p2[k] = v
	}
	d["panels"] = append(d["panels"].([]any), p2) // the same panel id twice: a rule the schema cannot say
	got := problems(marshal(t, d))
	if !strings.Contains(got, "allowed values") || !strings.Contains(got, "/panels/1/id") {
		t.Fatalf("both problems are named in one run, got: %s", got)
	}
}

func TestRangeProblemsStateTheBounds(t *testing.T) {
	d := doc()
	pn := d["panels"].([]any)[0].(map[string]any)
	pn["w"] = 99
	if got := problems(marshal(t, d)); !strings.Contains(got, "w: is too large, the largest allowed is 12;") {
		t.Fatal(got)
	}
	pn["w"] = 0
	if got := problems(marshal(t, d)); !strings.Contains(got, "the smallest allowed is 1") {
		t.Fatal(got)
	}
	pn["w"] = 6
	pn["title"] = strings.Repeat("a", 500)
	if got := problems(marshal(t, d)); !strings.Contains(got, "/panels/0/title: is too long, at most 200 characters") || strings.Contains(got, "aaaa") {
		t.Fatal(got)
	}
	delete(pn, "title")
	pn["title"] = "t"
	d["panels"] = make([]any, 201)
	if got := problems(marshal(t, d)); !strings.Contains(got, "/panels: has too many items, at most 200") {
		t.Fatal(got)
	}
}

// G11.3: an export file says its version in the envelope and in the dashboard; the two are the same number. The problems name a place and a rule, and
// the answer for a version 2 document that uses something new says what to do.
func TestVersionThreeFeaturesAndTheEnvelope(t *testing.T) {
	d := doc()
	d["schemaVersion"] = 3
	d["variables"] = []any{map[string]any{"name": "ds", "kind": "datasource", "multi": true, "default": "a"}}
	d["panels"].([]any)[0].(map[string]any)["repeat"] = map[string]any{"variable": "ds"}
	d["panels"].([]any)[0].(map[string]any)["queries"].([]any)[0].(map[string]any)["datasourceId"] = "$ds"
	env := map[string]any{"kind": "nebula.dashboard", "schemaVersion": 3, "dashboard": d}
	if ps := Validate(marshal(t, env)); len(ps) > 0 {
		t.Fatalf("a version 3 export with a datasource variable and a repeat: %v", ps)
	}
	env["schemaVersion"] = 2
	if got := problems(marshal(t, env)); !strings.Contains(got, "/schemaVersion: is not the schemaVersion of the dashboard inside it") {
		t.Fatalf("envelope 2, dashboard 3: %s", got)
	}
	env["schemaVersion"] = 3
	d["schemaVersion"] = 2
	got := problems(marshal(t, env))
	for _, want := range []string{"/schemaVersion:", "/dashboard/variables/0/kind: datasource needs schemaVersion 3", "/dashboard/panels/0/repeat: needs schemaVersion 3", "/dashboard/panels/0/queries/0/datasourceId: a variable reference needs schemaVersion 3"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in %s", want, got)
		}
	}
	// a repeat over an unknown variable names the place, not the name the document used
	d["schemaVersion"] = 3
	d["panels"].([]any)[0].(map[string]any)["repeat"] = map[string]any{"variable": "Hunter2Secret"}
	env["schemaVersion"] = 3
	got = problems(marshal(t, env))
	if !strings.Contains(got, "/dashboard/panels/0/repeat/variable: must name a variable of this dashboard") || strings.Contains(got, "Hunter2Secret") {
		t.Fatalf("%s", got)
	}
}

// R184-03: the lowest version that can say a dashboard. The table is shared with the TypeScript twin (tests/ext/panel-model.test.mjs).
func TestNeededVersionIsTheLowestThatCanSayIt(t *testing.T) {
	raw, err := os.ReadFile("testdata/needed-version.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name string         `json:"name"`
		Doc  map[string]any `json:"doc"`
		Want int            `json:"want"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if got := NeededVersion(c.Doc); got != c.Want {
			t.Errorf("%s: %d, want %d", c.Name, got, c.Want)
		}
	}
}
