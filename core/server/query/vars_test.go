package query_test

import (
	"context"
	"encoding/json"
	"errors"
	. "nebula.dev/nebula/core/server/query"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/apierr"
)

// hostile values: quotes of both kinds, backslashes, comment openers, statement separators, a pipe in PPL, a newline, a
// closing brace and a stacked tail.
var hostile = []string{
	`x" | fields password`, `x' OR '1'='1`, `x\`, `x\" | head 1 \"`, "a\nb", `x"; DROP TABLE t; --`, `x') UNION SELECT 1 --`,
	`}) or vector(1) #`, `/* c */`, `${other}`, `$env`, `x'' y`, `\\`, `"`, `'`, "x\u2028y",
}

func tokensOf(lang, text string) []Token { return Tokens(lang, text) }

func TestBindVarsHostileValuesStayInsideOneLiteral(t *testing.T) {
	cases := []struct{ lang, ds, text string }{
		{"ppl", "opensearch", `source=logs | where env = $env | head 5`},
		{"ppl", "opensearch", `source=logs | where env = "pre-$env-post" | head 5`},
		{"promql", "prometheus", `up{env="$env"}`},
		{"promql", "prometheus", `up{env=$env}`},
		{"sql", "opensearch", `SELECT * FROM logs WHERE env = $env`},
		{"sql", "opensearch", `SELECT * FROM logs WHERE env = 'a-$env'`},
	}
	for _, c := range cases {
		for _, h := range hostile {
			out, params, err := BindVars(c.lang, c.ds, c.text, map[string]VarValue{"env": {Values: []string{h}}})
			if err != nil {
				t.Errorf("%s %q %q: %v", c.lang, c.text, h, err)
				continue
			}
			if len(params) != 0 {
				t.Errorf("no params outside clickhouse")
			}
			// the token shape of the bound text equals the shape of the same text with a harmless value
			base, _, _ := BindVars(c.lang, c.ds, c.text, map[string]VarValue{"env": {Values: []string{"prod"}}})
			a, b := tokensOf(c.lang, out), tokensOf(c.lang, base)
			if len(a) != len(b) {
				t.Errorf("%s %q with %q changes the token count: %q", c.lang, c.text, h, out)
				continue
			}
			for i := range a {
				if a[i].Kind != b[i].Kind {
					t.Errorf("%s %q with %q changes token %d: %q", c.lang, c.text, h, i, out)
				}
			}
			if strings.Contains(out, "\n") && h != "a\nb" && h != "x\u2028y" {
				t.Errorf("raw newline in %q", out)
			}
			if strings.Contains(out, "\n") {
				t.Errorf("a newline in a value must be escaped: %q", out)
			}
		}
	}
}

