package shellassets

import (
	"testing"
	"testing/fstest"
)

// The embedded shell, when one is built, must carry shell.css with the marker; a build without them fails here, loudly, instead of shipping unstyled views.
func TestTheEmbeddedShellCarriesItsStylesheetAndMarker(t *testing.T) {
	f, ok := Files()
	if !ok {
		t.Skip("no shell build is embedded in this checkout (npm run build:shell)")
	}
	if err := Check(f); err != nil {
		t.Fatal(err)
	}
}

func TestACheckFailsWhenTheStylesheetOrItsMarkerIsMissing(t *testing.T) {
	good := ":root{--a:1}\n" + Marker + "\n.shell{x:y}"
	cases := map[string]fstest.MapFS{
		"no shell.css":      {"index.html": {Data: []byte("x")}},
		"no marker":         {"shell.css": {Data: []byte(":root{--a:1}\n.shell{x:y}")}},
		"no kit rules":      {"shell.css": {Data: []byte(Marker + "\n.shell{x:y}")}},
		"no shell rules":    {"shell.css": {Data: []byte(":root{--a:1}\n" + Marker + "\n")}},
		"marker misspelled": {"shell.css": {Data: []byte(":root{--a:1}\n.nb-shell-rule{}\n.shell{x:y}")}},
	}
	for name, f := range cases {
		if Check(f) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := Check(fstest.MapFS{"shell.css": {Data: []byte(good)}}); err != nil {
		t.Fatalf("a good sheet refused: %v", err)
	}
}
