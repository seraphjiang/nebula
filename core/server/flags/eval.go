package flags

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"slices"

	"nebula.dev/nebula/core/server/tenant"
)

// Subject is the evaluation context: who is asking.
type Subject struct {
	Tenant string
	User   string
	Roles  []string
}

// SubjectFrom builds the evaluation context from the authenticated principal.
func SubjectFrom(p tenant.Principal) Subject {
	return Subject{Tenant: p.TenantID, User: p.UserID, Roles: p.Roles}
}

// Bucket places a subject id into [0, 100) deterministically for a flag. It is stable across restarts and
// processes (SHA-256 of flag key and id), independent between flags, and uniform.
func Bucket(flagKey, id string) float64 {
	h := sha256.Sum256([]byte(flagKey + "\x00" + id))
	return float64(binary.BigEndian.Uint64(h[:8])%10000) / 100
}

func (r Rule) matches(flagKey string, s Subject) bool {
	if len(r.Tenants) > 0 && !slices.Contains(r.Tenants, s.Tenant) {
		return false
	}
	if len(r.Users) > 0 && !slices.Contains(r.Users, s.User) {
		return false
	}
	if len(r.Roles) > 0 && !slices.ContainsFunc(s.Roles, func(x string) bool { return slices.Contains(r.Roles, x) }) {
		return false
	}
	if r.Percent != nil {
		id := s.Tenant + "/" + s.User
		if r.By == "tenant" {
			id = s.Tenant
		}
		return Bucket(flagKey, id) < *r.Percent
	}
	return true
}

func result(d Def, variant, reason string) Result {
	return Result{Key: d.Key, Variant: variant, Enabled: variant != Off, Reason: reason, Known: true}
}

// evaluate resolves a normalized definition for a subject. killed forces the kill variant.
func evaluate(d Def, s Subject, killed string) Result {
	switch {
	case killed != "":
		return result(d, d.KillVariant, killed)
	case d.Kill:
		return result(d, d.KillVariant, "kill-switch")
	}
	for i, r := range d.Rules {
		if r.matches(d.Key, s) {
			return result(d, r.Serve, fmt.Sprintf("rule[%d]", i))
		}
	}
	return result(d, d.Default, "default")
}
