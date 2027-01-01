package manifest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// navRaw builds a manifest with n nav entries whose strings have the given lengths.
func navRaw(n, title, section, route, id int) string {
	var es []string
	for i := 0; i < n; i++ {
		es = append(es, fmt.Sprintf(`{"id":"%s%d","title":"%s","section":"%s","route":"/%s%d"}`,
			strings.Repeat("i", id), i, strings.Repeat("t", title), strings.Repeat("s", section), strings.Repeat("r", route), i))
	}
	return `{"id":"acme.navcap","version":"1.0.0","engines":{"nebula":"^0.1.0"},"contributes":{"nav":[` + strings.Join(es, ",") + `]}}`
}

// R197-01: the nav of a manifest is capped (count and string lengths) and every manifest has a size limit.
func TestNavCapsAtInstall(t *testing.T) {
	if _, err := Parse([]byte(navRaw(MaxNavEntries, 100, 50, 100, 30))); err != nil {
		t.Fatalf("at the caps: %v", err)
	}
	for name, raw := range map[string]string{
		"count":   navRaw(MaxNavEntries+1, 10, 10, 10, 5),
		"title":   navRaw(1, 121, 10, 10, 5),
		"section": navRaw(1, 10, 61, 10, 5),
		"route":   navRaw(1, 10, 10, 200, 5),
		"id":      navRaw(1, 10, 10, 10, 65),
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("%s over the cap was accepted", name)
		}
	}
	// the probe of the review: 5,000 entries with 2,000-character titles
	if _, err := Parse([]byte(navRaw(5000, 2000, 500, 10, 5))); err == nil {
		t.Error("the 12 MB probe manifest was accepted")
	}
	big := `{"id":"acme.big","version":"1.0.0","engines":{"nebula":"^0.1.0"},"description":"` + strings.Repeat("x", MaxManifestBytes) + `"}`
	if _, err := Parse([]byte(big)); err == nil || !strings.Contains(err.Error(), "KB") {
		t.Errorf("an oversize manifest of any kind: %v", err)
	}
}

// An installed manifest over the caps still loads (lenient reader): entries are skipped or clipped, and the result is what the shell is sent.
func TestNavCapsLenientKeepsLoading(t *testing.T) {
	m, err := ParseLenient([]byte(navRaw(5000, 2000, 500, 10, 5)))
	if err != nil {
		t.Fatalf("lenient: %v", err)
	}
	var back struct {
		Contributes struct {
			Nav []struct {
				Title string `json:"title"`
			} `json:"nav"`
		} `json:"contributes"`
	}
	if err := json.Unmarshal(m.Raw, &back); err != nil || len(back.Contributes.Nav) != MaxNavEntries {
		t.Fatalf("Raw (sent to the shell) not repaired: %v %d", err, len(back.Contributes.Nav))
	}
	if n := len([]rune(back.Contributes.Nav[0].Title)); n > 120 {
		t.Errorf("title not clipped: %d", n)
	}
	if len(m.Raw) > MaxManifestBytes {
		t.Errorf("Raw is %d bytes", len(m.Raw))
	}
}

// Every first-party manifest passes the strict reader with the new caps.
func TestFirstPartyManifestsFitTheCaps(t *testing.T) {
	files, _ := filepath.Glob("../../../extensions/*/nebula.json")
	if len(files) == 0 {
		t.Fatal("no first-party manifests found")
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(raw); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}
