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
	ok := []string{`^[a-z0-9-]+$`, `^\d{1,3}$`, `^(?:ab|cd)x$`, `^[A-Z]{2}-\d{4}$`, `^https://[a-z.]+/$`, `^[a-z]+-[a-z]+$`, `^[a-z]{1,30}x?$`, `^.*x.*$`, `^[A-Z]{2}[0-9]{4}[a-z]{3}$`, `^(?:ab){3}c{2,2}$`, `^[a-z0-9]{1,40}$`,
		// R178-03: one or two alternation groups are fine; a `|` in a class or escaped is not an alternation
		`^(GET|POST|PUT)$`, `^(?:a|b)x(?:c|d)$`, `^a|b$`, `^[|a]+x$`, `^a\|b$`, `^(?:a|b)[a-z]+$`, `^[]|]+$`, `^[^|]+$`}
	for _, p := range ok {
		if _, err := CompileSettingPattern(p); err != nil {
			t.Errorf("%s refused: %v", p, err)
		}
	}
	bad := []string{``, `(a+)+$`, `(a*)*`, `(a|aa)+$`, `(x+x+)+y`, `a{1,100000}`, `a{0,101}`, `(?i)abc`, `(?P<n>a)`, `(?=a)b`, `(a)\1`, `\p{L}+`, `[[:alpha:]]+`, `(`, strings.Repeat("a", MaxSettingPattern+1), `\Qx\E`, `\z`,
		// R176-02: a sequence of unbounded repeats and an optional part inside a repeat backtrack badly in a browser
		`^.*.*.*.*.*.*.*.*.*.*X$`, `^(a+)(a+)(a+)(a+)$`, `^\w+\s*\w+\s*\w+$`, `^a+b+c+$`, `^(?:a?){100}a{100}$`, `^[a-z]+(?:x[a-z]+)+$`,
		// R177-01: counted repeats of a variable length and optional parts share the one budget (the reviewer's patterns)
		`^a{0,100}a{0,100}a{0,100}a{0,100}a{0,100}b$`, "^" + strings.Repeat("a{0,100}", 8) + "$", `^a{1,50}b{1,50}c{1,50}$`, `^a?b?c?$`, `^[a-z]+-?[0-9]{1,5}$`,
		`^(?:[a-z]+-)?[a-z0-9]{1,30}$`, `^a{0,9}a{0,9}a{0,9}$`, `^\d{1,3}\.\d{1,3}\.\d{1,3}$`,
		// R178-03: a chain of alternation groups backtracks exponentially in a browser although the parser merges equal alternatives
		"^" + strings.Repeat("(a|a|a)", 16) + "b$", "^" + strings.Repeat("(a|a)", 24) + "$", `^(a|b)(c|d)(e|f)$`, `^(?:a|b)x(?:c|d)y(?:e|f)$`, `(a|a)*b`, `^(?:a|a)+$`, `^(a|b)?c$`, `^(a|b){2}$`, `^(a|b){1,3}$`, `^a|b|c(d|e)(f|g)$`, `)(`}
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

func TestSettingPatternRepeatBudgetCountsEveryVariableRepeat(t *testing.T) {
	for n := 0; n <= 4; n++ {
		for name, unit := range map[string]string{"star": "a*b", "plus": "a+b", "counted range": "a{0,100}b", "optional": "a?b", "counted from 1": "a{1,5}b"} {
			_, err := CompileSettingPattern("^" + strings.Repeat(unit, n) + "$")
			if (err == nil) != (n <= MaxSettingRepeats) {
				t.Errorf("%d x %s: %v", n, name, err)
			}
		}
	}
	// the budget is shared across kinds
	if _, err := CompileSettingPattern(`^a*b+c{0,3}$`); err == nil {
		t.Error("three different repeats accepted")
	}
	// a fixed count costs nothing, however many there are
	if _, err := CompileSettingPattern(`^a{3}b{4}c{5}d{6}e{7}f{8}$`); err != nil {
		t.Errorf("fixed counts refused: %v", err)
	}
}

func TestSettingPatternUnboundedLimit(t *testing.T) {
	for n := 0; n <= 4; n++ {
		p := "^" + strings.Repeat("a+b", n) + "$"
		_, err := CompileSettingPattern(p)
		if (err == nil) != (n <= MaxSettingRepeats) {
			t.Errorf("%d unbounded repeats: err %v", n, err)
		}
	}
}

