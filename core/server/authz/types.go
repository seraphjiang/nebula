// Package authz is the central, deny by default authorization engine (X36.3a, ADR 0004, docs/AUTHORIZATION.md).
//
// A resource is (tenant, type, id) with an owner. A principal may act on it when the UNION of three sources allows the
// action: the type level permissions of its roles (scopes), ownership, and the object level grants (user, group,
// everyone). There is no explicit deny in v1. Everything else is denied, a caller without `visible` gets the same
// "hidden" answer as for a missing id, and any error while deciding is a denial (fail closed).
//
// This first slice is uncached: every decision reads the store. The cache (docs/POLICY-ENGINE.md) comes later and
// must stay equal to this implementation (authztest.CacheEquivalence).
package authz

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"nebula.dev/nebula/core/server/tenant"
)

// Actions. visible < read < write by implication; delete and share are separate; admin implies all. Create and
// CreateShared are type level (no object exists yet).
const (
	Visible      = "visible"
	Read         = "read"
	Write        = "write"
	Delete       = "delete"
	Share        = "share"
	Admin        = "admin"
	Create       = "create"
	CreateShared = "create_shared" // create an object nobody owns, for the whole workspace (today: tenant scoped storage, admin only)

	// Execute is a type specific action (a type lists it in TypeDef.Actions; today the workflow type): start something the object
	// describes. User decision 2026-12-28 (docs/WORKFLOWS.md 4.2a, 9.1, S-062): it is separate from read and write, NEVER implied by
	// write or by a role's "*", never given to everyone (grants and creates refuse it), and grantable to users and groups by whoever
	// holds it and may share. Only the owner, an object admin and an explicit grant hold it.
	Execute = "execute"

	// Use is the second type specific action (service identities, ADR 0009, SERVICE-IDENTITIES 4): lend the identity's authority to a
	// job or workflow. Same rules as Execute (R55-02 style): separate from read and write, never implied by write, admin or a role's "*",
	// never given to everyone, held by the owner and by explicit grant, and handed on only by someone who holds it. A token never
	// holds it: only a signed-in session (or a token with the admin scope, for the admin tooling) can exercise it.
	Use = "use"
)

var objectActions = []string{Visible, Read, Write, Delete, Share, Admin}

// typeSpecific are the actions a type may add to the six. A type that does not list one answers it with no_such_action.
var typeSpecific = []string{Execute, Use}

