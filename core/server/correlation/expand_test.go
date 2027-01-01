package correlation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/tenant"
)

const tid = "4bf92f3577b34da6a3ce929d0e0e4736"

func expandBody(rows ...map[string]string) map[string]any {
	return map[string]any{"datasource": "tempo", "from": "now-1h", "to": "now", "rows": rows}
}

func rowsOf(r resp) []any { l, _ := r.JSON["rows"].([]any); return l }

// G8.2: the default records are ordinary records: every one passes the validation a workspace's own records pass.
func TestDefaultsValidate(t *testing.T) {
	for _, d := range Defaults() {
		in := d.Input
		if ps := in.Validate(); len(ps) > 0 {
			t.Errorf("%s: %v", d.Name, ps)
		}
		if !ValidName(d.Name) {
			t.Errorf("name %s", d.Name)
		}
	}
	if len(Defaults()) < 2 {
		t.Fatal("no defaults")
	}
}

func TestExpandDefaultsTraceIdAndServiceWindow(t *testing.T) {
	e := newEnv(t, Options{})
	r := e.want(e.do("POST", "/v1/correlations/expand", "user-a", expandBody(map[string]string{"trace_id": tid, "service.name": "checkout", "span_id": "00f067aa0ba902b7"})), 200)
	rows := rowsOf(r)
	if len(rows) != 1 {
		t.Fatalf("%s", r.Raw)
	}
	links := rows[0].(map[string]any)["links"].([]any)
	hrefs := map[string]string{}
	for _, l := range links {
		m := l.(map[string]any)
		hrefs[m["title"].(string)] = m["href"].(string)
		if m["default"] != true {
			t.Errorf("a default is marked: %v", m)
		}
	}
	if h := hrefs["Open trace"]; !strings.HasPrefix(h, "/traces?") || !strings.Contains(h, "trace="+tid) || !strings.Contains(h, "ds=tempo") {
		t.Fatalf("trace link: %q", h)
	}
	h := hrefs["Logs for this service"]
	if !strings.HasPrefix(h, "/explorer?") || !strings.Contains(h, "from=now-1h") || !strings.Contains(h, "to=now") || !strings.Contains(h, "service%3A%22checkout%22") {
		t.Fatalf("logs link: %q", h)
	}
	// a field the record does not name never travels
	if strings.Contains(h, "00f067aa") {
		t.Fatalf("the span id travelled: %q", h)
	}
}

func TestExpandRefusesACredentialInsteadOfLinkingIt(t *testing.T) {
	e := newEnv(t, Options{})
	// a service name that is an AWS key: refused with the reason, never put into a link
	r := e.want(e.do("POST", "/v1/correlations/expand", "user-a", expandBody(map[string]string{"service": "AKIAIOSFODNN7EXAMPLE"})), 200)
	row := rowsOf(r)[0].(map[string]any)
	if n := len(row["links"].([]any)); n != 0 {
		t.Fatalf("a link was made: %s", r.Raw)
	}
	ref, _ := row["refused"].([]any)
	if len(ref) == 0 || !strings.Contains(ref[0].(map[string]any)["reason"].(string), "looks like a credential") {
		t.Fatalf("the refusal is shown: %s", r.Raw)
	}
	if strings.Contains(string(r.Raw), "AKIAIOSFODNN7EXAMPLE") {
		t.Fatalf("the value is echoed: %s", r.Raw)
	}
	// a 32 hex digit value in a field that is not an id field is refused (R176-01), in an id field it links
	r = e.want(e.do("POST", "/v1/correlations/expand", "user-a", expandBody(map[string]string{"session": tid}, map[string]string{"traceId": tid})), 200)
	rs := rowsOf(r)
	if len(rs[0].(map[string]any)["links"].([]any)) != 0 || len(rs[1].(map[string]any)["links"].([]any)) != 1 {
		t.Fatalf("%s", r.Raw)
	}
}

