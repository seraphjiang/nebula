package manifest

import "strings"

// ReservedPrefixes are the id namespaces no tenant, registry, center or upload may use (S-004, X45.0d): nebula. is the project's own
// first-party set (the managed dashboard documents, the revocation authority and the first-party checks key on it) and core. belongs to the
// shell. They install only from the operator's own catalog or from a package signed by the first-party release key.
var ReservedPrefixes = []string{"nebula.", "core."}

// IsReservedID reports whether id is, or imitates, a reserved id. The comparison is on a normalised form so that case, surrounding or
// embedded white space, a trailing dot and any non ASCII character (a look-alike letter) cannot slip through: an id that is not plain
// ASCII is treated as reserved because the manifest schema accepts no such id anyway.
func IsReservedID(id string) bool {
	n := strings.ToLower(strings.TrimRight(strings.TrimSpace(id), "."))
	for i := 0; i < len(n); i++ {
		if n[i] >= 0x80 || n[i] <= ' ' || n[i] == 0x7f {
			return true
		}
	}
	for _, p := range ReservedPrefixes {
		if n == strings.TrimSuffix(p, ".") || strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}
