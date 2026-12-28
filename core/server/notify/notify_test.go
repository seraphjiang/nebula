package notify

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestPlainName(t *testing.T) {
	for _, c := range []struct {
		in string
		ok bool
	}{
		{"Checkout latency", true}, {"R&D alerts", true}, {"ab", false}, {strings.Repeat("a", 81), false}, {strings.Repeat("a", 80), true},
		{"line\nbreak", false}, {"tab\there", false}, {"<b>bold</b>", false}, {"see https://evil.example/x", false},
		{"javascript:alert(1)", false}, {"zero\u200bwidth", false}, {"bidi\u202eflip", false}, {"back`tick`", false}, {"  padded  ", false},
	} {
		if err := PlainName(c.in); (err == nil) != c.ok {
			t.Errorf("PlainName(%q) = %v, want ok=%v", c.in, err, c.ok)
		}
	}
}

func TestTemplatesAreClosed(t *testing.T) {
	// every core template is known, its variables are typed, and an unknown variable, a wrong type or an over long value is refused
	if _, ok := Templates["alert.group"]; !ok {
		t.Fatal("alert.group missing")
	}
	good := map[string]any{"rule": "Checkout latency", "state": "firing", "count": 3, "link": "/alerting/groups/g1"}
	if err := CheckVars("alert.group", good); err != nil {
		t.Fatalf("good vars refused: %v", err)
	}
	bad := []map[string]any{
		{"rule": "x", "state": "firing", "count": 3, "link": "/a", "extra": "no"},          // unknown variable
		{"rule": "x", "state": "firing", "count": "3", "link": "/a"},                       // wrong type
		{"rule": strings.Repeat("a", 81), "state": "firing", "count": 3, "link": "/a"},     // over long
		{"rule": "x", "state": "exploding", "count": 3, "link": "/a"},                      // not in the enum
		{"rule": "x", "state": "firing", "count": 3, "link": "https://evil.example/phish"}, // link must be an own path
		{"rule": "x", "state": "firing", "count": 3},                                       // missing required
		{"rule": "line\nbreak", "state": "firing", "count": 3, "link": "/a"},               // control character
	}
	for i, v := range bad {
		if err := CheckVars("alert.group", v); err == nil {
			t.Errorf("case %d accepted: %v", i, v)
		}
	}
	if err := CheckVars("no.such.template", good); err == nil {
		t.Error("unknown template accepted")
	}
	// no template body carries logic: only {{name}} slots of declared variables
	slot := regexp.MustCompile(`\{\{\s*([a-z][A-Za-z0-9]*)\s*\}\}`)
	for id, tp := range Templates {
		rest := slot.ReplaceAllString(tp.Title+tp.Summary, "")
		if strings.Contains(rest, "{{") || strings.Contains(rest, "}}") {
			t.Errorf("template %s has something other than plain slots: %q", id, rest)
		}
		for _, m := range slot.FindAllStringSubmatch(tp.Title+tp.Summary, -1) {
			if _, ok := tp.Vars[m[1]]; !ok {
				t.Errorf("template %s uses undeclared variable %s", id, m[1])
			}
		}
	}
}

func TestChannelHostValidation(t *testing.T) {
	for _, c := range []struct {
		h  string
		ok bool
	}{
		{"hooks.example.com", true}, {"smtp.mail.example.org", true}, {"*.example.com", false}, {"example", false}, {"127.0.0.1", false},
		{"10.0.0.5", false}, {"[::1]", false}, {"localhost", false}, {"foo.local", false}, {"foo.internal", false}, {"169.254.169.254", false},
		{"2130706433", false}, {"0x7f.1", false}, {"a b.example.com", false}, {"example.com:443", false}, {"example.com/path", false}, {"user@example.com", false},
		{"", false}, {strings.Repeat("a", 64) + ".example.com", false}, {"xn--bcher-kva.example", true},
	} {
		if err := ValidHost(c.h); (err == nil) != c.ok {
			t.Errorf("ValidHost(%q) = %v, want ok=%v", c.h, err, c.ok)
		}
	}
}

func TestRefusalCodesAreStable(t *testing.T) {
	want := []string{"channel_unknown", "not_allowed", "recipient_not_allowed", "rate", "disabled", "policy", "template_unknown", "vars_invalid", "level"}
	if len(Refusals) != len(want) {
		t.Fatalf("refusals %v", Refusals)
	}
	for i, w := range want {
		if string(Refusals[i]) != w {
			t.Errorf("refusal %d = %s, want %s", i, Refusals[i], w)
		}
	}
}

