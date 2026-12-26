package semver

import (
	"encoding/json"
	"os"
	"testing"
)

type cases struct {
	Satisfies   [][3]any `json:"satisfies"`
	Compare     [][3]any `json:"compare"`
	BadVersions []string `json:"badVersions"`
	BadRanges   []string `json:"badRanges"`
}

func load(t *testing.T) cases {
	b, err := os.ReadFile("../../../tests/unit/fixtures/semver-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c cases
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSatisfies(t *testing.T) {
	for _, c := range load(t).Satisfies {
		v, r, want := c[0].(string), c[1].(string), c[2].(bool)
		got, err := Satisfies(v, r)
		if err != nil {
			t.Errorf("Satisfies(%q, %q): %v", v, r, err)
			continue
		}
		if got != want {
			t.Errorf("Satisfies(%q, %q) = %v, want %v", v, r, got, want)
		}
	}
}

func TestCompare(t *testing.T) {
	for _, c := range load(t).Compare {
		a, b, want := c[0].(string), c[1].(string), int(c[2].(float64))
		if got := CompareStrings(a, b); got != want {
			t.Errorf("Compare(%q, %q) = %d, want %d", a, b, got, want)
		}
	}
}

func TestBadInput(t *testing.T) {
	cs := load(t)
	for _, v := range cs.BadVersions {
		if _, err := Parse(v); err == nil {
			t.Errorf("Parse(%q) should fail", v)
		}
	}
	for _, r := range cs.BadRanges {
		if _, err := ParseRange(r); err == nil {
			t.Errorf("ParseRange(%q) should fail", r)
		}
	}
}
