package hygiene

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// S-074 route coverage (QUERY-ENGINE 8): a data query reaches a connector only through datasource.Service.Query, which the query
// engine shell wraps. A new package that takes the connector registry or the Connector interface could call Query itself and skip
// authorization, limits, redaction and audit, so it fails here until a reviewer adds it to the list with the reason.
var connectorAccess = regexp.MustCompile(`\bconnector\.(Default|NewRegistry|Registry|Connector)\b`)

// connectorAllowlist maps a file to why it may hold the connector registry or the Connector interface.
var connectorAllowlist = map[string]string{
	"core/server/datasource/service.go":  "the choke point: runs Connector.Query and Test with scope, allowlist, caps, redaction and audit",
	"core/server/datasource/exttypes.go": "registers datasource types contributed by extension manifests into the registry; runs no query",
	"cmd/nebula/wire_vault.go":           "builds the datasource service with connector.Default and registers manifest types; runs no query",
}

func connectorAccessFiles(root string, files []string, read func(string) ([]byte, error)) []string {
	var out []string
	for _, f := range files {
		if !strings.HasSuffix(f, ".go") || strings.HasSuffix(f, "_test.go") {
			continue
		}
		if !(strings.HasPrefix(f, "core/") || strings.HasPrefix(f, "cmd/")) || strings.HasPrefix(f, "core/server/connector/") || strings.HasPrefix(f, "core/server/hygiene/") {
			continue
		}
		b, err := read(filepath.Join(root, f))
		if err != nil {
			continue
		}
		if connectorAccess.Match(b) {
			out = append(out, f)
		}
	}
	return out
}

func TestOnlyTheDatasourcePackageHoldsTheConnectorRegistry(t *testing.T) {
	root := repoRoot(t)
	got := connectorAccessFiles(root, trackedFiles(t, root), os.ReadFile)
	for _, f := range got {
		if _, ok := connectorAllowlist[f]; !ok {
			t.Errorf("%s uses the connector registry or interface: route data queries through the query engine or datasource.Service.Query (S-074), or add it to connectorAllowlist with a reason", f)
		}
	}
	for f, why := range connectorAllowlist {
		if why == "" {
			t.Errorf("%s: allowlist entry without a reason", f)
		}
		found := false
		for _, g := range got {
			found = found || g == f
		}
		if !found {
			t.Errorf("%s no longer uses the connector registry: remove its allowlist entry", f)
		}
	}
}

func TestConnectorAccessScannerFindsANewCaller(t *testing.T) {
	read := func(p string) ([]byte, error) {
		return []byte("package x\nvar r = connector.Default\n"), nil
	}
	got := connectorAccessFiles("/r", []string{"core/server/newthing/x.go", "core/server/newthing/x_test.go", "core/server/connector/opensearch/y.go", "docs/a.md"}, read)
	if len(got) != 1 || got[0] != "core/server/newthing/x.go" {
		t.Fatalf("%v", got)
	}
}