// C24 of SECURITY-LEVELS is the table of the level limits; code and table cannot drift (NOTIFICATIONS 11).
func TestLevelLimitsFollowC24(t *testing.T) {
	b, err := os.ReadFile("../../../docs/SECURITY-LEVELS.md")
	if err != nil {
		t.Fatal(err)
	}
	var row string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "| C24 ") {
			row = l
		}
	}
	if row == "" {
		t.Fatal("SECURITY-LEVELS has no C24 row")
	}
	cells := strings.Split(row, "|")
	if len(cells) < 7 {
		t.Fatalf("C24 row has %d cells", len(cells))
	}
	for i, lvl := range []string{"open", "standard", "strict", "hardened"} {
		cell := cells[3+i]
		lim := LevelLimitsFor(lvl)
		if !strings.Contains(cell, itoa(lim.TenantPerMin)+" per minute") {
			t.Errorf("%s: cell %q does not say %d per minute", lvl, cell, lim.TenantPerMin)
		}
		if lim.ThirdPartyOperatorHostsOnly != strings.Contains(cell, "operator allowlisted") {
			t.Errorf("%s: third party rule differs from %q", lvl, cell)
		}
		if lim.ExternalRecipientMaxDays == 0 != strings.Contains(cell, "external recipients refused") {
			t.Errorf("%s: external recipient rule differs from %q", lvl, cell)
		}
		if lim.ExternalRecipientMaxDays > 0 && !strings.Contains(cell, itoa(lim.ExternalRecipientMaxDays)+" d") {
			t.Errorf("%s: cell %q does not say %d d", lvl, cell, lim.ExternalRecipientMaxDays)
		}
	}
	// an unknown level is read as the strictest (fail closed)
	if LevelLimitsFor("nonsense") != LevelLimitsFor("hardened") {
		t.Error("unknown level is not the strictest")
	}
}

func TestDefaultLimitsMatchTheDesign(t *testing.T) {
	d := DefaultLimits()
	if d.TenantPerMin != 120 || d.ChannelPerMin != 30 || d.RecipientPerHour != 20 || d.MaxRecipients != 25 || d.StormThreshold != 10 || d.QueueMax != 5000 || d.RetryMax != 5 {
		t.Errorf("defaults drifted from NOTIFICATIONS 11: %+v", d)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// The SDK mirrors the closed lists (packages/sdk/src/notify.ts); a change on one side without the other fails here.
func TestSDKMirrorsTheClosedLists(t *testing.T) {
	b, err := os.ReadFile("../../../packages/sdk/src/notify.ts")
	if err != nil {
		t.Fatal(err)
	}
	ts := string(b)
	line := func(prefix string) string {
		for _, l := range strings.Split(ts, "\n") {
			if strings.HasPrefix(l, prefix) {
				return l
			}
		}
		t.Fatalf("notify.ts has no line starting %q", prefix)
		return ""
	}
	check := func(name, l string, want []string) {
		got := regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(l[strings.Index(l, "="):], -1)
		var g []string
		for _, m := range got {
			g = append(g, m[1])
		}
		if strings.Join(g, ",") != strings.Join(want, ",") {
			t.Errorf("%s: sdk %v, server %v", name, g, want)
		}
	}
	var cls, ref []string
	for _, c := range Classes {
		cls = append(cls, string(c))
	}
	for _, r := range Refusals {
		ref = append(ref, string(r))
	}
	check("classes", line("export const NOTIFY_CLASSES"), cls)
	check("protocols", line("export const NOTIFY_PROTOCOLS"), Protocols)
	check("formats", line("export const NOTIFY_FORMATS"), Formats)
	// the refusals are on one wrapped line after the declaration
	i := strings.Index(ts, "export const NOTIFY_REFUSALS")
	j := strings.Index(ts[i:], "];")
	check("refusals", ts[i:i+j], ref)
	// every template and every variable of the server exists in the SDK block
	for id, tp := range Templates {
		k := strings.Index(ts, `id: "`+id+`", class: "`+string(tp.Class)+`"`)
		if k < 0 {
			t.Errorf("template %s (class %s) is missing in the SDK", id, tp.Class)
			continue
		}
		end := strings.Index(ts[k:], "\n")
		row := ts[k : k+end]
		for v := range tp.Vars {
			if !strings.Contains(row, v+": {") {
				t.Errorf("template %s: variable %s is missing in the SDK", id, v)
			}
		}
		if n := strings.Count(row, ": { type:"); n != len(tp.Vars) {
			t.Errorf("template %s: the SDK has %d variables, the server %d", id, n, len(tp.Vars))
		}
	}
}
