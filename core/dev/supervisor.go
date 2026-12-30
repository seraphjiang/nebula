package dev

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/dev/graph"
	"nebula.dev/nebula/core/server/manifest"
)

type Config struct {
	Root          string
	Graph         *graph.Graph
	Exec          Executor
	Launcher      Launcher
	Hub           *Hub
	Log           func(format string, args ...any)
	HealthTimeout time.Duration // how long a new server may take to become healthy (default 30s: a loaded machine needs more than 15s)
	// OnReady runs after a new server is healthy and serving (once per start or restart); errors are its own to log.
	OnReady func(ctx context.Context, port int)
}

type Supervisor struct {
	cfg   Config
	state *graph.State
	sw    *Switch

	mu          sync.Mutex // serializes Handle/Start/Stop
	child       Child
	artifacts   map[string]string
	runningHash string
	skipped     map[string]bool
	outputs     map[string]Output
}

func New(cfg Config) *Supervisor {
	if cfg.Log == nil {
		cfg.Log = func(string, ...any) {}
	}
	if cfg.Hub == nil {
		cfg.Hub = NewHub()
	}
	if cfg.HealthTimeout == 0 {
		cfg.HealthTimeout = 30 * time.Second
	}
	return &Supervisor{cfg: cfg, state: graph.NewState(), sw: NewSwitch(cfg.Hub),
		artifacts: map[string]string{}, skipped: map[string]bool{}, outputs: map[string]Output{}}
}

// Handler is the dev server's public face (a proxy to the current server plus /__dev/*).
func (s *Supervisor) Handler() http.Handler { return s.sw }

// AllowHost lists extra Host values the front door accepts (the address it listens on); see Switch.Allow.
func (s *Supervisor) AllowHost(hosts ...string) { s.sw.Allow(hosts...) }
func (s *Supervisor) Hub() *Hub                 { return s.cfg.Hub }

// Start builds everything that is stale and starts the server.
func (s *Supervisor) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apply(ctx, nil, true)
	s.cfg.Hub.Publish(Event{Type: "ready", Message: fmt.Sprintf("serving on port %d", s.sw.Port())})
	return nil
}

// StartWatching is Start plus Serve with the file watcher already running. The watcher takes its baseline BEFORE the
// initial build, so an edit made while the first build or the server's OnReady hook is still running (a developer, or an
// end-to-end test, that starts typing as soon as the server answers) is a change against that baseline and gets built;
// a baseline taken after Start would silently absorb such an edit and the file would never be rebuilt.
func (s *Supervisor) StartWatching(ctx context.Context, interval, debounce time.Duration) error {
	changes, err := Watch(ctx, s.cfg.Root, interval, debounce)
	if err != nil {
		return err
	}
	if err := s.Start(ctx); err != nil {
		return err
	}
	go s.Serve(ctx, changes)
	return nil
}

// Serve applies batches of changed paths until ctx ends or the channel closes.
func (s *Supervisor) Serve(ctx context.Context, changes <-chan []string) {
	for {
		select {
		case <-ctx.Done():
			return
		case batch, ok := <-changes:
			if !ok {
				return
			}
			s.Handle(ctx, batch)
		}
	}
}

// Handle reacts to one batch of changed files.
func (s *Supervisor) Handle(ctx context.Context, changed []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cl := s.cfg.Graph.Classify(changed)
	var only map[string]bool
	if len(cl.Unmatched) > 0 {
		// Be conservative: something changed that no rule knows about. Hashes still decide what really runs.
		msg := "files no build rule claims, checking every target: " + strings.Join(cl.Unmatched, ", ")
		s.cfg.Log("warning: %s", msg)
		s.cfg.Hub.Publish(Event{Type: "warning", Message: msg})
	} else {
		if len(cl.Affected) == 0 {
			s.cfg.Log("no work for %s", strings.Join(changed, ", "))
			return
		}
		only = map[string]bool{}
		for _, id := range cl.Affected {
			only[id] = true
		}
	}
	s.apply(ctx, only, false)
}

// apply runs the stale targets (optionally limited to a subset) and then the reactions of those that really ran.
// At startup (initial) the only reaction is starting the server: there is no browser to reload yet, and announcing
// hot-swaps or a stale supervisor on launch would be noise or plainly wrong.
func (s *Supervisor) apply(ctx context.Context, only map[string]bool, initial bool) {
	start := time.Now()
	res, err := s.cfg.Graph.RunSubset(s.state, only, func(t *graph.Target) (string, error) {
		s.cfg.Hub.Publish(Event{Type: "build-start", Target: t.ID})
		out, err := s.cfg.Exec.Execute(ctx, t)
		if err != nil {
			return "", err
		}
		s.outputs[t.ID] = out
		s.skipped[t.ID] = out.Skipped
		if out.Artifact != "" {
			s.artifacts[t.ID] = out.Artifact
		}
		return out.Hash, nil
	})
	if err != nil {
		s.cfg.Hub.Publish(Event{Type: "build-error", Message: err.Error()})
		return
	}
	ids := make([]string, 0, len(res.Failed))
	for id := range res.Failed {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		var be *BuildError
		msg := res.Failed[id].Error()
		if errors.As(res.Failed[id], &be) {
			msg = strings.TrimSpace(be.Log)
		}
		s.cfg.Log("%s failed", id)
		// Forget the last good input hash: if the developer undoes the broken edit the inputs equal that last good
		// build, and without this the target would look up to date, never rebuild, and the error would stay up.
		delete(s.state.Inputs, id)
		s.cfg.Hub.Publish(Event{Type: "build-error", Target: id, Message: tail(msg, 4000)})
	}
	var real []string
	for _, id := range res.Ran {
		if s.skipped[id] {
			s.cfg.Log("%s skipped: %s", id, s.outputs[id].Log)
			continue
		}
		s.cfg.Hub.Publish(Event{Type: "build-ok", Target: id})
		real = append(real, id)
	}
	if len(real) > 0 {
		s.cfg.Log("built %s in %s", strings.Join(real, ", "), time.Since(start).Round(time.Millisecond))
	}
	s.react(ctx, real, initial)
}

