package httpapi

import (
	"encoding/json"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// X30.4: help tours are same-origin media. The page may load media only from its own origin (never a remote video or a data: URL), and the
// two file types of a tour have a fixed type, not whatever the host's type table or sniffing says.
func TestHelpMediaIsSameOriginOnly(t *testing.T) {
	if !strings.Contains(shellCSP, "media-src 'self';") {
		t.Fatalf("the shell CSP must allow media from 'self' only: %s", shellCSP)
	}
	for _, d := range strings.Split(shellCSP, ";") {
		d = strings.TrimSpace(d)
		if strings.HasPrefix(d, "media-src") && d != "media-src 'self'" {
			t.Fatalf("media-src must be exactly 'self', got %q", d)
		}
	}
	if !strings.Contains(shellCSP, "frame-src 'none'") || !strings.Contains(shellCSP, "object-src 'none'") {
		t.Fatalf("no frames or plug-ins for embeds: %s", shellCSP)
	}
}

func TestHelpMediaTypes(t *testing.T) {
	for ext, want := range map[string]string{".webm": "video/webm", ".vtt": "text/vtt"} {
		if got := mime.TypeByExtension(ext); !strings.HasPrefix(got, want) {
			t.Errorf("%s is served as %q, want %s", ext, got, want)
		}
	}
}

// R45-02: .webm reaches a native decoder, so /ext/ serves it only for first-party extensions (nebula. id, coreExtension, trusted
// provenance). Text media (.vtt, .md) stay available to every extension. The help extension (first-party) keeps working.
func TestWebmOnlyFromFirstPartyExtensions(t *testing.T) {
	e := newEnvWith(t, "", func(dir string) {
		mkExt(t, dir, "core", `{"id":"nebula.vid","name":"Vid","version":"1.0.0","coreExtension":true,"engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"}}`)
		mkExt(t, dir, "fake", `{"id":"nebula.fake","name":"Fake","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"}}`)
		for _, d := range []string{"plain", "core", "fake"} {
			for n, b := range map[string]string{"v.webm": "\x1a\x45\xdf\xa3", "c.vtt": "WEBVTT", "h.md": "# hi"} {
				if err := os.WriteFile(filepath.Join(dir, d, "web", n), []byte(b), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
	})
	for _, id := range []string{"t.plain", "nebula.vid", "nebula.fake"} {
		e.install("admin-a", id)
	}
	e.want(e.do("GET", "/ext/nebula.vid/1.0.0/web/v.webm", "admin-a", nil), 200, "")
	e.want(e.do("GET", "/ext/t.plain/1.0.0/web/v.webm", "admin-a", nil), 404, "not_found")
	e.want(e.do("GET", "/ext/nebula.fake/1.0.0/web/v.webm", "admin-a", nil), 404, "not_found") // the id alone is not a claim to first-party
	for _, p := range []string{"/ext/t.plain/1.0.0/web/c.vtt", "/ext/t.plain/1.0.0/web/h.md"} {
		e.want(e.do("GET", p, "admin-a", nil), 200, "")
	}
	// the boot payload tells the shell which extensions are first-party (R45-01); only the verdict, from provenance
	var boot struct {
		Extensions []struct {
			ID         string `json:"id"`
			FirstParty bool   `json:"firstParty"`
			Reserved   bool   `json:"reserved"`
		} `json:"extensions"`
	}
	r := e.do("GET", "/v1/boot", "admin-a", nil)
	e.want(r, 200, "")
	if err := json.Unmarshal(r.Raw, &boot); err != nil {
		t.Fatal(err)
	}
	got, reserved := map[string]bool{}, map[string]bool{}
	for _, x := range boot.Extensions {
		got[x.ID], reserved[x.ID] = x.FirstParty, x.Reserved
	}
	// R188-02: the server's reserved verdict: a reserved id from the operator's catalog (no coreExtension claim needed), never a plain id
	if !reserved["nebula.vid"] || !reserved["nebula.fake"] || reserved["t.plain"] {
		t.Errorf("boot reserved = %v", reserved)
	}
	if !got["nebula.vid"] || got["nebula.fake"] || got["t.plain"] {
		t.Errorf("boot firstParty = %v", got)
	}
}
