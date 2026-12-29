package notify

import (
	"encoding/json"
	"os"
	"testing"
)

// The hosts a channel type may and may not name are listed once, in packages/testkit/test/fixtures/notify-hosts.json, and read by the SDK
// kit (conformNotify, hostProblem) and here, so the kit that tells an author "this is refused" cannot drift from the rule the core applies.
func TestSharedHostFixtures(t *testing.T) {
	b, err := os.ReadFile("../../../packages/testkit/test/fixtures/notify-hosts.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct{ Valid, Invalid []string }
	if err := json.Unmarshal(b, &f); err != nil || len(f.Valid) == 0 || len(f.Invalid) == 0 {
		t.Fatalf("%v", err)
	}
	for _, h := range f.Valid {
		if err := ValidHost(h); err != nil {
			t.Errorf("%q should be valid: %v", h, err)
		}
	}
	for _, h := range f.Invalid {
		if err := ValidHost(h); err == nil {
			t.Errorf("%q should be refused", h)
		}
	}
}
