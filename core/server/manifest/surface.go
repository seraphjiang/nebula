package manifest

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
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

// RouteClean reports whether a nav route is a plain path: it starts with a slash, every segment is made of letters, digits and `._~:-`, and none is a dot segment.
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
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("._~:-", c) >= 0) {
				return false
			}
		}
	}
	return true
}

// RouteUnder reports whether the canonical route is base or below it. The root is not "above" anything: a page at `/` is its own address only (R186-02).
func RouteUnder(route, base string) bool {
	return route == base || strings.HasPrefix(route, base+"/")
}

// RoutesOverlap reports whether two canonical routes can answer the same address: compared segment by segment over the shorter one, a segment matches an equal one
// or a `:` parameter. It covers the same page, a parent and its child (`/reports` and `/reports/:`), and a literal under a parameter (`/reports/new` and `/reports/:`),
// because the router prefers the more specific page and so would hand a slice of the other's addresses over (R186-02).
func RoutesOverlap(a, b string) bool {
	x, y := strings.Split(strings.Trim(a, "/"), "/"), strings.Split(strings.Trim(b, "/"), "/")
	if a == "/" || b == "/" {
		return a == b
	}
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] != y[i] && x[i] != ":" && y[i] != ":" {
			return false
		}
	}
	return true
}

// Owner returns the longest id in ids that key is in the namespace of ("" when none): the extension with the most specific id owns a command id, so a
// shorter id cannot take what lies in the namespace of a longer one (`acme.reports` cannot declare `acme.reports.pro.x`, R186-03).
func Owner(key string, ids []string) string {
	best := ""
	for _, id := range ids {
		if InNamespace(id, key) && len(id) > len(best) {
			best = id
		}
	}
	return best
}

// trimsForReserved is the ONE trim rule of the reserved check, shared with the TypeScript twin: every Unicode White_Space rune plus U+FEFF (R189-01). Go's
// TrimSpace alone misses U+FEFF and JS trim() alone misses U+0085; trimming the union on both sides fails closed (`nebula` wrapped in either still counts as reserved).
func trimsForReserved(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF }

// ReservedNamespace reports whether an id lies in a reserved namespace (`nebula`, `core`, or under `nebula.` / `core.`), on the same normalised form IsReservedID
// uses. Unlike IsReservedID it does not treat a non-ASCII or blank id as reserved: it answers only "is this a name the platform keeps" (R188-01).
func ReservedNamespace(id string) bool {
	n := strings.ToLower(strings.TrimRight(strings.TrimFunc(id, trimsForReserved), "."))
	for _, p := range ReservedPrefixes {
		if n == strings.TrimSuffix(p, ".") || strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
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
	for _, id := range cmds { // R188-01: a name the platform keeps for itself, whether or not an extension uses it yet
		if ReservedNamespace(id) {
			return fmt.Errorf("the id %q is in a reserved namespace (nebula. and core. belong to the platform)", id)
		}
	}
	for _, id := range m.NavIDs() { // X25.p41-3: its own words, so the hint can speak of nav ids
		if ReservedNamespace(id) {
			return fmt.Errorf("contributes.nav: the nav id %q is in a reserved namespace (nebula. and core. belong to the platform)", id)
		}
	}
	for _, c := range cmds {
		if !InNamespace(m.ID, c) {
			return fmt.Errorf("contributes.commands: the command id %q must be %q, or start with %q followed by a name", c, m.ID, m.ID+".")
		}
	}
	_, routes := m.Surfaces()
	for _, r := range routes {
		if r == "/" {
			return fmt.Errorf("contributes.nav: a third-party page cannot be the root %q", "/")
		}
	}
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

func slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range asciiLower(s) { // ASCII fold only, as the shell does: U+0130 and the like are not letters here (R187-04)
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-' {
			b.WriteRune(r)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// AutomationIDs returns the `ext.<extension>.<name>` ids the shell computes for this manifest's commands and declared agent actions (shell/ext/autoid.ts). Two
// extensions that compute the same id make the shell move both to the `/` form, so an install that would do that to an installed extension is refused (R186-04).
// A framed page's commands are keyed by extension and have no such id.
func (m *Manifest) AutomationIDs() []string {
	cmds, _ := m.Surfaces()
	names := append([]string{}, cmds...)
	var c struct {
		Contributes struct {
			Agent struct {
				SafeActions []string `json:"safeActions"`
				Tools       []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"agent"`
		} `json:"contributes"`
	}
	if json.Unmarshal(m.Raw, &c) == nil && !PageFrameJSON(m.Raw) {
		names = append(names, c.Contributes.Agent.SafeActions...)
		for _, t := range c.Contributes.Agent.Tools {
			names = append(names, t.Name)
		}
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, "ext."+slug(m.ID)+"."+slug(n))
	}
	return out
}

// Slug is the shell's slug (shell/ext/autoid.ts) for the parts of an automation id: ASCII lower case, a run of anything outside `a-z0-9_.-` becomes one `-`,
// no `-` at either end. Exported for the shared table test (testdata/surface-canon.json, "slug").
func Slug(s string) string { return slug(s) }

// NavIDs returns the ids of contributes.nav.
func (m *Manifest) NavIDs() []string {
	var c struct {
		Contributes struct {
			Nav []struct {
				ID string `json:"id"`
			} `json:"nav"`
		} `json:"contributes"`
	}
	if json.Unmarshal(m.Raw, &c) != nil {
		return nil
	}
	var out []string
	for _, n := range c.Contributes.Nav {
		if n.ID != "" {
			out = append(out, n.ID)
		}
	}
	return out
}
