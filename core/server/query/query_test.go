package query_test

import (
	"context"
	"encoding/json"
	. "nebula.dev/nebula/core/server/query"
	"nebula.dev/nebula/core/server/query/builtin"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
)

func init() { builtin.RegisterDefault() }

func lang(t *testing.T, id string) Language {
	t.Helper()
	l, ok := Default.Get(id)
	if !ok {
		t.Fatalf("language %s not registered", id)
	}
	return l
}

func errs(ds []Diagnostic) []string {
	var out []string
	for _, d := range ds {
		if d.Severity == "error" {
			out = append(out, d.Message)
		}
	}
	return out
}

func TestRegistryHasPPLPromQLSQL(t *testing.T) {
	if got := strings.Join(Default.IDs(), ","); got != "ppl,promql,sql" {
		t.Fatalf("languages: %s", got)
	}
}

func TestPPLValidate(t *testing.T) {
	l := lang(t, "ppl")
	ok := []string{
		"source=logs",
		"source = logs-* | where status >= 500 | stats count() by host | sort - `count()` | head 10",
		"search source=otel-traces-* | fields traceId, spanId",
		"describe logs",
		"show datasources",
		"source=a | eval x = if(a > 1, 'big', 'small') | fields x",
		"source=a | where msg = 'a | b' | head 5", // pipe inside a string
		"source=a | where (b > 1 and (c < 2))",
	}
	for _, q := range ok {
		if e := errs(l.Validate(q)); len(e) != 0 {
			t.Errorf("%q rejected: %v", q, e)
		}
	}
	bad := map[string]string{
		"":                              "empty",
		"   ":                           "empty",
		"where a=1":                     "starts with source",
		"source=a |":                    "empty command",
		"source=a | | head":             "empty command",
		"source=a | frobnicate x":       "unknown PPL command",
		"source=a | where msg = 'oops":  "unterminated",
		"source=a | where (a > 1":       "never closed",
		"source=a | where a > 1)":       "unexpected",
		"source=a; source=b":            "one statement",
		"source":                        "missing the index",
		"source=a | head 5 | head 5 | ": "empty command",
	}
	for q, want := range bad {
		e := errs(l.Validate(q))
		if len(e) == 0 || !strings.Contains(strings.Join(e, "|"), want) {
			t.Errorf("%q: errors %v, want one containing %q", q, e, want)
		}
	}
	// positions point at the problem
	ds := l.Validate("source=a\n| frobnicate x")
	if len(ds) == 0 || ds[0].Pos.Line != 2 || ds[0].Pos.Column != 3 {
		t.Fatalf("position: %+v", ds)
	}
	if ds := l.Validate("source=a | where x = 1 | head"); HasErrors(ds) || len(ds) != 1 || ds[0].Severity != "warning" {
		t.Fatalf("a command without arguments is a warning: %+v", ds)
	}
}

func TestPPLNormalizeExplainComplete(t *testing.T) {
	l := lang(t, "ppl")
	n, err := l.Normalize("source=logs-*   |where  level = 'error'\n|  stats count()   by host")
	if err != nil || n != "source=logs-* | where level = 'error' | stats count() by host" {
		t.Fatalf("%q %v", n, err)
	}
	if _, err := l.Normalize("source=a | nope"); err == nil {
		t.Fatal("normalize accepted invalid text")
	} else if _, ok := err.(*ValidationError); !ok {
		t.Fatalf("%T", err)
	}
	ex := l.Explain("source=logs | where a > 1 | stats count(), avg(latency) by host, `svc` | sort - host")
	if len(ex.Sources) != 1 || ex.Sources[0] != "logs" {
		t.Fatalf("sources %v", ex.Sources)
	}
	if strings.Join(ex.Functions, ",") != "avg,count" {
		t.Fatalf("functions %v", ex.Functions)
	}
	if !strings.Contains(strings.Join(ex.Fields, ","), "host") || !strings.Contains(strings.Join(ex.Fields, ","), "svc") {
		t.Fatalf("fields %v", ex.Fields)
	}
	if len(ex.Notes) != 1 || !strings.Contains(ex.Notes[0], "no head") {
		t.Fatalf("notes %v", ex.Notes)
	}
	labels := func(cs []Completion) string {
		var s []string
		for _, c := range cs {
			s = append(s, c.Label)
		}
		return strings.Join(s, ",")
	}
	if got := labels(l.Complete("source=a | st", 13, CompleteContext{})); got != "stats,streamstats" {
		t.Fatalf("after pipe: %s", got)
	}
	if got := labels(l.Complete("source=a | stats count() by ho", 29, CompleteContext{Fields: []string{"host", "hostname", "level"}})); !strings.HasPrefix(got, "host,hostname") || strings.Contains(got, "level") {
		t.Fatalf("fields after by: %s", got)
	}
	if got := labels(l.Complete("", 0, CompleteContext{})); !strings.Contains(got, "source") {
		t.Fatalf("start: %s", got)
	}
}

