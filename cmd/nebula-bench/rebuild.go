package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"nebula.dev/nebula/core/dev"
	"nebula.dev/nebula/core/dev/graph"
)

// RebuildResult is the dev-server edit-to-ready latency, measured with the real supervisor on a scratch copy of the repo.
type RebuildResult struct {
	InitialBuildMs float64 `json:"initialBuildMs"` // cold: every target built, server started
	ShellMs        float64 `json:"shellMs"`        // edit a shell source file until the reload-shell event
	ServerMs       float64 `json:"serverMs"`       // edit a Go source file until the new server is healthy
	Skipped        string  `json:"skipped,omitempty"`
}

var copyDirs = []string{"api", "cmd", "core", "schema", "scripts", "shell", "packages", "extensions", "tests/contract"}
var copyFiles = []string{"go.mod", "go.sum", "package.json", "package-lock.json", "tsconfig.ext.json"}

// scratchRepo copies the sources (not build output, not .git) so edits never touch the checkout.
func scratchRepo(root string) (string, error) {
	dst, err := os.MkdirTemp("", "nebula-bench-repo-")
	if err != nil {
		return "", err
	}
	skip := func(p string) bool {
		return strings.Contains(p, "node_modules") || strings.Contains(p, "/dist/") || strings.HasSuffix(p, "/dist") ||
			strings.HasSuffix(p, "_test.go") || strings.Contains(p, "/web/index.js") || strings.Contains(p, "/testdata/")
	}
	for _, d := range copyDirs {
		src := filepath.Join(root, d)
		err := filepath.WalkDir(src, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			if skip("/" + filepath.ToSlash(rel)) {
				if e.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			t := filepath.Join(dst, rel)
			if e.IsDir() {
				return os.MkdirAll(t, 0o755)
			}
			if !e.Type().IsRegular() {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(t, b, 0o644)
		})
		if err != nil {
			os.RemoveAll(dst)
			return "", err
		}
	}
	for _, f := range copyFiles {
		if b, err := os.ReadFile(filepath.Join(root, f)); err == nil {
			_ = os.WriteFile(filepath.Join(dst, f), b, 0o644)
		}
	}
	// the shell embed target must exist for `go build`
	_ = os.MkdirAll(filepath.Join(dst, "core/server/shellassets/dist"), 0o755)
	_ = os.WriteFile(filepath.Join(dst, "core/server/shellassets/dist/.gitkeep"), nil, 0o644)
	if err := os.Symlink(filepath.Join(root, "node_modules"), filepath.Join(dst, "node_modules")); err != nil {
		os.RemoveAll(dst)
		return "", err
	}
	return dst, nil
}

func waitEvent(ch <-chan dev.Event, typ string, d time.Duration) (dev.Event, error) {
	t := time.After(d)
	for {
		select {
		case e := <-ch:
			if e.Type == typ {
				return e, nil
			}
			if e.Type == "build-error" {
				return e, fmt.Errorf("build error in %s: %s", e.Target, firstLine(e.Message))
			}
		case <-t:
			return dev.Event{}, fmt.Errorf("timed out waiting for %q", typ)
		}
	}
}

func appendTo(path, text string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(text)
	return err
}

func runRebuild(root string) *RebuildResult {
	res := &RebuildResult{}
	if _, err := exec.LookPath("node"); err != nil {
		res.Skipped = "node is not installed"
		return res
	}
	if _, err := os.Stat(filepath.Join(root, "node_modules", "esbuild")); err != nil {
		res.Skipped = "npm install has not been run"
		return res
	}
	scratch, err := scratchRepo(root)
	if err != nil {
		res.Skipped = "scratch repo: " + err.Error()
		return res
	}
	defer os.RemoveAll(scratch)
	g, err := graph.Default(scratch)
	if err != nil {
		res.Skipped = err.Error()
		return res
	}
	hub := dev.NewHub()
	devDir := filepath.Join(scratch, ".nebula", "dev")
	sup := dev.New(dev.Config{
		Root: scratch, Graph: g, Hub: hub, HealthTimeout: 30 * time.Second,
		Exec:     &dev.ShellExecutor{Root: scratch, DevDir: devDir},
		Launcher: &dev.ProcessLauncher{ExtensionsDir: filepath.Join(scratch, "extensions"), DBPath: filepath.Join(devDir, "dev.db")},
	})
	ctx := context.Background()
	t0 := time.Now()
	if err := sup.Start(ctx); err != nil {
		res.Skipped = "start: " + err.Error()
		return res
	}
	defer sup.Stop()
	res.InitialBuildMs = ms(time.Since(t0))
	ch, cancel := hub.Subscribe()
	defer cancel()

	// 1. frontend edit: a real source change, so the bundle hash changes and the shell is told to reload.
	t0 = time.Now()
	if err := appendTo(filepath.Join(scratch, "shell/app.ts"), "\nconsole.debug(\"bench edit 1\");\n"); err != nil {
		res.Skipped = err.Error()
		return res
	}
	sup.Handle(ctx, []string{"shell/app.ts"})
	if _, err := waitEvent(ch, "reload-shell", 60*time.Second); err != nil {
		res.Skipped = "shell rebuild: " + err.Error()
		return res
	}
	res.ShellMs = ms(time.Since(t0))

	// 2. Go edit: change a string constant (a comment would give an identical binary and, correctly, no restart).
	mainGo := filepath.Join(scratch, "cmd/nebula/main.go")
	b, _ := os.ReadFile(mainGo)
	if err := os.WriteFile(mainGo, []byte(strings.Replace(string(b), `"0.1.0-dev"`, `"0.1.0-bench-edit"`, 1)), 0o644); err != nil {
		res.Skipped = err.Error()
		return res
	}
	t0 = time.Now()
	sup.Handle(ctx, []string{"cmd/nebula/main.go"})
	if _, err := waitEvent(ch, "server-restarted", 120*time.Second); err != nil {
		res.Skipped = "server rebuild: " + err.Error()
		return res
	}
	res.ServerMs = ms(time.Since(t0))
	return res
}
