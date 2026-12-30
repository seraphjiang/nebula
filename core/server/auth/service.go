// Package auth is Nebula's identity module: local login with argon2id, server-side sessions, roles and RBAC,
// scoped API tokens and OIDC login. It plugs in through httpapi.Module and owns its own SQLite database.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// Config configures the module. Zero values pick safe defaults.
type Config struct {
	DB            *sql.DB // from OpenDB
	BasePath      string  // URL prefix, no trailing slash; also the cookie Path
	DefaultTenant string  // tenant for local login when no domain matches; also receives the bootstrap admin
	// TenantDomains maps the request Host (without port) to a tenant: how a login page picks its tenant.
	TenantDomains map[string]string
	// InsecureCookies drops the Secure flag. Only for plain-http loopback development.
	InsecureCookies bool
	TrustedOrigins  []string // extra Origin values accepted on cookie-authenticated writes (scheme://host)
	SessionTTL      time.Duration
	IdleTTL         time.Duration
	MaxFailures     int           // failed logins per username before lockout (default 5)
	LockoutFor      time.Duration // default 15m
	// The confirmation of removing a person (ConfirmPassword) counts and locks on its own, and only itself (never the sign-in).
	StepUpMaxFailures int           // wrong passwords before the confirmation locks (default 5)
	StepUpLockFor     time.Duration // the lock, and the window in which the wrong passwords count (default 5m)
	IPLimit           int           // login attempts per IP per minute (default 30)
	HashParams        *hashParams   // tests only
	OIDC              *OIDCConfig
	OAuth             *OAuthConfig // OAuth 2.1 authorization server for MCP clients; nil disables it
	Log               *slog.Logger
	Out               io.Writer // where the one-time setup token is printed (default os.Stdout)
	Now               func() time.Time
	// Audit receives token lifecycle events (create, rotate, revoke, refused escalation). Never receives secrets.
	Audit interface {
		Record(ctx context.Context, e audit.Entry) error
	}
	TokenMaxTTL time.Duration // longest token lifetime (default 90 days)
	// TokenMaxTTLFor, when set, supplies the lifetime cap per call so a tenant's lowered override applies. It can only
	// lower TokenMaxTTL.
	TokenMaxTTLFor func(ctx context.Context) time.Duration
	// ExternalTokenTTL bounds tokens of users who come from an identity provider (OIDC, trusted proxy): such a token is
	// created with at most this lifetime and stops working once the owner was not vouched for by the identity source for
	// this long, so deprovisioning at the provider takes effect here within the window (default 24h).
	ExternalTokenTTL time.Duration
	TokenRate        int // tokens a user may create or rotate per minute (default 10)
	TokenMaxActive   int // active tokens per user (default 100)
}

// Service holds all identity state.
type Service struct {
	reservedMu   sync.RWMutex
	reservedName func(ctx context.Context, tenantID, name string) bool // see SetReservedUsername
	cfg          Config
	db           *sql.DB
	log          *slog.Logger
	now          func() time.Time
	hp           hashParams
	tokRate      map[string][]time.Time // user -> token mint times, for the per minute limit
	tokSeen      map[string]int64       // token id -> last_used_at written, to bound write amplification
	sem          chan struct{}          // bounds concurrent argon2 work (memory)
	oidc         *oidcClient

	onUserRemoved []func(ctx context.Context, tenantID, userID string) error                   // erasure hooks (journeys, S-029)
	onUserCount   []func(ctx context.Context, tenantID, userID string) (map[string]int, error) // what the hooks would erase or hand over (R150-01)
	onRevoked     []func(ctx context.Context, tenantID, userID string)                         // sessions of a user ended by a reset or disable (workflow runs, R65-01)
	acc           accessState                                                                  // groups, bindings and the last administrator guard (access.go)

	extraAuth  []httpapi.Authenticator // other authenticators (trusted proxy) that may identify the user at the consent screen
	oauthForms map[string]oauthForm

	mu         sync.Mutex
	setupHash  string // sha256 of the one-time setup token; empty when consumed or not needed
	setupFails int
	ipHits     map[string][]time.Time
	touched    map[string]time.Time
}

// OpenDB opens the module database (named "auth") under dir. An empty dir means in-memory.
func OpenDB(dir string) (*sql.DB, error) { return store.OpenModuleDB(dir, "auth", migrations) }

