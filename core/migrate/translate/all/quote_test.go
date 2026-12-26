package all

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/migrate/translate"
)

// scanLiterals reads the output with the lexical rules of the target engine and returns the text outside string
// literals and the decoded literals. For OpenSearch PPL/SQL a backslash before a quote is consumed together with
// it (and not unescaped); for ClickHouse a backslash escapes the next character.
func scanLiterals(s, style string) (outside string, lits []string, ok bool) {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\'' {
			out.WriteByte(s[i])
			continue
		}
		var lit strings.Builder
		i++
		closed := false
		for ; i < len(s); i++ {
			c := s[i]
			switch {
			case c == '\\' && i+1 < len(s):
				if style == translate.QuoteClickHouse {
					m := map[byte]byte{'n': '\n', 'r': '\r', 't': '\t'}
					if r, found := m[s[i+1]]; found {
						lit.WriteByte(r)
					} else {
						lit.WriteByte(s[i+1])
					}
				} else {
					lit.WriteByte(c)
					lit.WriteByte(s[i+1])
				}
				i++
			case c == '\'' && i+1 < len(s) && s[i+1] == '\'':
				lit.WriteByte('\'')
				i++
			case c == '\'':
				closed = true
			default:
				lit.WriteByte(c)
			}
			if closed {
				break
			}
		}
		if !closed {
			return "", nil, false
		}
		out.WriteString("<S>")
		lits = append(lits, lit.String())
	}
	return out.String(), lits, true
}

var payloads = []string{
	`x' OR 1=1 --`, `x\' OR 1=1 --`, `a\`, `\'`, `\\'`, `'; DROP TABLE logs; --`, `a/--b`, `a#b`, `a;b`, `a'b'c`, `''`, `'`,
	"a\nb", "a\x00b", "a\rb", `a\\b`, `\d+`, `é"\u0027`, "a\tb", `%_`, `x') OR ('1'='1`,
}

func TestStringLiteralInjection(t *testing.T) {
	type target struct {
		name, from, to, style string
		hints                 translate.Hints
	}
	targets := []target{
		{"ppl", "spl", "ppl", translate.QuotePPL, translate.Hints{Index: "i"}},
		{"opensearch-sql", "spl", "sql", translate.QuoteOpenSearch, translate.Hints{Table: "t"}},
		{"clickhouse-sql", "spl", "sql", translate.QuoteClickHouse, translate.Hints{Table: "t", Dialect: "clickhouse"}},
	}
	// SPL text with the payload as a double quoted search value, as an eval string and as a free text phrase
	shapes := []func(p string) string{
		func(p string) string { return `index=i field="` + spl(p) + `"` },
		func(p string) string { return `index=i | eval x="` + spl(p) + `"` },
		func(p string) string { return `index=i "` + spl(p) + `"` },
		func(p string) string { return `index=i | where f="` + spl(p) + `"` },
	}
	for _, tg := range targets {
		for si, shape := range shapes {
			base, err := translate.Default.Translate(context.Background(), translate.TranslateRequest{FromLanguage: tg.from, ToLanguage: tg.to, Text: shape("zzz"), Hints: tg.hints})
			if err != nil || base.Text == "" {
				t.Fatalf("%s shape %d baseline: %v %q %+v", tg.name, si, err, base.Text, base.Unsupported)
			}
			wantOutside, _, _ := scanLiterals(base.Text, tg.style)
			for _, p := range payloads {
				text := shape(p)
				r, err := translate.Default.Translate(context.Background(), translate.TranslateRequest{FromLanguage: tg.from, ToLanguage: tg.to, Text: text, Hints: tg.hints})
				if err != nil {
					t.Fatal(err)
				}
				if r.Text == "" || r.Partial {
					continue // refused: safe
				}
				outside, lits, ok := scanLiterals(r.Text, tg.style)
				if !ok {
					t.Errorf("%s shape %d payload %q: unbalanced literal in %s", tg.name, si, p, r.Text)
					continue
				}
				if outside != wantOutside {
					t.Errorf("%s shape %d payload %q: structure changed\n got: %s\nwant: %s\nfull: %s", tg.name, si, p, outside, wantOutside, r.Text)
				}
				found := false
				for _, l := range lits {
					if l == p || strings.Contains(l, "%") && strings.Contains(l, strings.ReplaceAll(p, "%", "")) {
						found = true
					}
				}
				if !found && !strings.Contains(r.Text, "like(") && !strings.Contains(r.Text, " LIKE ") {
					t.Errorf("%s shape %d payload %q: value not carried exactly: %v in %s", tg.name, si, p, lits, r.Text)
				}
			}
		}
	}
}

// spl escapes a payload for a double quoted SPL string.
func spl(p string) string { return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(p) }

func TestQuoteStringTable(t *testing.T) {
	cases := []struct {
		style, in, want string
		bad             bool
	}{
		{translate.QuotePPL, "a'b", "'a''b'", false},
		{translate.QuotePPL, `a\b`, `'a\b'`, false},
		{translate.QuotePPL, `a\`, "", true},
		{translate.QuotePPL, `\'`, "", true},
		{translate.QuotePPL, "a\nb", "", true},
		{translate.QuotePPL, "a\x00b", "", true},
		{translate.QuoteOpenSearch, `x' OR 1=1 --`, `'x'' OR 1=1 --'`, false},
		{translate.QuoteOpenSearch, `x\' OR 1=1 --`, "", true},
		{translate.QuoteClickHouse, `x\' OR 1=1 --`, `'x\\\' OR 1=1 --'`, false},
		{translate.QuoteClickHouse, "a\nb", `'a\nb'`, false},
		{translate.QuoteClickHouse, "a\x00b", "", true},
		{translate.QuoteClickHouse, `a\`, `'a\\'`, false},
	}
	for _, c := range cases {
		got, err := translate.QuoteString(c.style, c.in)
		if c.bad {
			if !errors.Is(err, translate.ErrUnquotable) {
				t.Errorf("%s %q: want refusal, got %q %v", c.style, c.in, got, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s %q: got %q %v want %q", c.style, c.in, got, err, c.want)
		}
	}
}

// R16-02: size and nesting limits return quickly.
func TestLimits(t *testing.T) {
	big := strings.Repeat("a ", 600_000)
	nested := strings.Repeat("[ search ", 5000) + strings.Repeat("]", 5000)
	deep := "index=i | where " + strings.Repeat("(", 20000) + "1" + strings.Repeat(")", 20000)
	for _, p := range [][2]string{{"spl", "ppl"}, {"lucene", "ppl"}, {"promql", "promql"}, {"clickhouse", "sql"}, {"dsl", "ppl"}} {
		start := time.Now()
		if _, err := translate.Default.Translate(context.Background(), translate.TranslateRequest{FromLanguage: p[0], ToLanguage: p[1], Text: big}); err == nil {
			t.Errorf("%v: 1 MB input was accepted", p)
		}
		for _, in := range []string{nested, deep, strings.Repeat("(", 30000), strings.Repeat(`{"bool":{"must":[`, 3000)} {
			if len(in) > translate.MaxTextBytes {
				in = in[:translate.MaxTextBytes]
			}
			translate.Default.Translate(context.Background(), translate.TranslateRequest{FromLanguage: p[0], ToLanguage: p[1], Text: in, Hints: translate.Hints{Index: "i"}})
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("%v took %v", p, d)
		}
	}
}
