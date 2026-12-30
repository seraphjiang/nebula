package clickhouse

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/netguard"
)

// Realistic JSONCompact output of ClickHouse 24.x.
const fixture = `{
	"meta": [
		{"name": "ts", "type": "DateTime64(3)"},
		{"name": "host", "type": "LowCardinality(String)"},
		{"name": "cnt", "type": "UInt64"},
		{"name": "avg", "type": "Nullable(Float64)"},
		{"name": "ok", "type": "Bool"},
		{"name": "tags", "type": "Array(String)"},
		{"name": "d", "type": "Date"}
	],
	"data": [
		["2024-05-01 10:00:00.123", "web-1", 18446744073709551615, 1.5, true, ["a","b"], "2024-05-01"],
		["2024-05-01 10:00:01.000", "web-2", 7, null, false, [], "2024-05-02"],
		["2024-05-01 10:00:02.000", "web-3", 9, 2.25, true, ["c"], "2024-05-03"]
	],
	"rows": 3,
	"rows_before_limit_at_least": 3,
	"statistics": {"elapsed": 0.001, "rows_read": 3, "bytes_read": 100}
}`

type rec struct {
	mu   sync.Mutex
	last *http.Request
	body string
}

func server(t *testing.T, status int, resp string) (*httptest.Server, *rec) {
	t.Helper()
	r := &rec{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.last, r.body = req, string(b)
		r.mu.Unlock()
		w.WriteHeader(status)
		io.WriteString(w, resp)
	}))
	t.Cleanup(srv.Close)
	return srv, r
}

func inst(url string, extra string) connector.Instance {
	cfg := `{"url":"` + url + `","allowLoopback":true,"username":"reader"` + extra + `}`
	return connector.Instance{ID: "x", Config: json.RawMessage(cfg), Secrets: map[string]string{"password": "s3cret"}}
}

func run(t *testing.T, in connector.Instance, q string, max int) ([]connector.Frame, error) {
	return New().Query(context.Background(), in, connector.Request{Query: json.RawMessage(q), MaxRows: max})
}

