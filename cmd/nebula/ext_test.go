package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func extSrc(t *testing.T) string {
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "web"), 0o755)
	os.WriteFile(filepath.Join(d, "nebula.json"), []byte(`{"id":"acme.hello","name":"Hello","version":"1.2.3","engines":{"nebula":"^0.1.0","sdk":"^0.1.0"},"permissions":[],"web":{"entry":"web/index.js"}}`), 0o644)
	os.WriteFile(filepath.Join(d, "web", "index.js"), []byte("export default {}"), 0o644)
	return d
}

func TestExtPackSignVerifyCLI(t *testing.T) {
	work := t.TempDir()
	var out bytes.Buffer
	prefix := filepath.Join(work, "pub")
	if err := runExt([]string{"keygen", "--out", prefix}, &out); err != nil {
		t.Fatal(err)
	}
	if err := runExt([]string{"keygen", "--out", prefix}, &out); err == nil {
		t.Fatal("keygen overwrote an existing secret key")
	}
	if fi, _ := os.Stat(prefix + ".key"); fi.Mode().Perm() != 0o600 {
		t.Fatalf("secret key mode %v", fi.Mode())
	}
	file := filepath.Join(work, "hello.nebulaext")
	if err := runExt([]string{"pack", extSrc(t), "--out", file, "--key", prefix + ".key"}, &out); err != nil {
		t.Fatal(err)
	}
	// deterministic
	file2 := filepath.Join(work, "again.nebulaext")
	runExt([]string{"pack", extSrc(t), "--out", file2}, &out)
	a, _ := os.ReadFile(file)
	b, _ := os.ReadFile(file2)
	if !bytes.Equal(a, b) {
		t.Fatal("pack output differs between runs")
	}
	out.Reset()
	if err := runExt([]string{"verify", file, "--trust", prefix + ".pub"}, &out); err != nil || !strings.Contains(out.String(), "signature ok") {
		t.Fatalf("verify: %v %s", err, out.String())
	}
	// signature present but no trust anchor is an error, never a silent pass
	if err := runExt([]string{"verify", file}, &out); err == nil {
		t.Fatal("signature without --trust accepted")
	}
	// another key
	other := filepath.Join(work, "other")
	runExt([]string{"keygen", "--out", other}, &out)
	if err := runExt([]string{"verify", file, "--trust", other + ".pub"}, &out); err == nil {
		t.Fatal("wrong key accepted")
	}
	// tampered archive
	a[len(a)/2] ^= 0xff
	os.WriteFile(file, a, 0o644)
	if err := runExt([]string{"verify", file, "--trust", prefix + ".pub"}, &out); err == nil {
		t.Fatal("tampered archive accepted")
	}
	// unsigned archive verifies structurally and says so
	out.Reset()
	if err := runExt([]string{"verify", file2}, &out); err != nil || !strings.Contains(out.String(), "unsigned") {
		t.Fatalf("unsigned: %v %s", err, out.String())
	}
	if err := runExt([]string{"verify", file2, "--trust", prefix + ".pub"}, &out); err == nil {
		t.Fatal("--trust with no signature must fail")
	}
	if err := runExt(nil, &out); err == nil {
		t.Fatal("no subcommand")
	}
}

func TestExtTestFindsKitAndReportsMissingNode(t *testing.T) {
	var out strings.Builder
	t.Setenv("NEBULA_TESTKIT_CLI", "")
	dir := t.TempDir()
	t.Chdir(dir)
	if err := runExt([]string{"test", "."}, &out); err == nil || !strings.Contains(err.Error(), "test kit was not found") {
		t.Fatalf("no kit: %v", err)
	}
	cli := filepath.Join(dir, "cli.mjs")
	if err := os.WriteFile(cli, []byte("console.log('args', process.argv.slice(2).join(' '), process.env.NEBULA_BIN ? 'bin' : 'nobin'); process.exit(process.argv.includes('fail') ? 1 : 0)"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NEBULA_TESTKIT_CLI", cli)
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	if err := runExt([]string{"test", "somedir", "--skip", "a11y"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "args somedir --skip a11y bin") {
		t.Errorf("arguments and NEBULA_BIN not passed on: %q", out.String())
	}
	if err := runExt([]string{"test", "fail"}, &out); err == nil {
		t.Error("a failing kit run must fail the command")
	}
}
