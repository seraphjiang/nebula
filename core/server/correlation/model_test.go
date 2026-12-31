package correlation

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func good() Input {
	return Input{Title: "Trace to logs", Source: Source{Datasource: "tempo", Field: "trace_id", Match: Match{Type: "any"}},
		Target: Target{Page: "/explorer", Params: map[string]string{"query": "trace_id:{{value}} service:{{row.service}}", "from": "{{from}}", "to": "{{to}}"}}}
}

func problems(in Input) string {
	var b []string
	for _, p := range in.Validate() {
		b = append(b, p.String())
	}
	return strings.Join(b, "; ")
}

func TestAGoodRecordIsAccepted(t *testing.T) {
	if p := problems(good()); p != "" {
		t.Fatal(p)
	}
	in := good()
	in.Source = Source{Field: "service.name", Match: Match{Type: "prefix", Value: "checkout-"}}
	in.Target = Target{Page: "/traces"}
	if p := problems(in); p != "" {
		t.Fatalf("a record with no parameters, any datasource and a prefix match: %s", p)
	}
}

// Every refusal is tested in its own case, and the good record is changed by exactly one field so the case proves that field.
func TestRecordsAreRefusedForOneFaultAtATime(t *testing.T) {
	cases := map[string]struct {
		mut  func(*Input)
		want string
	}{
		"empty title":       {func(i *Input) { i.Title = "" }, "title"},
		"padded title":      {func(i *Input) { i.Title = " x" }, "title"},
		"long title":        {func(i *Input) { i.Title = strings.Repeat("a", 81) }, "title"},
		"control in title":  {func(i *Input) { i.Title = "a\u0007b" }, "title"},
		"bidi in title":     {func(i *Input) { i.Title = "a\u202eb" }, "title"},
		"credential title":  {func(i *Input) { i.Title = "key AKIAIOSFODNN7EXAMPLE" }, "title"},
		"bad datasource":    {func(i *Input) { i.Source.Datasource = "Tempo X" }, "source.datasource"},
		"empty field":       {func(i *Input) { i.Source.Field = "" }, "source.field"},
		"digit field":       {func(i *Input) { i.Source.Field = "1x" }, "source.field"},
		"password field":    {func(i *Input) { i.Source.Field = "password" }, "source.field"},
		"token field":       {func(i *Input) { i.Source.Field = "auth.token" }, "source.field"},
		"api key field":     {func(i *Input) { i.Source.Field = "apiKey" }, "source.field"},
		"unknown match":     {func(i *Input) { i.Source.Match.Type = "regex" }, "source.match.type"},
		"equals no value":   {func(i *Input) { i.Source.Match = Match{Type: "equals"} }, "source.match.value"},
		"any with value":    {func(i *Input) { i.Source.Match = Match{Type: "any", Value: "x"} }, "source.match.value"},
		"huge match value":  {func(i *Input) { i.Source.Match = Match{Type: "prefix", Value: strings.Repeat("a", 201)} }, "source.match.value"},
		"page not a path":   {func(i *Input) { i.Target.Page = "explorer" }, "target.page"},
		"page scheme":       {func(i *Input) { i.Target.Page = "https://evil.example/x" }, "target.page"},
		"page double slash": {func(i *Input) { i.Target.Page = "//evil.example" }, "target.page"},
		"page inner double": {func(i *Input) { i.Target.Page = "/trace//open" }, "target.page"},
		"page dot dot":      {func(i *Input) { i.Target.Page = "/a/../v1/x" }, "target.page"},
		"page api":          {func(i *Input) { i.Target.Page = "/v1/query" }, "target.page"},
		"page ext":          {func(i *Input) { i.Target.Page = "/ext/x/y" }, "target.page"},
		"page auth":         {func(i *Input) { i.Target.Page = "/auth/login" }, "target.page"},
		"page trailing":     {func(i *Input) { i.Target.Page = "/explorer/" }, "target.page"},
		"page upper":        {func(i *Input) { i.Target.Page = "/Explorer" }, "target.page"},
		"page query":        {func(i *Input) { i.Target.Page = "/explorer?x=1" }, "target.page"},
		"page fragment":     {func(i *Input) { i.Target.Page = "/explorer#x" }, "target.page"},
		"nine params":       {func(i *Input) { i.Target.Params = nine() }, "target.params"},
		"param name":        {func(i *Input) { i.Target.Params = map[string]string{"Bad-Name": "x"} }, "target.params.Bad-Name"},
		"credential param":  {func(i *Input) { i.Target.Params = map[string]string{"api_key": "x"} }, "target.params.api_key"},
		"auth param":        {func(i *Input) { i.Target.Params = map[string]string{"authorization": "x"} }, "target.params.authorization"},
		"empty template":    {func(i *Input) { i.Target.Params = map[string]string{"q": ""} }, "target.params.q"},
		"unknown name":      {func(i *Input) { i.Target.Params = map[string]string{"q": "{{user}}"} }, "unknown name"},
		"expression":        {func(i *Input) { i.Target.Params = map[string]string{"q": "{{value | upper}}"} }, "unknown name"},
		"call":              {func(i *Input) { i.Target.Params = map[string]string{"q": "{{eval('1')}}"} }, "unknown name"},
		"js template":       {func(i *Input) { i.Target.Params = map[string]string{"q": "${value}{{ value }}"} }, "unknown name"},
		"spaced name":       {func(i *Input) { i.Target.Params = map[string]string{"q": "{{ value }}"} }, "unknown name"},
		"upper name":        {func(i *Input) { i.Target.Params = map[string]string{"q": "{{Value}}"} }, "unknown name"},
		"triple brace":      {func(i *Input) { i.Target.Params = map[string]string{"q": "{{{value}}}"} }, "unknown name"},
		"nested":            {func(i *Input) { i.Target.Params = map[string]string{"q": "{{row.{{value}}}}"} }, "nests"},
		"unclosed":          {func(i *Input) { i.Target.Params = map[string]string{"q": "a {{value"} }, "never closed"},
		"stray close":       {func(i *Input) { i.Target.Params = map[string]string{"q": "a }} b"} }, "closes nothing"},
		"row credential":    {func(i *Input) { i.Target.Params = map[string]string{"q": "{{row.password}}"} }, "unknown name"},
		"row session":       {func(i *Input) { i.Target.Params = map[string]string{"q": "{{row.sessionId}}"} }, "unknown name"},
		"row bad chars":     {func(i *Input) { i.Target.Params = map[string]string{"q": "{{row.a b}}"} }, "unknown name"},
		"row empty":         {func(i *Input) { i.Target.Params = map[string]string{"q": "{{row.}}"} }, "unknown name"},
		"thirteen subs":     {func(i *Input) { i.Target.Params = map[string]string{"q": strings.Repeat("{{value}}", 13)} }, "more than"},
		"long template":     {func(i *Input) { i.Target.Params = map[string]string{"q": strings.Repeat("a", 501)} }, "longer than"},
		"control in text":   {func(i *Input) { i.Target.Params = map[string]string{"q": "a\x00b"} }, "control"},
		"newline in text":   {func(i *Input) { i.Target.Params = map[string]string{"q": "a\nb"} }, "control"},
		"bearer literal":    {func(i *Input) { i.Target.Params = map[string]string{"q": "Bearer abcdefghijklmnop"} }, "credential"},
		"jwt literal": {func(i *Input) {
			i.Target.Params = map[string]string{"q": "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghij"}
		}, "credential"},
		"aws key literal":    {func(i *Input) { i.Target.Params = map[string]string{"q": "AKIAIOSFODNN7EXAMPLE"} }, "credential"},
		"long token literal": {func(i *Input) { i.Target.Params = map[string]string{"q": "abcdefghijklmnopqrstuvwxyz0123456789ABCD"} }, "credential"},
		"email literal":      {func(i *Input) { i.Target.Params = map[string]string{"q": "owner:me@example.com"} }, "credential"},
		"dsn literal":        {func(i *Input) { i.Target.Params = map[string]string{"q": "postgres://u:hunter2@db.example/x"} }, "credential"},
		"password literal":   {func(i *Input) { i.Target.Params = map[string]string{"q": "user=a password=hunter2"} }, "credential"},
		"api key literal":    {func(i *Input) { i.Target.Params = map[string]string{"q": "api_key: x1"} }, "credential"},
		"secret next to sub": {func(i *Input) { i.Target.Params = map[string]string{"q": "token={{value}}"} }, "credential"},
		"basic header":       {func(i *Input) { i.Target.Params = map[string]string{"q": "Authorization: Basic dXNlcjpwYXNz"} }, "credential"},
		"connection string":  {func(i *Input) { i.Target.Params = map[string]string{"q": "Server=db;Pwd=abc"} }, "credential"},
		"basic scheme":       {func(i *Input) { i.Target.Params = map[string]string{"q": "Basic dXNlcjpwYXNz"} }, "credential"},
		"private key":        {func(i *Input) { i.Target.Params = map[string]string{"q": "-----BEGIN RSA PRIVATE KEY-----"} }, "credential"},
	}
	for name, c := range cases {
		in := good()
		c.mut(&in)
		got := problems(in)
		if got == "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: problems %q, want one mentioning %q", name, got, c.want)
		}
	}
}

