package manifest

import (
	"fmt"
	"slices"
	"strings"
)

// The surface rules (R184-01, R185-01, R185-02). A page route and a command id are what one extension can take from another, so the three places that
// compare them (Surfaces here, the install clash check, and the shell, shell/ext/surface.ts) use the same two functions, and one table file
// (testdata/surface-canon.json) is read by both the Go and the TypeScript tests so the twins cannot drift apart.

// CanonRoute is the one form a page route is compared in: empty segments and the trailing slash dropped (the router does the same), every `:name`
// parameter segment replaced by `:` (the router matches any one segment whatever the name), ASCII lower case.
func CanonRoute(r string) string {
	var out []string
	for _, s := range strings.Split(r, "/") {
		if s == "" {
			continue
		}
		if s[0] == ':' && len(s) > 1 {
			s = ":"
		}
		out = append(out, asciiLower(s))
	}
	return "/" + strings.Join(out, "/")
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

// InNamespace reports whether key is the extension's own id or sits under it at a dot boundary: `acme.rep` owns `acme.rep.x`, not `acme.reports.x`.
func InNamespace(extID, key string) bool {
	return key == extID || strings.HasPrefix(key, extID+".")
}

// RouteClean reports whether a nav route is a plain path: it starts with a slash, every segment is made of letters, digits and `._~:*{}-`, and none is a dot segment.
func RouteClean(r string) bool {
	if !strings.HasPrefix(r, "/") {
		return false
	}
	for _, s := range strings.Split(r, "/") {
		if s == "." || s == ".." {
			return false
		}
		for i := 0; i < len(s); i++ {
			c := s[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("._~:*{}-", c) >= 0) {
				return false
			}
		}
	}
	return true
}

// RouteUnder reports whether the canonical route is base or below it.
func RouteUnder(route, base string) bool {
	return base == "/" || route == base || strings.HasPrefix(route, base+"/")
}

// CheckSurfaceRules is what an install (not a scan of an extension that is already installed, which stays lenient: the shell drops what breaks a rule and
// the extension keeps loading) requires of the surfaces a manifest declares: plain nav routes; for a third party (not IsReservedID) every command id in the
// extension's own namespace; every `onRoute:` event at or under one of the extension's own nav routes.
func (m *Manifest) CheckSurfaceRules() error {
	_, raw := m.rawSurfaces()
	cmds, _ := m.Surfaces() // none for a framed page: the shell keys its commands by extension
	for _, r := range raw {
		if !RouteClean(r) {
			return fmt.Errorf("contributes.nav: the route %q must be a plain path (letters, digits and ._~:*{}- in each segment, no dot segment, ?, #, backslash or space)", r)
		}
	}
	if IsReservedID(m.ID) {
		return nil
	}
	for _, c := range cmds {
		if !InNamespace(m.ID, c) {
			return fmt.Errorf("contributes.commands: the command id %q must be %q or start with %q", c, m.ID, m.ID+".")
		}
	}
	_, routes := m.Surfaces()
	for _, ev := range m.ActivationEvents {
		v, ok := strings.CutPrefix(ev, "onRoute:")
		if !ok {
			continue
		}
		c := CanonRoute(v)
		if !slices.ContainsFunc(routes, func(r string) bool { return RouteUnder(c, r) }) {
			return fmt.Errorf("activationEvents: onRoute:%s must be a page the extension declares in contributes.nav, or below one", v)
		}
	}
	return nil
}
