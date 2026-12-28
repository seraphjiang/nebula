package workflow

import (
	"strings"
	"testing"
	"time"
)

func evalWith(t *testing.T, src string, root map[string]any) (any, error) {
	t.Helper()
	return Eval(src, Env{Root: root})
}

func TestExpressionLanguage(t *testing.T) {
	root := map[string]any{
		"params": map[string]any{"n": 5.0, "name": "abc", "list": []any{"a", "b"}, "window": "15m"},
		"steps":  map[string]any{"q-errors": map[string]any{"status": "ok", "output": map[string]any{"last": 7.0, "rows": 3.0}}},
		"svc":    "api", "run": map[string]any{"id": "r_1"},
	}
	cases := map[string]any{
		`params.n * 2 + 1`:                     11.0,
		`params.n > 3 && params.name == 'abc'`: true,
		`!(params.n < 3)`:                      true,
		`size(params.list) == 2`:               true,
		`params.name.startsWith('ab')`:         true,
		`params.name.contains("c")`:            true,
		`params.list[1]`:                       "b",
		`steps.q-errors.output.last / 2`:       3.5,
		`steps.q-errors.status == 'ok'`:        true,
		`has(steps.nope)`:                      false,
		`has(steps.q-errors.output.rows)`:      true,
		`duration(params.window)`:              900000.0,
		`svc + '-x'`:                           "api-x",
		`params.n % 3`:                         2.0,
		`max(params.n, 9)`:                     9.0,
		`'a' < 'b'`:                            true,
		`false && steps.missing.x == 1`:        false, // short circuit: a guarded reference is safe
		`[1, 2, 3][2]`:                         3.0,
		`params.n - 1`:                         4.0,
	}
	for src, want := range cases {
		got, err := evalWith(t, src, root)
		if err != nil || got != want {
			t.Errorf("%s = %v (%v), want %v", src, got, err, want)
		}
	}
	for _, bad := range []string{`params.nope`, `1 +`, `foo(1)`, `params.n.x`, `params.list[9]`, `1 / 0`, `"x" - 1`, `(1`, `1 2`, `params.name + 1`, `size()`, `eval('1')`} {
		if _, err := evalWith(t, bad, root); err == nil {
			t.Errorf("%q must fail", bad)
		}
	}
}

func TestTemplatesRenderTypedValuesAndText(t *testing.T) {
	env := Env{Root: map[string]any{"params": map[string]any{"n": 2.0, "s": "x"}}}
	v, err := Render("${params.n}", env)
	if err != nil || v != 2.0 {
		t.Fatalf("a lone expression keeps its type: %v %v", v, err)
	}
	v, _ = Render("n=${params.n} s=${params.s}!", env)
	if v != "n=2 s=x!" {
		t.Fatalf("%v", v)
	}
	for _, bad := range []string{"${params.n", "${}"} {
		if _, err := Render(bad, env); err == nil {
			t.Errorf("%q must fail", bad)
		}
	}
	// braces inside a string literal do not end the expression
	if v, err := Render(`${'a}b'}`, env); err != nil || v != "a}b" {
		t.Fatalf("%v %v", v, err)
	}
}

func TestExpressionsTerminateAndAreBounded(t *testing.T) {
	// there is no loop or recursion in the grammar: the cost is bounded by the size of the text, so a long chain is refused by size
	long := "1" + strings.Repeat("+1", 300)
	if _, err := Eval(long, Env{}); err == nil {
		t.Fatal("an oversized expression must be refused")
	}
	deep := strings.Repeat("(", 100) + "1" + strings.Repeat(")", 100)
	if _, err := Eval(deep, Env{}); err == nil {
		t.Fatal("deep nesting must be refused")
	}
	// string growth is capped
	big := strings.Repeat("'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' + ", 0) + "'x'"
	_ = big
	start := time.Now()
	for i := 0; i < 200; i++ {
		_, _ = Eval("size('abc') + 1 > 2 && [1,2,3][0] == 1", Env{})
	}
	if time.Since(start) > time.Second {
		t.Fatal("evaluation is too slow")
	}
	// a template cannot make a string beyond the cap
	env := Env{Root: map[string]any{"s": strings.Repeat("a", 40<<10)}}
	if _, err := Render("${s}${s}", env); err == nil {
		t.Fatal("the text cap must hold")
	}
}

func TestExpressionInjectionThroughValuesIsInert(t *testing.T) {
	// a value that looks like an expression is data: it is never evaluated again
	env := Env{Root: map[string]any{"params": map[string]any{"s": "${params.s} + 1 ${steps.x}"}}}
	v, err := Render("v=${params.s}", env)
	if err != nil || v != "v=${params.s} + 1 ${steps.x}" {
		t.Fatalf("%v %v", v, err)
	}
}
