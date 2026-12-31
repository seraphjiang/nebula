package hygiene

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// S-074 route coverage (QUERY-ENGINE 8): a data query reaches a connector only through datasource.Service.Query, which the query
// engine shell wraps. A package that takes the connector registry or the Connector interface, or imports a connector implementation,
// could run a query itself and skip authorization, limits, redaction and audit, so it fails here until a reviewer adds it to the list
// with the reason. The test reads imports and selector expressions (go/parser), so an import alias or a dot import does not hide it
// (R63-03).

const connectorPkg = "nebula.dev/nebula/core/server/connector"

// registryNames are the identifiers of the connector package that hold or describe the registry.
var registryNames = map[string]bool{"Default": true, "NewRegistry": true, "Registry": true, "Connector": true}

// connectorAllowlist maps a file to why it may hold the connector registry, the Connector interface or a connector implementation.
var connectorAllowlist = map[string]string{
	"core/server/datasource/service.go":   "the choke point: runs Connector.Query and Test with scope, allowlist, caps, redaction and audit",
	"core/server/datasource/exttypes.go":  "registers datasource types contributed by extension manifests into the registry; runs no query",
	"cmd/nebula/wire_vault.go":            "builds the datasource service with connector.Default and registers manifest types; runs no query",
	"cmd/nebula/wire_connectors.go":       "blank imports that register the built in connectors in init(); calls nothing",
	"core/sampledata/conn.go":             "signs sample data writes with the opensearch connector's own signer and operator gates (WriteAuth, X50.1) instead of a second copy; runs no query",
	"core/server/extsrc/s3settings.go":    "extension package store settings reuse the s3 connector's config type; not a data query",
	"core/server/extsrc/s3client.go":      "the extension package store signs its own requests with the s3 connector's client; not a data query",
	"core/server/extsrc/s3fake/s3fake.go": "test server for the package store, imports the s3 signing helpers; not a data query",
}

func connectorAccess(fset *token.FileSet, f *ast.File) []string {
	var hits []string
	local := ""
	for _, im := range f.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		name := ""
		if im.Name != nil {
			name = im.Name.Name
		}
		switch {
		case p == connectorPkg:
			switch name {
			case "_":
			case ".":
				hits = append(hits, "dot import of the connector package")
			case "":
				local = "connector"
			default:
				local = name
			}
		case strings.HasPrefix(p, connectorPkg+"/") && p != connectorPkg+"/netguard":
			hits = append(hits, "imports "+p)
		}
	}
	if local != "" {
		ast.Inspect(f, func(n ast.Node) bool {
			if se, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := se.X.(*ast.Ident); ok && id.Name == local && registryNames[se.Sel.Name] {
					hits = append(hits, "uses "+local+"."+se.Sel.Name+" at "+fset.Position(se.Pos()).String())
				}
			}
			return true
		})
	}
	return hits
}

func connectorAccessFiles(root string, files []string) map[string][]string {
	out := map[string][]string{}
	for _, rel := range files {
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			continue
		}
		if !(strings.HasPrefix(rel, "core/") || strings.HasPrefix(rel, "cmd/")) || strings.HasPrefix(rel, "core/server/connector/") || strings.HasPrefix(rel, "core/server/hygiene/") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, rel, src, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		if h := connectorAccess(fset, f); len(h) > 0 {
			out[rel] = h
		}
	}
	return out
}

func TestOnlyTheDatasourcePackageHoldsTheConnectorRegistry(t *testing.T) {
	root := repoRoot(t)
	got := connectorAccessFiles(root, trackedFiles(t, root))
	var files []string
	for f := range got {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		if _, ok := connectorAllowlist[f]; !ok {
			t.Errorf("%s takes the connector registry or a connector (%s): route data queries through the query engine or datasource.Service.Query (S-074), or add it to connectorAllowlist with a reason", f, strings.Join(got[f], "; "))
		}
	}
	for f, why := range connectorAllowlist {
		if why == "" {
			t.Errorf("%s: allowlist entry without a reason", f)
		}
		if _, ok := got[f]; !ok {
			if _, err := os.Stat(filepath.Join(root, f)); err == nil {
				t.Errorf("%s no longer takes the connector registry: remove its allowlist entry", f)
			}
		}
	}
}

func parseSrc(t *testing.T, src string) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	return connectorAccess(fset, f)
}

func TestConnectorAccessScannerSeesAliasesDotImportsAndSubpackages(t *testing.T) {
	for name, src := range map[string]string{
		"plain":       "package x\nimport \"nebula.dev/nebula/core/server/connector\"\nvar r = connector.Default\n",
		"alias":       "package x\nimport cx \"nebula.dev/nebula/core/server/connector\"\nvar r = cx.NewRegistry()\n",
		"interface":   "package x\nimport c \"nebula.dev/nebula/core/server/connector\"\nvar r c.Connector\n",
		"dot import":  "package x\nimport . \"nebula.dev/nebula/core/server/connector\"\n",
		"subpackage":  "package x\nimport \"nebula.dev/nebula/core/server/connector/opensearch\"\nvar _ = opensearch.New\n",
		"aliased sub": "package x\nimport o \"nebula.dev/nebula/core/server/connector/prometheus\"\nvar _ = o.New\n",
	} {
		if len(parseSrc(t, src)) == 0 {
			t.Errorf("%s: not found", name)
		}
	}
	for name, src := range map[string]string{
		"frames only":   "package x\nimport \"nebula.dev/nebula/core/server/connector\"\nvar f connector.Frame\n",
		"netguard":      "package x\nimport \"nebula.dev/nebula/core/server/connector/netguard\"\nvar _ = netguard.NewClient\n",
		"blank import":  "package x\nimport _ \"nebula.dev/nebula/core/server/connector\"\n",
		"name in a var": "package x\nvar connector struct{ Default int }\nvar _ = connector.Default\n",
	} {
		if h := parseSrc(t, src); len(h) != 0 {
			t.Errorf("%s: false positive %v", name, h)
		}
	}
}