func TestExpandWorkspaceRecordReplacesADefaultAndOthersStaySeparate(t *testing.T) {
	e := newEnv(t, Options{})
	custom := map[string]any{"title": "Trace in our tool", "source": map[string]any{"field": "trace_id", "match": map[string]any{"type": "any"}},
		"target": map[string]any{"page": "/traces", "params": map[string]any{"trace": "{{value}}"}}}
	e.want(e.do("PUT", "/v1/correlations/default-trace-1", "admin-a", custom), 200)
	titles := func(tok string) []string {
		r := e.want(e.do("POST", "/v1/correlations/expand", tok, expandBody(map[string]string{"trace_id": tid})), 200)
		var out []string
		for _, l := range rowsOf(r)[0].(map[string]any)["links"].([]any) {
			out = append(out, l.(map[string]any)["title"].(string))
		}
		return out
	}
	if a := titles("user-a"); len(a) != 1 || a[0] != "Trace in our tool" {
		t.Fatalf("the workspace record replaces the default: %v", a)
	}
	if b := titles("user-b"); len(b) != 1 || b[0] != "Open trace" {
		t.Fatalf("another workspace keeps the default: %v", b)
	}
	// the defaults are never listed or stored
	if n := len(items(e.want(e.do("GET", "/v1/correlations", "user-b", nil), 200))); n != 0 {
		t.Fatalf("defaults listed: %d", n)
	}
}

func TestExpandLimitsAndAuth(t *testing.T) {
	e := newEnv(t, Options{})
	e.want(e.do("POST", "/v1/correlations/expand", "", expandBody()), 401)
	many := make([]map[string]string, MaxExpandRows+1)
	for i := range many {
		many[i] = map[string]string{"service": "x"}
	}
	e.want(e.do("POST", "/v1/correlations/expand", "user-a", expandBody(many...)), 422)
	e.want(e.do("POST", "/v1/correlations/expand", "user-a", `{"rows":[{"a":1}]}`), 422)
	big := map[string]string{}
	for i := 0; i < MaxExpandRowFields+1; i++ {
		big[strings.Repeat("f", 1)+string(rune('a'+i%26))+strings.Repeat("g", i/26)] = "v"
	}
	big["service"] = "checkout"
	e.want(e.do("POST", "/v1/correlations/expand", "user-a", expandBody(big)), 422) // the spec refuses a row over the field limit before the handler
}

// The handler's own guard (defence in depth behind the spec): a row over the field limit gets no links, whatever reached it.
func TestExpandGuardsARowOverTheFieldLimitWithoutTheSpec(t *testing.T) {
	e := newEnv(t, Options{})
	row := map[string]string{"service": "checkout"}
	for i := 0; i < MaxExpandRowFields; i++ {
		row[strings.Repeat("f", i+1)] = "v"
	}
	raw, _ := json.Marshal(map[string]any{"datasource": "tempo", "rows": []map[string]string{row}})
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "u1", Scopes: []string{"read"}})
	out, err := e.svc.Expand(ctx, raw)
	if err != nil || len(out) != 1 || len(out[0].Links) != 0 || len(out[0].Refused) != 0 {
		t.Fatalf("%v %+v", err, out)
	}
}

func makeDenseRecords(t *testing.T, e *env, n, params, subs int, field string) {
	t.Helper()
	for i := 0; i < n; i++ {
		ps := map[string]any{}
		for p := 0; p < params; p++ {
			ps[fmt.Sprintf("p%d", p)] = strings.Repeat("{{value}}", subs)
		}
		rec := map[string]any{"title": "dense", "source": map[string]any{"field": field, "match": map[string]any{"type": "any"}},
			"target": map[string]any{"page": "/explorer", "params": ps}}
		e.want(e.do("PUT", fmt.Sprintf("/v1/correlations/dense-%03d", i), "admin-a", rec), 200)
	}
}

func readCtx() context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "u1", Scopes: []string{"read"}})
}