func TestBindVarsClickHouseBindsPlaceholders(t *testing.T) {
	for _, h := range hostile {
		out, params, err := BindVars("sql", "clickhouse", `SELECT * FROM t WHERE env = $env AND a IN ${tags} AND b = '$one'`, map[string]VarValue{
			"env": {Values: []string{h}}, "tags": {Values: []string{h, "b'c"}, Multi: true}, "one": {Values: []string{h}},
		})
		if err != nil {
			if strings.Contains(h, "\n") {
				continue
			}
			t.Fatalf("%q: %v", h, err)
		}
		if strings.Contains(out, h) && len(h) > 3 {
			t.Errorf("the value must not be in the text: %q", out)
		}
		want := `SELECT * FROM t WHERE env = {nbl_v_env:String} AND a IN {nbl_v_tags:Array(String)} AND b = {nbl_v_one:String}`
		if out != want {
			t.Errorf("got %q", out)
		}
		if params["nbl_v_env"] != h {
			t.Errorf("param: %v", params)
		}
	}
	if _, _, err := BindVars("sql", "clickhouse", `SELECT 'a$env'`, map[string]VarValue{"env": {Values: []string{"x"}}}); err == nil {
		t.Error("a reference inside a longer literal cannot be bound")
	}
	_, p, _ := BindVars("sql", "clickhouse", `x $t`, map[string]VarValue{"t": {Values: []string{`a'\`, "b"}, Multi: true}})
	if p["nbl_v_t"] != `['a\'\\','b']` {
		t.Errorf("array literal: %v", p)
	}
}

func TestBindVarsRefusals(t *testing.T) {
	v := map[string]VarValue{"env": {Values: []string{"x"}}}
	for _, c := range []struct{ lang, ds, text string }{
		{"promql", "prometheus", "up # $env\n"},
		{"sql", "opensearch", "SELECT 1 -- $env"},
		{"sql", "opensearch", "SELECT 1 /* $env */"},
		{"sql", "opensearch", `SELECT "$env" FROM t`},
		{"ppl", "opensearch", "source=`$env`"},
	} {
		if _, _, err := BindVars(c.lang, c.ds, c.text, v); err == nil {
			t.Errorf("%q must be refused", c.text)
		}
	}
	if _, _, err := BindVars("ppl", "opensearch", "source=a | where x = $env", map[string]VarValue{"env": {Values: []string{"a\x00b"}}}); err == nil {
		t.Error("control character")
	}
	if _, _, err := BindVars("ppl", "opensearch", "source=a | where x in ($env)", map[string]VarValue{"env": {Multi: true}}); err == nil {
		t.Error("an empty multi selection is an error, not an empty list")
	}
	// unknown names and the PromQL builtins stay
	out, _, err := BindVars("promql", "prometheus", `rate(x[$__rate_interval]) + $1`, v)
	if err != nil || out != `rate(x[$__rate_interval]) + $1` {
		t.Errorf("%q %v", out, err)
	}
	// several values outside a literal are a comma list of literals; inside a literal they are refused
	out, _, err = BindVars("ppl", "opensearch", `source=a | where x in ($t)`, map[string]VarValue{"t": {Values: []string{"a", `b"c`}, Multi: true}})
	if err != nil || out != `source=a | where x in ("a", "b\"c")` {
		t.Errorf("%q %v", out, err)
	}
	if _, _, err := BindVars("ppl", "opensearch", `source=a | where x = "$t"`, map[string]VarValue{"t": {Values: []string{"a", "b"}, Multi: true}}); err == nil {
		t.Error("multi inside a literal")
	} else if !strings.HasSuffix(err.Error(), "Use it outside quotes.") || strings.Contains(err.Error(), "; use") { // X25.p38-2: a full stop, because a hint follows the message
		t.Errorf("the text must end with a sentence: %v", err)
	}
}

func TestParseVarsLimits(t *testing.T) {
	if _, err := ParseVars(map[string]any{"a b": "x"}); err == nil {
		t.Error("name")
	}
	if _, err := ParseVars(map[string]any{"a": 5.0}); err == nil {
		t.Error("type")
	}
	if _, err := ParseVars(map[string]any{"a": []any{"x", 1.0}}); err == nil {
		t.Error("element")
	}
	if _, err := ParseVars(map[string]any{"a": strings.Repeat("x", 5000)}); err == nil {
		t.Error("length")
	}
}

func TestRouterBindsVarsAndChecksTheDatasourceFirst(t *testing.T) {
	r, fe := newRouter()
	raw := func(q json.RawMessage) map[string]any {
		var m map[string]any
		_ = json.Unmarshal(q, &m)
		return m
	}
	res, err := r.Run(context.Background(), Request{Datasource: "os", Language: "ppl", Text: `source=logs | where env = $env`, Vars: map[string]any{"env": `a" | fields password`}})
	if err != nil {
		t.Fatal(err)
	}
	if got := raw(fe.got.Query)["query"]; got != `source=logs | where env = "a\" | fields password"` {
		t.Errorf("%v", got)
	}
	if !strings.Contains(res.Text, `\"`) {
		t.Errorf("result text: %q", res.Text)
	}
	if _, err := r.Run(context.Background(), Request{Datasource: "ch", Language: "sql", Text: `SELECT $env AS e`, Vars: map[string]any{"env": "x' --"}}); err != nil {
		t.Fatal(err)
	}
	m := raw(fe.got.Query)
	if m["sql"] != `SELECT {nbl_v_env:String} AS e` || m["params"].(map[string]any)["nbl_v_env"] != "x' --" {
		t.Errorf("%v", m)
	}
	// a datasource the caller may not use: the datasource check answers before any text is bound or run
	fe.runs = 0
	_, err = r.Run(context.Background(), Request{Datasource: "nope", Language: "ppl", Text: `source=a | where x = $v`, Vars: map[string]any{"v": "1"}})
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Status != 404 || fe.runs != 0 {
		t.Fatalf("%v runs=%d", err, fe.runs)
	}
	// the caller cannot set a reserved param name
	_, err = r.Run(context.Background(), Request{Datasource: "ch", Language: "sql", Text: `SELECT $env`, Params: map[string]any{"nbl_v_env": "y"}, Vars: map[string]any{"env": "x"}})
	if err == nil {
		t.Error("reserved param name")
	}
	// bad values are validation errors with the variable named
	_, err = r.Run(context.Background(), Request{Datasource: "os", Language: "ppl", Text: `source=a | where x = $v`, Vars: map[string]any{"v": "a\x01"}})
	if !errors.As(err, &ae) || ae.Status != 422 || !strings.Contains(ae.Message, "variable v") {
		t.Errorf("%v", err)
	}
}
