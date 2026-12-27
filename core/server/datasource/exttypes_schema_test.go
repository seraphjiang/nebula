package datasource

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// S-015: an extension-declared connector schema cannot make the server read a file or call a URL.
func TestExtensionTypeSchemaCannotReadFiles(t *testing.T) {
	f := filepath.Join(t.TempDir(), "s.json")
	_ = os.WriteFile(f, []byte(`{"type":"string","description":"TOP-SECRET-CONTENT"}`), 0o600)
	for _, ref := range []string{"file://" + f, "file:///no/such/file.json", "http://127.0.0.1:1/x.json"} {
		err := compileSchema(json.RawMessage(`{"$ref":"` + ref + `"}`))
		if err == nil || strings.Contains(err.Error(), "TOP-SECRET-CONTENT") || strings.Contains(err.Error(), "no such file") {
			t.Fatalf("%s: %v", ref, err)
		}
	}
}
