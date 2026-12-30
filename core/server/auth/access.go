package auth

// Groups, roles and bindings (X36.3b, ADR 0004 sections 3 and 4, docs/AUTHORIZATION.md sections 3 and 4).
//
//   - A group is "local:<name>" (managed here, members are people of the tenant) or "idp:<name>" (members come from the group claim of
//     a verified login, read only). The prefix is part of the id, so a local group can never take the name of an identity provider
//     group, of a role, or of another tenant's group (S-019 area, ADR 0004 section 9).
//   - A role is the existing named set of scopes and datasources. Built in roles are immutable; docs/AUTHORIZATION.md role templates
//     are copies an administrator edits.
//   - A binding gives a role to a person or a group. Effective roles of a request are the person's own roles plus every binding of the
//     person and of each group they belong to, computed per request (nothing is cached in a credential, S-038).
//
// Rules enforced here, in the service, so every caller (REST, MCP, the alias routes, tests) gets them:
//   - escalation refusal: nobody creates, edits or binds a role containing a scope or datasource they do not hold themselves;
//   - last administrator guard: a change that leaves a tenant that has an active administrator without one is refused;
//   - no ghost principals: a binding or membership names a person or group that exists now;
//   - every change is audited before it commits (no audit writer, no change) and bumps the tenant policy epoch.

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/tenant"
)

const (
	localPrefix = "local:"
	idpPrefix   = "idp:"
	// maxIdPGroups bounds the registry of identity provider groups per tenant (a claim is verified, but a misconfigured provider
	// could send thousands of names). Membership still works beyond it; only the listing and the pickers stop growing.
	maxIdPGroups = 5000
	maxLocalGrps = 1000
	maxMembers   = 5000
)

var localNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// validIdpName accepts a group name as an identity provider sends it: printable, no control characters, at most 256 bytes.
// reservedRoleName: role names share the namespace of group ids in an access list (R58-04), so a role cannot be called like one.
func reservedRoleName(n string) bool {
	return strings.HasPrefix(n, localPrefix) || strings.HasPrefix(n, idpPrefix)
}

func validIdpName(n string) bool {
	if n == "" || len(n) > 256 || n != strings.TrimSpace(n) {
		return false
	}
	for _, r := range n {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return false
		}
	}
	return true
}

// dbq is what a query needs: the database or a transaction.
type dbq interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

// accessState is the service state of this file (a mutex that serialises access changes so the last administrator guard cannot be
// raced, and the change hooks).
type accessState struct {
	mu     sync.Mutex
	hooks  []func(ctx context.Context, tenantID string) error                             // before a change commits (the engine bumps its epoch); an error refuses the change
	gone   []func(ctx context.Context, tenantID, groupID string) error                    // when a local group is deleted or created (grants naming it go); an error refuses the change
	gate   func(ctx context.Context, tenantID, actorID, groupID string) ([]string, error) // see SetMemberGate
	hookMu sync.Mutex
}

// OnAccessChange registers a hook called for every change of groups, memberships, roles, bindings and users, just before it commits.
// An error from it refuses the change (fail closed: a policy change that could not be announced must not happen, R58-05).
func (s *Service) OnAccessChange(h func(ctx context.Context, tenantID string) error) {
	s.acc.hookMu.Lock()
	defer s.acc.hookMu.Unlock()
	s.acc.hooks = append(s.acc.hooks, h)
}

// OnGroupRemoved registers a hook that removes the grants naming a local group. It runs when the group is deleted and again when a
// group of that name is created, so a failed cleanup can never revive old grants (docs/SHARING.md rule 5, R58-05). An error refuses the change.
func (s *Service) OnGroupRemoved(h func(ctx context.Context, tenantID, groupID string) error) {
	s.acc.hookMu.Lock()
	defer s.acc.hookMu.Unlock()
	s.acc.gone = append(s.acc.gone, h)
}

// SetMemberGate registers the escalation check of adding a person to a group beyond roles: access the group lends that only an owner may hand out (the use of
// a service identity, X25.p27a). It returns the objects the group lends such access of, which go into the audit row of the addition, and an error to refuse it
// (an API error: the refusal is audited as denied).
func (s *Service) SetMemberGate(g func(ctx context.Context, tenantID, actorID, groupID string) ([]string, error)) {
	s.acc.hookMu.Lock()
	defer s.acc.hookMu.Unlock()
	s.acc.gate = g
}

func (s *Service) changed(ctx context.Context, tenantID string) error {
	s.acc.hookMu.Lock()
	hs := slices.Clone(s.acc.hooks)
	s.acc.hookMu.Unlock()
	for _, h := range hs {
		if err := h(ctx, tenantID); err != nil {
			s.log.Error("auth: policy epoch hook failed", "err", err)
			return errPolicyHook()
		}
	}
	return nil
}

func (s *Service) groupGone(ctx context.Context, tenantID, groupID string) error {
	s.acc.hookMu.Lock()
	hs := slices.Clone(s.acc.gone)
	s.acc.hookMu.Unlock()
	for _, h := range hs {
		if err := h(ctx, tenantID, groupID); err != nil {
			s.log.Error("auth: group cleanup hook failed", "err", err)
			return errPolicyHook()
		}
	}
	return nil
}

func errPolicyHook() error {
	return apierr.New(503, "access_unavailable", "the access change could not be applied everywhere", "Nothing was changed. Try again.")
}