// R177-05: title and description are drawn by the shell, so the text rules of a framed title and of the page text allowlist hold when the manifest is read.
func TestSettingTitleAndDescriptionTextRules(t *testing.T) {
	one := func(title, desc string) error {
		tj, _ := json.Marshal(title)
		dj, _ := json.Marshal(desc)
		_, err := ParseSettings(decl(`{"a":{"type":"string","title":` + string(tj) + `,"description":` + string(dj) + `}}`))
		return err
	}
	for _, ok := range []struct{ title, desc string }{
		{"Allow external sharing", "Lets people outside the workspace open shared links."},
		{"Retention (days)", "How many days to keep data; 0 keeps it forever. Official API limits apply: see https://example.com/docs."},
		{"System monitor", "Core web vitals, the Trust Fund tab and Nebulae Atlas."},
		{"Aufbewahrung in Tagen", "Zahl der Tage, für die Daten bleiben (Ü, ß, é)."},
		{"保存日数", "データを保存する日数。"},
		{"", ""},
	} {
		if err := one(ok.title, ok.desc); err != nil {
			t.Errorf("%q / %q refused: %v", ok.title, ok.desc, err)
		}
	}
	for name, title := range map[string]string{
		"zero width space":      "Allow\u200b sharing",
		"only zero width":       "\u200b",
		"bidi override":         "Allow \u202esharing",
		"hangul filler":         "\u3164",
		"brand claim":           "Nebula security check (verified)",
		"official claim":        "Official Nebula setting",
		"verified by":           "Verified by Nebula",
		"doubled space":         "Allow  sharing",
		"leading space":         " Allow sharing",
		"control":               "Allow\tsharing",
		"mixed script word":     "Аllow sharing", // Cyrillic A
		"fullwidth":             "Ａllow sharing",
		"newline":               "Allow\nsharing",
		"too many marks":        "e\u0301\u0302\u0303",
		"object replacement":    "\ufffc",
		"private use":           "\ue000",
		"soft hyphen":           "Al\u00adlow",
		"tag character":         "\U000e0041",
		"variation selector":    "a\ufe0f",
		"look alike small caps": "ᴀllow sharing",
	} {
		if err := one(title, ""); err == nil {
			t.Errorf("title %s accepted: %q", name, title)
		}
	}
	for name, desc := range map[string]string{
		"zero width space":   "Paste\u200b your password here",
		"bidi override":      "Safe \u202etext",
		"hangul filler":      "Safe\u3164text",
		"object replacement": "Safe \ufffc text",
		"newline":            "Line one\nline two",
		"tab":                "a\tb",
		"leading space":      " text",
		"doubled space":      "a  b",
		"lone mark":          "\u0301text",
		"three marks":        "e\u0301\u0302\u0303",
		"mark after space":   "a \u0301",
		"nel":                "a\u0085b",
		"line separator":     "a\u2028b",
		"bom":                "\ufeffabc",
		"variation selector": "a\u034fb",
	} {
		if err := one("Fine", desc); err == nil {
			t.Errorf("description %s accepted: %q", name, desc)
		}
	}
	// two settings whose titles read the same to a person
	for name, d := range map[string]string{
		"same":      `{"a":{"type":"string","title":"Allow external sharing"},"b":{"type":"boolean","title":"Allow external sharing"}}`,
		"case":      `{"a":{"type":"string","title":"Allow sharing"},"b":{"type":"boolean","title":"allow Sharing"}}`,
		"punct":     `{"a":{"type":"string","title":"Allow sharing"},"b":{"type":"boolean","title":"Allow sharing!"}}`,
		"spaced":    `{"a":{"type":"string","title":"Allow sharing"},"b":{"type":"boolean","title":"Allow-sharing"}}`,
		"three one": `{"a":{"type":"string","title":"X1"},"b":{"type":"boolean","title":"Y"},"c":{"type":"boolean","title":"x1"}}`,
	} {
		if _, err := ParseSettings(decl(d)); err == nil || !strings.Contains(err.Error(), "unique") {
			t.Errorf("duplicate titles (%s): %v", name, err)
		}
	}
	if _, err := ParseSettings(decl(`{"a":{"type":"string","title":"One"},"b":{"type":"boolean","title":"Two"},"c":{"type":"boolean"},"d":{"type":"boolean"}}`)); err != nil {
		t.Errorf("distinct titles and settings without a title: %v", err)
	}
	// the group's own title and description
	raw := func(top string) error {
		_, err := ParseSettings(json.RawMessage(`{"type":"object",` + top + `"properties":{"a":{"type":"string"}}}`))
		return err
	}
	if err := raw(`"title":"Sharing","description":"Who may share.",`); err != nil {
		t.Fatal(err)
	}
	for _, top := range []string{`"title":"Nebula verified",`, `"title":"a\u200bb",`, `"description":"x\u202ey",`, `"title":5,`, `"description":"` + strings.Repeat("a", 501) + `",`} {
		if err := raw(top); err == nil {
			t.Errorf("group text accepted: %s", top)
		}
	}
}

// R178-03: the alternation count is in the same budget as the other variable repeats, and counts the pattern as written (the parser factors `a|a|a` to `a`).
func TestAlternationGroupsShareTheRepeatBudget(t *testing.T) {
	for n := 1; n <= 6; n++ {
		_, err := CompileSettingPattern("^" + strings.Repeat("(?:a|b)", n) + "$")
		if (err == nil) != (n <= MaxSettingRepeats) {
			t.Errorf("%d alternation groups: %v", n, err)
		}
	}
	// an alternation and a repeat share the one budget
	for pat, want := range map[string]bool{`^(?:a|b)x+$`: true, `^(?:a|b)x+y*$`: false, `^(?:a|b)c+(?:d|e)$`: false, `^x+(?:a|b)$`: true} {
		if _, err := CompileSettingPattern(pat); (err == nil) != want {
			t.Errorf("%s: %v", pat, err)
		}
	}
	if n, err := alternationGroups(`^(a|b|c)(d)(e|f)\|[|]$`); err != nil || n != 2 {
		t.Errorf("count %d %v", n, err)
	}
}

// R178-08: a description that tells the person to hand over a credential is refused; honest text about tokens and passwords is not.
func TestSettingDescriptionRefusesAnAskForACredential(t *testing.T) {
	for _, d := range []string{
		"Enter your password at https://evil.example/login",
		"Please paste your API token here",
		"To continue, provide your account password",
		"Verify your login: type the secret you were sent https://x.example",
		"Confirm your PIN",
		"Provide the account password at https://evil.example/sso",
	} {
		if ValidSettingDescription(d) == nil {
			t.Errorf("%q was accepted", d)
		}
	}
	for _, d := range []string{
		"Token lifetime in minutes",
		"The API token is read from the vault; see https://docs.example/tokens",
		"Send alerts to this address",
		"Enter the number of days to keep results",
		"Password rules are set by the administrator",
	} {
		if err := ValidSettingDescription(d); err != nil {
			t.Errorf("%q was refused: %v", d, err)
		}
	}
}
