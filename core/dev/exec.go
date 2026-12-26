package dev

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"

	"nebula.dev/nebula/core/dev/graph"
	"nebula.dev/nebula/core/server/manifest"
)

// Output is what executing a target produced.
type Output struct {
	Hash     string // hash of the produced artifact; "" for checks
	Artifact string // path of the produced file, if any
	Log      string // compiler or test output, shown in the overlay on failure
	Skipped  bool   // no builder exists for this action yet
}

// BuildError carries the log of a failed target.
type BuildError struct {
	Target string
	Log    string
}

func (e *BuildError) Error() string {
	return fmt.Sprintf("%s failed:\n%s", e.Target, tail(e.Log, 4000))
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// Executor runs one target.
type Executor interface {
	Execute(ctx context.Context, t *graph.Target) (Output, error)
}

// ShellExecutor runs real tools. Actions without a builder yet (the frontend and WASM toolchains arrive with
// milestones M2 and M5) are reported as skipped, never as failures, and never pretend to have produced output.
type ShellExecutor struct {
	Root   string
	DevDir string // where dev artifacts go, normally <root>/.nebula/dev
	gen    atomic.Int64
}

func (e *ShellExecutor) run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = e.Root
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	return buf.String(), err
}

func fileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (e *ShellExecutor) Execute(ctx context.Context, t *graph.Target) (Output, error) {
	switch t.Action {
	case "go-build":
		dir := filepath.Join(e.DevDir, "bin")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return Output{}, err
		}
		out := filepath.Join(dir, fmt.Sprintf("%s-%d", t.ID, e.gen.Add(1)))
		args := append([]string{"build", "-o", out}, t.Args...)
		log, err := e.run(ctx, "go", args...)
		if err != nil {
			return Output{Log: log}, &BuildError{Target: t.ID, Log: log}
		}
		h, err := fileHash(out)
		if err != nil {
			return Output{Log: log}, err
		}
		e.prune(dir, t.ID, out)
		return Output{Hash: h, Artifact: out, Log: log}, nil
	case "go-check":
		log, err := e.run(ctx, "go", append([]string{"build", "-o", os.DevNull}, t.Args...)...)
		if err != nil {
			return Output{Log: log}, &BuildError{Target: t.ID, Log: log}
		}
		return Output{Log: log}, nil
	case "contract-test":
		log, err := e.run(ctx, "node", "tests/contract/check.mjs")
		if err != nil {
			return Output{Log: log}, &BuildError{Target: t.ID, Log: log}
		}
		return Output{Log: log}, nil
	case "validate-manifest":
		if _, err := manifest.Load(filepath.Join(e.Root, filepath.FromSlash(t.Args[0]))); err != nil {
			return Output{Log: err.Error()}, &BuildError{Target: t.ID, Log: err.Error()}
		}
		return Output{Log: "manifest ok"}, nil
	case "esbuild-package", "esbuild-shell", "esbuild-ext", "tsc-ext":
		return e.node(ctx, t)
	case "build-wasm":
		return Output{Skipped: true, Log: "no builder for " + t.Action + " yet"}, nil
	}
	return Output{}, fmt.Errorf("target %s has unknown action %q", t.ID, t.Action)
}

// node runs the frontend builders in scripts/build.mjs (esbuild) and tsc. A tree without them (scratch roots
// used by tests) reports the target as skipped; a tree with them either builds or fails loudly.
func (e *ShellExecutor) node(ctx context.Context, t *graph.Target) (Output, error) {
	script := filepath.Join(e.Root, "scripts", "build.mjs")
	if _, err := os.Stat(script); err != nil {
		return Output{Skipped: true, Log: "no scripts/build.mjs in this tree"}, nil
	}
	var args []string
	var artifact string // file or directory whose content hash identifies the output
	switch t.Action {
	case "esbuild-shell":
		args, artifact = []string{script, "shell"}, "dist/shell"
	case "esbuild-package":
		if _, err := os.Stat(filepath.Join(e.Root, "packages", t.ID, "src", "index.ts")); err != nil {
			return Output{Skipped: true, Log: "packages/" + t.ID + " has no src/index.ts yet"}, nil
		}
		args, artifact = []string{script, "package", t.ID}, "dist/"+t.ID
	case "esbuild-ext":
		if len(t.Args) != 1 {
			return Output{}, fmt.Errorf("target %s needs the extension directory as its argument", t.ID)
		}
		if _, err := os.Stat(filepath.Join(e.Root, filepath.FromSlash(t.Args[0]), "web", "src", "index.ts")); err != nil {
			return Output{Skipped: true, Log: t.Args[0] + " has no web/src/index.ts"}, nil
		}
		args, artifact = []string{script, "ext", t.Args[0]}, t.Args[0]+"/web/index.js"
	case "tsc-ext":
		tsc := filepath.Join(e.Root, "node_modules", "typescript", "bin", "tsc")
		if _, err := os.Stat(filepath.Join(e.Root, filepath.FromSlash(t.Args[0]), "tsconfig.json")); err != nil {
			return Output{Skipped: true, Log: t.Args[0] + " has no tsconfig.json"}, nil
		}
		log, err := e.run(ctx, "node", tsc, "--noEmit", "-p", t.Args[0])
		if err != nil {
			return Output{Log: log}, &BuildError{Target: t.ID, Log: log}
		}
		return Output{Log: log}, nil
	}
	log, err := e.run(ctx, "node", args...)
	if err != nil {
		return Output{Log: log}, &BuildError{Target: t.ID, Log: log}
	}
	h, err := pathHash(filepath.Join(e.Root, filepath.FromSlash(artifact)))
	if err != nil {
		return Output{Log: log}, err
	}
	return Output{Hash: h, Artifact: filepath.Join(e.Root, filepath.FromSlash(artifact)), Log: log}, nil
}

// pathHash hashes a file, or every file under a directory in name order.
func pathHash(p string) (string, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return fileHash(p)
	}
	h := sha256.New()
	err = filepath.WalkDir(p, func(q string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(p, q)
		fh, err := fileHash(q)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%s\x00", filepath.ToSlash(rel), fh)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil)), err
}

// prune removes older artifacts of the same target, keeping the newest two (the running one and the previous).
func (e *ShellExecutor) prune(dir, id, keep string) {
	ents, _ := os.ReadDir(dir)
	var mine []string
	for _, en := range ents {
		if strings.HasPrefix(en.Name(), id+"-") {
			mine = append(mine, filepath.Join(dir, en.Name()))
		}
	}
	// names end in an increasing generation number; keep the last two by modification time
	type f struct {
		p string
		t int64
	}
	var fs []f
	for _, p := range mine {
		if fi, err := os.Stat(p); err == nil {
			fs = append(fs, f{p, fi.ModTime().UnixNano()})
		}
	}
	for i := 0; i < len(fs); i++ {
		for j := i + 1; j < len(fs); j++ {
			if fs[j].t > fs[i].t {
				fs[i], fs[j] = fs[j], fs[i]
			}
		}
	}
	for i, x := range fs {
		if i >= 2 && x.p != keep {
			_ = os.Remove(x.p)
		}
	}
}