// ---- errors ----

func errLastAdmin() error {
	return apierr.Conflict("last_admin", "this would leave the workspace without an administrator",
		"Give another active person the admin role here first (administrators who only get the role from your identity provider do not count), then make this change.")
}

func errEscalation(what string) error {
	return apierr.Forbidden("escalation_refused", "you cannot give access you do not have yourself ("+what+")",
		"Ask an administrator who holds it, or choose a role within your own access.")
}

func errNoAudit() error {
	return apierr.New(503, "audit_unavailable", "access cannot be changed while the audit log is unavailable", "Try again once the audit log is back.")
}

// ---- hold check (escalation refusal) ----

// CheckHold refuses when actor does not hold every scope and every datasource of the roles. An administrator holds read, write,
// query, agent and admin; `approve:auto` and `run` are never implied by admin (tenant.Principal.HasScope), so only someone who holds
// them explicitly (an operator credential, a role that carries them) can hand them on.
func (s *Service) CheckHold(ctx context.Context, actor tenant.Principal, roleNames []string) error {
	tab, err := s.roleTable(ctx, actor.TenantID)
	if err != nil {
		return err
	}
	for _, n := range roleNames {
		r, ok := tab[n]
		if !ok {
			return apierr.Validation("unknown role "+n, "List roles with GET /v1/access/roles.")
		}
		if err := holdsRole(actor, r); err != nil {
			return err
		}
	}
	return nil
}

func holdsRole(actor tenant.Principal, r Role) error {
	for _, sc := range r.Scopes {
		if !actor.HasScope(sc) {
			return errEscalation("scope " + sc + " of role " + r.Name)
		}
	}
	for _, d := range r.Datasources {
		switch {
		case d == "*" && actor.Datasources != nil && !slices.Contains(actor.Datasources, "*"):
			return errEscalation("all data sources, in role " + r.Name)
		case d != "*" && !actor.MayUseDatasource(d):
			return errEscalation("data source " + d + " of role " + r.Name)
		}
	}
	return nil
}

// holdsStoredQ is the hold check for the EXISTING definition of roles an actor is about to take away or overwrite (R86-02). Removing is not a
// grant, but a restricted administrator who could cut other people off from data sources he cannot reach, or demote a full administrator,
// holds a power his own limit was meant to refuse; disabling a person is already checked the same way (holdsTargetQ). A role that does not
// exist is skipped (the caller answers not found).
func (s *Service) holdsStoredQ(ctx context.Context, q dbq, actor tenant.Principal, names ...string) error {
	tab, err := s.roleTableQ(ctx, q, actor.TenantID)
	if err != nil {
		return err
	}
	for _, n := range names {
		if r, ok := tab[n]; ok {
			// approve:auto and run are never implied by admin, so no ordinary administrator holds them; taking them away is not what
			// the limit is about (the data source list and the scopes an administrator does hold are)
			keep := make([]string, 0, len(r.Scopes))
			for _, sc := range r.Scopes {
				if sc != "approve:auto" && sc != "run" || actor.HasScope(sc) {
					keep = append(keep, sc)
				}
			}
			r.Scopes = keep
			if err := holdsRole(actor, r); err != nil {
				return err
			}
		}
	}
	return nil
}

