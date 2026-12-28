// Package localreq decides whether a request plainly comes from a browser or client on this machine talking to a
// loopback server directly. Surfaces with well-known credentials (dev tokens, the test login, the nebula dev
// supervisor) require it: a forwarding header or a non-loopback peer means a proxy or tunnel is in between (R56-01,
// R57-01), and a Host that is not a loopback name means DNS rebinding from a page in the developer's browser (R57-02).
package localreq

import (
	"net"
	"net/http"
	"strings"
)

var forwarding = []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip", "Via"}

// Check reports whether r is a direct loopback request: no forwarding header, a loopback peer, and a Host that is
// localhost, 127.0.0.1, [::1] (any port) or one of the extra bound addresses (host:port, compared in full).
func Check(r *http.Request, bound ...string) bool {
	for _, h := range forwarding {
		if len(r.Header.Values(h)) > 0 {
			return false
		}
	}
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	if ip := net.ParseIP(peer); ip == nil || !ip.IsLoopback() {
		return false
	}
	return hostAllowed(r.Host, bound)
}

func hostAllowed(host string, bound []string) bool {
	h := strings.ToLower(host)
	name := h
	if hn, _, err := net.SplitHostPort(h); err == nil {
		name = hn
	} else {
		name = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	}
	switch name {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	for _, b := range bound {
		if b != "" && h == strings.ToLower(b) {
			return true
		}
	}
	return false
}
