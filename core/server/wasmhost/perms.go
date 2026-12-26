package wasmhost

import (
	"net"
	"net/url"
	"strings"
)

// Perms is the capability set parsed from a manifest's permissions. Anything not listed is denied.
type Perms struct {
	KV          bool
	HTTP        []string // host or host:port patterns; "*.example.com" matches subdomains
	Datasources map[string]bool
	Events      map[string]bool
}

// ParsePerms ignores permissions the wasm host does not implement (secret:, agent:invoke, mcp:).
func ParsePerms(list []string) Perms {
	p := Perms{Datasources: map[string]bool{}, Events: map[string]bool{}}
	for _, s := range list {
		switch {
		case s == "kv":
			p.KV = true
		case strings.HasPrefix(s, "http:"):
			p.HTTP = append(p.HTTP, strings.ToLower(strings.TrimPrefix(s, "http:")))
		case strings.HasPrefix(s, "datasource:"):
			p.Datasources[strings.TrimPrefix(s, "datasource:")] = true
		case strings.HasPrefix(s, "events:"):
			p.Events[strings.TrimPrefix(s, "events:")] = true
		}
	}
	return p
}

// AllowsURL reports whether an outbound URL is permitted. Only http and https. A pattern without a port
// matches only the scheme's default port, so "http:api.example.com" does not open :8080.
func (p Perms) AllowsURL(u *url.URL) bool {
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	for _, pat := range p.HTTP {
		ph, pp, err := net.SplitHostPort(pat)
		if err != nil {
			ph, pp = pat, map[string]string{"http": "80", "https": "443"}[u.Scheme]
		}
		if pp != port {
			continue
		}
		if ph == host || (strings.HasPrefix(ph, "*.") && strings.HasSuffix(host, ph[1:]) && len(host) > len(ph)-1) {
			return true
		}
	}
	return false
}