// groupRolesQ lists the roles bound to a group (the roles its members hold through it).
func (s *Service) groupRolesQ(ctx context.Context, q dbq, tenantID, groupID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT role FROM bindings WHERE tenant_id=? AND kind='group' AND principal=?`, tenantID, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---- audit and the change pipeline ----

// mutate runs fn in a transaction with the last administrator guard and the audit row, then commits (unless dry). Order, so that a
// failure never leaves a change without its row: fn, guard, audit row, commit, hooks. A refusal writes an audit row with outcome
// "denied" and the reason. needAudit false is for the alias routes that never had one (they audit when a writer exists).
func (s *Service) mutate(ctx context.Context, actor tenant.Principal, action, target string, detail map[string]any, dry, needAudit bool, fn func(tx *sql.Tx) error) error {
	aud := s.cfg.Audit
	if aud == nil && needAudit {
		return errNoAudit()
	}
	s.acc.mu.Lock()
	defer s.acc.mu.Unlock()
	deny := func(err error) error {
		if aud != nil && !dry {
			d := map[string]any{}
			for k, v := range detail {
				d[k] = v
			}
			var ae *apierr.Error
			if errors.As(err, &ae) {
				d["reason"] = ae.Code
			}
			_ = aud.Record(ctx, audit.Entry{Action: action, Target: target, Outcome: "denied", Detail: d, Tenant: actor.TenantID, Actor: actor.UserID})
		}
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	before, err := s.activeAdmins(ctx, tx, actor.TenantID)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		var ae *apierr.Error
		if errors.As(err, &ae) {
			return deny(err)
		}
		return err
	}
	after, err := s.activeAdmins(ctx, tx, actor.TenantID)
	if err != nil {
		return err
	}
	if len(before) > 0 && len(after) == 0 {
		return deny(errLastAdmin())
	}
	if dry {
		return nil
	}
	if aud != nil {
		if err := aud.Record(ctx, audit.Entry{Action: action, Target: target, Outcome: "ok", Detail: detail, Tenant: actor.TenantID, Actor: actor.UserID}); err != nil {
			return errNoAudit() // no audit row, no change
		}
	}
	// the policy epoch moves before the commit: if it cannot, nothing changes. A commit that fails afterwards leaves an extra bump,
	// which only makes a cache refill.
	if err := s.changed(ctx, actor.TenantID); err != nil {
		return err
	}
	return tx.Commit()
}

// activeAdmins lists the active (not disabled) users who hold the admin scope through their own roles, a binding or a group.
func (s *Service) activeAdmins(ctx context.Context, q dbq, tenantID string) ([]string, error) {
	tab, err := s.roleTableQ(ctx, q, tenantID)
	if err != nil {
		return nil, err
	}
	isAdminRole := func(r string) bool {
		role, ok := tab[r]
		return ok && slices.Contains(role.Scopes, "admin")
	}
	bound := map[string][]string{} // kind|principal -> roles
	rows, err := q.QueryContext(ctx, `SELECT kind, principal, role FROM bindings WHERE tenant_id=?`, tenantID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k, p, r string
		if err := rows.Scan(&k, &p, &r); err != nil {
			rows.Close()
			return nil, err
		}
		if isAdminRole(r) && !strings.HasPrefix(p, idpPrefix) { // an identity provider group can lose its members at the next login (R58-07)
			bound[k+"|"+p] = append(bound[k+"|"+p], r)
		}
	}
	rows.Close()
	members := map[string][]string{} // user -> local group ids
	mrows, err := q.QueryContext(ctx, `SELECT user_id, grp FROM local_group_members WHERE tenant_id=?`, tenantID)
	if err != nil {
		return nil, err
	}
	for mrows.Next() {
		var u, g string
		if err := mrows.Scan(&u, &g); err != nil {
			mrows.Close()
			return nil, err
		}
		members[u] = append(members[u], localPrefix+g)
	}
	mrows.Close()
	urows, err := q.QueryContext(ctx, `SELECT id, roles, groups, disabled, ext_issuer FROM users WHERE tenant_id=?`, tenantID)
	if err != nil {
		return nil, err
	}
	defer urows.Close()
	var out []string
	for urows.Next() {
		var id, roles, groups, issuer string
		var dis int
		if err := urows.Scan(&id, &roles, &groups, &dis, &issuer); err != nil {
			return nil, err
		}
		if dis != 0 {
			continue
		}
		// roles of a person the trusted proxy vouches for are rewritten from its allowlist on every request: not a durable administrator
		admin := issuer != proxyIssuer && slices.ContainsFunc(parseList(roles), isAdminRole) || len(bound["user|"+id]) > 0
		for _, g := range members[id] {
			admin = admin || len(bound["group|"+g]) > 0
		}
		if admin {
			out = append(out, id)
		}
	}
	return out, urows.Err()
}

// guardUserChange is the last administrator guard for the user routes (disable, roles, delete). change applies the change inside a
// transaction that is always rolled back: it only answers whether the tenant would be left without an administrator.
func (s *Service) guardUserChange(ctx context.Context, tenantID string, change func(tx *sql.Tx) error) error { // the caller holds s.acc.mu
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	before, err := s.activeAdmins(ctx, tx, tenantID)
	if err != nil {
		return err
	}
	if err := change(tx); err != nil {
		return err
	}
	after, err := s.activeAdmins(ctx, tx, tenantID)
	if err != nil {
		return err
	}
	if len(before) > 0 && len(after) == 0 {
		return errLastAdmin()
	}
	return nil
}

// ---- groups ----

// Group is a local or identity provider group as the API shows it.
type Group struct {
	ID          string   `json:"id"`     // local:<name> or idp:<name>
	Name        string   `json:"name"`   // without the prefix
	Source      string   `json:"source"` // local | idp
	Description string   `json:"description,omitempty"`
	MemberCount int      `json:"memberCount"`
	Roles       []string `json:"roles"`
	Members     []Member `json:"members,omitempty"` // only in the detail of one group
}

// Member is one person in a group.
type Member struct {
	ID       string `json:"id"`
	Username string `json:"name"`
}

func splitGroupID(id string) (source, name string, ok bool) {
	switch {
	case strings.HasPrefix(id, localPrefix) && localNameRe.MatchString(id[len(localPrefix):]):
		return "local", id[len(localPrefix):], true
	case strings.HasPrefix(id, idpPrefix) && validIdpName(id[len(idpPrefix):]):
		return "idp", id[len(idpPrefix):], true
	}
	return "", "", false
}

// groupIDsQ returns the groups a person belongs to now: local memberships and the identity provider groups of their last login.
func (s *Service) groupIDsQ(ctx context.Context, q dbq, u *User) ([]string, error) {
	var out []string
	for _, g := range u.Groups {
		out = append(out, idpPrefix+g)
	}
	rows, err := q.QueryContext(ctx, `SELECT grp FROM local_group_members WHERE tenant_id=? AND user_id=?`, u.tenantID, u.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var g string
		if err := rows.Scan(&g); err != nil {
			return nil, err
		}
		out = append(out, localPrefix+g)
	}
	sort.Strings(out)
	return slices.Compact(out), rows.Err()
}

func (s *Service) rolesOfGroups(ctx context.Context, q dbq, tenantID string) (map[string][]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT principal, role FROM bindings WHERE tenant_id=? AND kind='group' ORDER BY role`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var p, r string
		if err := rows.Scan(&p, &r); err != nil {
			return nil, err
		}
		out[p] = append(out[p], r)
	}
	return out, rows.Err()
}