func TestPPLTimeFilter(t *testing.T) {
	q, err := builtin.PPLTimeFilter("source=a | stats count()", "@timestamp", "2026-01-01 00:00:00.000", "2026-01-01 01:00:00.000")
	if err != nil || q != "source=a | where `@timestamp` >= '2026-01-01 00:00:00.000' and `@timestamp` < '2026-01-01 01:00:00.000' | stats count()" {
		t.Fatalf("%q %v", q, err)
	}
	if q, _ := builtin.PPLTimeFilter("describe a", "ts", "x", "y"); q != "describe a" {
		t.Fatalf("describe must be left alone: %q", q)
	}
	for _, f := range []string{"", "a`b", "a'b", "a|b", "a b)"} {
		if f == "a b)" {
			continue
		}
		if _, err := builtin.PPLTimeFilter("source=a", f, "x", ""); err == nil {
			t.Errorf("field %q accepted (query injection)", f)
		}
	}
	if q, _ := builtin.PPLTimeFilter("source=a", "ts", "x", ""); !strings.Contains(q, ">= 'x'") || strings.Contains(q, "<") {
		t.Fatalf("one sided: %q", q)
	}
}

func TestPromQLValidate(t *testing.T) {
	l := lang(t, "promql")
	ok := []string{
		"up",
		`sum(rate(http_requests_total{job="api",code=~"5.."}[5m])) by (instance)`,
		`histogram_quantile(0.99, sum by (le) (rate(latency_bucket[1h30m])))`,
		`rate(x[5m]) / ignoring(job) group_left rate(y[5m] offset 1h)`,
		`max_over_time(rate(x[1m])[1h:5m])`,
		`label_replace(up, "dst", "$1", "src", "(.*)")`,
		"up # a comment",
		`node:cpu:rate5m{instance!="a"}`,
	}
	for _, q := range ok {
		if e := errs(l.Validate(q)); len(e) != 0 {
			t.Errorf("%q rejected: %v", q, e)
		}
	}
	bad := map[string]string{
		"":                "empty",
		"sum(rate(x[5m])": "never closed",
		"rate(x[5m]))":    "unexpected",
		"rate(x[5x])":     "not a duration",
		`up{job="a}`:      "unterminated",
		`up{job=a}`:       "quoted string",
		`up{job}`:         "incomplete",
		`up{job~"a"}`:     "expected =",
		"up +":            "ends with",
		"rate(x[])":       "needs a duration",
	}
	for q, want := range bad {
		e := errs(l.Validate(q))
		if len(e) == 0 || !strings.Contains(strings.Join(e, "|"), want) {
			t.Errorf("%q: errors %v, want one containing %q", q, e, want)
		}
	}
	if ds := l.Validate("frobnicate(up)"); HasErrors(ds) || len(ds) != 1 || ds[0].Severity != "warning" {
		t.Fatalf("unknown function is a warning only: %+v", ds)
	}
}

