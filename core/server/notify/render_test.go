package notify

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/redact"
)

// NTF-S3: injection strings never survive a profile in a form that acts on the target.
func TestEscapeProfilesNeutralizeInjection(t *testing.T) {
	bad := []string{"line\r\nBcc: evil@example.com", "<script>alert(1)</script>", "[click](javascript:alert(1))", "@channel look", "<!channel> now", "hello\u202eevil", "zero\u200bwidth", "a\x00b", strings.Repeat("x", 50)}
	for _, f := range []string{"text", "markdown-lite", "html-email", "json"} {
		for _, in := range bad {
			out := Escape(f, in)
			if strings.ContainsAny(out, "\r\n\x00\u202e\u200b") {
				t.Errorf("%s %q: control characters survived: %q", f, in, out)
			}
			switch f {
			case "html-email":
				if strings.ContainsAny(out, "<>") {
					t.Errorf("html-email %q: markup survived: %q", in, out)
				}
			case "markdown-lite":
				if strings.Contains(out, "](") || strings.Contains(strings.ToLower(out), "javascript:") || strings.Contains(out, "<") || regexpMention(out) {
					t.Errorf("markdown-lite %q: %q", in, out)
				}
			}
		}
	}
	if got := Escape("text", "a  b\tc\nd"); got != "a b c d" {
		t.Errorf("text collapse: %q", got)
	}
}

func regexpMention(s string) bool { return mentionRe.MatchString(s) }

func TestBodyIsBuiltByASerializerAndLinkComesFromCore(t *testing.T) {
	ct := ChannelType{ID: "x", Protocol: "http-post", ContentType: "application/json", Format: "markdown-lite", BodyMap: map[string]string{"text": "{{title}} {{link}}", "k": "{{state}}"}, MaxBody: 4096}
	p := Pipeline{Redact: redact.NewEngine(redact.Options{}), Origin: "https://nebula.example/"}
	r, err := p.Render(ct, "alert.group", map[string]any{"rule": `Evil "quote" @here [x](http://a)`, "state": "firing", "count": 1, "link": "/alerting/g?x=1"}, "nd_1", "A", "k", "2026-12-28T10:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]string
	if err := json.Unmarshal(r.Body, &m); err != nil {
		t.Fatalf("not JSON: %s", r.Body)
	}
	if !strings.HasSuffix(m["text"], "https://nebula.example/alerting/g?x=1") || strings.Contains(m["text"], "@here") && !strings.Contains(m["text"], "\u2024") {
		t.Errorf("text %q", m["text"])
	}
	if r.BodyHash == "" || len(r.BodyHash) != 64 {
		t.Error("no body hash")
	}
	// size limit
	ct.MaxBody = 20
	if _, err := p.Render(ct, "alert.group", map[string]any{"rule": "x", "state": "firing", "count": 1, "link": "/a"}, "nd_1", "A", "k", "2026-12-28T10:00:00Z"); err == nil {
		t.Error("a body over the channel limit was accepted")
	}
	// a variable that holds a slot is not filled again
	ct.MaxBody = 4096
	r, _ = p.Render(ct, "alert.group", map[string]any{"rule": "{{state}}", "state": "firing", "count": 1, "link": "/a"}, "nd_1", "A", "k", "2026-12-28T10:00:00Z")
	_ = json.Unmarshal(r.Body, &m)
	if !strings.Contains(m["text"], "{{state}}") && !strings.Contains(m["text"], "state") {
		t.Errorf("slot text: %q", m["text"])
	}
}

func TestNotifyRedactionSinkKeepsTheCredentialFloor(t *testing.T) {
	e := redact.NewEngine(redact.Options{})
	out, rep := e.Apply(context.Background(), redact.SinkNotify, "token Bearer abcdefghijklmnopqrstuvwxyz0123456789 and AKIAIOSFODNN7EXAMPLE and https://u:pw@host.example/x")
	s, _ := out.(string)
	if strings.Contains(s, "abcdefghijklmnop") || strings.Contains(s, "AKIAIOSFODNN7EXAMPLE") || strings.Contains(s, "pw@") || rep.Total() == 0 {
		t.Fatalf("floor: %q (%d)", s, rep.Total())
	}
	if long, _ := e.Apply(context.Background(), redact.SinkNotify, strings.Repeat("a b ", 400)); len(long.(string)) > 600 {
		t.Errorf("a message value is capped (%d)", len(long.(string)))
	}
}