// ListGroups lists the local groups and the identity provider groups the tenant has seen or declared, with member counts and bound roles.
func (s *Service) ListGroups(ctx context.Context, tenantID string) ([]Group, error) {
	roles, err := s.rolesOfGroups(ctx, s.db, tenantID)
	if err != nil {
		return nil, err
	}
	out := []Group{}
	rows, err := s.db.QueryContext(ctx, `SELECT g.name, g.description, (SELECT COUNT(*) FROM local_group_members m WHERE m.tenant_id=g.tenant_id AND m.grp=g.name)
		FROM local_groups g WHERE g.tenant_id=? ORDER BY g.name`, tenantID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		g := Group{Source: "local"}
		if err := rows.Scan(&g.Name, &g.Description, &g.MemberCount); err != nil {
			rows.Close()
			return nil, err
		}
		g.ID = localPrefix + g.Name
		g.Roles = orEmpty(roles[g.ID])
		out = append(out, g)
	}
	rows.Close()
	counts := map[string]int{}
	urows, err := s.db.QueryContext(ctx, `SELECT groups FROM users WHERE tenant_id=? AND groups<>'[]' AND disabled=0`, tenantID)
	if err != nil {
		return nil, err
	}
	for urows.Next() {
		var gs string
		if err := urows.Scan(&gs); err != nil {
			urows.Close()
			return nil, err
		}
		for _, g := range uniq(parseList(gs)) {
			counts[g]++
		}
	}
	urows.Close()
	irows, err := s.db.QueryContext(ctx, `SELECT name FROM idp_groups WHERE tenant_id=? ORDER BY name`, tenantID)
	if err != nil {
		return nil, err
	}
	defer irows.Close()
	for irows.Next() {
		g := Group{Source: "idp"}
		if err := irows.Scan(&g.Name); err != nil {
			return nil, err
		}
		g.ID = idpPrefix + g.Name
		g.MemberCount = counts[g.Name]
		g.Roles = orEmpty(roles[g.ID])
		out = append(out, g)
	}
	return out, irows.Err()
}

func orEmpty(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// GetGroup returns one group with its members. A group that does not exist is the same 404 for every tenant.
func (s *Service) GetGroup(ctx context.Context, tenantID, id string) (*Group, error) {
	src, name, ok := splitGroupID(id)
	if !ok {
		return nil, errNoGroup()
	}
	all, err := s.ListGroups(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	var g *Group
	for i := range all {
		if all[i].ID == id {
			g = &all[i]
		}
	}
	if g == nil {
		return nil, errNoGroup()
	}
	g.Members = []Member{}
	var rows *sql.Rows
	if src == "local" {
		rows, err = s.db.QueryContext(ctx, `SELECT u.id, u.username FROM local_group_members m JOIN users u ON u.tenant_id=m.tenant_id AND u.id=m.user_id
			WHERE m.tenant_id=? AND m.grp=? ORDER BY u.username LIMIT ?`, tenantID, name, maxMembers)
	} else {
		rows, err = s.db.QueryContext(ctx, `SELECT id, username FROM users, json_each(users.groups) j WHERE tenant_id=? AND j.value=? AND disabled=0 ORDER BY username LIMIT ?`, tenantID, name, maxMembers)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.ID, &m.Username); err != nil {
			return nil, err
		}
		g.Members = append(g.Members, m)
	}
	return g, rows.Err()
}

func errNoGroup() error {
	return apierr.NotFound("no such group", "List groups with GET /v1/access/groups.")
}

// CreateGroup adds a local group. The name is the whole identity: letters, digits and . _ - only.
func (s *Service) CreateGroup(ctx context.Context, actor tenant.Principal, name, description string, dry bool) (*Group, error) {
	if !localNameRe.MatchString(name) {
		return nil, apierr.Validation("invalid group name", "Use letters, digits and . _ - (at most 64 characters, starting with a letter or digit).")
	}
	if len(description) > 300 || strings.ContainsFunc(description, unicode.IsControl) {
		return nil, apierr.Validation("invalid description", "Use plain text, at most 300 characters.")
	}
	id := localPrefix + name
	err := s.mutate(ctx, actor, "access.group.create", id, map[string]any{"group": id}, dry, true, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM local_groups WHERE tenant_id=?`, actor.TenantID).Scan(&n); err != nil {
			return err
		}
		if n >= maxLocalGrps {
			return apierr.Conflict("too_many_groups", "this workspace has the most groups it can have", "Remove groups you no longer use.")
		}
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO local_groups(tenant_id,name,description,created_by,created_at) VALUES(?,?,?,?,?)`,
			actor.TenantID, name, description, actor.UserID, s.unix())
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return apierr.Conflict("group_exists", "a group with this name already exists", "Choose another name.")
		}
		tab, err := s.roleTableQ(ctx, tx, actor.TenantID)
		if err != nil {
			return err
		}
		if _, clash := tab[name]; clash { // R58-06: a bare name must mean one thing
			return apierr.Conflict("name_taken", "a role has this name", "Choose another name for the group; a name in an access list must mean one thing.")
		}
		if dry {
			return nil
		}
		return s.groupGone(ctx, actor.TenantID, id) // never revive grants an earlier group of this name left behind
	})
	if err != nil {
		return nil, err
	}
	return &Group{ID: id, Name: name, Source: "local", Description: description, Roles: []string{}}, nil
}