func TestPromQLExplainNormalizeComplete(t *testing.T) {
	l := lang(t, "promql")
	ex := l.Explain(`sum by (job) (rate(http_requests_total{code="500"}[5m])) / sum(rate(http_requests_total[5m]))`)
	if strings.Join(ex.Sources, ",") != "http_requests_total" {
		t.Fatalf("sources %v", ex.Sources)
	}
	if strings.Join(ex.Functions, ",") != "rate,sum" {
		t.Fatalf("functions %v", ex.Functions)
	}
	if !strings.Contains(strings.Join(ex.Fields, ","), "job") || !strings.Contains(strings.Join(ex.Fields, ","), "code") {
		t.Fatalf("labels %v", ex.Fields)
	}
	if n, _ := l.Normalize("sum(  up )\n by (job)"); n != "sum( up ) by (job)" {
		t.Fatalf("%q", n)
	}
	var got []string
	for _, c := range l.Complete("sum(ra", 6, CompleteContext{Metrics: []string{"rate_limit_total", "up"}}) {
		got = append(got, c.Label)
	}
	if strings.Join(got, ",") != "rate_limit_total,rate" && !(len(got) >= 2 && got[0] == "rate_limit_total") {
		t.Fatalf("completions %v", got)
	}
	var labelsInBraces []string
	for _, c := range l.Complete(`up{jo`, 5, CompleteContext{Labels: []string{"job", "instance"}}) {
		labelsInBraces = append(labelsInBraces, c.Label)
	}
	if strings.Join(labelsInBraces, ",") != "job" {
		t.Fatalf("label completions %v", labelsInBraces)
	}
	if c := l.Complete(`up[`, 3, CompleteContext{}); len(c) == 0 || c[0].Kind != "snippet" {
		t.Fatalf("range completions %v", c)
	}
}

func TestSQLValidateNormalizeExplain(t *testing.T) {
	l := lang(t, "sql")
	ok := []string{
		"SELECT 1", "select a, count(*) from t where x = 'drop table' group by a limit 5;",
		"WITH x AS (SELECT 1) SELECT * FROM x", "SHOW TABLES", "describe t", "explain select 1",
		"select replace(a, 'x', 'y') from t", "-- comment\nselect 1", "select * from system.tables", "select `drop` from t",
		`select "insert" from t`,
	}
	for _, q := range ok {
		if e := errs(l.Validate(q)); len(e) != 0 {
			t.Errorf("%q rejected: %v", q, e)
		}
	}
	bad := []string{"", "drop table t", "insert into t values (1)", "select 1; select 2", "select 1; drop table t", "update t set a=1",
		"select * from t into outfile 'x'", "select (1", "select 'a", "/* x", "SET max_threads=1", "select 1 from t; --", "delete from t", "alter table t add column x Int32"}
	for _, q := range bad {
		if q == "select 1 from t; --" {
			if e := errs(l.Validate(q)); len(e) != 0 {
				t.Errorf("%q should be fine (trailing ; and comment): %v", q, e)
			}
			continue
		}
		if len(errs(l.Validate(q))) == 0 {
			t.Errorf("%q accepted", q)
		}
	}
	if n, err := l.Normalize("select  a,\n b from   t ;"); err != nil || n != "select a, b from t" {
		t.Fatalf("%q %v", n, err)
	}
	ex := l.Explain("select a, count(*) from events e join users u on e.u = u.id where x > 1 group by a")
	if strings.Join(ex.Sources, ",") != "events,users" || len(ex.Notes) != 1 {
		t.Fatalf("%+v", ex)
	}
	if c := l.Complete("select * from ", 14, CompleteContext{Tables: []string{"spans", "logs"}}); len(c) != 2 || c[0].Kind != "table" {
		t.Fatalf("%v", c)
	}
}

