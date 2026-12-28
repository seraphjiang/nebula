package dev

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"html"
	"nebula.dev/nebula/core/server/localreq"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// Switch is the stable front door of the dev server. It forwards to the current server instance, so a restart is
// invisible to the browser: the new instance takes over only once it is healthy, and a failed build never
// replaces the running one. It also serves /__dev/events (server-sent events) and /__dev/status.
type Switch struct {
	mu    sync.RWMutex
	port  int
	up    *upstream
	hub   *Hub
	allow []string
}

// upstream is one server instance behind the proxy, with a count of requests still being served by it.
type upstream struct {
	rp *httputil.ReverseProxy
	wg sync.WaitGroup
}

// drain waits for requests in flight to this instance, but not longer than max: long-lived streams must not hold
// a restart hostage (their clients reconnect to the new instance).
func (u *upstream) drain(max time.Duration) {
	if u == nil {
		return
	}
	done := make(chan struct{})
	go func() { u.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(max):
	}
}

//go:embed client.js
var clientJS []byte

func NewSwitch(hub *Hub) *Switch { return &Switch{hub: hub} }

// Set points the proxy at a new server port (0 means none) and returns a function that waits for the requests still
// running against the previous instance. Stop the old instance only after calling it, or in-flight requests are cut.
func (s *Switch) Set(port int) (drainOld func(max time.Duration)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.up
	s.port = port
	if port == 0 {
		s.up = nil
		return old.drain
	}
	u := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port)}
	rp := httputil.NewSingleHostReverseProxy(u)
	rp.Director = func(r *http.Request) { // as the default, but add no X-Forwarded-For: the child sees a plain local request (ServeHTTP refused anything forwarded)
		r.URL.Scheme, r.URL.Host = u.Scheme, u.Host
		r.Header["X-Forwarded-For"] = nil
	}
	rp.FlushInterval = -1 // stream server-sent events and MCP responses immediately
	rp.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		s.page(w, http.StatusBadGateway, "The dev server is restarting")
	}
	s.up = &upstream{rp: rp}
	return old.drain
}

func (s *Switch) Port() int { s.mu.RLock(); defer s.mu.RUnlock(); return s.port }

// Allow lists extra Host values (host:port) beyond localhost, 127.0.0.1 and [::1]: the address the supervisor is bound to.
func (s *Switch) Allow(hosts ...string) { s.mu.Lock(); s.allow = hosts; s.mu.Unlock() }

func (s *Switch) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The supervisor fronts a server with well-known dev tokens and must itself be the only hop: refuse (do not
	// strip) a request that carries forwarding headers, comes from a non-loopback peer or names a foreign Host, so
	// a tunnel or reverse proxy in front of it cannot hide behind it, nor DNS rebinding reach it (R57-01, R57-02).
	s.mu.RLock()
	allow := s.allow
	s.mu.RUnlock()
	if !localreq.Check(r, allow...) {
		http.Error(w, "nebula dev answers direct requests from this machine only", http.StatusForbidden)
		return
	}
	// Tells the shell, without any request, that it is served by `nebula dev` (see the dev feature-detect in shell/app.ts).
	// Not HttpOnly on purpose: the shell reads it. It carries no data.
	http.SetCookie(w, &http.Cookie{Name: "nebula-dev", Value: "1", Path: "/", SameSite: http.SameSiteLaxMode})
	switch {
	case r.URL.Path == "/__dev/events":
		s.events(w, r)
		return
	case r.URL.Path == "/__dev/client.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(clientJS)
		return
	case r.URL.Path == "/__dev/status":
		errs := s.hub.LastErrors()
		keys := make([]string, 0, len(errs))
		for k := range errs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		list := []Event{}
		for _, k := range keys {
			list = append(list, errs[k])
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"dev": true, "serverPort": s.Port(), "ready": s.Port() != 0, "errors": list, "recent": s.hub.Recent()})
		return
	case strings.HasPrefix(r.URL.Path, "/__dev/"):
		http.NotFound(w, r)
		return
	}
	s.mu.RLock()
	up := s.up
	if up != nil {
		up.wg.Add(1) // counted under the read lock, so Set cannot swap and drain between choosing and counting
	}
	s.mu.RUnlock()
	if up == nil {
		s.page(w, http.StatusServiceUnavailable, "Nebula is building")
		return
	}
	defer up.wg.Done()
	up.rp.ServeHTTP(w, r)
}

func (s *Switch) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	ch, cancel := s.hub.Subscribe()
	defer cancel()
	write := func(e Event) {
		b, _ := json.Marshal(e)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, b)
	}
	for _, e := range s.hub.LastErrors() { // a page that loads late still sees what is broken now
		write(e)
	}
	fl.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case e, ok := <-ch:
			if !ok {
				return
			}
			write(e)
			fl.Flush()
		}
	}
}

// page is shown while there is no server to forward to. It retries by itself and shows the current build errors,
// escaped, because compiler output contains characters that are HTML.
func (s *Switch) page(w http.ResponseWriter, status int, title string) {
	var b strings.Builder
	for _, e := range s.hub.LastErrors() {
		fmt.Fprintf(&b, "<h2>%s</h2><pre>%s</pre>", html.EscapeString(e.Target), html.EscapeString(e.Message))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Retry-After", "1")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<!doctype html><meta charset=utf-8><meta http-equiv=refresh content=1><title>%s</title>
<body style="font:15px system-ui,sans-serif;max-width:60rem;margin:3rem auto;padding:0 1rem"><h1>%s</h1>%s`,
		html.EscapeString(title), html.EscapeString(title), b.String())
}