// UpdateGroup changes the description of a local group.
func (s *Service) UpdateGroup(ctx context.Context, actor tenant.Principal, id, description string, dry bool) error {
	src, name, ok := splitGroupID(id)
	if !ok || src != "local" {
		return s.readOnlyOrMissing(ctx, actor.TenantID, id)
	}
	if len(description) > 300 || strings.ContainsFunc(description, unicode.IsControl) {
		return apierr.Validation("invalid description", "Use plain text, at most 300 characters.")
	}
	return s.mutate(ctx, actor, "access.group.update", id, map[string]any{"group": id}, dry, true, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE local_groups SET description=? WHERE tenant_id=? AND name=?`, description, actor.TenantID, name)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return errNoGroup()
		}
		return nil
	})
}

func (s *Service) readOnlyOrMissing(ctx context.Context, tenantID, id string) error {
	if src, _, ok := splitGroupID(id); ok && src == "idp" {
		return apierr.Conflict("group_read_only", "this group comes from your identity provider and is managed there", "Change its members at the identity provider; bind roles to it with a binding.")
	}
	return errNoGroup()
}

// DeleteGroup removes a local group, its memberships and its bindings. Identity provider groups are read only.
func (s *Service) DeleteGroup(ctx context.Context, actor tenant.Principal, id string, dry bool) error {
	src, name, ok := splitGroupID(id)
	if !ok || src != "local" {
		return s.readOnlyOrMissing(ctx, actor.TenantID, id)
	}
	err := s.mutate(ctx, actor, "access.group.delete", id, map[string]any{"group": id}, dry, true, func(tx *sql.Tx) error {
		roles, err := s.groupRolesQ(ctx, tx, actor.TenantID, id) // the members lose what the group gave them: the actor must hold it (R86-02)
		if err != nil {
			return err
		}
		if err := s.holdsStoredQ(ctx, tx, actor, roles...); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM local_groups WHERE tenant_id=? AND name=?`, actor.TenantID, name)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return errNoGroup()
		}
		for _, q := range []string{`DELETE FROM local_group_members WHERE tenant_id=? AND grp=?`} {
			if _, err := tx.ExecContext(ctx, q, actor.TenantID, name); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM bindings WHERE tenant_id=? AND kind='group' AND principal=?`, actor.TenantID, id); err != nil {
			return err
		}
		if dry {
			return nil
		}
		return s.groupGone(ctx, actor.TenantID, id) // grants that name the group go with it; if that fails the group stays
	})
	return err
}

// AddMember puts an active person into a local group. Adding someone to a group that carries roles hands them those roles, so the
// actor must hold them (escalation refusal).
func (s *Service) AddMember(ctx context.Context, actor tenant.Principal, groupID, userRef string, dry bool) error {
	src, name, ok := splitGroupID(groupID)
	if !ok || src != "local" {
		return s.readOnlyOrMissing(ctx, actor.TenantID, groupID)
	}
	uid, _, found, err := s.LookupUser(ctx, actor.TenantID, userRef)
	if err != nil {
		return err
	}
	if !found {
		return apierr.New(422, "unknown_principal", "that person cannot be added", "Check the name; only active people of this workspace can be added.")
	}
	detail := map[string]any{"group": groupID, "user": uid}
	return s.mutate(ctx, actor, "access.member.add", groupID, detail, dry, true, func(tx *sql.Tx) error {
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM local_groups WHERE tenant_id=? AND name=?`, actor.TenantID, name).Scan(&one); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errNoGroup()
			}
			return err
		}
		roles, err := s.rolesOfGroups(ctx, tx, actor.TenantID)
		if err != nil {
			return err
		}
		tab, err := s.roleTableQ(ctx, tx, actor.TenantID)
		if err != nil {
			return err
		}
		for _, r := range roles[groupID] {
			if err := holdsRole(actor, tab[r]); err != nil {
				return err
			}
		}
		// access an owner alone may hand out (service identity use): only that owner may put someone in a group that holds it, and the row says so
		s.acc.hookMu.Lock()
		gate := s.acc.gate
		s.acc.hookMu.Unlock()
		if gate != nil {
			lent, err := gate(ctx, actor.TenantID, actor.UserID, groupID)
			if err != nil {
				return err
			}
			if len(lent) > 0 {
				detail["lendsUseOf"] = lent
			}
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM local_group_members WHERE tenant_id=? AND grp=?`, actor.TenantID, name).Scan(&n); err != nil {
			return err
		}
		if n >= maxMembers {
			return apierr.Conflict("group_full", "this group has the most members it can have", "")
		}
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO local_group_members(tenant_id,grp,user_id,added_by,added_at) VALUES(?,?,?,?,?)`, actor.TenantID, name, uid, actor.UserID, s.unix())
		return err
	})
}

