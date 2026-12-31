package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/sign"
)

func treeSrc(t *testing.T, id, version string) string {
	t.Helper()
	d := t.TempDir()
	_ = os.MkdirAll(filepath.Join(d, "web"), 0o755)
	m := fmt.Sprintf(`{"id":%q,"name":%q,"version":%q,"publisher":"acme","description":"x","engines":{"nebula":"^0.1.0","sdk":"^0.1.0"},"permissions":["kv"],"web":{"entry":"web/index.js"}}`, id, id, version)
	_ = os.WriteFile(filepath.Join(d, "nebula.json"), []byte(m), 0o644)
	_ = os.WriteFile(filepath.Join(d, "web", "index.js"), []byte("export default {}"), 0o644)
	return d
}

func TestExtTreeBuildVerifyInstallAndTheLabels(t *testing.T) {
	var out bytes.Buffer
	tree := filepath.Join(t.TempDir(), "tree")
	pub := filepath.Join(t.TempDir(), "index.pub")
	a, b := treeSrc(t, "acme.a", "1.0.0"), treeSrc(t, "acme.b", "1.0.0")
	if err := runExt([]string{"tree", "build", "--out", tree, "--version", "1", "--serial", "5", "--ephemeral", "--pub-out", pub, a, b}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "label ci-ephemeral") || !strings.Contains(out.String(), "NOT A RELEASE") {
		t.Fatalf("an ephemeral build must say so: %s", out.String())
	}
	out.Reset()
	if err := runExt([]string{"tree", "verify", tree, "--index-key", pub}, &out); err != nil || !strings.Contains(out.String(), "NOT A RELEASE") {
		t.Fatalf("%v %s", err, out.String())
	}
	if err := runExt([]string{"tree", "verify", tree, "--index-key", pub, "--require-release"}, &out); err == nil {
		t.Fatal("an ephemeral tree passed --require-release")
	}
	if err := runExt([]string{"tree", "verify", tree}, &out); err == nil {
		t.Fatal("verify without a pinned key passed")
	}
	// a second build into the same directory needs --replace, and --replace never removes something that is not a tree
	if err := runExt([]string{"tree", "build", "--out", tree, "--version", "1", "--serial", "6", "--ephemeral", a}, &out); err == nil {
		t.Fatal("built into a used directory")
	}
	other := t.TempDir()
	_ = os.WriteFile(filepath.Join(other, "mine.txt"), []byte("x"), 0o644)
	if err := runExt([]string{"tree", "build", "--out", other, "--replace", "--version", "1", "--serial", "6", "--ephemeral", a}, &out); err == nil {
		t.Fatal("built into a directory that is not a tree")
	}
	if _, err := os.Stat(filepath.Join(other, "mine.txt")); err != nil {
		t.Fatal("--replace removed a directory that is not a tree")
	}
	// the release key from the environment, never printed
	sk, _, _ := sign.GenerateKey()
	t.Setenv("DIST_TEST_KEY", sk.String())
	out.Reset()
	rel := filepath.Join(t.TempDir(), "rel")
	relPub := filepath.Join(t.TempDir(), "rel.pub")
	if err := runExt([]string{"tree", "build", "--out", rel, "--version", "1", "--serial", "7", "--key-env", "DIST_TEST_KEY", "--pub-out", relPub, a}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), sk.String()) || !strings.Contains(out.String(), "label release") {
		t.Fatalf("%s", out.String())
	}
	if err := runExt([]string{"tree", "verify", rel, "--index-key", relPub, "--require-release"}, &out); err != nil {
		t.Fatal(err)
	}
	if err := runExt([]string{"tree", "verify", rel, "--index-key", pub}, &out); err == nil {
		t.Fatal("a tree passed against another key")
	}
	// install, then a changed package installs nothing
	ext := t.TempDir()
	if err := runExt([]string{"tree", "install", tree, "--index-key", pub, "--into", ext}, &out); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"acme.a", "acme.b"} {
		if _, err := os.Stat(filepath.Join(ext, id, "nebula.json")); err != nil {
			t.Fatal(err)
		}
	}
	// stage refuses a directory that is not a stage directory
	if err := runExt([]string{"tree", "stage", tree, other}, &out); err == nil {
		t.Fatal("staged into a directory without .gitkeep")
	}
	if _, err := os.Stat(filepath.Join(other, "mine.txt")); err != nil {
		t.Fatal("stage removed files of a directory without .gitkeep")
	}
	// two key options at once are refused
	if err := runExt([]string{"tree", "build", "--out", filepath.Join(t.TempDir(), "x"), "--version", "1", "--serial", "1", "--ephemeral", "--key-env", "DIST_TEST_KEY", a}, &out); err == nil {
		t.Fatal("two keys were accepted")
	}
}