// R181-01 and R182-02: the work of one request is bounded as a product (rows x records x parameters x substitutions). The reviewer's shape, 200 records on
// one field, 8 parameters of twelve {{value}}, long values, 100 rows, took minutes; now each row stops after MaxRowMatches matches with one note, so the call
// answers quickly and keeps every row's first links instead of failing whole.
func TestExpandOfDenseRecordsDegradesPerRowQuickly(t *testing.T) {
	e := newEnv(t, Options{})
	makeDenseRecords(t, e, 200, 8, 12, "message")
	for _, size := range []int{990, 250} {
		rows := make([]map[string]string, 100)
		for i := range rows {
			rows[i] = map[string]string{"message": fmt.Sprintf("%04d ", i) + strings.Repeat("ab cd ", size/6)}
		}
		raw, _ := json.Marshal(map[string]any{"datasource": "loki", "rows": rows})
		start := time.Now()
		out, err := e.svc.Expand(readCtx(), raw)
		if took := time.Since(start); took > time.Second && !raceDetector {
			t.Errorf("size %d: %v", size, took)
		}
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		for i, r := range out {
			if len(r.Links)+len(r.Refused) > MaxRowMatches+1 || !hasTooManyNote(r) {
				t.Fatalf("size %d row %d: %d links, refused %v", size, i, len(r.Links), r.Refused)
			}
		}
		if b, _ := json.Marshal(out); len(b) > MaxExpandAnswerBytes {
			t.Errorf("size %d: the answer is %d bytes", size, len(b))
		}
	}
}

func hasTooManyNote(r ExpandedRow) bool {
	for _, f := range r.Refused {
		if f.Name == "more-records" && strings.Contains(f.Reason, "too many records match this row") {
			return true
		}
	}
	return false
}

// R182-02: 41 (and 100) dense records on one field x 50 rows used to answer 422 and lose every link.
func TestFortyOneDenseRecordsTimesFiftyRowsAnswer200WithNotes(t *testing.T) {
	for _, n := range []int{41, 100} {
		e := newEnv(t, Options{})
		makeDenseRecords(t, e, n, 1, 1, "message")
		rows := make([]map[string]string, 50)
		for i := range rows {
			rows[i] = map[string]string{"message": fmt.Sprintf("row %d", i), "service": "checkout"}
		}
		raw, _ := json.Marshal(map[string]any{"datasource": "loki", "rows": rows})
		out, err := e.svc.Expand(readCtx(), raw)
		if err != nil || len(out) != 50 {
			t.Fatalf("%d records: %v", n, err)
		}
		for i, r := range out {
			if len(r.Links) == 0 || !hasTooManyNote(r) {
				t.Fatalf("%d records, row %d: %d links, refused %v", n, i, len(r.Links), r.Refused)
			}
		}
	}
}

// One row of the same dense records still answers (the budget is for the product), and each distinct value is checked once.
func TestExpandChecksEachDistinctValueOnce(t *testing.T) {
	in := Input{Title: "t", Source: Source{Field: "f", Match: Match{Type: "any"}}, Target: Target{Page: "/explorer", Params: map[string]string{}}}
	for i := 0; i < 8; i++ {
		in.Target.Params[fmt.Sprintf("p%d", i)] = strings.Repeat("{{value}}", 12)
	}
	memo := SecretMemo{}
	v := Values{Field: "f", Value: "a plain value", Row: map[string]string{"f": "a plain value"}}
	for i := 0; i < 5; i++ {
		if _, err := in.ExpandMemo(v, memo); err != nil {
			t.Fatal(err)
		}
	}
	secretChecks := 0
	for k := range memo {
		if strings.Contains(k, "\x00") {
			secretChecks++
		}
	}
	if secretChecks != 1 || len(memo) != 2 { // one look for a credential, one look for a control character
		t.Fatalf("the value was checked more than once (memo %v)", memo)
	}
	e := newEnv(t, Options{})
	makeDenseRecords(t, e, 30, 8, 12, "message")
	raw, _ := json.Marshal(map[string]any{"datasource": "loki", "rows": []map[string]string{{"message": "abcdefgh"}}})
	start := time.Now()
	out, err := e.svc.Expand(readCtx(), raw)
	if err != nil || len(out[0].Links) == 0 || !hasTooManyNote(out[0]) {
		t.Fatalf("%v %d", err, len(out[0].Links))
	}
	if took := time.Since(start); took > 500*time.Millisecond && !raceDetector {
		t.Fatalf("a row of 30 dense records took %v", took)
	}
}

func TestExpandStopsWhenTheCallerIsGone(t *testing.T) {
	e := newEnv(t, Options{})
	makeDenseRecords(t, e, 5, 2, 2, "message")
	ctx, cancel := context.WithCancel(readCtx())
	cancel()
	raw, _ := json.Marshal(map[string]any{"datasource": "loki", "rows": []map[string]string{{"message": "x"}, {"message": "y"}}})
	if _, err := e.svc.Expand(ctx, raw); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled request went on: %v", err)
	}
}