// actionsOf returns the object actions that exist for the type: the six plus its own.
func actionsOf(td TypeDef) []string {
	out := slices.Clone(objectActions)
	for _, a := range td.Actions {
		if slices.Contains(typeSpecific, a) && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

func typeHas(td TypeDef, action string) bool { return slices.Contains(actionsOf(td), action) }

// levelMissingAction reports whether the level carries a type specific action the type does not have.
func levelMissingAction(td TypeDef, level string) bool {
	for _, a := range levelActions[level] {
		if slices.Contains(typeSpecific, a) && !typeHas(td, a) {
			return true
		}
	}
	return false
}

// levelHasTypeSpecific reports whether the level carries execute or use (actions nobody holds on a workspace object).
func levelHasTypeSpecific(level string) bool {
	for _, a := range levelActions[level] {
		if slices.Contains(typeSpecific, a) {
			return true
		}
	}
	return false
}

// IsTypeAction reports the actions that are checked against a type, not an object.
func IsTypeAction(a string) bool { return a == Create || a == CreateShared }

// Levels are what a grant gives. A level is a set of actions; `manage` is the preset "can edit, delete and share".
var levelActions = map[string][]string{
	Visible:  {Visible},
	Read:     {Visible, Read},
	Write:    {Visible, Read, Write},
	Delete:   {Visible, Read, Delete},
	Share:    {Visible, Read, Share},
	"manage": {Visible, Read, Write, Delete, Share},
	Admin:    {Visible, Read, Write, Delete, Share, Admin},
	// execute: may start it; may see it exists. It does NOT include read (a starter reads their own runs only, WORKFLOWS 9.1) and no
	// level of the six includes execute. Valid only on a type that lists the action.
	Execute: {Visible, Execute},
	// use: may lend the identity's authority; may see it exists. It does NOT include read (a binder sees the metadata only through read).
	Use: {Visible, Use},
}

// LevelActions returns the actions a level carries (nil for an unknown level).
func LevelActions(level string) []string { return slices.Clone(levelActions[level]) }

// ValidLevel reports a known level name.
func ValidLevel(level string) bool { _, ok := levelActions[level]; return ok }

// Kind is the kind of a principal in a grant.
type Kind string

const (
	KindUser     Kind = "user"
	KindGroup    Kind = "group"
	KindEveryone Kind = "everyone" // every person of the tenant (not service identities)
	KindService  Kind = "service"  // a service identity (X35.3): no decision is ever allowed for it (valid() is false) and grants to it are refused until direct grants are designed
)

// EveryoneID is the principal id stored for the everyone grant.
const EveryoneID = "*"

// Principal is who acts. Built from the credential (FromTenant), never from a request body.
type Principal struct {
	Tenant string
	ID     string
	Kind   Kind
	// Groups are the groups the person belongs to: "local:<name>" and "idp:<name>" groups (X36.3b) and, kept for the grants made before
	// local groups existed, the person's role names. A local group id always carries its prefix, role names may not start with "local:" or
	// "idp:" (refused at creation, dropped here), so a role never matches a grant to a group; a bare name that is both a role and a
	// local group is refused at creation (R58-04, R58-06).
	Groups []string
	// Session is true for a signed-in user session (not an API token or an OAuth grant). The execute action accepts a session or the
	// distinct `run` scope (R55-02).
	Session bool
	// Scopes are the credential's scopes: the ceiling (a credential can never exceed them) and the base of the role permissions.
	Scopes []string
}

// FromTenant builds the principal from the authenticated one. A principal without tenant or user id is returned as is and
// every check on it is denied.
func FromTenant(p tenant.Principal) Principal {
	groups := slices.Clone(p.Roles)
	// a role called like a group id would match grants to that group (R58-04): the names are refused at creation, and a legacy one
	// is left out here
	groups = slices.DeleteFunc(groups, func(r string) bool { return strings.HasPrefix(r, "local:") || strings.HasPrefix(r, "idp:") })
	for _, g := range p.Groups {
		if !slices.Contains(groups, g) {
			groups = append(groups, g)
		}
	}
	kind := KindUser
	if p.AuthMethod == tenant.AuthService {
		kind = KindService // fail closed: the engine decides nothing for a service principal (valid() is false), whatever its scopes say
	}
	return Principal{Tenant: p.TenantID, ID: p.UserID, Kind: kind, Groups: groups, Scopes: slices.Clone(p.Scopes), Session: p.AuthMethod == tenant.AuthSession}
}

// HasScope applies the same rule as tenant.Principal.HasScope (admin implies the four standard scopes).
func (p Principal) HasScope(scope string) bool {
	return tenant.Principal{Scopes: p.Scopes}.HasScope(scope)
}

func (p Principal) valid() bool { return p.Tenant != "" && p.ID != "" && p.Kind == KindUser }

// Ref names a resource. For a type level action ID may be empty.
type Ref struct{ Tenant, Type, ID string }

func (r Ref) String() string { return r.Type + "/" + r.ID }

// Applies says which objects a role permission covers.
type Applies string

const (
	AppliesAll     Applies = "all"     // every object of the type
	AppliesOwn     Applies = "own"     // objects the principal owns (already implied by ownership)
	AppliesUnowned Applies = "unowned" // objects nobody owns (workspace objects)
)

// RolePerm is a type level permission: a principal holding Scope gets Actions on the objects it Applies to. ("*" is every action.)
type RolePerm struct {
	Scope   string
	Applies Applies
	Actions []string
}

// Sharing is the ceiling of what an owner may share.
type Sharing struct {
	// Everyone is the most an owner may give to everyone in the workspace: "none", "read" or "write".
	Everyone string
	Groups   bool
	Users    bool
}

// TypeDef declares a resource type. Core registers its types in Go; extensions declare theirs in the manifest later (X36.3c).
type TypeDef struct {
	Name  string // <namespace>.<name>
	Title string
	// Actions lists the type specific actions the type has beside the six ("execute" and "use" exist).
	Actions   []string
	RolePerms []RolePerm
	Sharing   Sharing
	// Ceilings names, per generic ceiling scope ("read", "write", "admin"), one more scope the type accepts for it: a token that holds
	// the named scope passes the ceiling of the actions that need the generic one, on this type only (alerting: alerts:read, alerts:write,
	// alerts:admin, ALERTING 9). It widens nothing by itself: role permissions, ownership and grants still decide.
	Ceilings map[string]string
	// OwnerOnly names actions of this type that only the object's owner may hand out: lend (grant or add to a group that holds it) or take back. A person who
	// was lent such an action holds it for themselves and cannot pass it on, whatever else they hold (an administrator's `share`, for one). A grant of it made
	// by anyone but the owner (or the system, for adoption) does not count when the object is read (service identities: `use`, X25.p27a).
	OwnerOnly []string
}

var typeNameRe = regexp.MustCompile(`^[a-z0-9]+(\.[a-z0-9-]+)+$`)
var idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// ValidID reports an id the store accepts (the same alphabet as extension storage keys).
func ValidID(id string) bool { return idRe.MatchString(id) }

// Registry holds the known types.
type Registry struct{ types map[string]TypeDef }

func NewRegistry() *Registry { return &Registry{types: map[string]TypeDef{}} }

// Register adds a type; a bad definition is an error, a second registration of a name too.
func (r *Registry) Register(d TypeDef) error {
	if !typeNameRe.MatchString(d.Name) {
		return fmt.Errorf("authz: bad type name %q", d.Name)
	}
	if _, dup := r.types[d.Name]; dup {
		return fmt.Errorf("authz: type %s registered twice", d.Name)
	}
	switch d.Sharing.Everyone {
	case "none", "read", "write":
	default:
		return fmt.Errorf("authz: type %s: sharing.everyone must be none, read or write", d.Name)
	}
	for _, rp := range d.RolePerms {
		switch rp.Applies {
		case AppliesAll, AppliesOwn, AppliesUnowned:
		default:
			return fmt.Errorf("authz: type %s: bad applies %q", d.Name, rp.Applies)
		}
		for _, a := range rp.Actions {
			if a != "*" && !slices.Contains(objectActions, a) && !IsTypeAction(a) && !(slices.Contains(typeSpecific, a) && slices.Contains(d.Actions, a)) {
				return fmt.Errorf("authz: type %s: unknown action %q", d.Name, a)
			}
		}
	}
	for _, a := range d.Actions {
		if !slices.Contains(typeSpecific, a) {
			return fmt.Errorf("authz: type %s: unknown type action %q", d.Name, a)
		}
	}
	r.types[d.Name] = d
	return nil
}

func (r *Registry) Get(name string) (TypeDef, bool) { d, ok := r.types[name]; return d, ok }

// Types lists the registered type names, sorted.
func (r *Registry) Types() []string {
	out := make([]string, 0, len(r.types))
	for n := range r.types {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// requiredScope is the credential ceiling of an action.
func requiredScope(action string) string {
	switch action {
	case Visible, Read:
		return "read"
	case CreateShared:
		return "admin"
	case Execute:
		return "run"
	case Use:
		return "admin"
	}
	return "write"
}

// ceilingOK applies the credential ceiling. Execute is the one action a session may do without holding the scope: a person who is
// signed in and holds execute on the object starts it (WORKFLOWS 5); every other credential needs the distinct `run` scope, which
// neither write nor admin implies (tenant.Principal.HasScope, R55-02).
func (p Principal) ceilingOK(td TypeDef, action string) bool {
	if (action == Execute || action == Use) && p.Session {
		return true
	}
	req := requiredScope(action)
	if p.HasScope(req) {
		return true
	}
	alt, ok := td.Ceilings[req]
	return ok && p.HasScope(alt)
}

// Decision is the answer of Can. Allow false with Hidden true means "answer as if it does not exist" (404); Allow false and
// Hidden false means the caller may know it exists (403). Err is set when the decision could not be made (always a denial).
type Decision struct {
	Allow  bool
	Hidden bool
	Reason string   // short code: owner, grant, role, ceiling, no_grant, no_such_type, tenant, error
	Via    []string // what allowed it, for the audit and the future simulator
	Err    error
}

var (
	ErrDenied   = errors.New("authz: denied")
	ErrNotFound = errors.New("authz: not found")
)

func hasAction(set []string, a string) bool {
	return slices.Contains(set, a) || slices.Contains(set, Admin) && !IsTypeAction(a)
}

func union(sets ...[]string) []string {
	m := map[string]bool{}
	for _, s := range sets {
		for _, a := range s {
			m[a] = true
		}
	}
	out := make([]string, 0, len(m))
	for a := range m {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

func sanitize(s string) string { return strings.TrimSpace(s) }

// AllActions lists the object actions the type has: the six and its own (execute, use).
func (d TypeDef) AllActions() []string { return actionsOf(d) }
