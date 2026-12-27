package schemasafe

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func compile(t *testing.T, raw string) error {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader([]byte(raw)))
	if err != nil {
		t.Fatal(err)
	}
	c := NewCompiler()
	if err := c.AddResource("nebula://t.json", doc); err != nil {
		return err
	}
	_, err = c.Compile("nebula://t.json")
	return err
}

func TestExternalReferencesAreDeniedWithoutAnOracle(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret-file.json")
	if err := os.WriteFile(secret, []byte(`{"type":"string","description":"TOP-SECRET-CONTENT"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{
		"file ref":        `{"$ref":"file://` + secret + `"}`,
		"missing file":    `{"$ref":"file:///no/such/file/anywhere.json"}`,
		"http ref":        `{"$ref":"http://127.0.0.1:1/x.json"}`,
		"https ref":       `{"properties":{"a":{"$ref":"https://example.invalid/s.json"}}}`,
		"another nebula":  `{"$ref":"nebula://other.json"}`,
		"$id moves base":  `{"$id":"file://` + filepath.Dir(secret) + `/","$ref":"secret-file.json"}`,
		"custom $schema":  `{"$schema":"file://` + secret + `","type":"object"}`,
		"http $schema":    `{"$schema":"http://127.0.0.1:1/meta.json","type":"object"}`,
		"relative to doc": `{"$ref":"other.json"}`,
	} {
		err := compile(t, raw)
		if err == nil {
			t.Errorf("%s: compiled", name)
			continue
		}
		msg := err.Error()
		if strings.Contains(msg, "TOP-SECRET-CONTENT") {
			t.Errorf("%s: the file was read: %s", name, msg)
		}
		if strings.Contains(msg, "no such file") || strings.Contains(msg, "connection refused") || strings.Contains(msg, "lookup") {
			t.Errorf("%s: error is an existence oracle: %s", name, msg)
		}
	}
	// local references still work
	if err := compile(t, `{"$defs":{"s":{"type":"string"}},"properties":{"a":{"$ref":"#/$defs/s"}}}`); err != nil {
		t.Fatalf("local $defs: %v", err)
	}
	// and so does a $schema naming a built-in draft
	if err := compile(t, `{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object"}`); err != nil {
		t.Fatalf("builtin meta schema: %v", err)
	}
}

// Every compiler in the repository must come from NewCompiler. A new jsonschema.NewCompiler() call outside this package
// would bring back the file: and http: loader (S-015).
func TestNoOtherCompilerIsCreated(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(here), "..", "..")
	var bad []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", ".git", "dist", "worktrees", "schemasafe":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, _ := os.ReadFile(p)
		if bytes.Contains(b, []byte("jsonschema.NewCompiler(")) {
			bad = append(bad, p)
		}
		return nil
	})
	if len(bad) > 0 {
		t.Fatalf("use schemasafe.NewCompiler (deny-all loader) in: %v", bad)
	}
	_ = json.Marshal
}
