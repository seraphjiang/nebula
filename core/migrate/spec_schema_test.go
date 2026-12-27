package migrate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// S-015: a config schema cannot make the server read a file (existence or content oracle).
func TestConfigSchemaCannotReadFiles(t *testing.T) {
	f := filepath.Join(t.TempDir(), "s.json")
	_ = os.WriteFile(f, []byte(`{"type":"string","description":"TOP-SECRET-CONTENT"}`), 0o600)
	err := ValidateConfig(json.RawMessage(`{"$ref":"file://`+f+`"}`), map[string]any{})
	if err == nil || strings.Contains(err.Error(), "TOP-SECRET-CONTENT") {
		t.Fatalf("%v", err)
	}
}