// RemoveMember takes a person out of a local group (idempotent; the person may no longer exist).
func (s *Service) RemoveMember(ctx context.Context, actor tenant.Principal, groupID, userRef string, dry bool) error {
	src, name, ok := splitGroupID(groupID)
	if !ok || src != "local" {
		return s.readOnlyOrMissing(ctx, actor.TenantID, groupID)
	}
	uid := userRef
	if id, _, found, err := s.LookupUser(ctx, actor.TenantID, userRef); err == nil && found {
		uid = id
	}
	return s.mutate(ctx, actor, "access.member.remove", groupID, map[string]any{"group": groupID, "user": uid}, dry, true, func(tx *sql.Tx) error {
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM local_groups WHERE tenant_id=? AND name=?`, actor.TenantID, name).Scan(&one); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errNoGroup()
			}
			return err
		}
		roles, err := s.groupRolesQ(ctx, tx, actor.TenantID, groupID)
		if err != nil {
			return err
		}
		if err := s.holdsStoredQ(ctx, tx, actor, roles...); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM local_group_members WHERE tenant_id=? AND grp=? AND user_id=?`, actor.TenantID, name, uid)
		return err
	})
}

// ResolveGroup answers whether a name in an access list is a group of the tenant and returns its canonical id: a full id
// (local:ops, idp:ops), a role name (kept for grants made before local groups; a role is a group of its holders), or a bare name of
// a local group.
func (s *Service) ResolveGroup(ctx context.Context, tenantID, name string) (string, bool, error) {
	switch src, n, ok := splitGroupID(name); {
	case ok && src == "local":
		var one int
		err := s.db.QueryRowContext(ctx, `SELECT 1 FROM local_groups WHERE tenant_id=? AND name=?`, tenantID, n).Scan(&one)
		return name, err == nil, ignoreNoRows(err)
	case ok && src == "idp":
		var one int
		err := s.db.QueryRowContext(ctx, `SELECT 1 FROM idp_groups WHERE tenant_id=? AND name=?`, tenantID, n).Scan(&one)
		return name, err == nil, ignoreNoRows(err)
	}
	if has, err := s.HasRole(ctx, tenantID, name); err != nil || has {
		return name, has, err
	}
	if localNameRe.MatchString(name) {
		var one int
		err := s.db.QueryRowContext(ctx, `SELECT 1 FROM local_groups WHERE tenant_id=? AND name=?`, tenantID, name).Scan(&one)
		return localPrefix + name, err == nil, ignoreNoRows(err)
	}
	return "", false, nil
}

func ignoreNoRows(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// noteIdPGroups records the group names of a verified login (OIDC claim or trusted proxy header) so administrators can bind roles to
// them and share with them. It only ever adds, is bounded, and never fails a login.
func (s *Service) noteIdPGroups(ctx context.Context, tenantID string, groups []string) {
	if len(groups) == 0 {
		return
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM idp_groups WHERE tenant_id=?`, tenantID).Scan(&n); err != nil {
		s.log.Error("auth: idp groups", "err", err)
		return
	}
	now := s.unix()
	for _, g := range groups {
		if !validIdpName(g) {
			continue
		}
		res, err := s.db.ExecContext(ctx, `UPDATE idp_groups SET last_seen=? WHERE tenant_id=? AND name=?`, now, tenantID, g)
		if err != nil {
			s.log.Error("auth: idp groups", "err", err)
			return
		}
		if c, _ := res.RowsAffected(); c == 0 && n < maxIdPGroups {
			if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO idp_groups(tenant_id,name,source,first_seen,last_seen) VALUES(?,?,'claim',?,?)`, tenantID, g, now, now); err != nil {
				s.log.Error("auth: idp groups", "err", err)
				return
			}
			n++
		}
	}
}

// ---- bindings ----

// Binding gives a role to a person or a group.
type Binding struct {
	Kind          string `json:"kind"`      // user | group
	Principal     string `json:"principal"` // a user id, local:<name> or idp:<name>
	PrincipalName string `json:"principalName,omitempty"`
	Role          string `json:"role"`
	CreatedBy     string `json:"createdBy,omitempty"`
	CreatedAt     int64  `json:"-"`
}

