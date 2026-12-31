package manifest

import (
	"strings"
	"testing"
)

func idRaw(id string) string {
	return `{"id":"` + id + `","version":"1.0.0","engines":{"nebula":"^0.1.0"}}`
}

// longID is an id of exactly n characters in the allowed alphabet.
func longID(n int) string { return "acme." + strings.Repeat("a", n-5) }

// R177-02b: a new install is refused over 80 characters (Parse, hence install, upload and the registry), an id of exactly 80 is fine, and what is
// installed under a longer id still loads (the lenient reader and Scan), with a warning entry that is not a drop.
func TestExtensionIDIsCappedAtInstallAndLongInstalledOnesStillLoad(t *testing.T) {
	if _, err := Parse([]byte(idRaw(longID(MaxExtensionIDLen)))); err != nil {
		t.Fatalf("80 characters: %v", err)
	}
	_, err := Parse([]byte(idRaw(longID(MaxExtensionIDLen + 1))))
	if err == nil || !strings.Contains(err.Error(), "limit is 80") {
		t.Fatalf("81 characters: %v", err)
	}
	if _, err := Parse([]byte(idRaw(longID(500)))); err == nil {
		t.Fatal("500 characters accepted")
	}
	if _, err := ParseLenient([]byte(idRaw(longID(500)))); err != nil {
		t.Fatalf("an installed long id must load leniently: %v", err)
	}
	dir := t.TempDir()
	long := longID(120)
	writeExt(t, dir, "long", idRaw(long))
	writeExt(t, dir, "ok", idRaw("acme.fine"))
	cat, errs := Scan(dir)
	if len(errs) != 0 {
		t.Fatalf("scan errors: %v", errs)
	}
	if _, ok := cat.Get(long); !ok {
		t.Fatal("the long id was dropped from the catalog")
	}
	var warn []Dropped
	for _, d := range cat.Dropped() {
		warn = append(warn, d)
	}
	if len(warn) != 1 || !warn[0].Loaded || warn[0].ID != long || warn[0].Category != "id-length" || !warn[0].Local || warn[0].Duplicate {
		t.Fatalf("one warning for the long id, none for the ordinary one: %+v", warn)
	}
}
