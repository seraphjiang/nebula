package httpapi

import (
	"mime"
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
