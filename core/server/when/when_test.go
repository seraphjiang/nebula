package when

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

type vectors struct {
	Parse []struct {
		Src string `json:"src"`
		OK  bool   `json:"ok"`
	} `json:"parse"`
	Limits []struct {
		Name string `json:"name"`
		Src  string `json:"src"`
		OK   bool   `json:"ok"`
	} `json:"limits"`
	Errors []struct {
		Src string `json:"src"`
		At  int    `json:"at"`
		Msg string `json:"msg"`
	} `json:"errors"`
	Eval []struct {
		Src  string                     `json:"src"`
		Ctx  map[string]json.RawMessage `json:"ctx"`
		Want bool                       `json:"want"`
	} `json:"eval"`
}

func load(t *testing.T) vectors {
	t.Helper()
	raw, err := os.ReadFile("../../../tests/unit/fixtures/when-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// The same vectors as tests/unit/when.test.mjs: the two parsers accept, refuse and evaluate the same inputs the same way.
func TestSharedVectors(t *testing.T) {
	v := load(t)
	for _, c := range v.Parse {
		if err := Check(c.Src); (err == nil) != c.OK {
			t.Errorf("%q: got err %v, want ok=%v", c.Src, err, c.OK)
		}
	}
	for _, c := range v.Limits {
		if err := Check(c.Src); (err == nil) != c.OK {
			t.Errorf("%s: got err %v, want ok=%v", c.Name, err, c.OK)
		}
	}
	for _, c := range v.Eval {
		n, err := Parse(c.Src)
		if err != nil {
			t.Errorf("%q: %v", c.Src, err)
			continue
		}
		var cx Context
		for k, raw := range c.Ctx {
			if k == "user.roles" {
				var l []string
				_ = json.Unmarshal(raw, &l)
				cx.Roles = l
				if cx.Roles == nil {
					cx.Roles = []string{}
				}
				continue
			}
			var s string
			_ = json.Unmarshal(raw, &s)
			switch k {
			case "route":
				cx.Route = &s
			case "datasource.type":
				cx.DatasourceTyp = &s
			case "selection.kind":
				cx.SelectionKind = &s
			}
		}
		if got := n.Eval(cx); got != c.Want {
			t.Errorf("%q with %v: got %v, want %v", c.Src, c.Ctx, got, c.Want)
		}
	}
}

func TestRefusalsSayWhyAndWhere(t *testing.T) {
	cases := []struct {
		src, msg string
		at       int
	}{
		{"route == ", "expected a value", 9},
		{"user.name == 'a'", `unknown name "user.name"`, 0},
		{"route = 'a'", `unexpected "="`, 6},
		{"route == 'a", "a text is not closed", 9},
	}
	for _, c := range cases {
		err := Check(c.src)
		e, ok := err.(*Error)
		if !ok || !strings.Contains(e.Msg, c.msg) || e.At != c.at {
			t.Errorf("%q: got %v, want %q at %d", c.src, err, c.msg, c.at)
		}
	}
}

// R169-05: the offsets of an error are code points, the same numbers as the TypeScript twin reports for the same text.
func TestErrorOffsetsAreCodePointsLikeTheTwin(t *testing.T) {
	raw, err := os.ReadFile("../../../tests/unit/fixtures/when-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Errors) < 5 {
		t.Fatalf("error vectors: %d", len(v.Errors))
	}
	for _, c := range v.Errors {
		e, ok := Check(c.Src).(*Error)
		if !ok || e.At != c.At || !strings.Contains(e.Msg, c.Msg) {
			t.Errorf("%q: got %v, want %q at %d", c.Src, e, c.Msg, c.At)
		}
	}
}

func TestFuzzNeverPanics(t *testing.T) {
	alphabet := []string{"route", "user.roles", "'a'", "\"b\"", "[", "]", ",", "(", ")", "!", "&&", "||", "==", "!=", "in", "true", "false", " ", "\\", "'", "\"", "é", "x", "."}
	seed := uint32(20260101)
	rnd := func(n int) int { seed = seed*1664525 + 1013904223; return int(seed % uint32(n)) }
	cx := Context{Roles: []string{"a"}}
	for i := 0; i < 20000; i++ {
		var b strings.Builder
		for n := rnd(24); n > 0; n-- {
			b.WriteString(alphabet[rnd(len(alphabet))])
		}
		if n, err := Parse(b.String()); err == nil {
			n.Eval(cx)
		}
	}
	for _, s := range []string{strings.Repeat("(", 100000), strings.Repeat("!", 100000)} {
		if Check(s) == nil {
			t.Error("a very deep input must be refused")
		}
	}
}
