package hygiene

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// G2.1: the three built in query languages (PPL, PromQL, SQL) live in core/server/query/builtin and are registered by the process. The
// router (core/server/query), the query engine and the datasource service work on the Language interface and the registry they are given,
// so they cannot depend on a grammar, and a language that ships in the binary has no special path an extension's language lacks. A
// package that imports the builtin package (by any alias, dot or blank import) in non test code fails here until a reviewer adds it with
// the reason. Test files are not scanned: a test may register the grammars to run the router over query.Default.

const grammarPkg = "nebula.dev/nebula/core/server/query/builtin"

var grammarImportAllowlist = map[string]string{
	"cmd/nebula/wire_query.go": "registers the built in languages into query.Default at process start (builtin.RegisterDefault)",
}

func grammarImports(root string, files []string) []string {
	var hits []string
	fset := token.NewFileSet()
	for _, rel := range files {
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") || strings.Contains(rel, "/testdata/") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(root, rel), nil, parser.ImportsOnly)
		if err != nil {
			continue
		}
		for _, im := range f.Imports {
			if p, _ := strconv.Unquote(im.Path.Value); p == grammarPkg || strings.HasPrefix(p, grammarPkg+"/") {
				hits = append(hits, rel)
				break
			}
		}
	}
	sort.Strings(hits)
	return hits
}

func TestOnlyTheProcessWiringImportsTheBuiltinGrammars(t *testing.T) {
	root := repoRoot(t)
	got := grammarImports(root, trackedFiles(t, root))
	seen := map[string]bool{}
	for _, f := range got {
		seen[f] = true
		if _, ok := grammarImportAllowlist[f]; !ok {
			t.Errorf("%s imports the built in query grammars: the router, the query engine and the datasource service must take languages through query.Registry (G2.1); add it to grammarImportAllowlist with a reason only if it is process wiring", f)
		}
	}
	for f, why := range grammarImportAllowlist {
		if why == "" {
			t.Errorf("%s: allowlist entry without a reason", f)
		}
		if !seen[f] {
			if _, err := os.Stat(filepath.Join(root, f)); err == nil {
				t.Errorf("%s no longer imports the builtin grammars: remove its allowlist entry (or the server starts with no languages)", f)
			} else {
				t.Errorf("%s is in grammarImportAllowlist but does not exist", f)
			}
		}
	}
}

func TestGrammarImportScannerSeesAliasBlankAndDotImports(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) string {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	files := []string{
		write("plain.go", "package a\nimport \"nebula.dev/nebula/core/server/query/builtin\"\nvar _ = builtin.Languages\n"),
		write("alias.go", "package a\nimport g \"nebula.dev/nebula/core/server/query/builtin\"\nvar _ = g.Languages\n"),
		write("blank.go", "package a\nimport _ \"nebula.dev/nebula/core/server/query/builtin\"\n"),
		write("dot.go", "package a\nimport . \"nebula.dev/nebula/core/server/query/builtin\"\n"),
		write("clean.go", "package a\nimport \"nebula.dev/nebula/core/server/query\"\nvar _ = query.Default\n"),
		write("plain_test.go", "package a\nimport \"nebula.dev/nebula/core/server/query/builtin\"\n"),
	}
	got := grammarImports(dir, files)
	if strings.Join(got, ",") != "alias.go,blank.go,dot.go,plain.go" {
		t.Fatalf("got %v", got)
	}
}
