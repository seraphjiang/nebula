package manifest

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func decl(props string) json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":` + props + `}`)
}

func TestSettingsAcceptsTheSubset(t *testing.T) {
	s, err := ParseSettings(decl(`{
	  "refreshSeconds": {"type":"integer","scope":"user","default":30,"minimum":5,"maximum":3600,"title":"Refresh"},
	  "mode": {"type":"string","enum":["a","b"],"default":"a"},
	  "name": {"type":"string","minLength":1,"maxLength":40,"pattern":"^[a-z]+$","scope":"datasource"},
	  "dense": {"type":"boolean","default":false},
	  "ratio": {"type":"number","minimum":0,"maximum":1},
	  "tags": {"type":"array","items":{"type":"string"},"maxItems":5,"uniqueItems":true}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Props) != 6 || s.Props[0].Key != "dense" {
		t.Fatalf("props sorted by key: %+v", s.Props)
	}
	if p, _ := s.Prop("mode"); p.Scope != ScopeTenant {
		t.Fatalf("default scope is tenant, got %q", p.Scope)
	}
	if d := s.Defaults(); len(d) != 3 {
		t.Fatalf("defaults: %v", d)
	}
	if s2, err := ParseSettings(nil); err != nil || s2 != nil {
		t.Fatal("no settings is fine")
	}
}

func TestSettingsRefusesWhatIsOutsideTheSubset(t *testing.T) {
	bad := map[string]string{
		"ref":              `{"a":{"$ref":"#/x","type":"string"}}`,
		"remote ref":       `{"a":{"$ref":"https://evil.example/s.json"}}`,
		"unknown keyword":  `{"a":{"type":"string","format":"email"}}`,
		"oneOf":            `{"a":{"oneOf":[{"type":"string"}]}}`,
		"object value":     `{"a":{"type":"object"}}`,
		"nested array":     `{"a":{"type":"array","items":{"type":"array","items":{"type":"string"}}}}`,
		"items extras":     `{"a":{"type":"array","items":{"type":"string","pattern":"x"}}}`,
		"bad scope":        `{"a":{"type":"string","scope":"global"}}`,
		"no type":          `{"a":{"default":"x"}}`,
		"credential name":  `{"apiKey":{"type":"string"}}`,
		"password name":    `{"dbPassword":{"type":"string"}}`,
		"proto":            `{"constructor":{"type":"string"}}`,
		"proto2":           `{"__proto__":{"type":"string"}}`,
		"upper first":      `{"Name":{"type":"string"}}`,
		"dash":             `{"a-b":{"type":"string"}}`,
		"default mismatch": `{"a":{"type":"integer","default":"x"}}`,
		"default range":    `{"a":{"type":"integer","default":9,"maximum":3}}`,
		"default enum":     `{"a":{"type":"string","enum":["x"],"default":"y"}}`,
		"default object":   `{"a":{"type":"string","default":{"x":1}}}`,
		"minLength on int": `{"a":{"type":"integer","minLength":2}}`,
		"min>max":          `{"a":{"type":"integer","minimum":5,"maximum":1}}`,
		"huge maxLength":   `{"a":{"type":"string","maxLength":100000}}`,
		"huge maxItems":    `{"a":{"type":"array","items":{"type":"string"},"maxItems":5000}}`,
		"enum dup":         `{"a":{"type":"string","enum":["x","x"]}}`,
		"enum empty":       `{"a":{"type":"string","enum":[]}}`,
		"enum on array":    `{"a":{"type":"array","items":{"type":"string"},"enum":["x"]}}`,
		"dup key":          `{"a":{"type":"string"},"a":{"type":"string"}}`,
		"dup keyword":      `{"a":{"type":"string","type":"integer"}}`,
		"bound too large":  `{"a":{"type":"number","maximum":1e300}}`,
		"null default":     `{"a":{"type":"string","default":null}}`,
	}
	for name, props := range bad {
		if _, err := ParseSettings(decl(props)); err == nil {
			t.Errorf("%s: accepted %s", name, props)
		}
	}
	for name, raw := range map[string]string{
		"top ref":     `{"type":"object","$ref":"#/x","properties":{}}`,
		"top defs":    `{"type":"object","$defs":{},"properties":{"a":{"type":"string"}}}`,
		"extra top":   `{"type":"object","additionalProperties":true,"properties":{"a":{"type":"string"}}}`,
		"wrong top":   `{"type":"array","properties":{"a":{"type":"string"}}}`,
		"no props":    `{"type":"object"}`,
		"string decl": `"x"`,
	} {
		if _, err := ParseSettings(json.RawMessage(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSettingsSchemaBombsAreRefused(t *testing.T) {
	var b strings.Builder
	b.WriteString("{")
	for i := 0; i < MaxSettingProps+1; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `"k%c%c":{"type":"string"}`, 'a'+i/26, 'a'+i%26)
	}
	b.WriteString("}")
	if _, err := ParseSettings(decl(b.String())); err == nil {
		t.Fatal("too many properties accepted")
	}
	deep := decl(`{"a":{"type":"array","items":` + strings.Repeat(`{"x":`, 5000) + `1` + strings.Repeat(`}`, 5000) + `}}`)
	if _, err := ParseSettings(deep); err == nil {
		t.Fatal("deep nesting accepted")
	}
	big := decl(`{"a":{"type":"string","description":"` + strings.Repeat("x", MaxSettingsDecl) + `"}}`)
	if _, err := ParseSettings(big); err == nil {
		t.Fatal("oversized declaration accepted")
	}
	enum := make([]string, MaxSettingEnum+1)
	for i := range enum {
		enum[i] = fmt.Sprintf(`"v%d"`, i)
	}
	if _, err := ParseSettings(decl(`{"a":{"type":"string","enum":[` + strings.Join(enum, ",") + `]}}`)); err == nil {
		t.Fatal("long enum accepted")
	}
}

func TestSettingPatterns(t *testing.T) {
	ok := []string{`^[a-z0-9-]+$`, `^\d{1,3}$`, `^(?:ab|cd)x$`, `^[A-Z]{2}-\d{4}$`, `^https://[a-z.]+/$`, `^[a-z]+-[a-z]+$`, `^(?:[a-z]+-)?[a-z0-9]{1,30}$`, `^.*x.*$`}
	for _, p := range ok {
		if _, err := CompileSettingPattern(p); err != nil {
			t.Errorf("%s refused: %v", p, err)
		}
	}
	bad := []string{``, `(a+)+$`, `(a*)*`, `(a|aa)+$`, `(x+x+)+y`, `a{1,100000}`, `a{0,101}`, `(?i)abc`, `(?P<n>a)`, `(?=a)b`, `(a)\1`, `\p{L}+`, `[[:alpha:]]+`, `(`, strings.Repeat("a", MaxSettingPattern+1), `\Qx\E`, `\z`,
		// R176-02: a sequence of unbounded repeats and an optional part inside a repeat backtrack badly in a browser
		`^.*.*.*.*.*.*.*.*.*.*X$`, `^(a+)(a+)(a+)(a+)$`, `^\w+\s*\w+\s*\w+$`, `^a+b+c+$`, `^(?:a?){100}a{100}$`, `^[a-z]+(?:x[a-z]+)+$`}
	for _, p := range bad {
		if _, err := CompileSettingPattern(p); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
}

func TestSettingValidate(t *testing.T) {
	s, err := ParseSettings(decl(`{
	  "n": {"type":"integer","minimum":1,"maximum":10},
	  "f": {"type":"number","minimum":0,"maximum":1},
	  "s": {"type":"string","minLength":2,"maxLength":5,"pattern":"^[a-z]+$"},
	  "e": {"type":"string","enum":["a","b"]},
	  "ne": {"type":"integer","enum":[1,2]},
	  "b": {"type":"boolean"},
	  "big": {"type":"integer"},
	  "plain": {"type":"string"},
	  "arr": {"type":"array","items":{"type":"integer"},"maxItems":2,"uniqueItems":true}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	check := func(key, raw string, want bool) {
		t.Helper()
		p, _ := s.Prop(key)
		v, err := DecodeSettingValue(json.RawMessage(raw))
		if err == nil {
			err = p.Validate(v)
		}
		if (err == nil) != want {
			t.Errorf("%s=%s: err=%v want ok=%v", key, raw, err, want)
		}
	}
	for _, c := range []struct {
		k, v string
		ok   bool
	}{
		{"n", `5`, true}, {"n", `5.0`, true}, {"n", `5.5`, false}, {"n", `0`, false}, {"n", `11`, false}, {"n", `"5"`, false}, {"n", `1e400`, false}, {"n", `null`, false},
		{"f", `0.5`, true}, {"f", `1.5`, false},
		{"s", `"abc"`, true}, {"s", `"a"`, false}, {"s", `"abcdef"`, false}, {"s", `"ABC"`, false}, {"s", `5`, false}, {"s", `"ab\u0000"`, false},
		{"e", `"a"`, true}, {"e", `"c"`, false}, {"ne", `2`, true}, {"ne", `2.0`, true}, {"ne", `3`, false},
		{"big", `1e300`, false}, {"big", `9007199254740991`, true}, {"plain", `"a\u0000b"`, false}, {"plain", `"ab"`, true}, {"b", `true`, true}, {"b", `"true"`, false}, {"b", `1`, false},
		{"arr", `[1,2]`, true}, {"arr", `[1,1]`, false}, {"arr", `[1,2,3]`, false}, {"arr", `["x"]`, false}, {"arr", `1`, false}, {"arr", `[[1]]`, false}, {"arr", `[{"a":1}]`, false},
		{"n", `{"a":1}`, false}, {"n", `5 6`, false}, {"n", `{`, false},
	} {
		check(c.k, c.v, c.ok)
	}
	big, _ := json.Marshal(strings.Repeat("a", MaxSettingValueSize))
	if _, err := DecodeSettingValue(big); err == nil {
		t.Error("an oversized value decoded")
	}
}

func TestParseRunsSettingsValidationAtInstall(t *testing.T) {
	base := func(settings string) []byte {
		return []byte(`{"id":"acme.demo","version":"1.0.0","engines":{"nebula":"^0.1.0"},"permissions":["settings"],"contributes":{"settings":` + settings + `}}`)
	}
	m, err := Parse(base(`{"type":"object","properties":{"a":{"type":"string","default":"x"}}}`))
	if err != nil || m.Settings == nil {
		t.Fatalf("valid settings parsed: %v %v", m, err)
	}
	for _, s := range []string{`{"type":"object","properties":{"a":{"$ref":"#/x"}}}`, `{"type":"object","properties":{"apiToken":{"type":"string"}}}`} {
		if _, err := Parse(base(s)); err == nil {
			t.Errorf("install accepted %s", s)
		}
		if _, err := ParseLenient(base(s)); err == nil {
			t.Errorf("restart accepted %s (the settings rules are not name authority, they hold for what is already installed too)", s)
		}
	}
}

func TestNoDupKeysIsDeepAndExact(t *testing.T) {
	for _, ok := range []string{`{"a":1,"b":{"a":2}}`, `{"a":[{"x":1},{"x":2}]}`, `{"a":"a","b":"a"}`, `[{"a":1},{"a":1}]`, `{"\u0000value":1,"a":2}`, `"x"`} {
		if err := NoDupKeys([]byte(ok)); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{`{"a":1,"a":2}`, `{"x":{"a":1,"a":2}}`, `{"x":[{"a":1,"a":2}]}`, `{"a":{"b":1},"a":3}`, `{"a":"s","a":"t"}`} {
		if err := NoDupKeys([]byte(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestSettingPatternUnboundedLimit(t *testing.T) {
	for n := 0; n <= 4; n++ {
		p := "^" + strings.Repeat("a+b", n) + "$"
		_, err := CompileSettingPattern(p)
		if (err == nil) != (n <= MaxSettingUnbounded) {
			t.Errorf("%d unbounded repeats: err %v", n, err)
		}
	}
}