func TestExpandAnswerIsBoundedInSize(t *testing.T) {
	e := newEnv(t, Options{})
	for i := 0; i < 60; i++ {
		ps := map[string]any{}
		for p := 0; p < 8; p++ {
			ps[fmt.Sprintf("p%d", p)] = "{{value}}{{value}}{{value}}"
		}
		rec := map[string]any{"title": "fat", "source": map[string]any{"field": "message", "match": map[string]any{"type": "any"}},
			"target": map[string]any{"page": "/explorer", "params": ps}}
		e.want(e.do("PUT", fmt.Sprintf("/v1/correlations/fat-%03d", i), "admin-a", rec), 200)
	}
	rows := make([]map[string]string, 20)
	for i := range rows {
		rows[i] = map[string]string{"message": fmt.Sprintf("%02d ", i) + strings.Repeat("ab_cd.", 11)} // 24 x 69 bytes: the links stay under 2048 bytes each
	}
	raw, _ := json.Marshal(map[string]any{"datasource": "loki", "rows": rows})
	out, err := e.svc.Expand(readCtx(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(out); len(b) > MaxExpandAnswerBytes {
		t.Fatalf("the answer is %d bytes", len(b))
	}
	for i, r := range out {
		if len(r.Links) > MaxRowMatches || !hasTooManyNote(r) {
			t.Fatalf("row %d: %d links, %v", i, len(r.Links), r.Refused)
		}
	}
}

type logsValue struct {
	Value    string `json:"value"`
	Accepted bool   `json:"accepted"`
}

// R181-02 and R182-01: a service name is log data, and the default logs link puts it inside one quoted string of the Explorer search. That search has no
// escape (a quote ends the string), so a name with a double quote is refused with a reason and a backslash stays as it is. The same table is read by
// tests/ext/explorer.test.mjs, which checks the Explorer's own parser reads each accepted link as one field term with exactly that value.
func TestTheLogsLinkRefusesAQuoteAndKeepsABackslash(t *testing.T) {
	raw, err := os.ReadFile("testdata/logs-link-values.json")
	if err != nil {
		t.Fatal(err)
	}
	var table []logsValue
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, Options{})
	for _, c := range table {
		r := e.want(e.do("POST", "/v1/correlations/expand", "user-a", expandBody(map[string]string{"service": c.Value})), 200)
		row := rowsOf(r)[0].(map[string]any)
		var q string
		for _, l := range row["links"].([]any) {
			u, err := url.Parse(l.(map[string]any)["href"].(string))
			if err != nil {
				t.Fatal(err)
			}
			if u.Path == "/explorer" {
				q = u.Query().Get("q")
			}
		}
		if !c.Accepted {
			refused, _ := json.Marshal(row["refused"])
			if q != "" || !strings.Contains(string(refused), "double quote") {
				t.Errorf("%q: want a refusal naming the quote, got q=%q refused=%s", c.Value, q, refused)
			}
			continue
		}
		if q != `service:"`+c.Value+`"` {
			t.Errorf("%q: q is %q", c.Value, q)
		}
	}
}

func TestAQuoteFilterIsOnlyForAKnownName(t *testing.T) {
	for _, tpl := range []string{`{{value|q}}`, `"{{row.x|q}}"`} {
		if ps := checkTemplate(tpl); len(ps) > 0 {
			t.Errorf("%s: %v", tpl, ps)
		}
	}
	for _, tpl := range []string{`{{nope|q}}`, `{{value|x}}`, `{{value|q|q}}`, `{{|q}}`} {
		if ps := checkTemplate(tpl); len(ps) == 0 {
			t.Errorf("%s accepted", tpl)
		}
	}
}

// errAfter is a context that is fine for its first n looks and cancelled after.
type errAfter struct {
	context.Context
	n int
}

func (c *errAfter) Err() error {
	if c.n--; c.n < 0 {
		return context.Canceled
	}
	return nil
}

func TestExpandStopsInTheMiddleOfAManyRecordRow(t *testing.T) {
	e := newEnv(t, Options{})
	makeDenseRecords(t, e, 150, 1, 1, "message")
	raw, _ := json.Marshal(map[string]any{"datasource": "loki", "rows": []map[string]string{{"message": "x"}}})
	if _, err := e.svc.Expand(&errAfter{readCtx(), 1}, raw); !errors.Is(err, context.Canceled) {
		t.Fatalf("a long row did not look at its context: %v", err)
	}
}

func TestASubstitutedValueIsAtMost256Bytes(t *testing.T) {
	in := Input{Title: "t", Source: Source{Field: "f", Match: Match{Type: "any"}}, Target: Target{Page: "/explorer", Params: map[string]string{"a": "{{value}}"}}}
	ok := strings.Repeat("a_b.", 64)
	if _, err := in.Expand(Values{Field: "f", Value: ok}); err != nil {
		t.Fatalf("256 bytes: %v", err)
	}
	if _, err := in.Expand(Values{Field: "f", Value: ok + "x"}); err == nil {
		t.Fatal("257 bytes accepted")
	}
}

func TestExpandLooksAtItsContextPerRowEvenWhenNothingMatches(t *testing.T) {
	e := newEnv(t, Options{})
	rows := make([]map[string]string, 50)
	for i := range rows {
		rows[i] = map[string]string{"nothing_matches_this": "x"}
	}
	raw, _ := json.Marshal(map[string]any{"datasource": "loki", "rows": rows})
	for n := 0; n < 10; n++ { // the caller goes away after n looks: wherever that is, the request stops (the reading of the records looks too)
		if _, err := e.svc.Expand(&errAfter{readCtx(), n}, raw); !errors.Is(err, context.Canceled) {
			t.Fatalf("n=%d: %v", n, err)
		}
	}
}

// R182-03: a client that left is not an internal error.
func TestACanceledRequestIsNotAnInternalError(t *testing.T) {
	var ae *apierr.Error
	if !errors.As(mapErr(context.Canceled), &ae) || ae.Status != 499 {
		t.Fatalf("got %v", mapErr(context.Canceled))
	}
	for _, e := range []error{context.DeadlineExceeded, fmt.Errorf("reading the records: %w", context.DeadlineExceeded)} { // R184-02
		if !errors.As(mapErr(e), &ae) || ae.Status != 504 || ae.Message != "the request took too long" {
			t.Fatalf("a deadline must be a plain 504: %v", mapErr(e))
		}
	}
	if !errors.As(mapErr(errors.New("boom")), &ae) || ae.Status != 500 {
		t.Fatalf("an unknown error must stay internal: %v", ae)
	}
}

// R183-01: the per-row cap takes the default records first. 25 workspace records named a00..a24 sort before "default-" and match the same field; the row still
// gets the default Open trace and Logs links, and the note that the rest were left out.
func TestPerRowCapKeepsTheDefaultLinks(t *testing.T) {
	e := newEnv(t, Options{})
	for i := 0; i < 25; i++ {
		rec := map[string]any{"title": "mine", "source": map[string]any{"field": "service", "match": map[string]any{"type": "any"}},
			"target": map[string]any{"page": "/explorer", "params": map[string]any{"q": "{{value}}"}}}
		e.want(e.do("PUT", fmt.Sprintf("/v1/correlations/a%02d", i), "admin-a", rec), 200)
	}
	raw, _ := json.Marshal(map[string]any{"datasource": "loki", "rows": []map[string]string{{"service": "api", "trace_id": "t1"}}})
	out, err := e.svc.Expand(readCtx(), raw)
	if err != nil {
		t.Fatal(err)
	}
	r := out[0]
	var trace, logs, mine int
	for _, l := range r.Links {
		switch {
		case l.Name == "default-trace-1":
			trace++
		case l.Name == "default-logs-1":
			logs++
		default:
			mine++
		}
	}
	if trace != 1 || logs != 1 || len(r.Links) != MaxRowMatches || mine != MaxRowMatches-2 || !hasTooManyNote(r) {
		t.Fatalf("trace %d logs %d mine %d of %d links, refused %v", trace, logs, mine, len(r.Links), r.Refused)
	}
}
