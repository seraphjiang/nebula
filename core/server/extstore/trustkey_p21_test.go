package extstore

import (
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/sign"
)

// X25.p21-1: the two-line .pub file `nebula ext keygen` writes is accepted as pasted (also with CRLF line ends and no final newline); a refusal is a plain sentence with a full stop.
func TestAddTrustedKeyAcceptsTheWholePubFile(t *testing.T) {
	h := newHarness(t)
	_, pk, _ := sign.GenerateKey()
	for name, in := range map[string]string{
		"two lines":        pk.File(),
		"crlf":             strings.ReplaceAll(pk.File(), "\n", "\r\n"),
		"no final newline": strings.TrimSuffix(pk.File(), "\n"),
		"second line only": pk.String(),
	} {
		k, err := h.svc.AddTrustedKey(adminCtx("A", "alice"), in, name, true)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if k.KeyID != pk.ID.String() {
			t.Fatalf("%s: key id %s", name, k.KeyID)
		}
	}
	_, err := h.svc.AddTrustedKey(adminCtx("A", "alice"), "untrusted comment: x\nnot base64 at all", "x", true)
	if err == nil {
		t.Fatal("garbage must be refused")
	}
	msg := err.Error()
	if !strings.Contains(msg, "That is not a minisign public key.") || strings.Contains(msg, "publicKey") {
		t.Fatalf("the refusal must be a plain sentence: %q", msg)
	}
}