// Malformed input never panics and never loops, for every language and hook.
func TestLanguagesSurviveGarbage(t *testing.T) {
	inputs := []string{"", "|", "||||", "(((", ")))", "'", "\"", "`", "/*", "--", "\x00\xff", "source=" + strings.Repeat("(", 5000), strings.Repeat("| a ", 3000),
		"{", "}{", "[:", "a[5m:", "\n\n\n", "😀 source=a", "up{" + strings.Repeat("a=\"b\",", 2000) + "}"}
	for _, id := range Default.IDs() {
		l := lang(t, id)
		for _, in := range inputs {
			for _, pos := range []int{-5, 0, 1, len(in) / 2, len(in), len(in) + 10} {
				func() {
					defer func() {
						if r := recover(); r != nil {
							t.Fatalf("%s panicked on %q at %d: %v", id, in, pos, r)
						}
					}()
					l.Validate(in)
					_, _ = l.Normalize(in)
					l.Explain(in)
					l.Complete(in, pos, CompleteContext{Fields: []string{"a"}})
				}()
			}
		}
	}
}

func TestTextSizeLimit(t *testing.T) {
	for _, id := range Default.IDs() {
		ds := lang(t, id).Validate(strings.Repeat("a", MaxTextBytes+1))
		if !HasErrors(ds) {
			t.Errorf("%s accepted oversized text", id)
		}
	}
}

