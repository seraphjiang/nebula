package dev

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/core/dev/graph"
)

// scratchFrontend copies the frontend sources of this repo into a temp tree so real builds leave the checkout alone.
func scratchFrontend(t *testing.T) string {
	t.Helper()
	repo, _ := filepath.Abs("../..")
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	if _, err := os.Stat(filepath.Join(repo, "node_modules", "esbuild")); err != nil {
		t.Skip("npm install has not been run")
	}
	root := t.TempDir()
	for _, p := range []string{"scripts", "shell", "packages/sdk", "packages/ui/src", "packages/ui/package.json", "extensions/hello-ext", "extensions/_shared", "tsconfig.ext.json", "package.json", "package-lock.json"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("cp", "-r", filepath.Join(repo, p), filepath.Join(root, filepath.Dir(p))+"/").CombinedOutput(); err != nil {
			t.Fatalf("cp %s: %v %s", p, err, out)
		}
	}
	_ = os.Remove(filepath.Join(root, "extensions/hello-ext/web/index.js"))
	if err := os.Symlink(filepath.Join(repo, "node_modules"), filepath.Join(root, "node_modules")); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestShellExecutorRunsRealEsbuildAndTsc(t *testing.T) {
	root := scratchFrontend(t)
	ex := &ShellExecutor{Root: root, DevDir: filepath.Join(root, ".nebula/dev")}
	ctx := context.Background()
	run := func(id, action string, args ...string) (Output, error) {
		return ex.Execute(ctx, &graph.Target{ID: id, Action: action, Args: args})
	}

	o, err := run("shell", "esbuild-shell")
	if err != nil || o.Skipped || o.Hash == "" {
		t.Fatalf("shell: %+v %v", o, err)
	}
	for _, f := range []string{"dist/shell/app.js", "dist/shell/sdk.js", "dist/shell/boot.js", "dist/shell/index.html"} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Errorf("missing %s", f)
		}
	}
	if o2, _ := run("shell", "esbuild-shell"); o2.Hash != o.Hash {
		t.Error("an unchanged shell must hash the same (early cutoff depends on it)")
	}

	if o, err = run("sdk", "esbuild-package"); err != nil || o.Skipped || o.Hash == "" {
		t.Fatalf("sdk package: %+v %v", o, err)
	}
	if o, err = run("ui", "esbuild-package"); err != nil || o.Skipped || o.Hash == "" {
		t.Errorf("ui has sources (the shell agent panel imports them) and must build: %+v %v", o, err)
	}
	// a package without sources is still reported as skipped, not failed
	if o, err = run("nosuchpkg", "esbuild-package"); err != nil || !o.Skipped {
		t.Errorf("a package without src must be skipped: %+v %v", o, err)
	}

	web := filepath.Join(root, "extensions/hello-ext/web")
	o, err = run("ext:hello-ext:web", "esbuild-ext", "extensions/hello-ext")
	if err != nil || o.Skipped || o.Hash == "" {
		t.Fatalf("ext: %+v %v", o, err)
	}
	if b, _ := os.ReadFile(filepath.Join(web, "index.js")); !strings.Contains(string(b), "@nebula/sdk") {
		t.Error("the bundle must import @nebula/sdk from the import map, not inline it")
	}
	if _, err = run("ext:hello-ext:types", "tsc-ext", "extensions/hello-ext"); err != nil {
		t.Fatalf("tsc on a good extension: %v", err)
	}

	// a type error fails tsc but a syntax-valid file still bundles; a syntax error fails esbuild
	src := filepath.Join(web, "src/index.ts")
	good, _ := os.ReadFile(src)
	if err := os.WriteFile(src, append(good, []byte("\nconst n: number = 'x'; void n;\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = run("ext:hello-ext:types", "tsc-ext", "extensions/hello-ext")
	if be, ok := err.(*BuildError); !ok || !strings.Contains(be.Log, "TS2322") {
		t.Errorf("type error must fail tsc with its log: %v", err)
	}
	if err := os.WriteFile(src, []byte("export default {{{"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = run("ext:hello-ext:web", "esbuild-ext", "extensions/hello-ext")
	if be, ok := err.(*BuildError); !ok || be.Log == "" {
		t.Errorf("syntax error must fail esbuild with a log: %v", err)
	}
}
