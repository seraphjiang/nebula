package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"nebula.dev/nebula/core/dev"
	"nebula.dev/nebula/core/dev/graph"
	"nebula.dev/nebula/core/provision"
)

// runDev is `nebula dev`: build what is stale, run the server, and keep both current as files change.
func runDev(args []string) error {
	fs := flag.NewFlagSet("dev", flag.ExitOnError)
	root := fs.String("root", ".", "repository root (contains go.mod and api/openapi.yaml)")
	addr := fs.String("addr", "127.0.0.1:8300", "address of the dev server; must be loopback because it uses well-known dev tokens")
	poll := fs.Duration("poll", 150*time.Millisecond, "how often to look for changed files")
	debounce := fs.Duration("debounce", 120*time.Millisecond, "quiet time to wait after the last change before building")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !isLoopback(*addr) {
		return fmt.Errorf("the dev server uses well-known tokens and must listen on loopback, not %s", *addr)
	}
	abs, err := filepath.Abs(*root)
	if err != nil {
		return err
	}
	for _, f := range []string{"go.mod", "api/openapi.yaml"} {
		if _, err := os.Stat(filepath.Join(abs, f)); err != nil {
			return fmt.Errorf("%s does not look like the Nebula repository (missing %s)", abs, f)
		}
	}
	g, err := graph.Default(abs)
	if err != nil {
		return err
	}
	logf := func(format string, a ...any) { fmt.Fprintf(os.Stderr, "[dev] "+format+"\n", a...) }
	devDir := filepath.Join(abs, ".nebula", "dev")
	sup := dev.New(dev.Config{
		Root: abs, Graph: g, Hub: dev.NewHub(), Log: logf,
		Exec:    &dev.ShellExecutor{Root: abs, DevDir: devDir},
		OnReady: func(ctx context.Context, port int) { provisionCore(ctx, port, logf) },
		Launcher: &dev.ProcessLauncher{
			ExtensionsDir: filepath.Join(abs, "extensions"),
			ShellDir:      filepath.Join(abs, "dist", "shell"),
			DBPath:        filepath.Join(devDir, "dev.db"), // state survives server restarts
			Log:           func(l string) { fmt.Fprintln(os.Stderr, "[server] "+l) },
		},
	})
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	hs := &http.Server{Addr: *addr, Handler: sup.Handler(), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- hs.ListenAndServe() }()
	logf("http://%s  (dev tokens: dev-admin, dev-user, dev-other; events at /__dev/events)", *addr)

	if err := sup.Start(ctx); err != nil {
		return err
	}
	changes, err := dev.Watch(ctx, abs, *poll, *debounce)
	if err != nil {
		return err
	}
	go sup.Serve(ctx, changes)
	select {
	case err := <-errc:
		sup.Stop()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	logf("shutting down")
	sup.Stop()
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return hs.Shutdown(sctx)
}

// provisionCore installs the required core extensions (manifest coreExtension) default-on for the dev tenant, the way `nebula provision`
// does on a deployment, so a fresh dev server already has the pages that no longer live in the shell. Idempotent; failures are only logged.
func provisionCore(ctx context.Context, port int, logf func(string, ...any)) {
	c, err := provision.NewClient(fmt.Sprintf("http://127.0.0.1:%d", port), "dev-admin", true)
	if err != nil {
		logf("core extensions: %v", err)
		return
	}
	plan, err := c.BuildPlan(ctx, &provision.File{Version: 1}, provision.Options{AllowUnsignedCore: true})
	if err != nil {
		logf("core extensions: %v", err)
		return
	}
	if err := plan.Apply(ctx, c, func(s provision.Step) { logf("core extensions: %s %s: %s", s.Kind, s.Target, s.Summary) }); err != nil {
		logf("core extensions: %v", err)
	}
}