// ListBindings lists the bindings of the tenant, optionally of one role or one principal.
func (s *Service) ListBindings(ctx context.Context, tenantID, role, principal string) ([]Binding, error) {
	q := `SELECT b.kind, b.principal, COALESCE(u.username,''), b.role, b.created_by FROM bindings b
		LEFT JOIN users u ON b.kind='user' AND u.tenant_id=b.tenant_id AND u.id=b.principal WHERE b.tenant_id=?`
	args := []any{tenantID}
	if role != "" {
		q += ` AND b.role=?`
		args = append(args, role)
	}
	if principal != "" {
		q += ` AND b.principal=?`
		args = append(args, principal)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY b.role, b.kind, b.principal`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Binding{}
	for rows.Next() {
		var b Binding
		if err := rows.Scan(&b.Kind, &b.Principal, &b.PrincipalName, &b.Role, &b.CreatedBy); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// PutBinding gives a role to a person or a group (idempotent). It refuses a ghost principal, a role that does not exist and, when
// hold is true, a role the actor does not hold. Returns whether a binding was added.
func (s *Service) PutBinding(ctx context.Context, actor tenant.Principal, b Binding, hold bool) (bool, error) {
	return s.putBinding(ctx, actor, b, hold, false)
}

// CheckBinding is PutBinding as a dry run.
func (s *Service) CheckBinding(ctx context.Context, actor tenant.Principal, b Binding) error {
	_, err := s.putBinding(ctx, actor, b, true, true)
	return err
}

func (s *Service) putBinding(ctx context.Context, actor tenant.Principal, b Binding, hold, dry bool) (added bool, err error) {
	target := b.Kind + "/" + b.Principal
	detail := map[string]any{"kind": b.Kind, "principal": b.Principal, "role": b.Role}
	err = s.mutate(ctx, actor, "access.binding.put", target, detail, dry, true, func(tx *sql.Tx) error {
		tab, err := s.roleTableQ(ctx, tx, actor.TenantID)
		if err != nil {
			return err
		}
		role, ok := tab[b.Role]
		if !ok {
			return apierr.Validation("unknown role "+b.Role, "List roles with GET /v1/access/roles.")
		}
		switch b.Kind {
		case "user":
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE tenant_id=? AND id=? AND disabled=0`, actor.TenantID, b.Principal).Scan(&n); err != nil {
				return err
			}
			if n == 0 { // a ghost (unknown, disabled, or another tenant's id: all the same answer)
				return apierr.New(422, "unknown_principal", "that person cannot be given a role", "Check the person; only active people of this workspace can be given a role.")
			}
		case "group":
			src, name, ok := splitGroupID(b.Principal)
			if !ok {
				return apierr.Validation("invalid group", "Name a group as local:<name> or idp:<name>.")
			}
			if src == "local" {
				var n int
				if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM local_groups WHERE tenant_id=? AND name=?`, actor.TenantID, name).Scan(&n); err != nil {
					return err
				}
				if n == 0 {
					return apierr.New(422, "unknown_principal", "that group cannot be given a role", "Create the group first.")
				}
			} else if !dry { // an identity provider group may be named before anyone of it logged in (the claim is the authority): declared
				now := s.unix()
				var n int
				if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM idp_groups WHERE tenant_id=?`, actor.TenantID).Scan(&n); err != nil {
					return err
				}
				if n < maxIdPGroups {
					if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO idp_groups(tenant_id,name,source,first_seen,last_seen) VALUES(?,?,'declared',?,?)`, actor.TenantID, name, now, now); err != nil {
						return err
					}
				}
			}
		default:
			return apierr.Validation("kind must be user or group", "Bind a role to a person or to a group; everyone and service identities are not bindable.")
		}
		if hold {
			if err := holdsRole(actor, role); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO bindings(tenant_id,kind,principal,role,created_by,created_at) VALUES(?,?,?,?,?,?)`,
			actor.TenantID, b.Kind, b.Principal, b.Role, actor.UserID, s.unix())
		if err != nil {
			return err
		}
		c, _ := res.RowsAffected()
		added = c > 0
		return nil
	})
	return added, err
}

// DeleteBinding removes a binding (audited true: an actor with a hold, false: the system); the last administrator guard applies. Removing is not a grant, but the actor must hold the role being
// taken away (R86-02), like disabling a person.
func (s *Service) DeleteBinding(ctx context.Context, actor tenant.Principal, b Binding, audited bool) error {
	return s.deleteBinding(ctx, actor, b, audited, false)
}

// CheckDeleteBinding is DeleteBinding as a dry run.
func (s *Service) CheckDeleteBinding(ctx context.Context, actor tenant.Principal, b Binding) error {
	return s.deleteBinding(ctx, actor, b, true, true)
}

func (s *Service) deleteBinding(ctx context.Context, actor tenant.Principal, b Binding, byActor bool, dry bool) error { // always audited, fail closed (R58-07)
	detail := map[string]any{"kind": b.Kind, "principal": b.Principal, "role": b.Role}
	return s.mutate(ctx, actor, "access.binding.delete", b.Kind+"/"+b.Principal, detail, dry, true, func(tx *sql.Tx) error {
		if byActor { // false only for provisioning code and tests that act as the system (no person behind it)
			if err := s.holdsStoredQ(ctx, tx, actor, b.Role); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM bindings WHERE tenant_id=? AND kind=? AND principal=? AND role=?`, actor.TenantID, b.Kind, b.Principal, b.Role)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return apierr.NotFound("no such binding", "List bindings with GET /v1/access/bindings.")
		}
		return nil
	})
}

// ---- roles (with the escalation rule) ----

// PutRoleBy creates or replaces a custom role. The actor must hold every scope and datasource in the new definition AND in the stored one
// (R86-02): overwriting a role that a full administrator holds with a weaker one takes access away from the people who hold it.
func (s *Service) PutRoleBy(ctx context.Context, actor tenant.Principal, r Role, dry bool) error {
	if !validName(r.Name) {
		return apierr.Validation("invalid role name", "Use letters, digits and . _ @ : - (max 128).")
	}
	if _, ok := builtinRoles[r.Name]; ok {
		return apierr.Conflict("builtin_role", "the built-in roles admin, editor, member and viewer cannot be changed", "Create a custom role with another name.")
	}
	if reservedRoleName(r.Name) {
		return apierr.Validation("invalid role name", "A role name cannot start with idp: or local: (those name groups).")
	}
	if err := checkScopes(r.Scopes); err != nil {
		return err
	}
	if len(r.Scopes) == 0 {
		return apierr.Validation("a role needs at least one scope", "Known scopes: "+strings.Join(KnownScopes, ", ")+".")
	}
	if len(r.Datasources) > 200 {
		return apierr.Validation("too many data sources", "At most 200; use * for all.")
	}
	r.Scopes, r.Datasources = uniq(r.Scopes), uniq(r.Datasources)
	return s.mutate(ctx, actor, "access.role.put", r.Name, map[string]any{"role": r.Name, "scopes": r.Scopes, "datasources": r.Datasources}, dry, true, func(tx *sql.Tx) error {
		if err := holdsRole(actor, r); err != nil {
			return err
		}
		if err := s.holdsStoredQ(ctx, tx, actor, r.Name); err != nil {
			return err
		}
		var clash int // R58-06: a bare name must mean one thing, a role or a group, not both
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM local_groups WHERE tenant_id=? AND name=?`, actor.TenantID, r.Name).Scan(&clash); err != nil {
			return err
		}
		if clash > 0 {
			return apierr.Conflict("name_taken", "a group has this name", "Choose another name for the role; a name in an access list must mean one thing.")
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO roles(tenant_id,name,scopes,datasources) VALUES(?,?,?,?)
			ON CONFLICT(tenant_id,name) DO UPDATE SET scopes=excluded.scopes, datasources=excluded.datasources`,
			actor.TenantID, r.Name, jsonList(r.Scopes), jsonList(r.Datasources))
		return err
	})
}

// DeleteRoleBy removes a custom role and the bindings and mappings of it (the last administrator guard applies).
func (s *Service) DeleteRoleBy(ctx context.Context, actor tenant.Principal, name string, dry bool) error {
	if _, ok := builtinRoles[name]; ok {
		return apierr.Conflict("builtin_role", "the built-in roles cannot be deleted", "")
	}
	return s.mutate(ctx, actor, "access.role.delete", name, map[string]any{"role": name}, dry, true, func(tx *sql.Tx) error {
		if err := s.holdsStoredQ(ctx, tx, actor, name); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM roles WHERE tenant_id=? AND name=?`, actor.TenantID, name)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return apierr.NotFound("no such role", "List roles with GET /v1/access/roles.")
		}
		for _, q := range []string{`DELETE FROM group_roles WHERE tenant_id=? AND role=?`, `DELETE FROM bindings WHERE tenant_id=? AND role=?`} {
			if _, err := tx.ExecContext(ctx, q, actor.TenantID, name); err != nil {
				return err
			}
		}
		return nil
	})
}

