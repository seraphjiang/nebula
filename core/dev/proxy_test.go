package dev

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

// R57-01, R57-02: the supervisor refuses what looks proxied or rebound, never strips it, and a plain loopback browser
// request reaches the child with no forwarding header added.
func TestSwitchRefusesForwardedAndForeignHost(t *testing.T) {
	var reached int
	var sawXFF string
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		sawXFF = r.Header.Get("X-Forwarded-For")
		w.WriteHeader(204)
	}))
	defer child.Close()
	u, _ := url.Parse(child.URL)
	port, _ := strconv.Atoi(u.Port())
	sw := NewSwitch(NewHub())
	sw.Set(port)
	do := func(peer, host string, hdr map[string]string) int {
		r := httptest.NewRequest("GET", "/v1/me", nil)
		r.RemoteAddr, r.Host = peer, host
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		sw.ServeHTTP(w, r)
		return w.Code
	}
	if c := do("127.0.0.1:5", "127.0.0.1:8300", nil); c != 204 || reached != 1 || sawXFF != "" {
		t.Fatalf("plain loopback request: status %d, reached %d, X-Forwarded-For %q", c, reached, sawXFF)
	}
	if c := do("[::1]:5", "localhost:8300", nil); c != 204 {
		t.Fatalf("localhost host: %d", c)
	}
	before := reached
	for name, c := range map[string]int{
		"X-Forwarded-For": do("127.0.0.1:5", "127.0.0.1:8300", map[string]string{"X-Forwarded-For": "1.2.3.4"}),
		"Forwarded":       do("127.0.0.1:5", "127.0.0.1:8300", map[string]string{"Forwarded": "for=1.2.3.4"}),
		"X-Real-Ip":       do("127.0.0.1:5", "127.0.0.1:8300", map[string]string{"X-Real-Ip": "1.2.3.4"}),
		"Via":             do("127.0.0.1:5", "127.0.0.1:8300", map[string]string{"Via": "1.1 p"}),
		"remote peer":     do("203.0.113.9:5", "127.0.0.1:8300", nil),
		"Host evil":       do("127.0.0.1:5", "evil.example:8300", nil),
	} {
		if c != 403 {
			t.Errorf("%s: status %d, want 403", name, c)
		}
	}
	if reached != before {
		t.Errorf("a refused request reached the child (%d -> %d)", before, reached)
	}
	sw.Allow("127.0.0.2:8300")
	if c := do("127.0.0.1:5", "127.0.0.2:8300", nil); c != 204 {
		t.Errorf("bound address host: %d", c)
	}
}