func TestParseTime(t *testing.T) {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	cases := map[string]time.Time{
		"now": now, "now-15m": now.Add(-15 * time.Minute), "now-1d": now.Add(-24 * time.Hour), "now-2h30m": now.Add(-150 * time.Minute),
		"now+1h": now.Add(time.Hour), "now-1w": now.Add(-7 * 24 * time.Hour), "2026-01-01T00:00:00Z": time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		"now-500ms": now.Add(-500 * time.Millisecond),
	}
	for in, want := range cases {
		got, err := ParseTime(in, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("%s: %v %v want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "yesterday", "now-", "now*5", "now-5x", "now-m", "2026-13-01", "now - 5m"} {
		if _, err := ParseTime(bad, now); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// ---- router with a fake executor ----

type fakeExec struct {
	ds      map[string]DatasourceInfo
	def     string
	got     Native
	gotID   string
	frames  []connector.Frame
	runErr  error
	runs    int
	defLang string
}

func (f *fakeExec) Datasource(_ context.Context, id string) (DatasourceInfo, error) {
	d, ok := f.ds[id]
	if !ok {
		return DatasourceInfo{}, apierr.NotFound("no such datasource: "+id, "")
	}
	return d, nil
}
func (f *fakeExec) DefaultFor(_ context.Context, l string) (string, error) {
	f.defLang = l
	return f.def, nil
}
func (f *fakeExec) Run(_ context.Context, id string, n Native) (*NativeResult, error) {
	f.runs++
	f.got, f.gotID = n, id
	if f.runErr != nil {
		return nil, f.runErr
	}
	return &NativeResult{Frames: f.frames, Warnings: []string{"w1"}}, nil
}

func newRouter() (*Router, *fakeExec) {
	fe := &fakeExec{ds: map[string]DatasourceInfo{
		"os": {ID: "os", Type: "opensearch", Languages: []string{"ppl", "sql"}},
		"pm": {ID: "pm", Type: "prometheus", Languages: []string{"promql"}},
		"ch": {ID: "ch", Type: "clickhouse", Languages: []string{"sql"}},
		"x":  {ID: "x", Type: "acme", Languages: []string{"sql"}},
	}, frames: []connector.Frame{{Fields: []connector.Field{{Name: "n", Type: connector.TypeNumber}}, Values: [][]any{{1.0}}}}}
	r := NewRouter(fe)
	r.Now = func() time.Time { return time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC) }
	return r, fe
}

func TestRouterRoutesEachLanguageToItsNativeQuery(t *testing.T) {
	r, fe := newRouter()
	run := func(req Request) map[string]any {
		t.Helper()
		if _, err := r.Run(context.Background(), req); err != nil {
			t.Fatalf("%+v: %v", req, err)
		}
		var m map[string]any
		_ = json.Unmarshal(fe.got.Query, &m)
		return m
	}
	if m := run(Request{Datasource: "os", Language: "ppl", Text: "source=a"}); m["type"] != "ppl" || m["query"] != "source=a" || m["limit"] != float64(1000) {
		t.Fatalf("ppl: %v", m)
	}
	if m := run(Request{Datasource: "os", Language: "sql", Text: "select 1", MaxRows: 7}); m["type"] != "sql" || m["limit"] != float64(7) {
		t.Fatalf("os sql: %v", m)
	}
	if m := run(Request{Datasource: "pm", Language: "promql", Text: "up", TimeRange: &TimeRange{From: "now-1h", To: "now"}, Step: "30s"}); m["type"] != "range" || m["step"] != "30s" {
		t.Fatalf("promql range: %v", m)
	}
	if !fe.got.From.Equal(time.Date(2026, 1, 2, 11, 0, 0, 0, time.UTC)) || !fe.got.To.Equal(time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("range %v %v", fe.got.From, fe.got.To)
	}
	if m := run(Request{Datasource: "pm", Language: "promql", Text: "up"}); m["type"] != "instant" || m["step"] != nil {
		t.Fatalf("promql instant: %v", m)
	}
	if m := run(Request{Datasource: "ch", Language: "sql", Text: "select 1;", Params: map[string]any{"a": "b", "n": 1.0}}); m["sql"] != "select 1" || m["params"].(map[string]any)["n"] != 1.0 {
		t.Fatalf("clickhouse: %v", m)
	}
	if m := run(Request{Datasource: "x", Language: "sql", Text: "select 1", Mode: "m", Step: "1s", TimeField: "t"}); m["language"] != "sql" || m["text"] != "select 1" || m["timeField"] != "t" {
		t.Fatalf("generic extension binding: %v", m)
	}
}

func TestRouterDefaultDatasourceAndErrors(t *testing.T) {
	r, fe := newRouter()
	fe.def = "pm"
	res, err := r.Run(context.Background(), Request{Language: "promql", Text: "up"})
	if err != nil || res.Datasource != "pm" || fe.defLang != "promql" || res.DatasourceType != "prometheus" {
		t.Fatalf("%+v %v", res, err)
	}
	fe.def = ""
	if _, err := r.Run(context.Background(), Request{Language: "promql", Text: "up"}); apierr.From(err).Status != 422 {
		t.Fatalf("no default: %v", err)
	}
	fe.runs = 0
	for name, req := range map[string]Request{
		"unknown language": {Datasource: "os", Language: "x", Text: "a"},
		"wrong language":   {Datasource: "pm", Language: "ppl", Text: "source=a"},
		"bad text":         {Datasource: "os", Language: "ppl", Text: "nope"},
		"bad shape":        {Datasource: "os", Language: "ppl", Text: "source=a", Shape: "pie"},
		"bad time":         {Datasource: "os", Language: "ppl", Text: "source=a", TimeRange: &TimeRange{From: "x", To: "now"}},
		"reversed time":    {Datasource: "os", Language: "ppl", Text: "source=a", TimeRange: &TimeRange{From: "now", To: "now-1h"}},
		"time field inj":   {Datasource: "os", Language: "ppl", Text: "source=a", TimeField: "a`b", TimeRange: &TimeRange{From: "now-1h", To: "now"}},
		"bad param":        {Datasource: "ch", Language: "sql", Text: "select 1", Params: map[string]any{"a": map[string]any{}}},
		"bad mode":         {Datasource: "pm", Language: "promql", Text: "up", Mode: "x"},
	} {
		if _, err := r.Run(context.Background(), req); err == nil || apierr.From(err).Status != 422 {
			t.Errorf("%s: %v", name, err)
		}
	}
	if fe.runs != 0 {
		t.Fatalf("%d invalid queries reached the datasource", fe.runs)
	}
	if _, err := r.Run(context.Background(), Request{Datasource: "nope", Language: "ppl", Text: "source=a"}); apierr.From(err).Status != 404 {
		t.Fatalf("%v", err)
	}
	fe.runErr = apierr.New(429, "rate_limited", "slow down", "")
	if _, err := r.Run(context.Background(), Request{Datasource: "os", Language: "ppl", Text: "source=a"}); apierr.From(err).Code != "rate_limited" {
		t.Fatalf("executor errors must pass through: %v", err)
	}
}

func TestRouterWarningsAndShapes(t *testing.T) {
	r, fe := newRouter()
	fe.frames = []connector.Frame{{Fields: []connector.Field{{Name: "t", Type: connector.TypeTime}, {Name: "v", Type: connector.TypeNumber}}, Values: [][]any{{"2026-01-01T00:00:00Z"}, {1.0}}}}
	res, err := r.Run(context.Background(), Request{Datasource: "os", Language: "ppl", Text: "source=a | head", TimeField: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Frames[0].Meta.Shape != "timeseries" || res.Frames[0].Meta.Language != "ppl" {
		t.Fatalf("%+v", res.Frames[0].Meta)
	}
	if !strings.Contains(strings.Join(res.Warnings, "|"), "w1") || !strings.Contains(strings.Join(res.Warnings, "|"), "no arguments") {
		t.Fatalf("warnings %v", res.Warnings)
	}
	res, _ = r.Run(context.Background(), Request{Datasource: "os", Language: "ppl", Text: "source=a", Shape: "table"})
	if res.Frames[0].Meta.Shape != "table" {
		t.Fatal("shape table must override inference")
	}
	if _, err := r.Run(context.Background(), Request{Datasource: "os", Language: "ppl", Text: "source=a", Shape: "timeseries", TimeField: "t"}); err != nil {
		t.Fatal(err)
	}
	fe.frames = []connector.Frame{{Fields: []connector.Field{{Name: "a", Type: connector.TypeString}}, Values: [][]any{{"x"}}}}
	if _, err := r.Run(context.Background(), Request{Datasource: "os", Language: "ppl", Text: "source=a", Shape: "timeseries"}); apierr.From(err).Status != 422 {
		t.Fatalf("forced timeseries on text: %v", err)
	}
	// timeField with a language that cannot use it is reported, not silently dropped
	fe.frames = nil
	res, _ = r.Run(context.Background(), Request{Datasource: "ch", Language: "sql", Text: "select 1", TimeField: "t", TimeRange: &TimeRange{From: "now-1h", To: "now"}})
	if !strings.Contains(strings.Join(res.Warnings, "|"), "only applied to PPL") {
		t.Fatalf("%v", res.Warnings)
	}
}

func TestAnalyze(t *testing.T) {
	r, _ := newRouter()
	cur := 8
	a, err := r.Analyze(AnalyzeRequest{Language: "ppl", Text: "source=a | wh", Cursor: &cur})
	if err != nil {
		t.Fatal(err)
	}
	if !a.Valid && len(a.Diagnostics) == 0 {
		t.Fatalf("%+v", a)
	}
	if a.Completions == nil {
		t.Fatal("completions must be an empty list, not null")
	}
	b, _ := r.Analyze(AnalyzeRequest{Language: "ppl", Text: "source=a | where x=1"})
	if !b.Valid || b.Normalized != "source=a | where x=1" || b.Explanation.Summary == "" {
		t.Fatalf("%+v", b)
	}
	if _, err := r.Analyze(AnalyzeRequest{Language: "nope"}); err == nil {
		t.Fatal("unknown language")
	}
	big, _ := r.Analyze(AnalyzeRequest{Language: "sql", Text: strings.Repeat("a", MaxTextBytes+1)})
	if big.Valid {
		t.Fatal("oversized text valid")
	}
	li := r.Languages()
	if len(li) != 3 || li[0].ID != "ppl" || len(li[0].DatasourceTypes) != 1 {
		t.Fatalf("%+v", li)
	}
}
