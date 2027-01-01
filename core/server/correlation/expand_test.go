package correlation

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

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
