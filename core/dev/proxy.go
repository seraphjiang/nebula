package dev

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strings"
	"sync"
)

// Switch is the stable front door of the dev server. It forwards to the current server instance, so a restart is
// invisible to the browser: the new instance takes over only once it is healthy, and a failed build never
// replaces the running one. It also serves /__dev/events (server-sent events) and /__dev/status.
type Switch struct {
	mu   sync.RWMutex
	port int
	rp   *httputil.ReverseProxy
	hub  *Hub
}

func NewSwitch(hub *Hub) *Switch { return &Switch{hub: hub} }

// Set points the proxy at a new server port. Port 0 means none.
func (s *Switch) Set(port int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.port = port
	if port == 0 {
		s.rp = nil
		return
	}
	u := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port)}
	rp := httputil.NewSingleHostReverseProxy(u)
	rp.FlushInterval = -1 // stream server-sent events and MCP responses immediately
	rp.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		s.page(w, http.StatusBadGateway, "The dev server is restarting")
	}
	s.rp = rp
}

func (s *Switch) Port() int { s.mu.RLock(); defer s.mu.RUnlock(); return s.port }

func (s *Switch) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/__dev/events":
		s.events(w, r)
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
		_ = json.NewEncoder(w).Encode(map[string]any{"serverPort": s.Port(), "ready": s.Port() != 0, "errors": list, "recent": s.hub.Recent()})
		return
	case strings.HasPrefix(r.URL.Path, "/__dev/"):
		http.NotFound(w, r)
		return
	}
	s.mu.RLock()
	rp := s.rp
	s.mu.RUnlock()
	if rp == nil {
		s.page(w, http.StatusServiceUnavailable, "Nebula is building")
		return
	}
	rp.ServeHTTP(w, r)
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