func New(cfg Config) (*Service, error) {
	if cfg.DB == nil {
		return nil, errors.New("auth: DB is required")
	}
	if cfg.DefaultTenant == "" {
		cfg.DefaultTenant = "default"
	}
	if cfg.SessionTTL == 0 {
		cfg.SessionTTL = 24 * time.Hour
	}
	if cfg.IdleTTL == 0 {
		cfg.IdleTTL = 4 * time.Hour
	}
	if cfg.MaxFailures == 0 {
		cfg.MaxFailures = 5
	}
	if cfg.LockoutFor == 0 {
		cfg.LockoutFor = 15 * time.Minute
	}
	if cfg.StepUpMaxFailures == 0 {
		cfg.StepUpMaxFailures = 5
	}
	if cfg.StepUpLockFor == 0 {
		cfg.StepUpLockFor = 5 * time.Minute
	}
	if cfg.IPLimit == 0 {
		cfg.IPLimit = 30
	}
	if cfg.TokenMaxTTL <= 0 {
		cfg.TokenMaxTTL = 90 * 24 * time.Hour
	}
	if cfg.ExternalTokenTTL <= 0 {
		cfg.ExternalTokenTTL = 24 * time.Hour
	}
	if cfg.TokenRate <= 0 {
		cfg.TokenRate = 10
	}
	if cfg.TokenMaxActive <= 0 {
		cfg.TokenMaxActive = 100
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Out == nil {
		cfg.Out = osStdout()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	s := &Service{cfg: cfg, db: cfg.DB, log: cfg.Log, now: cfg.Now, hp: defaultHash, sem: make(chan struct{}, 4),
		ipHits: map[string][]time.Time{}, tokRate: map[string][]time.Time{}, tokSeen: map[string]int64{}, touched: map[string]time.Time{}, oauthForms: map[string]oauthForm{}}
	if cfg.HashParams != nil {
		s.hp = *cfg.HashParams
	}
	s.reportLimitedAdminRoles(context.Background())
	if cfg.OIDC != nil {
		c, err := newOIDCClient(*cfg.OIDC, s.now)
		if err != nil {
			return nil, err
		}
		s.oidc = c
	}
	if cfg.OAuth != nil {
		if err := cfg.OAuth.check(); err != nil {
			return nil, err
		}
	}
	if err := s.maybeIssueSetupToken(); err != nil {
		return nil, err
	}
	s.reportReservedRoles()
	return s, nil
}

// ---- helpers ----

func hashSecret(v string) string { h := sha256.Sum256([]byte(v)); return hex.EncodeToString(h[:]) }

func randToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // no entropy: nothing safe can continue
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func newID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func eq(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (s *Service) unix() int64 { return s.now().Unix() }

func jsonList(v []string) string {
	if v == nil {
		v = []string{}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func parseList(s string) []string {
	var v []string
	_ = json.Unmarshal([]byte(s), &v)
	if v == nil {
		v = []string{}
	}
	return v
}

func uniq(v []string) []string {
	out := []string{}
	for _, x := range v {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

func (s *Service) hash(pw string) (string, error) {
	s.sem <- struct{}{}
	defer func() { <-s.sem }()
	return hashPassword(pw, s.hp)
}

func (s *Service) verify(pw, enc string) bool {
	s.sem <- struct{}{}
	defer func() { <-s.sem }()
	return verifyPassword(pw, enc)
}

// ---- roles ----

// KnownScopes are the scopes a role or token may carry.
//
// `run` (R55-02) starts a workflow run with an API token. It is a distinct scope: neither write nor admin implies it
// (tenant.Principal.HasScope) and, like approve:auto, a consent screen never offers it. A signed-in session starts runs without it.
//
// The alerting and notification scopes (X34.2a, ADR 0010) narrow a token to alerts or to sending: alerts:read, alerts:write, alerts:silence,
// alerts:admin (alerts:admin carries the other three) and notify:send (never implied, even by admin). A consent screen never offers them.
var KnownScopes = []string{"read", "write", "query", "agent", "admin", "approve:auto", "run", "alerts:read", "alerts:write", "alerts:silence", "alerts:admin", "notify:send", "mcp:call"}

type Role struct {
	Name        string   `json:"name"`
	Scopes      []string `json:"scopes"`
	Datasources []string `json:"datasources"` // ["*"] means all
	Builtin     bool     `json:"builtin"`
}

var builtinRoles = map[string]Role{
	"admin":  {Name: "admin", Scopes: []string{"admin"}, Datasources: []string{"*"}, Builtin: true},
	"editor": {Name: "editor", Scopes: []string{"read", "write", "query", "agent"}, Datasources: []string{"*"}, Builtin: true},
	// member is what a user vouched for by the trusted proxy starts with: the same access proxied users have always had.
	"member": {Name: "member", Scopes: []string{"read", "query", "agent"}, Datasources: []string{"*"}, Builtin: true},
	"viewer": {Name: "viewer", Scopes: []string{"read", "query"}, Datasources: []string{"*"}, Builtin: true},
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@:-]{0,127}$`)

func validName(n string) bool { return nameRe.MatchString(n) }

// SetReservedUsername registers the check that says whether a name belongs to a service identity of the tenant (X35.3). The identity module
// is built after this one, so it is attached later. An error in the check must answer true (fail closed).
func (s *Service) SetReservedUsername(f func(ctx context.Context, tenantID, name string) bool) {
	s.reservedMu.Lock()
	s.reservedName = f
	s.reservedMu.Unlock()
}

// usernameAllowed is the one check every way of creating a person goes through (CreateUser, OIDC and proxy just in time users, R75-02):
// well formed, not under the svc: prefix and not the name of a service identity. It does not check that the name is free.
func (s *Service) usernameAllowed(ctx context.Context, tenantID, name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	if !validName(name) || strings.HasPrefix(name, "svc:") {
		return false
	}
	s.reservedMu.RLock()
	f := s.reservedName
	s.reservedMu.RUnlock()
	return f == nil || !f(ctx, tenantID, name)
}

func (s *Service) roleTable(ctx context.Context, tenantID string) (map[string]Role, error) {
	return s.roleTableQ(ctx, s.db, tenantID)
}

func (s *Service) roleTableQ(ctx context.Context, q dbq, tenantID string) (map[string]Role, error) {
	m := map[string]Role{}
	for k, v := range builtinRoles {
		m[k] = v
	}
	rows, err := q.QueryContext(ctx, `SELECT name, scopes, datasources FROM roles WHERE tenant_id=?`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r Role
		var sc, ds string
		if err := rows.Scan(&r.Name, &sc, &ds); err != nil {
			return nil, err
		}
		r.Scopes, r.Datasources = parseList(sc), parseList(ds)
		m[r.Name] = r
	}
	return m, rows.Err()
}

func (s *Service) ListRoles(ctx context.Context, tenantID string) ([]Role, error) {
	m, err := s.roleTable(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := make([]Role, 0, len(m))
	for _, r := range m {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func checkScopes(scopes []string) error {
	for _, sc := range scopes {
		if !slices.Contains(KnownScopes, sc) {
			return apierr.Validation("unknown scope "+sc, "Known scopes: "+strings.Join(KnownScopes, ", ")+".")
		}
	}
	return nil
}

func (s *Service) PutRole(ctx context.Context, tenantID string, r Role) error {
	if reservedRoleName(r.Name) {
		return apierr.Validation("invalid role name", "A role name cannot start with idp: or local: (those name groups).")
	}
	if !validName(r.Name) {
		return apierr.Validation("invalid role name", "Use letters, digits and . _ @ : - (max 128).")
	}
	if _, ok := builtinRoles[r.Name]; ok {
		return apierr.Conflict("builtin_role", "the built-in roles admin, editor and viewer cannot be changed", "Create a custom role with another name.")
	}
	if err := checkScopes(r.Scopes); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO roles(tenant_id,name,scopes,datasources) VALUES(?,?,?,?)
		ON CONFLICT(tenant_id,name) DO UPDATE SET scopes=excluded.scopes, datasources=excluded.datasources`,
		tenantID, r.Name, jsonList(uniq(r.Scopes)), jsonList(uniq(r.Datasources)))
	return err
}

func (s *Service) DeleteRole(ctx context.Context, tenantID, name string) error {
	if _, ok := builtinRoles[name]; ok {
		return apierr.Conflict("builtin_role", "the built-in roles cannot be deleted", "")
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM roles WHERE tenant_id=? AND name=?`, tenantID, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apierr.NotFound("no such role", "List roles with GET /v1/auth/roles.")
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM group_roles WHERE tenant_id=? AND role=?`, tenantID, name)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM bindings WHERE tenant_id=? AND role=?`, tenantID, name)
	return err
}

// ---- group mapping (alias of bindings, kept for one release) ----

// GroupMapping is the old shape of a binding of a role to an identity provider group. It stays as an alias for one release
// (ADR 0004, X36.3b): the rows are bindings of the group "idp:<group>".
type GroupMapping struct {
	Group string `json:"group"`
	Role  string `json:"role"`
}

func (s *Service) ListGroupMappings(ctx context.Context, tenantID string) ([]GroupMapping, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT principal, role FROM bindings WHERE tenant_id=? AND kind='group' AND principal LIKE 'idp:%' ORDER BY principal, role`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GroupMapping{}
	for rows.Next() {
		var g GroupMapping
		if err := rows.Scan(&g.Group, &g.Role); err != nil {
			return nil, err
		}
		g.Group = strings.TrimPrefix(g.Group, idpPrefix)
		out = append(out, g)
	}
	return out, rows.Err()
}

// PutGroupMapping binds a role to an identity provider group as the system (no actor: tests, provisioning code). The group need not
// have logged in yet (it is recorded as declared). The HTTP handler uses PutGroupMappingBy, which checks the actor holds the role.
func (s *Service) PutGroupMapping(ctx context.Context, tenantID, group, role string) error {
	return s.putGroupMapping(ctx, tenant.Principal{TenantID: tenantID, UserID: "system"}, group, role, false)
}

func (s *Service) DeleteGroupMapping(ctx context.Context, tenantID, group, role string) error {
	return s.DeleteBinding(ctx, tenant.Principal{TenantID: tenantID, UserID: "system"}, Binding{Kind: "group", Principal: idpPrefix + group, Role: role}, false)
}

// PutGroupMappingBy is PutGroupMapping for an administrator: nobody binds a role they do not hold themselves (escalation refusal).
func (s *Service) PutGroupMappingBy(ctx context.Context, actor tenant.Principal, group, role string) error {
	return s.putGroupMapping(ctx, actor, group, role, true)
}

func (s *Service) DeleteGroupMappingBy(ctx context.Context, actor tenant.Principal, group, role string) error {
	return s.DeleteBinding(ctx, actor, Binding{Kind: "group", Principal: idpPrefix + group, Role: role}, true)
}

func (s *Service) putGroupMapping(ctx context.Context, actor tenant.Principal, group, role string, hold bool) error {
	if !validIdpName(group) {
		return apierr.Validation("invalid group", "Use the group name exactly as the identity provider sends it (at most 256 characters, no control characters).")
	}
	_, err := s.PutBinding(ctx, actor, Binding{Kind: "group", Principal: idpPrefix + group, Role: role}, hold)
	return err
}

// ---- users ----

type User struct {
	ID       string   `json:"id"`
	Username string   `json:"username"`
	Roles    []string `json:"roles"`
	Groups   []string `json:"groups"`
	Disabled bool     `json:"disabled"`
	External bool     `json:"external"`
	Created  int64    `json:"-"`
	tenantID string
	pwHash   string
}

const userCols = `id, username, pw_hash, roles, groups, disabled, ext_issuer, created_at`

type scanner interface{ Scan(...any) error }

func scanUser(sc scanner, tenantID string) (*User, error) {
	var u User
	var roles, groups, ext string
	var dis int
	if err := sc.Scan(&u.ID, &u.Username, &u.pwHash, &roles, &groups, &dis, &ext, &u.Created); err != nil {
		return nil, err
	}
	u.Roles, u.Groups, u.Disabled, u.External, u.tenantID = parseList(roles), parseList(groups), dis != 0, ext != "", tenantID
	return &u, nil
}

func (s *Service) userByID(ctx context.Context, tenantID, id string) (*User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE tenant_id=? AND id=?`, tenantID, id), tenantID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return u, err
}

func (s *Service) userByName(ctx context.Context, tenantID, name string) (*User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE tenant_id=? AND username=?`, tenantID, strings.ToLower(name)), tenantID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return u, err
}

func (s *Service) ListUsers(ctx context.Context, tenantID string) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userCols+` FROM users WHERE tenant_id=? ORDER BY username`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows, tenantID)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (s *Service) checkRoles(ctx context.Context, tenantID string, roles []string) error {
	tab, err := s.roleTable(ctx, tenantID)
	if err != nil {
		return err
	}
	for _, r := range roles {
		if _, ok := tab[r]; !ok {
			return apierr.Validation("unknown role "+r, "List roles with GET /v1/auth/roles.")
		}
	}
	return nil
}

// CreateUser adds a local user. Usernames are case-insensitive.
func (s *Service) CreateUser(ctx context.Context, tenantID, username, password string, roles []string) (*User, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if !validName(username) {
		return nil, apierr.Validation("invalid username", "Use letters, digits and . _ @ : - (max 128).")
	}
	if !s.usernameAllowed(ctx, tenantID, username) { // reserved for service identities (X35.3, SERVICE-IDENTITIES 7): a person must never look like one
		return nil, apierr.Validation("invalid username", "Names that start with svc: or equal the name of a service identity are reserved.")
	}
	if err := validatePassword(password, username); err != nil {
		return nil, apierr.Validation(err.Error(), "")
	}
	if err := s.checkRoles(ctx, tenantID, roles); err != nil {
		return nil, err
	}
	h, err := s.hash(password)
	if err != nil {
		return nil, err
	}
	u := &User{ID: newID("u_"), Username: username, Roles: uniq(roles), Groups: []string{}, tenantID: tenantID}
	_, err = s.db.ExecContext(ctx, `INSERT INTO users(tenant_id,id,username,pw_hash,roles,groups,created_at) VALUES(?,?,?,?,?,'[]',?)`,
		tenantID, u.ID, username, h, jsonList(u.Roles), s.unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, apierr.Conflict("user_exists", "a user with this name already exists", "")
		}
		return nil, err
	}
	return u, nil
}

type UserPatch struct {
	Roles    *[]string
	Disabled *bool
	Password *string
	Unlock   bool
}

// UpdateUser changes a user as the system (tests, operator code): no actor to check, audit optional. The HTTP handler uses UpdateUserBy.
func (s *Service) UpdateUser(ctx context.Context, tenantID, id string, p UserPatch) (*User, error) {
	return s.updateUser(ctx, tenant.Principal{TenantID: tenantID, UserID: "system"}, id, p, false)
}

// UpdateUserBy is UpdateUser for an administrator: the actor must hold everything the target holds before they reset a password,
// unlock, disable or change roles (R58-02: resetting the password of someone who holds `run` would be a way to use it), the change is
// audited before it commits, and the last administrator guard runs under the same lock as the write (R58-03).
func (s *Service) UpdateUserBy(ctx context.Context, actor tenant.Principal, id string, p UserPatch) (*User, error) {
	return s.updateUser(ctx, actor, id, p, true)
}

func (s *Service) updateUser(ctx context.Context, actor tenant.Principal, id string, p UserPatch, by bool) (*User, error) {
	tenantID := actor.TenantID
	u, err := s.userByID(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, apierr.NotFound("no such user", "")
	}
	var newHash string
	if p.Password != nil {
		if u.External {
			return nil, apierr.Validation("external users have no local password", "")
		}
		if err := validatePassword(*p.Password, u.Username); err != nil {
			return nil, apierr.Validation(err.Error(), "")
		}
		if newHash, err = s.hash(*p.Password); err != nil {
			return nil, err
		}
	}
	changes := []string{}
	if p.Roles != nil {
		changes = append(changes, "roles")
	}
	if p.Disabled != nil {
		changes = append(changes, "disabled")
	}
	if p.Password != nil {
		changes = append(changes, "password") // the fact, never the value
	}
	if p.Unlock {
		changes = append(changes, "unlock")
	}
	detail := map[string]any{"user": id, "changes": changes}
	if p.Roles != nil {
		detail["roles"] = uniq(*p.Roles)
	}
	var out *User
	revoked := false
	err = s.mutate(ctx, actor, "access.user.update", "user/"+id, detail, false, by, func(tx *sql.Tx) error {
		if by && (p.Password != nil || p.Unlock || p.Roles != nil || p.Disabled != nil && *p.Disabled) {
			cur, err := scanUser(tx.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE tenant_id=? AND id=?`, tenantID, id), tenantID)
			if errors.Is(err, sql.ErrNoRows) {
				return apierr.NotFound("no such user", "")
			}
			if err != nil {
				return err
			}
			if err := s.holdsTargetQ(ctx, tx, actor, cur); err != nil {
				return err
			}
		}
		u, err := scanUser(tx.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE tenant_id=? AND id=?`, tenantID, id), tenantID)
		if errors.Is(err, sql.ErrNoRows) {
			return apierr.NotFound("no such user", "")
		}
		if err != nil {
			return err
		}
		revoke := false
		if p.Roles != nil {
			tab, err := s.roleTableQ(ctx, tx, tenantID)
			if err != nil {
				return err
			}
			for _, r := range *p.Roles {
				if _, ok := tab[r]; !ok {
					return apierr.Validation("unknown role "+r, "List roles with GET /v1/access/roles.")
				}
			}
			u.Roles = uniq(*p.Roles)
		}
		if p.Disabled != nil {
			u.Disabled = *p.Disabled
			revoke = u.Disabled
		}
		if p.Password != nil {
			u.pwHash = newHash
			revoke = true
		}
		dis := 0
		if u.Disabled {
			dis = 1
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET roles=?, disabled=?, pw_hash=? WHERE tenant_id=? AND id=?`, jsonList(u.Roles), dis, u.pwHash, tenantID, id); err != nil {
			return err
		}
		revoked = revoke
		if revoke { // a password reset or disable must end every live session of that user
			if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE tenant_id=? AND user_id=?`, tenantID, id); err != nil {
				return err
			}
		}
		if p.Unlock {
			if _, err := tx.ExecContext(ctx, `DELETE FROM login_failures WHERE tenant_id=? AND username=?`, tenantID, u.Username); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM stepup_failures WHERE tenant_id=? AND user_id=?`, tenantID, id); err != nil {
				return err
			}
		}
		out = u
		return nil
	})
	if err != nil {
		return nil, err
	}
	if revoked {
		s.mu.Lock()
		hooks := append([]func(context.Context, string, string){}, s.onRevoked...)
		s.mu.Unlock()
		for _, h := range hooks {
			h(context.WithoutCancel(ctx), tenantID, id)
		}
	}
	return out, nil
}

func (s *Service) holdsTargetQ(ctx context.Context, q dbq, actor tenant.Principal, u *User) error {
	eff, err := s.effectiveQ(ctx, q, u)
	if err != nil {
		return err
	}
	ds := eff.Datasources
	if ds == nil {
		ds = []string{"*"}
	}
	return holdsRole(actor, Role{Name: u.Username, Scopes: eff.Scopes, Datasources: ds})
}

// OnUserRemoved registers a hook that erases what another module stores about a person. Hooks run before the user row is deleted, so a
// failed hook leaves the user in place and the removal can be retried (nothing is half removed silently).
func (s *Service) OnUserRemoved(h func(ctx context.Context, tenantID, userID string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onUserRemoved = append(s.onUserRemoved, h)
}

// OnUserCount registers the counting twin of an erasure hook: what the hook would erase or hand over for this person, as numbers under the fixed
// names of RemovalCounts. It must not change anything. The dry run of a removal sums the counters of every module (R150-01).
func (s *Service) OnUserCount(f func(ctx context.Context, tenantID, userID string) (map[string]int, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onUserCount = append(s.onUserCount, f)
}

// OnUserSessionsRevoked registers a hook that runs after a password reset or a disable ended every live session of a person, so
// another module can stop work that was started under those sessions. Hooks must not block.
func (s *Service) OnUserSessionsRevoked(h func(ctx context.Context, tenantID, userID string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onRevoked = append(s.onRevoked, h)
}

// DeleteUser removes a local user, ends their sessions, revokes their tokens and runs the erasure hooks (S-029).
func (s *Service) DeleteUser(ctx context.Context, tenantID, id string) error {
	u, err := s.userByID(ctx, tenantID, id)
	if err != nil {
		return err
	}
	if u == nil {
		return apierr.NotFound("no such user", "")
	}
	s.acc.mu.Lock() // the guard and the real removal run under one lock (R58-03)
	defer s.acc.mu.Unlock()
	if err := s.guardUserChange(ctx, tenantID, func(tx *sql.Tx) error { // the last administrator cannot be removed
		_, err := tx.ExecContext(ctx, `DELETE FROM users WHERE tenant_id=? AND id=?`, tenantID, id)
		return err
	}); err != nil {
		return err
	}
	// R49-10: end the person's sessions and tokens first, so nothing they still hold can write after the erasure hooks ran.
	for _, q := range []string{
		`DELETE FROM sessions WHERE tenant_id=? AND user_id=?`,
		`UPDATE tokens SET revoked_at=? WHERE tenant_id=? AND owner_id=? AND revoked_at=0`,
	} {
		args := []any{tenantID, id}
		if strings.Contains(q, "tokens") {
			args = []any{s.now().Unix(), tenantID, id}
		}
		if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
			return err
		}
	}
	if strings.Contains(u.Username, "@") { // the one address the server knows for a person; the hooks of modules that keep typed addresses use it (R149-01)
		ctx = tenant.WithAddresses(ctx, []string{u.Username})
	}
	s.mu.Lock()
	hooks := append([]func(context.Context, string, string) error{}, s.onUserRemoved...)
	s.mu.Unlock()
	for _, h := range hooks {
		if err := h(ctx, tenantID, id); err != nil {
			return err
		}
	}
	for _, q := range []string{ // no ghost memberships, bindings, tokens, grants or sign-in records of a person who is gone
		`DELETE FROM local_group_members WHERE tenant_id=? AND user_id=?`,
		`DELETE FROM bindings WHERE tenant_id=? AND kind='user' AND principal=?`,
		`DELETE FROM tokens WHERE tenant_id=? AND owner_id=?`,
		`DELETE FROM oauth_codes WHERE tenant_id=? AND user_id=?`,
	} {
		if _, err := s.db.ExecContext(ctx, q, tenantID, id); err != nil {
			return err
		}
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM login_failures WHERE tenant_id=? AND username=?`, tenantID, u.Username); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM stepup_failures WHERE tenant_id=? AND user_id=?`, tenantID, id); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM users WHERE tenant_id=? AND id=?`, tenantID, id); err != nil {
		return err
	}
	return s.changed(ctx, tenantID)
}

// effective computes roles, scopes and datasource allowlist for a user. Bindings and group memberships apply on every request, so
// removing a binding or a member takes effect immediately.
func (s *Service) effective(ctx context.Context, u *User) (tenant.Principal, error) {
	return s.effectiveQ(ctx, s.db, u)
}

func (s *Service) effectiveQ(ctx context.Context, q dbq, u *User) (tenant.Principal, error) {
	tab, err := s.roleTableQ(ctx, q, u.tenantID)
	if err != nil {
		return tenant.Principal{}, err
	}
	groups, err := s.groupIDsQ(ctx, q, u)
	if err != nil {
		return tenant.Principal{}, err
	}
	roles := append([]string{}, u.Roles...)
	rows, err := q.QueryContext(ctx, `SELECT kind, principal, role FROM bindings WHERE tenant_id=?`, u.tenantID)
	if err != nil {
		return tenant.Principal{}, err
	}
	for rows.Next() {
		var k, pr, r string
		if err := rows.Scan(&k, &pr, &r); err != nil {
			rows.Close()
			return tenant.Principal{}, err
		}
		if k == "user" && pr == u.ID || k == "group" && slices.Contains(groups, pr) {
			roles = append(roles, r)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return tenant.Principal{}, err
	}
	rows.Close()
	roles = uniq(roles)
	var scopes, ds []string
	for _, r := range roles {
		role, ok := tab[r]
		if !ok {
			continue
		}
		scopes = append(scopes, role.Scopes...)
		ds = append(ds, role.Datasources...)
	}
	scopes = uniq(scopes)
	p := tenant.Principal{TenantID: u.tenantID, UserID: u.ID, Name: u.Username, Roles: roles, Groups: groups, Scopes: scopes, AuthMethod: tenant.AuthSession}
	// Unrestricted only when a role says "*". The admin scope does not widen the data source list (P10-14, X25.86): a delegated administrator
	// limited to one data source must not be able to reach, or hand out, the others.
	if slices.Contains(ds, "*") {
		p.Datasources = nil // unrestricted
	} else {
		p.Datasources = uniq(ds)
	}
	return p, nil
}

// ---- lockout and rate limiting ----

var errLocked = errors.New("locked")

type lockedError struct{ until time.Time }

func (e lockedError) Error() string { return "locked" }

// checkLock returns a lockedError while the username is locked. It tracks unknown usernames too, so the
// response never reveals whether an account exists.
func (s *Service) checkLock(ctx context.Context, tenantID, username string) error {
	var until int64
	err := s.db.QueryRowContext(ctx, `SELECT locked_until FROM login_failures WHERE tenant_id=? AND username=?`, tenantID, username).Scan(&until)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if until > s.unix() {
		return lockedError{time.Unix(until, 0)}
	}
	return nil
}

func (s *Service) recordFailure(ctx context.Context, tenantID, username string) {
	now := s.unix()
	// failures older than the lockout window start over; a lockout that has expired also restarts the count
	_, err := s.db.ExecContext(ctx, `INSERT INTO login_failures(tenant_id,username,failures,locked_until,last_failure) VALUES(?,?,1,0,?)
		ON CONFLICT(tenant_id,username) DO UPDATE SET
		  failures = CASE WHEN last_failure < ? OR locked_until BETWEEN 1 AND ? THEN 1 ELSE failures+1 END,
		  last_failure = ?`, tenantID, username, now, now-int64(s.cfg.LockoutFor.Seconds()), now, now)
	if err != nil {
		s.log.Error("auth: record failure", "err", err)
		return
	}
	_, err = s.db.ExecContext(ctx, `UPDATE login_failures SET locked_until=? WHERE tenant_id=? AND username=? AND failures>=? AND locked_until<=?`,
		now+int64(s.cfg.LockoutFor.Seconds()), tenantID, username, s.cfg.MaxFailures, now) // a lock that runs is never moved
	if err != nil {
		s.log.Error("auth: lock", "err", err)
	}
	// opportunistic cleanup keeps attacker-supplied usernames from growing the table forever
	_, _ = s.db.ExecContext(ctx, `DELETE FROM login_failures WHERE last_failure < ? AND locked_until < ?`, now-86400, now)
}

func (s *Service) clearFailures(ctx context.Context, tenantID, username string) {
	_, _ = s.db.ExecContext(ctx, `DELETE FROM login_failures WHERE tenant_id=? AND username=?`, tenantID, username)
}

// ---- the step-up counter (its own, never the sign-in's) ----

// stepUpLocked returns a lockedError while the confirmation of this user is locked. It only reads: an attempt while locked is refused before the
// password is looked at and is not counted, so the lock never grows from attempts made while it holds.
func (s *Service) stepUpLocked(ctx context.Context, tenantID, userID string) error {
	var until int64
	err := s.db.QueryRowContext(ctx, `SELECT locked_until FROM stepup_failures WHERE tenant_id=? AND user_id=?`, tenantID, userID).Scan(&until)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if until > s.unix() {
		return lockedError{time.Unix(until, 0)}
	}
	return nil
}

// stepUpFailed counts a wrong confirmation password and returns how many tries are left before the lock. Wrong passwords older than the window,
// or of a lock that has ended, start the count again. The lock is set only when none is running.
func (s *Service) stepUpFailed(ctx context.Context, tenantID, userID string) int {
	now := s.unix()
	win := int64(s.cfg.StepUpLockFor.Seconds())
	if _, err := s.db.ExecContext(ctx, `INSERT INTO stepup_failures(tenant_id,user_id,failures,locked_until,last_failure) VALUES(?,?,1,0,?)
		ON CONFLICT(tenant_id,user_id) DO UPDATE SET
		  failures = CASE WHEN last_failure < ? OR locked_until BETWEEN 1 AND ? THEN 1 ELSE failures+1 END,
		  last_failure = ?`, tenantID, userID, now, now-win, now, now); err != nil {
		s.log.Error("auth: record step-up failure", "err", err)
		return 0
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE stepup_failures SET locked_until=? WHERE tenant_id=? AND user_id=? AND failures>=? AND locked_until<=?`,
		now+win, tenantID, userID, s.cfg.StepUpMaxFailures, now); err != nil {
		s.log.Error("auth: step-up lock", "err", err)
	}
	var n int
	_ = s.db.QueryRowContext(ctx, `SELECT failures FROM stepup_failures WHERE tenant_id=? AND user_id=?`, tenantID, userID).Scan(&n)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM stepup_failures WHERE last_failure < ? AND locked_until < ?`, now-86400, now)
	return max(s.cfg.StepUpMaxFailures-n, 0)
}

func (s *Service) stepUpCleared(ctx context.Context, tenantID, userID string) {
	_, _ = s.db.ExecContext(ctx, `DELETE FROM stepup_failures WHERE tenant_id=? AND user_id=?`, tenantID, userID)
}

// allowIP is a sliding one-minute window per client address.
func (s *Service) allowIP(ip string) bool { ok, _ := s.allowIPWait(ip); return ok }

// allowIPWait is allowIP that also says how long until the oldest attempt in the window leaves it (at least one second): the Retry-After of a
// refusal. A refused attempt is not recorded, so trying again does not push the time out.
func (s *Service) allowIPWait(ip string) (bool, time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	hits := s.ipHits[ip][:0:0]
	for _, t := range s.ipHits[ip] {
		if now.Sub(t) < time.Minute {
			hits = append(hits, t)
		}
	}
	if len(hits) >= s.cfg.IPLimit {
		s.ipHits[ip] = hits
		return false, max(hits[0].Add(time.Minute).Sub(now), time.Second)
	}
	s.ipHits[ip] = append(hits, now)
	if len(s.ipHits) > 10000 {
		s.ipHits = map[string][]time.Time{ip: s.ipHits[ip]}
	}
	return true, 0
}

// retrySeconds is a wait as whole seconds for Retry-After, rounded up, at least 1.
func retrySeconds(d time.Duration) string {
	n := int((d + time.Second - 1) / time.Second)
	return strconv.Itoa(max(n, 1))
}

var dummyHash = func() string { h, _ := hashPassword("not-a-real-password", defaultHash); return h }()

// Login verifies a password. Failure modes are indistinguishable to the caller except for lockout, which applies
// to every username alike.
func (s *Service) Login(ctx context.Context, tenantID, username, password string) (*User, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if username == "" || len(username) > 128 || len(password) > maxPassword {
		return nil, errBadLogin
	}
	if err := s.checkLock(ctx, tenantID, username); err != nil {
		return nil, err
	}
	u, err := s.userByName(ctx, tenantID, username)
	if err != nil {
		return nil, err
	}
	hash := dummyHash // equal work for unknown users: no timing oracle for enumeration
	if u != nil && u.pwHash != "" {
		hash = u.pwHash
	}
	ok := s.verify(password, hash)
	if !ok || u == nil || u.Disabled || u.External || u.pwHash == "" {
		s.recordFailure(ctx, tenantID, username)
		return nil, errBadLogin
	}
	s.clearFailures(ctx, tenantID, username)
	return u, nil
}

var errBadLogin = errors.New("invalid username or password")

// ---- sessions ----

type Session struct {
	ID        string // the secret cookie value; only its hash is stored
	CSRF      string
	ExpiresAt time.Time
}

// NewSession always mints a fresh random id; it never accepts one from the client (session fixation).
func (s *Service) NewSession(ctx context.Context, tenantID, userID string) (Session, error) {
	sess := Session{ID: randToken(32), CSRF: randToken(32), ExpiresAt: s.now().Add(s.cfg.SessionTTL)}
	now := s.unix()
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions(hash,csrf_hash,tenant_id,user_id,created_at,last_seen,expires_at) VALUES(?,?,?,?,?,?,?)`,
		hashSecret(sess.ID), hashSecret(sess.CSRF), tenantID, userID, now, now, sess.ExpiresAt.Unix())
	_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, now)
	return sess, err
}

func (s *Service) DeleteSession(ctx context.Context, id string) {
	_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE hash=?`, hashSecret(id))
}

type sessionRow struct {
	tenantID, userID, csrfHash string
}

// lookupSession returns the session or nil when missing, expired or idle for too long.
func (s *Service) lookupSession(ctx context.Context, id string) (*sessionRow, error) {
	h := hashSecret(id)
	var r sessionRow
	var last, exp int64
	err := s.db.QueryRowContext(ctx, `SELECT tenant_id,user_id,csrf_hash,last_seen,expires_at FROM sessions WHERE hash=?`, h).Scan(&r.tenantID, &r.userID, &r.csrfHash, &last, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	now := s.unix()
	if now >= exp || now-last >= int64(s.cfg.IdleTTL.Seconds()) {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE hash=?`, h)
		return nil, nil
	}
	s.mu.Lock()
	t := s.touched[h]
	due := s.now().Sub(t) > time.Minute
	if due {
		s.touched[h] = s.now()
		if len(s.touched) > 10000 {
			s.touched = map[string]time.Time{}
		}
	}
	s.mu.Unlock()
	if due {
		_, _ = s.db.ExecContext(ctx, `UPDATE sessions SET last_seen=? WHERE hash=?`, now, h)
	}
	return &r, nil
}

// ---- tokens ----

const tokenPrefix = "nbl_"

type Token struct {
	ID          string     `json:"id"`
	Token       string     `json:"token,omitempty"` // only on creation
	Label       string     `json:"label,omitempty"`
	Scopes      []string   `json:"scopes"`
	Datasources []string   `json:"datasources"`
	CreatedAt   time.Time  `json:"createdAt"`
	ExpiresAt   time.Time  `json:"expiresAt"`
	Revoked     bool       `json:"revoked"`
	Owner       string     `json:"owner,omitempty"`
	LastUsedAt  *time.Time `json:"lastUsedAt,omitempty"`
	ReplacedBy  string     `json:"replacedBy,omitempty"`
	// CanRevoke is false when the caller could not revoke this token: it is another person's and holds scopes or data sources the caller
	// does not (R87-01). Only set by ListTokens, so the screen can say why instead of failing.
	CanRevoke *bool `json:"canRevoke,omitempty"`
}

// tokenHeld is what an actor must hold to take away a token. At run time a token whose data source list is empty reaches no data source
// (tenant.Principal.MayUseDatasource: an empty list is none, only "*" is all). For the revoke check the empty list is deliberately read
// the stricter way, as "*": a limited administrator may not take away a token whose reach he cannot tell from everything (P11-01, R91-02).
// The two readings differ on purpose; a token that holds nothing needs nothing to be stopped, the check only errs toward refusing.
func tokenHeld(name string, scopes, datasources []string) Role {
	if len(datasources) == 0 {
		datasources = []string{"*"}
	}
	return Role{Name: name, Scopes: scopes, Datasources: datasources}
}

// CreateToken mints a token for the calling principal. It can never exceed the caller's own scopes or datasource
// access, and a token cannot mint further tokens (that would launder the expiry).
func (s *Service) CreateToken(ctx context.Context, p tenant.Principal, scopes, datasources []string, ttl time.Duration, label string) (*Token, error) {
	t, err := s.mint(ctx, p, scopes, datasources, ttl, label, true)
	if err != nil {
		s.auditTok(ctx, p, "token.create", "", "denied", map[string]any{"scopes": scopes, "datasources": datasources, "reason": errCode(err)})
		return nil, err
	}
	s.auditTok(ctx, p, "token.create", t.ID, "ok", map[string]any{"scopes": t.Scopes, "datasources": t.Datasources, "label": t.Label, "expiresAt": t.ExpiresAt})
	return t, nil
}

func errCode(err error) string {
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return "error"
}

// ValidateToken runs every check of CreateToken without minting (dry run).
func (s *Service) ValidateToken(ctx context.Context, p tenant.Principal, scopes, datasources []string, ttl time.Duration, label string) error {
	_, err := s.mint(ctx, p, scopes, datasources, ttl, label, false)
	return err
}

func (s *Service) allowTokenMint(user string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	hits := s.tokRate[user][:0:0]
	for _, t := range s.tokRate[user] {
		if now.Sub(t) < time.Minute {
			hits = append(hits, t)
		}
	}
	if len(hits) >= s.cfg.TokenRate {
		s.tokRate[user] = hits
		return false
	}
	s.tokRate[user] = append(hits, now)
	if len(s.tokRate) > 10000 {
		s.tokRate = map[string][]time.Time{user: s.tokRate[user]}
	}
	return true
}

func (s *Service) mint(ctx context.Context, p tenant.Principal, scopes, datasources []string, ttl time.Duration, label string, store bool) (*Token, error) {
	if p.AuthMethod == tenant.AuthToken {
		return nil, apierr.Forbidden("token_cannot_mint", "an API token cannot create other tokens", "Create the token with a user session.")
	}
	if len(scopes) == 0 {
		return nil, apierr.Validation("at least one scope is required", "")
	}
	if err := checkScopes(scopes); err != nil {
		return nil, err
	}
	for _, sc := range scopes {
		if !p.HasScope(sc) {
			return nil, apierr.Forbidden("scope_escalation", "you cannot grant the '"+sc+"' scope because you do not hold it", "Request only scopes you have.")
		}
	}
	ds := []string{}
	for _, d := range datasources {
		if !p.MayUseDatasource(d) {
			return nil, apierr.Forbidden("datasource_escalation", "you cannot grant access to datasource '"+d+"'", "")
		}
		ds = append(ds, d)
	}
	if ttl == 0 {
		ttl = time.Hour
	}
	maxTTL := s.cfg.TokenMaxTTL
	if s.cfg.TokenMaxTTLFor != nil {
		if m := s.cfg.TokenMaxTTLFor(ctx); m > 0 && m < maxTTL {
			maxTTL = m
		}
	}
	if u, err := s.userByID(ctx, p.TenantID, p.UserID); err == nil && u != nil && u.External && s.cfg.ExternalTokenTTL < maxTTL {
		maxTTL = s.cfg.ExternalTokenTTL // identity provider users: short tokens, see ExternalTokenTTL
	}
	if ttl < 0 || ttl > maxTTL {
		return nil, apierr.Validation("ttlSeconds is out of range", fmt.Sprintf("Use at most %d seconds.", int(maxTTL.Seconds())))
	}
	if len(label) > 200 {
		label = label[:200]
	}
	now := s.now()
	t := &Token{ID: newID("tk_"), Token: tokenPrefix + randToken(32), Label: label, Scopes: uniq(scopes), Datasources: uniq(ds),
		CreatedAt: now, ExpiresAt: now.Add(ttl), Owner: p.UserID}
	if !store {
		t.Token = ""
		return t, nil
	}
	if !s.allowTokenMint(p.TenantID + "/" + p.UserID) {
		return nil, apierr.RateLimited("too many tokens were created or rotated; the limit is "+strconv.Itoa(s.cfg.TokenRate)+" per minute", "Retry after the time in the Retry-After header.", time.Minute)
	}
	var active int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tokens WHERE tenant_id=? AND owner_id=? AND revoked_at=0 AND expires_at>?`, p.TenantID, p.UserID, now.Unix()).Scan(&active)
	if active >= s.cfg.TokenMaxActive {
		return nil, apierr.Conflict("too_many_tokens", "you already have "+strconv.Itoa(active)+" active tokens", "Revoke tokens you no longer use.")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO tokens(id,hash,tenant_id,owner_id,label,scopes,datasources,created_at,expires_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		t.ID, hashSecret(t.Token), p.TenantID, p.UserID, label, jsonList(t.Scopes), jsonList(t.Datasources), now.Unix(), t.ExpiresAt.Unix())
	return t, err
}

// RotateToken replaces an active token of the caller with a new secret carrying the same scopes, datasources,
// label and lifetime. The old secret stops working at once. Only the owner can rotate (an admin who could would
// learn the secret of someone else's identity); admins can revoke. The caller must still hold every scope: a token
// never outlives the creator's rights.
func (s *Service) RotateToken(ctx context.Context, p tenant.Principal, id string) (*Token, error) {
	var sc, ds, label string
	var created, exp int64
	err := s.db.QueryRowContext(ctx, `SELECT scopes,datasources,label,created_at,expires_at FROM tokens WHERE id=? AND tenant_id=? AND owner_id=? AND revoked_at=0 AND expires_at>?`,
		id, p.TenantID, p.UserID, s.unix()).Scan(&sc, &ds, &label, &created, &exp)
	if err != nil {
		return nil, apierr.NotFound("no such active token of yours", "List tokens with GET /v1/tokens. Only the owner can rotate a token.")
	}
	ttl := time.Duration(exp-created) * time.Second
	t, err := s.mint(ctx, p, parseList(sc), parseList(ds), ttl, label, true)
	if err != nil {
		s.auditTok(ctx, p, "token.rotate", id, "denied", map[string]any{"reason": errCode(err)})
		return nil, err
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE tokens SET revoked_at=?, replaced_by=? WHERE id=? AND tenant_id=?`, s.unix(), t.ID, id, p.TenantID)
	s.auditTok(ctx, p, "token.rotate", id, "ok", map[string]any{"newId": t.ID, "scopes": t.Scopes, "datasources": t.Datasources})
	return t, nil
}

func (s *Service) auditTok(ctx context.Context, p tenant.Principal, action, target, outcome string, detail map[string]any) {
	if s.cfg.Audit == nil {
		return
	}
	actor := p.UserID
	if p.AuthMethod == tenant.AuthToken {
		actor = p.Name
	}
	if err := s.cfg.Audit.Record(ctx, audit.Entry{Tenant: p.TenantID, Actor: actor, Action: action, Target: target, Outcome: outcome, Detail: detail}); err != nil {
		s.log.Warn("auth: token audit failed", "action", action, "err", err.Error())
	}
}

func (s *Service) ListTokens(ctx context.Context, p tenant.Principal, all bool) ([]Token, error) {
	q := `SELECT id,owner_id,label,scopes,datasources,created_at,expires_at,revoked_at,last_used_at,replaced_by FROM tokens WHERE tenant_id=?`
	args := []any{p.TenantID}
	if !all {
		q += ` AND owner_id=?`
		args = append(args, p.UserID)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY created_at DESC, id LIMIT 500`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Token{}
	for rows.Next() {
		var t Token
		var sc, ds string
		var c, e, rv, lu int64
		if err := rows.Scan(&t.ID, &t.Owner, &t.Label, &sc, &ds, &c, &e, &rv, &lu, &t.ReplacedBy); err != nil {
			return nil, err
		}
		t.Scopes, t.Datasources = parseList(sc), parseList(ds)
		can := !p.HasScope("admin") || t.Owner == p.UserID || holdsRole(p, tokenHeld("token "+t.ID, t.Scopes, t.Datasources)) == nil
		t.CanRevoke = &can
		t.CreatedAt, t.ExpiresAt, t.Revoked = time.Unix(c, 0).UTC(), time.Unix(e, 0).UTC(), rv != 0
		if lu != 0 {
			u := time.Unix(lu, 0).UTC()
			t.LastUsedAt = &u
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeToken revokes by id inside the caller's tenant. Non-admins can only revoke their own tokens.
func (s *Service) RevokeToken(ctx context.Context, p tenant.Principal, id string) error {
	q := `UPDATE tokens SET revoked_at=? WHERE tenant_id=? AND id=? AND revoked_at=0`
	args := []any{s.unix(), p.TenantID, id}
	if p.HasScope("admin") {
		// R87-01: taking away another person's token is the same "remove what you cannot give" as R86-02: an administrator who is not
		// the owner must hold the token's scopes and data sources (an operator or unrestricted administrator always does)
		var owner, sc, ds string
		err := s.db.QueryRowContext(ctx, `SELECT owner_id,scopes,datasources FROM tokens WHERE tenant_id=? AND id=? AND revoked_at=0`, p.TenantID, id).Scan(&owner, &sc, &ds)
		if err == nil && owner != p.UserID {
			if herr := holdsRole(p, tokenHeld("token "+id, parseList(sc), parseList(ds))); herr != nil {
				s.auditTok(ctx, p, "token.revoke", id, "denied", map[string]any{"reason": "escalation_refused"})
				return herr
			}
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	} else {
		q += ` AND owner_id=?`
		args = append(args, p.UserID)
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		s.auditTok(ctx, p, "token.revoke", id, "denied", map[string]any{"reason": "not_found"})
		return apierr.NotFound("no such active token", "List tokens with GET /v1/tokens.")
	}
	s.auditTok(ctx, p, "token.revoke", id, "ok", nil)
	return nil
}

// touchToken records the last use of a token, at most once a minute per token.
func (s *Service) touchToken(ctx context.Context, id string) {
	now := s.unix()
	s.mu.Lock()
	if last := s.tokSeen[id]; now-last < 60 {
		s.mu.Unlock()
		return
	}
	if len(s.tokSeen) > 10000 {
		s.tokSeen = map[string]int64{}
	}
	s.tokSeen[id] = now
	s.mu.Unlock()
	_, _ = s.db.ExecContext(ctx, `UPDATE tokens SET last_used_at=? WHERE id=?`, now, id)
}

// authToken resolves a bearer token. The tenant comes from the stored row, never from the request.
func (s *Service) authToken(ctx context.Context, raw string) (tenant.Principal, bool) {
	var id, tid, owner, sc, ds string
	var exp, rev int64
	err := s.db.QueryRowContext(ctx, `SELECT id,tenant_id,owner_id,scopes,datasources,expires_at,revoked_at FROM tokens WHERE hash=?`, hashSecret(raw)).
		Scan(&id, &tid, &owner, &sc, &ds, &exp, &rev)
	if err != nil || rev != 0 || s.unix() >= exp {
		return tenant.Principal{}, false
	}
	p := tenant.Principal{TenantID: tid, UserID: owner, Name: "token " + id, Roles: []string{"token"}, Scopes: parseList(sc), Datasources: parseList(ds), AuthMethod: tenant.AuthToken}
	// if the owner is a local user, the token can never outlive their access: disabled users lose it, role
	// reductions cap it
	if u, err := s.userByID(ctx, tid, owner); err == nil && u != nil {
		if u.Disabled {
			return tenant.Principal{}, false
		}
		if u.External && !s.externalFresh(ctx, tid, u.ID) {
			return tenant.Principal{}, false // the identity source has not vouched for the owner recently: possibly deprovisioned
		}
		if op, err := s.effective(ctx, u); err == nil {
			p.Scopes = slices.DeleteFunc(p.Scopes, func(x string) bool { return !op.HasScope(x) })
			p.Datasources = slices.DeleteFunc(p.Datasources, func(d string) bool { return d != "*" && !op.MayUseDatasource(d) })
			if slices.Contains(p.Datasources, "*") && op.Datasources != nil {
				p.Datasources = append(slices.DeleteFunc(p.Datasources, func(d string) bool { return d == "*" }), op.Datasources...)
			}
		}
	}
	if len(p.Scopes) == 0 {
		return tenant.Principal{}, false
	}
	s.touchToken(ctx, id)
	return p, true
}

// ---- first-run bootstrap ----

func (s *Service) hasUsers(ctx context.Context, tenantID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE tenant_id=?`, tenantID).Scan(&n)
	return n > 0, err
}

// maybeIssueSetupToken prints a one-time token on stdout when the default tenant has no users yet. There is
// never a default password; the first admin is created by presenting this token.
func (s *Service) maybeIssueSetupToken() error {
	has, err := s.hasUsers(context.Background(), s.cfg.DefaultTenant)
	if err != nil || has {
		return err
	}
	tok := randToken(24)
	s.setupHash = hashSecret(tok)
	fmt.Fprintf(s.cfg.Out, "nebula: first-run setup. No users exist. Create the admin with:\n"+
		"  POST %s/auth/setup  {\"token\":\"%s\",\"username\":\"...\",\"password\":\"...\"}\n"+
		"  The token is valid once and only until this process stops.\n", s.cfg.BasePath, tok)
	return nil
}

// SetupRequired reports whether first-run setup is still open.
func (s *Service) SetupRequired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setupHash != ""
}

func (s *Service) Setup(ctx context.Context, token, username, password string) (*User, error) {
	s.mu.Lock()
	if s.setupHash == "" {
		s.mu.Unlock()
		return nil, apierr.Forbidden("setup_closed", "first-run setup is not available", "An admin already exists.")
	}
	if !eq(hashSecret(token), s.setupHash) {
		s.setupFails++
		if s.setupFails >= 10 { // someone is guessing: burn the token, a restart issues a new one
			s.setupHash = ""
			s.log.Warn("auth: setup token invalidated after repeated failures")
		}
		s.mu.Unlock()
		return nil, apierr.Forbidden("bad_setup_token", "the setup token is wrong", "Use the token printed on the server's stdout.")
	}
	s.mu.Unlock()
	u, err := s.CreateUser(ctx, s.cfg.DefaultTenant, username, password, []string{"admin"})
	if err != nil {
		return nil, err // token stays valid so a too-weak password can be corrected
	}
	s.mu.Lock()
	s.setupHash = ""
	s.mu.Unlock()
	return u, nil
}

// ---- tenant resolution ----

// TenantForHost maps a Host header (port ignored) to a tenant, falling back to the default tenant.
func (s *Service) TenantForHost(host string) string {
	if i := strings.LastIndex(host, ":"); i > 0 && !strings.Contains(host[i:], "]") {
		host = host[:i]
	}
	if t, ok := s.cfg.TenantDomains[strings.ToLower(host)]; ok {
		return t
	}
	return s.cfg.DefaultTenant
}

// touchExternal records that the identity source vouched for an external user now (OIDC login, trusted proxy request).
// At most one write per user per minute.
func (s *Service) touchExternal(ctx context.Context, tid, id string) {
	now := s.unix()
	key := "ext/" + tid + "/" + id
	s.mu.Lock()
	if now-s.tokSeen[key] < 60 {
		s.mu.Unlock()
		return
	}
	if len(s.tokSeen) > 10000 {
		s.tokSeen = map[string]int64{}
	}
	s.tokSeen[key] = now
	s.mu.Unlock()
	_, _ = s.db.ExecContext(ctx, `UPDATE users SET ext_seen_at=? WHERE tenant_id=? AND id=?`, now, tid, id)
}

// externalFresh reports whether an external user was vouched for within ExternalTokenTTL.
func (s *Service) externalFresh(ctx context.Context, tid, id string) bool {
	var seen int64
	if err := s.db.QueryRowContext(ctx, `SELECT ext_seen_at FROM users WHERE tenant_id=? AND id=?`, tid, id).Scan(&seen); err != nil {
		return false
	}
	return s.unix()-seen <= int64(s.cfg.ExternalTokenTTL.Seconds())
}

// reportReservedRoles logs, once at start, custom roles whose name starts with idp: or local: (R58-04). They cannot be created any
// more; one made earlier keeps its scopes for its holders but is never matched as a group in an access list.
func (s *Service) reportReservedRoles() {
	rows, err := s.db.Query(`SELECT tenant_id, name FROM roles WHERE name LIKE 'idp:%' OR name LIKE 'local:%'`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var t, n string
		if rows.Scan(&t, &n) == nil {
			s.log.Warn("auth: a role is named like a group and is never matched in access lists; rename it", "tenant", t, "role", n)
		}
	}
}

// LimitedAdminRole is a stored role that has the admin scope and a data source list that is not "*".
type LimitedAdminRole struct {
	Tenant      string   `json:"tenant"`
	Role        string   `json:"role"`
	Datasources []string `json:"datasources"`
}

// LimitedAdminRoles lists the stored custom roles with the admin scope whose data source list is not "*". Before X25.86 (P10-14) the admin
// scope made the holder unrestricted whatever the list said; since then the list is a limit, so these roles now mean what they say (an empty
// list means no data source). No data migration is made (the stored rows are right as they are); this report is what an operator reads at
// start to see which roles changed meaning.
func (s *Service) LimitedAdminRoles(ctx context.Context) ([]LimitedAdminRole, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT tenant_id, name, scopes, datasources FROM roles ORDER BY tenant_id, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LimitedAdminRole
	for rows.Next() {
		var t, n, sc, ds string
		if err := rows.Scan(&t, &n, &sc, &ds); err != nil {
			return nil, err
		}
		scopes, sources := parseList(sc), parseList(ds)
		if slices.Contains(scopes, "admin") && !slices.Contains(sources, "*") {
			out = append(out, LimitedAdminRole{Tenant: t, Role: n, Datasources: uniq(sources)})
		}
	}
	return out, rows.Err()
}

func (s *Service) reportLimitedAdminRoles(ctx context.Context) {
	rs, err := s.LimitedAdminRoles(ctx)
	if err != nil {
		return
	}
	for _, r := range rs {
		s.log.Warn("auth: a role with the admin scope has a data source list; since X25.86 the list is a limit (it used to be ignored)",
			"tenant", r.Tenant, "role", r.Role, "datasources", r.Datasources)
	}
}