// ---- role templates ----

// RoleTemplate is an immutable starting point an administrator copies into a custom role (docs/AUTHORIZATION.md section 4).
type RoleTemplate struct {
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Scopes      []string `json:"scopes"`
	Datasources []string `json:"datasources"`
	Builtin     bool     `json:"builtin"`
}

// RoleTemplates are the templates in scope terms. `auditor` and `access-admin` need the `core.access` and `core.audit` types of
// X36.3e (delegated administration); they are not offered until those exist, because a template must not promise less or more than
// the engine enforces.
func RoleTemplates() []RoleTemplate {
	rd := []string{"*"}
	return []RoleTemplate{
		{Name: "admin", Title: "Administrator", Description: "Everything in the workspace, including access, extensions and settings.", Scopes: []string{"admin"}, Datasources: rd, Builtin: true},
		{Name: "editor", Title: "Editor", Description: "Look at everything, create and change shared content, query data sources and use the assistant.", Scopes: []string{"read", "write", "query", "agent"}, Datasources: rd, Builtin: true},
		{Name: "member", Title: "Member", Description: "Look at shared content, query data sources and use the assistant; cannot change shared content.", Scopes: []string{"read", "query", "agent"}, Datasources: rd, Builtin: true},
		{Name: "viewer", Title: "Viewer", Description: "Look at shared content and query data sources.", Scopes: []string{"read", "query"}, Datasources: rd, Builtin: true},
		{Name: "dashboard-author", Title: "Dashboard author", Description: "Create and change dashboards and queries; no assistant. Narrow the data sources before using it.", Scopes: []string{"read", "write", "query"}, Datasources: []string{}},
		{Name: "datasource-user", Title: "Data source user", Description: "Query the data sources you list and nothing else.", Scopes: []string{"read", "query"}, Datasources: []string{}},
		{Name: "service-reader", Title: "Service reader", Description: "For a service that only reads and queries.", Scopes: []string{"read", "query"}, Datasources: []string{}},
		{Name: "service-writer", Title: "Service writer", Description: "For a service that reads, writes and queries.", Scopes: []string{"read", "write", "query"}, Datasources: []string{}},
		{Name: "workflow-runner", Title: "Workflow runner", Description: "Start workflows by API token (the `run` scope). Which workflows is decided by the workflow's own access list.", Scopes: []string{"read", "run"}, Datasources: []string{}},
	}
}

// requireSession refuses every credential that is not a signed-in user session (R50-04, R58-01): who has access, which roles exist and
// who may sign in are a person's decisions, so a leaked API token or OAuth grant, even with the admin scope, cannot make them. The
// refusal leaves a denied audit row.
func (s *Service) requireSession(ctx context.Context, p tenant.Principal, action string) error {
	if p.AuthMethod == tenant.AuthSession {
		return nil
	}
	if aud := s.cfg.Audit; aud != nil {
		_ = aud.Record(ctx, audit.Entry{Action: action, Target: "access", Outcome: "denied", Detail: map[string]any{"reason": "not_a_session"}, Tenant: p.TenantID, Actor: p.UserID})
	}
	return apierr.Forbidden("session_required", "access can only be changed from a signed-in session, not with an API token", "Sign in to the web app to change who has access.")
}
