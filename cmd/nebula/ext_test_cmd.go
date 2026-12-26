package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

// `nebula ext test [dir] [flags]` runs the extension conformance set of @nebula/testkit against an extension directory.
// The checks are written in JavaScript (they drive a browser), so this command only finds Node and the kit's CLI and
// runs it with this very binary as the server under test. It never downloads anything.
func extTest(args []string, out io.Writer) error {
	cli := findTestkitCLI(args)
	if cli == "" {
		return fmt.Errorf("the extension test kit was not found. Install it next to your extension (npm install --save-dev @nebula/testkit playwright-core) or set NEBULA_TESTKIT_CLI to its bin/nebula-ext-test.mjs")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return fmt.Errorf("`nebula ext test` needs Node.js (22 or newer) on PATH: %w", err)
	}
	self, _ := os.Executable()
	cmd := exec.Command(node, append([]string{cli}, args...)...)
	cmd.Stdout, cmd.Stderr, cmd.Stdin = out, os.Stderr, nil
	cmd.Env = append(os.Environ(), "NEBULA_BIN="+self) // test the binary the user runs, unless they chose another
	if os.Getenv("NEBULA_BIN") != "" {
		cmd.Env = os.Environ()
	}
	if err := cmd.Run(); err != nil {
		if _, ok := err.(*exec.ExitError); ok {
			return fmt.Errorf("conformance checks failed")
		}
		return err
	}
	return nil
}

// findTestkitCLI looks for the kit's CLI: NEBULA_TESTKIT_CLI, then node_modules/@nebula/testkit or packages/testkit
// in the working directory and its parents (the nebula repository itself, or a project that depends on the kit).
func findTestkitCLI(args []string) string {
	if p := os.Getenv("NEBULA_TESTKIT_CLI"); p != "" {
		return p
	}
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	for d := wd; ; d = filepath.Dir(d) {
		for _, rel := range []string{"node_modules/@nebula/testkit/bin/nebula-ext-test.mjs", "packages/testkit/bin/nebula-ext-test.mjs"} {
			p := filepath.Join(d, rel)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		}
		if filepath.Dir(d) == d {
			return ""
		}
	}
}