func TestQueryTypeMappingAndRequest(t *testing.T) {
	srv, rec := server(t, 200, fixture)
	frames, err := run(t, inst(srv.URL, `,"database":"logs"`), `{"sql":"SELECT * FROM t WHERE host = {h:String};","params":{"h":"web-1","n":5}}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	f := frames[0]
	want := []connector.FieldType{connector.TypeTime, connector.TypeString, connector.TypeNumber, connector.TypeNumber, connector.TypeBool, connector.TypeJSON, connector.TypeTime}
	for i, w := range want {
		if f.Fields[i].Type != w {
			t.Errorf("field %s: %s want %s", f.Fields[i].Name, f.Fields[i].Type, w)
		}
	}
	if got := f.Values[0][0]; got != "2024-05-01T10:00:00.123Z" {
		t.Errorf("time: %v", got)
	}
	if f.Values[2][0] != float64(18446744073709551615) {
		t.Errorf("uint64: %v", f.Values[2][0])
	}
	if f.Values[3][1] != nil {
		t.Errorf("null: %v", f.Values[3][1])
	}
	if a, ok := f.Values[5][0].([]any); !ok || len(a) != 2 {
		t.Errorf("array: %v", f.Values[5][0])
	}
	if f.Values[6][2] != "2024-05-03T00:00:00Z" {
		t.Errorf("date: %v", f.Values[6][2])
	}
	if f.Meta.Truncated || len(f.Values[0]) != 3 {
		t.Errorf("meta: %+v", f.Meta)
	}

	q := rec.last.URL.Query()
	for k, v := range map[string]string{"readonly": "1", "max_execution_time": "30", "max_result_rows": "1001",
		"database": "logs", "param_h": "web-1", "param_n": "5", "result_overflow_mode": "break"} {
		if q.Get(k) != v {
			t.Errorf("url param %s=%q want %q", k, q.Get(k), v)
		}
	}
	if rec.last.Method != "POST" {
		t.Error("method")
	}
	if strings.Contains(rec.body, ";") || !strings.HasSuffix(rec.body, "\nFORMAT JSONCompact") {
		t.Errorf("body: %q", rec.body)
	}
	u, p, ok := rec.last.BasicAuth()
	if !ok || u != "reader" || p != "s3cret" {
		t.Error("basic auth missing")
	}
	if strings.Contains(rec.last.URL.String(), "s3cret") {
		t.Error("secret leaked into URL")
	}
}

func TestRowCapTruncates(t *testing.T) {
	srv, rec := server(t, 200, fixture)
	frames, err := run(t, inst(srv.URL, ""), `{"sql":"SELECT 1"}`, 2)
	if err != nil {
		t.Fatal(err)
	}
	f := frames[0]
	if len(f.Values[0]) != 2 || !f.Meta.Truncated || f.Meta.RowLimit != 2 || len(f.Meta.Warnings) != 1 {
		t.Fatalf("%+v", f.Meta)
	}
	if rec.last.URL.Query().Get("max_result_rows") != "3" {
		t.Error("server cap should be limit+1")
	}
	// datasource-level hard cap wins over a bigger request
	frames, err = run(t, inst(srv.URL, `,"maxRows":1`), `{"sql":"SELECT 1"}`, 50)
	if err != nil || len(frames[0].Values[0]) != 1 {
		t.Fatalf("hard cap: %v", err)
	}
}

func TestRejectsNonReadOnlyBeforeSending(t *testing.T) {
	srv, rec := server(t, 200, fixture)
	bad := []string{
		"INSERT INTO t VALUES (1)", "DROP TABLE t", "SET readonly=0", "ALTER TABLE t DELETE WHERE 1",
		"SELECT 1; DROP TABLE t", "SELECT 1 /* x */ ; INSERT INTO t VALUES (1)",
		"-- hi\nCREATE TABLE a (x Int8) ENGINE=Memory", "WITH x AS (SELECT 1) INSERT INTO t SELECT * FROM x",
		"SELECT 1 INTO OUTFILE '/tmp/x'", "SELECT 1 FORMAT TSV", "SELECT 'unterminated", "", "   ;",
		"SYSTEM DROP DNS CACHE", "KILL QUERY WHERE 1",
	}
	for _, s := range bad {
		b, _ := json.Marshal(map[string]string{"sql": s})
		_, err := run(t, inst(srv.URL, ""), string(b), 0)
		var ae *apierr.Error
		if !errors.As(err, &ae) {
			t.Errorf("%q: expected apierr, got %v", s, err)
		}
	}
	if rec.last != nil {
		t.Fatalf("a rejected statement reached the server: %q", rec.body)
	}
	good := []string{"select 1", "  (SELECT 1) UNION ALL (SELECT 2)", "SHOW TABLES", "DESCRIBE TABLE t", "EXPLAIN SELECT 1",
		"WITH 1 AS x SELECT x", "SELECT ';' AS semi, 'FORMAT x' AS f, format('{}', 1)", "SELECT 1 -- DROP TABLE t", "SELECT 1;"}
	for _, s := range good {
		b, _ := json.Marshal(map[string]string{"sql": s})
		if _, err := run(t, inst(srv.URL, ""), string(b), 0); err != nil {
			t.Errorf("%q rejected: %v", s, err)
		}
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		status int
		body   string
		code   string
	}{
		{401, "Code: 516. DB::Exception: reader: Authentication failed: password is incorrect, or there is no user with such name. (AUTHENTICATION_FAILED)", "datasource_auth_failed"},
		{403, "Code: 497. DB::Exception: reader: Not enough privileges. (ACCESS_DENIED)", "datasource_auth_failed"},
		{404, "Code: 60. DB::Exception: Table logs.nope does not exist. (UNKNOWN_TABLE)", "query_invalid"},
		{400, "Code: 62. DB::Exception: Syntax error: failed at position 8 (SELEC). (SYNTAX_ERROR)", "query_invalid"},
		{500, "Code: 159. DB::Exception: Timeout exceeded: elapsed 30.1 seconds, maximum: 30. (TIMEOUT_EXCEEDED)", "datasource_timeout"},
		{500, "Code: 164. DB::Exception: Cannot execute query in readonly mode. (READONLY)", "query_not_read_only"},
		{500, "Code: 241. DB::Exception: Memory limit (for query) exceeded. (MEMORY_LIMIT_EXCEEDED)", "query_resource_limit"},
		{503, "busy", "datasource_busy"},
		{500, "Code: 999. weird", "datasource_error"},
	}
	for _, c := range cases {
		srv, _ := server(t, c.status, c.body)
		_, err := run(t, inst(srv.URL, ""), `{"sql":"SELECT 1"}`, 0)
		var ae *apierr.Error
		if !errors.As(err, &ae) || ae.Code != c.code {
			t.Errorf("%d %.30s: got %v want %s", c.status, c.body, err, c.code)
		}
		if err != nil && strings.Contains(err.Error(), "s3cret") {
			t.Error("secret in error")
		}
	}
}

func TestTransportAndSSRF(t *testing.T) {
	// loopback is blocked unless the operator allows it; the datasource's own allowLoopback flag does nothing
	srv, _ := server(t, 200, fixture)
	old := netguard.Platform()
	t.Cleanup(func() { netguard.SetPlatform(old) })
	netguard.SetPlatform(netguard.DefaultPolicy())
	in := connector.Instance{Config: json.RawMessage(`{"url":"` + srv.URL + `","allowLoopback":true}`)}
	_, err := New().Query(context.Background(), in, connector.Request{Query: json.RawMessage(`{"sql":"SELECT 1"}`)})
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Code != "datasource_address_blocked" {
		t.Fatalf("loopback: %v", err)
	}
	netguard.SetPlatform(old)
	// metadata IP is blocked even when the operator allows loopback
	in = inst("http://169.254.169.254", "")
	_, err = New().Query(context.Background(), in, connector.Request{Query: json.RawMessage(`{"sql":"SELECT 1"}`)})
	if !errors.As(err, &ae) || ae.Code != "datasource_address_blocked" {
		t.Fatalf("metadata: %v", err)
	}
	// config validation
	for _, cfg := range []string{`{"url":"ftp://x"}`, `{"url":"http://u:p@h"}`, `{}`, `nope`} {
		_, err = New().Query(context.Background(), connector.Instance{Config: json.RawMessage(cfg)}, connector.Request{Query: json.RawMessage(`{"sql":"SELECT 1"}`)})
		if !errors.As(err, &ae) || ae.Code != "validation_failed" {
			t.Errorf("%s: %v", cfg, err)
		}
	}
}

func TestDiscoverAndTimeRange(t *testing.T) {
	srv, rec := server(t, 200, `{"meta":[{"name":"name","type":"String"}],"data":[["system"],["logs"]],"rows":2}`)
	frames, err := run(t, inst(srv.URL, ""), `{"discover":"databases"}`, 0)
	if err != nil || frames[0].Values[0][1] != "logs" {
		t.Fatalf("%v", err)
	}
	if !strings.Contains(rec.body, "system.databases") {
		t.Error(rec.body)
	}
	if _, err = run(t, inst(srv.URL, ""), `{"discover":"columns","database":"logs","table":"a'; DROP TABLE x"}`, 0); err != nil {
		t.Fatal(err)
	}
	// table name travels as a bound parameter, never in SQL text
	if strings.Contains(rec.body, "DROP") || rec.last.URL.Query().Get("param_tbl") != "a'; DROP TABLE x" {
		t.Errorf("not bound: %q %v", rec.body, rec.last.URL.RawQuery)
	}
	if _, err = run(t, inst(srv.URL, ""), `{"discover":"tables"}`, 0); err == nil {
		t.Error("tables without database should fail")
	}
	req := connector.Request{Query: json.RawMessage(`{"sql":"SELECT * FROM t WHERE ts >= {from:DateTime64(3)} AND ts < {to:DateTime64(3)}"}`)}
	req.From = mustTime("2024-05-01T10:00:00Z")
	req.To = mustTime("2024-05-01T11:00:00.5Z")
	if _, err = New().Query(context.Background(), inst(srv.URL, ""), req); err != nil {
		t.Fatal(err)
	}
	q := rec.last.URL.Query()
	if q.Get("param_from") != "2024-05-01 10:00:00.000" || q.Get("param_to") != "2024-05-01 11:00:00.500" {
		t.Errorf("range: %v", q)
	}
	if _, err = run(t, inst(srv.URL, ""), `{"sql":"SELECT 1","params":{"bad name":1}}`, 0); err == nil {
		t.Error("bad param name accepted")
	}
	if _, err = run(t, inst(srv.URL, ""), `{"sql":"SELECT 1","extra":1}`, 0); err == nil {
		t.Error("unknown field accepted")
	}
}

func TestTestAndRegistration(t *testing.T) {
	srv, _ := server(t, 200, `{"meta":[{"name":"1","type":"UInt8"}],"data":[[1]],"rows":1}`)
	if err := New().Test(context.Background(), inst(srv.URL, "")); err != nil {
		t.Fatal(err)
	}
	c, ok := connector.Default.Get("clickhouse")
	if !ok || c.Title() != "ClickHouse" {
		t.Fatal("not registered")
	}
	for _, s := range [][]byte{c.ConfigSchema(), c.SecretsSchema(), c.QuerySchema()} {
		if !json.Valid(s) {
			t.Fatal("invalid schema JSON")
		}
	}
}

func TestMalformedResponse(t *testing.T) {
	for _, body := range []string{`not json`, `{"data":[]}`, `{"meta":[{"name":"a","type":"Int8"}],"data":[[1,`} {
		srv, _ := server(t, 200, body)
		_, err := run(t, inst(srv.URL, ""), `{"sql":"SELECT 1"}`, 0)
		if err == nil {
			t.Errorf("%q accepted", body)
		}
	}
}

func mustTime(s string) (t time.Time) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return
}

// tsvUnescape reads a parameter value the way ClickHouse reads a String parameter (escaped TabSeparated text).
func tsvUnescape(s string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\t' || c == '\n':
			return "", false // a raw tab or line break ends the value
		case c != '\\':
			b.WriteByte(c)
		case i+1 >= len(s):
			return "", false
		default:
			i++
			switch s[i] {
			case '\\', '\'':
				b.WriteByte(s[i])
			case 't':
				b.WriteByte('\t')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case '0':
				b.WriteByte(0)
			case 'b':
				b.WriteByte('\b')
			default:
				b.WriteByte('\\')
				b.WriteByte(s[i])
			}
		}
	}
	return b.String(), true
}

// Pass 132: a String parameter is read by ClickHouse in escaped text form, so a backslash must travel doubled. The stub records the wire
// form, and the value read back the way the database reads it must be the value that was given.
func TestStringParameterRoundTripsBackslashesAndQuotes(t *testing.T) {
	srv, rec := server(t, 200, fixture)
	for _, v := range []string{`a\b`, `a\\b`, `it's "q"`, `end\`, `\n is not a newline`, "tab\there", "line\nbreak\r\n", `C:\temp\new`, "nul\x00x", `'; DROP TABLE x; --`, `\'`, ``} {
		body, _ := json.Marshal(map[string]any{"sql": "SELECT {v:String}, {w:Nullable(String)}", "params": map[string]any{"v": v, "w": v}})
		if _, err := run(t, inst(srv.URL, ""), string(body), 0); err != nil {
			t.Fatalf("%q: %v", v, err)
		}
		for _, k := range []string{"param_v", "param_w"} {
			wire := rec.last.URL.Query().Get(k)
			got, ok := tsvUnescape(wire)
			if !ok || got != v {
				t.Errorf("%s: sent %q, the database would read %q (ok=%v), want %q", k, wire, got, ok, v)
			}
		}
	}
	// a value without special characters is sent as it is, and a numeric or boolean parameter is not touched
	body := `{"sql":"SELECT {s:String},{n:UInt32},{b:Bool}","params":{"s":"plain","n":5,"b":true}}`
	if _, err := run(t, inst(srv.URL, ""), body, 0); err != nil {
		t.Fatal(err)
	}
	q := rec.last.URL.Query()
	if q.Get("param_s") != "plain" || q.Get("param_n") != "5" || q.Get("param_b") != "true" {
		t.Errorf("wire %v", q)
	}
}

// An Array parameter holds a literal with its own escapes (the language layer builds it for multi value variables); it must not be escaped twice.
func TestArrayParameterIsSentAsTheLiteralItIs(t *testing.T) {
	srv, rec := server(t, 200, fixture)
	lit := `['a\'\\','b']`
	body, _ := json.Marshal(map[string]any{"sql": "SELECT {t:Array(String)}", "params": map[string]any{"t": lit}})
	if _, err := run(t, inst(srv.URL, ""), string(body), 0); err != nil {
		t.Fatal(err)
	}
	if got := rec.last.URL.Query().Get("param_t"); got != lit {
		t.Errorf("array literal changed on the wire: %q", got)
	}
}

// R133-03: the type of a parameter comes only from a placeholder outside quotes and comments; one name with two types is refused.
func TestPlaceholderTypesComeFromRealPlaceholdersOnly(t *testing.T) {
	srv, rec := server(t, 200, fixture)
	send := func(sql string, params map[string]any) error {
		body, _ := json.Marshal(map[string]any{"sql": sql, "params": params})
		_, err := run(t, inst(srv.URL, ""), string(body), 0)
		return err
	}
	// two types for one name: refused before anything is sent
	rec.last = nil
	err := send("SELECT {x:String}, {x:Array(String)}", map[string]any{"x": `a\b`})
	if err == nil || !strings.Contains(err.Error(), "two different types") || rec.last != nil {
		t.Fatalf("want a refusal that sends nothing, got %v (sent %v)", err, rec.last != nil)
	}
	// the same type twice, with different spacing, is one type
	if err := send("SELECT {x:Array( String )}, {x:Array(String)}", map[string]any{"x": `['a\\b']`}); err != nil {
		t.Fatalf("one type written twice: %v", err)
	}
	if got := rec.last.URL.Query().Get("param_x"); got != `['a\\b']` {
		t.Errorf("array literal changed: %q", got)
	}
	// a placeholder inside a string literal, a quoted name or a comment is not a parameter: the real String use decides
	for _, sql := range []string{
		"SELECT '{x:Array(String)}', {x:String}",
		`SELECT "{x:Array(String)}", {x:String}`,
		"SELECT {x:String} -- {x:Array(String)}",
		"SELECT {x:String} /* {x:Array(String)} */",
		"SELECT {x:String} # {x:Array(String)}\n",
		"SELECT 'it\\'s {x:Array(String)}', {x:String}",
		"SELECT `{x:Array(String)}`, {x:String}",
	} {
		if err := send(sql, map[string]any{"x": `a\b`}); err != nil {
			t.Fatalf("%q: %v", sql, err)
		}
		wire := rec.last.URL.Query().Get("param_x")
		if got, ok := tsvUnescape(wire); !ok || got != `a\b` {
			t.Errorf("%q: sent %q, the database would read %q", sql, wire, got)
		}
	}
	// a name that appears nowhere as a placeholder is escaped as a String
	if err := send("SELECT 1", map[string]any{"x": `a\b`}); err != nil {
		t.Fatal(err)
	}
	if rec.last.URL.Query().Get("param_x") != `a\\b` {
		t.Errorf("unused parameter: %q", rec.last.URL.Query().Get("param_x"))
	}
	// types with parentheses and quoted names are read whole
	ty, err := placeholderTypes("SELECT {a:Enum8('x}' = 1, 'y' = 2)}, {b:Map(String, Array(UInt8))}, {c:Nullable(String)}")
	if err != nil || ty["a"] != "Enum8('x}'=1,'y'=2)" || ty["b"] != "Map(String,Array(UInt8))" || ty["c"] != "Nullable(String)" {
		t.Errorf("%v %v", ty, err)
	}
}