// react applies each distinct reaction once, in an order where the server is replaced before the browser is told.
func (s *Supervisor) react(ctx context.Context, ran []string, initial bool) {
	order := []string{"restart-server", "swap-wasm", "refresh-boot", "hot-swap-extension", "reload-shell", "restart-supervisor"}
	by := map[string][]*graph.Target{}
	for _, id := range ran {
		if t, ok := s.cfg.Graph.Target(id); ok && t.Reaction != "" {
			by[t.Reaction] = append(by[t.Reaction], t)
		}
	}
	for _, r := range order {
		ts := by[r]
		if len(ts) == 0 || (initial && r != "restart-server") {
			continue
		}
		switch r {
		case "restart-server":
			s.restartServer(ctx, ts[0])
		case "swap-wasm", "hot-swap-extension":
			typ := map[string]string{"swap-wasm": "swap-wasm", "hot-swap-extension": "hot-swap"}[r]
			for _, t := range ts {
				s.cfg.Hub.Publish(Event{Type: typ, Target: t.ID, Extension: s.extensionID(t)})
			}
		case "refresh-boot":
			s.cfg.Hub.Publish(Event{Type: "refresh-boot"})
		case "reload-shell":
			s.cfg.Hub.Publish(Event{Type: "reload-shell"})
		case "restart-supervisor":
			s.cfg.Hub.Publish(Event{Type: "supervisor-stale", Message: "the dev supervisor's own code changed: restart `nebula dev` to pick it up"})
		}
	}
}

// extensionID names the extension a target belongs to, by manifest id when it can be read.
func (s *Supervisor) extensionID(t *graph.Target) string {
	if len(t.Args) == 0 {
		return ""
	}
	if m, err := manifest.Load(filepath.Join(s.cfg.Root, filepath.FromSlash(t.Args[0]))); err == nil {
		return m.ID
	}
	return filepath.Base(t.Args[0])
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func (s *Supervisor) waitHealthy(ctx context.Context, port int, c Child) error {
	deadline := time.Now().Add(s.cfg.HealthTimeout)
	client := &http.Client{Timeout: 500 * time.Millisecond}
	for {
		select {
		case <-c.Done():
			return errors.New("the new server exited before becoming healthy")
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", port)); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the new server was not healthy after %s", s.cfg.HealthTimeout)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// restartServer starts the new binary next to the old one, switches the proxy once it is healthy, then stops the
// old one. If the new one cannot start, the old one keeps serving and the overlay shows why.
func (s *Supervisor) restartServer(ctx context.Context, t *graph.Target) {
	out := s.outputs[t.ID]
	if out.Artifact == "" {
		return
	}
	if out.Hash != "" && out.Hash == s.runningHash && s.child != nil {
		s.cfg.Log("server binary is identical, not restarting")
		return
	}
	fail := func(msg string) {
		s.cfg.Log("server: %s", msg)
		s.cfg.Hub.Publish(Event{Type: "build-error", Target: "server", Message: msg})
		// leave the state stale so the next change retries instead of believing this build is installed
		delete(s.state.Inputs, t.ID)
	}
	port, err := freePort()
	if err != nil {
		fail(err.Error())
		return
	}
	child, err := s.cfg.Launcher.Start(ctx, out.Artifact, port)
	if err != nil {
		fail("could not start the new server: " + err.Error())
		return
	}
	if err := s.waitHealthy(ctx, port, child); err != nil {
		_ = child.Stop()
		fail(err.Error())
		return
	}
	old := s.child
	s.child, s.runningHash = child, out.Hash
	drain := s.sw.Set(port)
	if old != nil {
		drain(5 * time.Second) // let requests already sent to the old instance finish
		_ = old.Stop()
	}
	s.cfg.Hub.Publish(Event{Type: "server-restarted", Message: fmt.Sprintf("now on port %d", port)})
	if s.cfg.OnReady != nil {
		s.cfg.OnReady(ctx, port)
	}
}

// Stop shuts down the server instance the supervisor started.
func (s *Supervisor) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sw.Set(0)(2 * time.Second)
	if s.child != nil {
		_ = s.child.Stop()
		s.child = nil
	}
}
