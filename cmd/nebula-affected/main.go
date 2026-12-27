// nebula-affected maps changed files to the build targets of the repository dependency graph (core/dev/graph) and prints
// the result as JSON. The test runner (scripts/test.mjs --changed, docs/TEST-RUNNER.md) uses it to pick the affected test groups.
//
//	git diff --name-only main... | go run ./cmd/nebula-affected [-root .]
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"nebula.dev/nebula/core/dev/graph"
)

func main() {
	root := flag.String("root", ".", "repository root")
	flag.Parse()
	targets, ignore, err := graph.DefaultTargets(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	g, err := graph.New(*root, targets, ignore)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var changed []string
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		if p := strings.TrimSpace(sc.Text()); p != "" {
			changed = append(changed, p)
		}
	}
	c := g.Classify(changed)
	out := map[string][]string{"direct": nz(c.Direct), "affected": nz(c.Affected), "ignored": nz(c.Ignored), "unmatched": nz(c.Unmatched)}
	_ = json.NewEncoder(os.Stdout).Encode(out)
}

func nz(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
