package graph

import (
	"os"
	"path/filepath"
	"sort"
)

// Targets for this repository. Extensions are discovered from extensions/*/nebula.json so adding one needs no edit here.
//
//	api/** and schema/**       embedded into the server (go:embed), so they rebuild it
//	packages/testkit            test kit only: not part of any build, ignored
//	packages/sdk, packages/ui   shared packages: rebuild them, then only TYPE-CHECK extensions (their bundles keep
//	                            working because the SDK is supplied by the core at runtime through the import map)
//	extensions/<id>/web/**      rebuild only that extension and hot-swap it
//	extensions/<id>/server/**   rebuild only its WASM module and swap it in the runtime
//	extensions/<id>/nebula.json validate and refresh the boot payload
func DefaultTargets(root string) ([]Target, []string, error) {
	goSrc := []string{"go.mod", "go.sum", "cmd/**", "core/server/**", "core/provision/**", "core/secscan/**", "core/schemasafe/**", "core/migrate/**", "core/sampledata/**", "templates/**", "api/**", "schema/**", "!**/*_test.go", "!**/testdata/**"}
	ts := []Target{
		{ID: "contract", Kind: Check, Action: "contract-test",
			Inputs: []string{"api/**", "schema/**", "tests/contract/**", "extensions/*/nebula.json", "packages/sdk/src/**"}},
		{ID: "server", Action: "go-build", Args: []string{"./cmd/nebula"}, Outputs: []string{"bin/nebula"},
			Inputs: goSrc, Reaction: "restart-server"},
		// the supervisor is part of the same binary but cannot restart itself: it asks the user to
		{ID: "supervisor", Action: "go-check", Args: []string{"./cmd/nebula"},
			Inputs: []string{"core/dev/**", "!**/*_test.go"}, Reaction: "restart-supervisor"},
		{ID: "sdk", Action: "esbuild-package", Outputs: []string{"dist/sdk"},
			Inputs: []string{"packages/sdk/**", "!packages/sdk/**/*.test.*"}, Reaction: "reload-shell"},
		{ID: "ui", Action: "esbuild-package", Outputs: []string{"dist/ui"}, Deps: []string{"sdk"},
			Inputs: []string{"packages/ui/**", "!packages/ui/**/*.test.*"}, Reaction: "reload-shell"},
		{ID: "shell", Action: "esbuild-shell", Outputs: []string{"dist/shell"}, Deps: []string{"sdk", "ui"},
			Inputs: []string{"shell/**", "scripts/build.mjs", "!shell/**/*.test.*"}, Reaction: "reload-shell"},
	}
	dirs, err := os.ReadDir(filepath.Join(root, "extensions"))
	if err != nil && !os.IsNotExist(err) {
		return nil, nil, err
	}
	var names []string
	for _, d := range dirs {
		if d.IsDir() {
			if _, err := os.Stat(filepath.Join(root, "extensions", d.Name(), "nebula.json")); err == nil {
				names = append(names, d.Name())
			}
		}
	}
	sort.Strings(names)
	for _, n := range names {
		dir := "extensions/" + n
		ts = append(ts,
			Target{ID: "ext:" + n + ":web", Action: "esbuild-ext", Args: []string{dir}, Outputs: []string{dir + "/web/index.js"},
				Inputs: []string{dir + "/web/**", dir + "/templates/**", "extensions/_shared/**", dir + "/package.json", dir + "/tsconfig.json", "scripts/build.mjs", "!" + dir + "/web/index.js", "!" + dir + "/web/index.css", "!" + dir + "/web/**/*.test.*"}, Reaction: "hot-swap-extension"},
			Target{ID: "ext:" + n + ":types", Kind: Check, Action: "tsc-ext", Args: []string{dir}, Deps: []string{"sdk", "ui"},
				Inputs: []string{dir + "/web/**", dir + "/templates/**", "extensions/_shared/**", dir + "/tsconfig.json", "!" + dir + "/web/index.js", "!" + dir + "/web/index.css"}},
			Target{ID: "ext:" + n + ":wasm", Action: "build-wasm", Args: []string{dir}, Outputs: []string{dir + "/dist/server/ext.wasm"},
				Inputs: []string{dir + "/server/**"}, Reaction: "swap-wasm"},
			Target{ID: "ext:" + n + ":manifest", Kind: Check, Action: "validate-manifest", Args: []string{dir},
				Inputs: []string{dir + "/nebula.json"}, Reaction: "refresh-boot"},
		)
	}
	ignore := []string{"docs/**", "advisories/**", "**/*.md", "tests/**", "packages/testkit/**", "README.md", "NOTICE", ".gitignore", "package.json", "package-lock.json",
		"deploy/**", "iac/**", "LICENSE", "VERSION", "tsconfig.ext.json", "extensions/*/web/index.js", "extensions/*/web/index.css", "Dockerfile", ".dockerignore", "docker-compose.yml", "Makefile", ".github/**", "scripts/ci/**", "scripts/test.mjs", "scripts/fuzz.mjs", "scripts/test-runner/**", "scripts/security-*.mjs", "security/**", "scripts/devdata.sh", "scripts/predeploy-smoke.sh", "scripts/record-size.sh", "scripts/record-tours.mjs", "scripts/record-diagrams.mjs", "scripts/diagrams-live.mjs", "scripts/lib/diagrams-live.mjs", "scripts/lib/tour*.mjs", "scripts/lib/esbuild-check.mjs", "scripts/subset-font.*", "extensions/help/tours/**", "skills/**", "scripts/size-backfill.mjs", "scripts/ux-shots.mjs", "scripts/ux-capture.mjs", "scripts/version.mjs", "scripts/authz-audit.mjs", "scripts/drill/**", "scripts/drill.mjs", "scripts/drill-*.mjs", "scripts/ux-metrics.mjs", "scripts/ux-fixtures.mjs", "scripts/lib/ux-*.mjs", "scripts/ux-compare-grafana.mjs", "reports/**", "site/**", "prev/**", "coverage.out", "perf-results.json", "compare.json", ".git", "node_modules", "**/.gitkeep", "**/*_test.go", "**/testdata/**", "**/*.test.*", "**/*.spec.*", ".claude/**", ".superpowers/**", "extensions/viz-*/fixtures/**", "extensions/viz-*/gen-manifest.mjs", "extensions/viz-*/pack.json", "extensions/viz-*/test/**"}
	return ts, ignore, nil
}

// Default builds the graph for a repository checkout.
func Default(root string) (*Graph, error) {
	ts, ig, err := DefaultTargets(root)
	if err != nil {
		return nil, err
	}
	return New(root, ts, ig)
}
