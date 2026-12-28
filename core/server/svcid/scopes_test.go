package svcid

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/auth"
)

// Doc test: the service scope set and the forbidden set are the ones SERVICE-IDENTITIES section 2 names, and every scope the server knows
// is classified, so a new scope cannot reach a service by accident (S-078, S-088).
func TestScopeSetsMatchTheDesignAndClassifyEveryKnownScope(t *testing.T) {
	b, err := os.ReadFile("../../../docs/SERVICE-IDENTITIES.md")
	if err != nil {
		t.Fatal(err)
	}
	var line string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "**Service scope set**") {
			line = l
		}
	}
	if line == "" {
		t.Fatal("the design has no 'Service scope set' paragraph")
	}
	i := strings.Index(line, "Never:")
	if i < 0 {
		t.Fatal("no Never list in the design")
	}
	tick := regexp.MustCompile("`([a-z:]+)`")
	names := func(s string) []string {
		var out []string
		for _, m := range tick.FindAllStringSubmatch(s, -1) {
			out = append(out, m[1])
		}
		return out
	}
	inSet := names(line[:i])
	never := names(line[i:])
	// the first mention of the set stops at the closing of the parenthesis list; the code lists must be contained and complete
	for _, s := range ServiceScopes {
		if !slices.Contains(inSet, s) {
			t.Errorf("scope %q is in code but not in the design set %v", s, inSet)
		}
	}
	for _, s := range ForbiddenScopes {
		if !slices.Contains(never, s) {
			t.Errorf("forbidden %q is in code but not in the design Never list %v", s, never)
		}
	}
	for _, s := range []string{"admin", "agent", "approve:auto", "access:admin"} {
		if !slices.Contains(ForbiddenScopes, s) {
			t.Errorf("the design forbids %q but the code does not", s)
		}
	}
	for _, k := range auth.KnownScopes {
		if !slices.Contains(ServiceScopes, k) && !slices.Contains(ForbiddenScopes, k) {
			t.Errorf("scope %q is known to the server but neither in the service scope set nor forbidden: classify it", k)
		}
		if slices.Contains(ServiceScopes, k) && slices.Contains(ForbiddenScopes, k) {
			t.Errorf("scope %q is both allowed and forbidden", k)
		}
	}
}

func TestValidateScopes(t *testing.T) {
	for _, c := range []struct {
		name   string
		scopes []string
		kind   string
		ok     bool
	}{
		{"empty", nil, "report", true},
		{"read query", []string{"read", "query"}, "report", true},
		{"dedupe", []string{"read", "read"}, "alert", true},
		{"admin", []string{"admin"}, "workflow", false},
		{"agent", []string{"agent"}, "workflow", false},
		{"approve auto", []string{"approve:auto"}, "ci", false},
		{"access admin", []string{"access:admin"}, "ci", false},
		{"unknown", []string{"root"}, "ci", false},
		{"write report", []string{"write"}, "report", false},
		{"write alert", []string{"write"}, "alert", false},
		{"write workflow", []string{"write"}, "workflow", true},
		{"write ci", []string{"run", "write"}, "ci", true},
		{"run report", []string{"run"}, "report", true},
	} {
		got, err := ValidateScopes(c.scopes, c.kind)
		if (err == nil) != c.ok {
			t.Errorf("%s: err %v", c.name, err)
		}
		if err == nil && got == nil {
			t.Errorf("%s: nil scopes", c.name)
		}
	}
	if got := intersectScopes([]string{"read", "admin", "agent"}, []string{"admin", "agent", "read"}); !slices.Equal(got, []string{"read"}) {
		t.Fatalf("a forbidden scope survived an intersection: %v", got)
	}
}

func TestNames(t *testing.T) {
	for n, ok := range map[string]bool{"nightly-report": true, "ci": false, "ab": false, "Upper": false, "svc-x": false, "svc": false, "system-jobs": false, "nebula-core": false,
		"admin": false, "a:b": false, "1abc": false, "report-1": true, strings.Repeat("a", 41): false} {
		if err := ValidName(n); (err == nil) != ok {
			t.Errorf("name %q: %v", n, err)
		}
	}
}

// the lifetime ceilings follow SECURITY-LEVELS C14 exactly (R55-01 style): code and table cannot drift
func TestLifetimeCeilingsFollowTheC14Row(t *testing.T) {
	b, err := os.ReadFile("../../../docs/SECURITY-LEVELS.md")
	if err != nil {
		t.Fatal(err)
	}
	var row string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "| C14 |") {
			row = l
		}
	}
	cells := strings.Split(row, "|")
	if len(cells) < 7 {
		t.Fatalf("C14 row: %q", row)
	}
	re := regexp.MustCompile(`up to (\d+) (year|days)`)
	for i, lvl := range []string{"open", "standard", "strict", "hardened"} {
		m := re.FindStringSubmatch(cells[3+i])
		if m == nil {
			t.Fatalf("level %s: no lifetime in %q", lvl, cells[3+i])
		}
		days := map[string]int{"year": 365, "days": 1}[m[2]]
		n := 0
		for _, c := range m[1] {
			n = n*10 + int(c-'0')
		}
		if got := LevelLifetime[lvl]; got != time.Duration(n*days)*24*time.Hour {
			t.Errorf("%s: code %v, C14 %q", lvl, got, cells[3+i])
		}
	}
	// the approval strength of the amended row (R73-03): step-up at standard and strict, four eyes at hardened
	for i, want := range []string{"", "step-up", "step-up", "four eyes"} {
		if want != "" && !strings.Contains(cells[3+i], want) {
			t.Errorf("C14 level %d no longer says %q: %q", i, want, cells[3+i])
		}
	}
}
