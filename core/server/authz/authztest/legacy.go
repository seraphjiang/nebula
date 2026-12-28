package authztest

// LegacyStorage is today's decision for an extension storage document, extracted as a pure function for the migration oracle
// (X37.2a, S-045). It is what extkv and the scope check do before any resource model: a document in scope `user` is reachable by its
// owner only; a document in scope `tenant` is readable by everyone with the read scope and written or deleted by admins only; and
// every operation first needs its scope (read for read, write for write and delete). Another tenant reaches nothing. A test in
// core/server/extkv runs the real code against this function so the two cannot drift apart.
type LegacyDoc struct {
	Tenant string
	Scope  string // "user" or "tenant"
	Owner  string // the owning user id for scope user, "" for scope tenant
}

type LegacyCaller struct {
	Tenant string
	ID     string
	Scopes []string
}

func (c LegacyCaller) has(s string) bool {
	for _, x := range c.Scopes {
		if x == s || x == "admin" && (s == "read" || s == "write") {
			return true
		}
	}
	return false
}

// LegacyAllows answers for the actions read, write and delete (visible counts as read).
func LegacyAllows(c LegacyCaller, d LegacyDoc, action string) bool {
	if c.Tenant == "" || c.Tenant != d.Tenant {
		return false
	}
	write := action == "write" || action == "delete"
	if write && !c.has("write") || !write && !c.has("read") {
		return false
	}
	switch d.Scope {
	case "user":
		return d.Owner == c.ID
	case "tenant":
		return !write || c.has("admin")
	}
	return false
}