func nine() map[string]string {
	m := map[string]string{}
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"} {
		m[n] = "x"
	}
	return m
}

// Honest records that look a little like the refused ones.
func TestHonestRecordsAreAccepted(t *testing.T) {
	for name, mut := range map[string]func(*Input){
		"trace id match":    func(i *Input) { i.Source.Field = "traceId" },
		"tokenizer field":   func(i *Input) { i.Source.Field = "tokenizer" },
		"keyboard field":    func(i *Input) { i.Source.Field = "keyboard" },
		"token count field": func(i *Input) { i.Source.Field = "tokenCount" },
		"dotted field":      func(i *Input) { i.Source.Field = "resource.service.name" },
		"at field":          func(i *Input) { i.Source.Field = "@timestamp" },
		"unicode title":     func(i *Input) { i.Title = "Spuren zu Logs, 日本語" },
		"query with braces": func(i *Input) { i.Target.Params = map[string]string{"q": `{service="a"} |= "{{value}}"`} },
		"single braces":     func(i *Input) { i.Target.Params = map[string]string{"q": "{a} {b}"} },
		"row field":         func(i *Input) { i.Target.Params = map[string]string{"q": "{{row.http.status}}"} },
		"datasource name":   func(i *Input) { i.Target.Params = map[string]string{"q": "{{datasource}}/{{field}}"} },
		"short colon text":  func(i *Input) { i.Target.Params = map[string]string{"q": "level:error"} },
		"deep page":         func(i *Input) { i.Target.Page = "/traces/open/now" },
		"explorer page":     func(i *Input) { i.Target.Page = "/explorer" },
		"equals value":      func(i *Input) { i.Source.Match = Match{Type: "equals", Value: "checkout"} },
		"eight params": func(i *Input) {
			i.Target.Params = map[string]string{"a": "x", "b": "x", "c": "x", "d": "x", "e": "x", "f": "x", "g": "x", "h": "x"}
		},
		"twelve subs":        func(i *Input) { i.Target.Params = map[string]string{"q": strings.Repeat("{{value}}", 12)} },
		"exactly 500 chars":  func(i *Input) { i.Target.Params = map[string]string{"q": strings.Repeat("a b ", 125)} },
		"time window params": func(i *Input) { i.Target.Params = map[string]string{"from": "{{from}}", "to": "{{to}}"} },
	} {
		in := good()
		mut(&in)
		if p := problems(in); p != "" {
			t.Errorf("%s refused: %s", name, p)
		}
	}
}

func TestDepthSizeAndShapeOfTheBody(t *testing.T) {
	deep := strings.Repeat(`{"a":`, 20) + "1" + strings.Repeat("}", 20)
	bad := map[string]string{
		"deep":           deep,
		"deep arrays":    strings.Repeat("[", 50) + strings.Repeat("]", 50),
		"huge":           `{"title":"` + strings.Repeat("a", MaxBody) + `"}`,
		"unknown field":  `{"title":"t","source":{"field":"f","match":{"type":"any"}},"target":{"page":"/explorer"},"run":"x"}`,
		"unknown nested": `{"title":"t","source":{"field":"f","match":{"type":"any"},"code":"x"},"target":{"page":"/explorer"}}`,
		"two documents":  `{"title":"t","source":{"field":"f","match":{"type":"any"}},"target":{"page":"/explorer"}} {}`,
		"wrong types":    `{"title":5}`,
		"not json":       `nope`,
	}
	for name, b := range bad {
		if _, err := Decode([]byte(b)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	okDoc, _ := json.Marshal(good())
	if _, err := Decode(okDoc); err != nil {
		t.Fatal(err)
	}
	// a bracket inside a string does not count as nesting
	in := good()
	in.Title = strings.Repeat("[", 30)
	raw, _ := json.Marshal(in)
	if _, err := Decode(raw); err != nil {
		t.Errorf("brackets in text counted as depth: %v", err)
	}
}

func row() Values {
	return Values{Datasource: "tempo", Field: "trace_id", Value: "4bf92f3577b34da6a3ce929d0e0e4736", From: "2026-12-29T10:00:00Z", To: "2026-12-29T10:05:00Z", Row: map[string]string{"service": "checkout"}}
}

func TestExpandCopiesTheTemplateWithNamedValues(t *testing.T) {
	in := good()
	got, err := in.Expand(row())
	if err != nil {
		t.Fatal(err)
	}
	if got["query"] != "trace_id:4bf92f3577b34da6a3ce929d0e0e4736 service:checkout" || got["from"] != "2026-12-29T10:00:00Z" || got["to"] != "2026-12-29T10:05:00Z" {
		t.Errorf("%v", got)
	}
}

// Injection through substitutions: a value is data. It is not read again as a template, cannot add a parameter, and cannot carry control characters.
func TestSubstitutedValuesAreNeverReadAgain(t *testing.T) {
	in := good()
	v := row()
	v.Row = map[string]string{"service": "{{value}}{{row.service}}{{"}
	got, err := in.Expand(v)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got["query"], "service:{{value}}{{row.service}}{{") || strings.Contains(got["query"], "4bf92f35 ") {
		t.Errorf("a value was expanded again: %q", got["query"])
	}
	if strings.Count(got["query"], "4bf92f3577b34da6a3ce929d0e0e4736") != 1 {
		t.Errorf("the value was substituted into itself: %q", got["query"])
	}
	// a value full of URL syntax stays one value through Link
	v = row()
	v.Row = map[string]string{"service": "a&admin=1#x=%26?"}
	got, _ = in.Expand(v)
	link := in.Link(got)
	u, err := url.Parse(link)
	if err != nil || u.Path != "/explorer" || u.Fragment != "" {
		t.Fatalf("link %q: %v", link, err)
	}
	q := u.Query()
	if len(q) != 3 || q.Get("admin") != "" || !strings.Contains(q.Get("query"), "service:a&admin=1#x=%26?") {
		t.Errorf("a value changed the parameters: %v", q)
	}
	// each hostile value is refused or kept inert
	for name, val := range map[string]string{"nul": "a\x00b", "newline": "a\nb", "tab": "a\tb", "bidi": "a\u202eb", "zero width": "a\u200bb", "huge": strings.Repeat("a", MaxValue+1), "invalid utf8": "a\xffb"} {
		v := row()
		v.Row = map[string]string{"service": val}
		if _, err := in.Expand(v); err == nil {
			t.Errorf("%s value accepted", name)
		}
	}
	v = row()
	v.Row = map[string]string{"service": strings.Repeat("ab cd ", MaxValue/6)}
	if _, err := in.Expand(v); err != nil {
		t.Errorf("a value of exactly the limit refused: %v", err)
	}
	v = row()
	v.Row = nil
	if _, err := in.Expand(v); err == nil {
		t.Error("a missing row field produced a link")
	}
	v = row()
	v.Row = map[string]string{"service": "x", "password": "hunter2"}
	got, err = in.Expand(v)
	if err != nil || strings.Contains(got["query"], "hunter2") {
		t.Errorf("a field the template does not name travelled: %v %v", got, err)
	}
	v = row()
	v.Row = map[string]string{"service": "x"}
	for i := 0; i < MaxRowFields; i++ {
		v.Row[fmt.Sprintf("f%d", i)] = "1"
	}
	if _, err := in.Expand(v); err == nil {
		t.Error("a row with too many fields accepted")
	}
	delete(v.Row, "f0")
	if _, err := in.Expand(v); err != nil {
		t.Errorf("a row at the field limit refused: %v", err)
	}
}

func TestMatching(t *testing.T) {
	cases := []struct {
		in    Input
		ds, f string
		val   string
		want  bool
	}{
		{Input{Source: Source{Datasource: "tempo", Field: "trace_id", Match: Match{Type: "any"}}}, "tempo", "trace_id", "abc", true},
		{Input{Source: Source{Datasource: "tempo", Field: "trace_id", Match: Match{Type: "any"}}}, "loki", "trace_id", "abc", false},
		{Input{Source: Source{Field: "trace_id", Match: Match{Type: "any"}}}, "loki", "trace_id", "abc", true},
		{Input{Source: Source{Field: "trace_id", Match: Match{Type: "any"}}}, "loki", "span_id", "abc", false},
		{Input{Source: Source{Field: "trace_id", Match: Match{Type: "any"}}}, "loki", "trace_id", "", false},
		{Input{Source: Source{Field: "svc", Match: Match{Type: "equals", Value: "a"}}}, "x", "svc", "a", true},
		{Input{Source: Source{Field: "svc", Match: Match{Type: "equals", Value: "a"}}}, "x", "svc", "ab", false},
		{Input{Source: Source{Field: "svc", Match: Match{Type: "prefix", Value: "a"}}}, "x", "svc", "ab", true},
		{Input{Source: Source{Field: "svc", Match: Match{Type: "prefix", Value: "a"}}}, "x", "svc", "ba", false},
		{Input{Source: Source{Field: "svc", Match: Match{Type: "bogus"}}}, "x", "svc", "a", false},
	}
	for i, c := range cases {
		if got := c.in.Matches(c.ds, c.f, c.val); got != c.want {
			t.Errorf("case %d: %v", i, got)
		}
	}
	in := good()
	v := row()
	v.Field = "other"
	if _, err := in.Expand(v); err == nil {
		t.Error("expanded a row the record does not apply to")
	}
}

func TestLinkWithoutParamsIsThePage(t *testing.T) {
	in := good()
	in.Target.Params = nil
	if l := in.Link(nil); l != "/explorer" {
		t.Errorf("%q", l)
	}
}

func TestCheckDepthCountsNestingNotText(t *testing.T) {
	n := func(d int) string { return strings.Repeat("[", d) + strings.Repeat("]", d) }
	if err := CheckDepth([]byte(n(MaxJSONDepth))); err != nil {
		t.Errorf("the limit itself refused: %v", err)
	}
	if err := CheckDepth([]byte(n(MaxJSONDepth + 1))); err == nil {
		t.Error("one level past the limit accepted")
	}
	if err := CheckDepth([]byte(`{"a":"` + strings.Repeat("[", 50) + `\"[","b":[1]}`)); err != nil {
		t.Errorf("brackets in a string counted: %v", err)
	}
}
