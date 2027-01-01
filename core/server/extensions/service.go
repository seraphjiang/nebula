// Package extensions implements the extension lifecycle for one tenant:
// available (catalog) -> installed (admin) -> approved (admin policy) -> enabled (user).
package extensions

import (
	"context"
	"encoding/json"
	"nebula.dev/nebula/core/server/extscan"
	"path"
	"slices"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/extdeps"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/semver"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

type Config struct {
	// AllowUnsigned lets installs proceed without the request carrying allowUnsigned=true (dev only).
	AllowUnsigned bool
	// BasePath is the URL prefix the app is served under, e.g. /host-app/nebula. No trailing slash.
	BasePath string
}

// Gate lets another module veto an installed version, for example because it was revoked fleet-wide.
type Gate interface {
	Revoked(id, version string) (reason string, revoked bool)
}

type Service struct {
	gate         Gate
	st           store.Store
	cat          *manifest.Catalog
	cfg          Config
	now          func() time.Time
	ui           func(ctx context.Context) BootUI
	deps         *extdeps.Service
	onUninstall  []func(ctx context.Context, tenantID, id string)
	installCheck []func(ctx context.Context, m *manifest.Manifest) error
	surf         surfaceState // R185-04: claims of installs that passed CheckSurfaceClash and have not written yet
	scan         *extscan.Service
	firstParty   FirstPartyCheck
	regSearch    RegistrySearch
}

// SetScanner installs the security scan (X29.3): installs from the local catalog are scanned before anything is
// written, the result is stored with the record and returned as Extension.Security. Nil disables it (unit tests).
func (s *Service) SetScanner(sc *extscan.Service) { s.scan = sc }

// admit scans the files of one catalog entry. It returns the summary (nil without a scanner).
func (s *Service) admit(ctx context.Context, e *manifest.Entry) (*extscan.Summary, error) {
	if s.scan == nil || s.scan.Mode() == extscan.ModeOff {
		return nil, nil
	}
	files, err := extscan.LoadDir(e.Dir, true)
	if err != nil {
		return nil, apierr.Conflict("scan_failed", "cannot read "+e.Manifest.ID+" for the security scan: "+err.Error(), "Check the extension directory.")
	}
	sum, err := s.scan.Admit(ctx, extscan.Input{ID: e.Manifest.ID, Version: e.Manifest.Version, Files: files, FirstParty: true})
	if err != nil {
		return nil, err
	}
	return &sum, nil
}

func (s *Service) recordScan(ctx context.Context, e *manifest.Entry, sum *extscan.Summary) {
	if s.scan != nil && sum != nil {
		_ = s.scan.Record(ctx, e.Manifest.ID, e.Manifest.Version, "", *sum)
	}
}

func New(st store.Store, cat *manifest.Catalog, cfg Config) *Service {
	return &Service{st: st, cat: cat, cfg: cfg, now: time.Now}
}

// SetUI installs the provider of the UI settings that /v1/boot reports. Call it before the server starts.
func (s *Service) SetUI(f func(ctx context.Context) BootUI) { s.ui = f }

// OnUninstall registers a cleanup that runs after an extension was uninstalled in a tenant, so modules that keep data
// for extensions (storage, preferences) delete it. Call it before the server starts handling requests. Hooks must not fail the uninstall.
func (s *Service) OnUninstall(f func(ctx context.Context, tenantID, id string)) {
	s.onUninstall = append(s.onUninstall, f)
}

// OnInstallCheck registers a check every install runs before anything is written (for example the visualization id
// clash check of core/server/viz). An error refuses the install. Call it before the server starts handling requests.
func (s *Service) OnInstallCheck(f func(ctx context.Context, m *manifest.Manifest) error) {
	s.installCheck = append(s.installCheck, f)
}

// SetGate installs the revocation gate. Call it before the server starts handling requests.
func (s *Service) SetGate(g Gate) { s.gate = g }

// SetDeps installs the dependency resolver. Without it dependencies are not enforced (unit tests of other areas).
func (s *Service) SetDeps(d *extdeps.Service) {
	s.deps = d
	if d != nil {
		d.SetEnabled(s.Enabled)
	}
}

// TenantGate is an optional extension of Gate: revocations that apply only to the versions a tenant runs from one signer
// (R44-03). The service asks it, with the caller's context, before the plain Gate.
type TenantGate interface {
	RevokedFor(ctx context.Context, id, version string) (reason string, revoked bool)
}

// FirstPartyCheck says whether the store content a tenant runs for id@version is first-party by provenance (see Extension.FirstParty).
type FirstPartyCheck func(ctx context.Context, id, version string) bool

// SetFirstPartyCheck installs the provenance check for store content. Without it only the local catalog counts.
func (s *Service) SetFirstPartyCheck(f FirstPartyCheck) { s.firstParty = f }

func (s *Service) revoked(ctx context.Context, te store.TenantExt) bool {
	_, r := s.revokedWhy(ctx, te.ID, te.Version)
	return r
}

func (s *Service) revokedWhy(ctx context.Context, id, version string) (string, bool) {
	if s.gate == nil {
		return "", false
	}
	if tg, ok := s.gate.(TenantGate); ok {
		return tg.RevokedFor(ctx, id, version)
	}
	return s.gate.Revoked(id, version)
}

// ---- API types (shapes follow api/openapi.yaml) ----

type Extension struct {
	ID                   string          `json:"id"`
	Name                 string          `json:"name,omitempty"`
	Version              string          `json:"version"`
	State                string          `json:"state"`
	Policy               string          `json:"policy"`
	Publisher            string          `json:"publisher,omitempty"`
	Verified             bool            `json:"verified"`
	GrantedPermissions   []string        `json:"grantedPermissions"`
	RequestedPermissions []string        `json:"requestedPermissions"`
	PendingPermissions   []string        `json:"pendingPermissions"`
	Manifest             json.RawMessage `json:"manifest,omitempty"`
	// VizOnly is the server's verdict (R49-01): the manifest contributes visualization types and nothing else. Only such an extension can run
	// in the sandbox frame (third-party) or be left unloaded at boot; the shell never infers it from the manifest. Any other contribution
	// (nav, commands, points) means the extension runs in the shell realm with the full session.
	VizOnly bool `json:"vizOnly,omitempty"`
	// PageFrame is the server's verdict (G3.1): the extension's pages and panels run in a sandboxed frame (web.isolation "iframe"; nav, panels and commands only,
	// manifest.PageFrameJSON). The shell then never imports its entry into the shell realm.
	PageFrame bool `json:"pageFrame,omitempty"`
	// Security is the static scan result stored at install (X29.3); absent when scanning is off.
	Security *extscan.Summary `json:"security,omitempty"`
	// FirstParty is for in-process consumers (the visualization in-realm policy, R44-01); it is not part of the API. True only
	// for a core extension in the nebula. namespace that came from the operator's own catalog directory, a source the operator
	// configured, or a release signed by the first-party key.
	FirstParty bool `json:"-"`
	// InstalledAt is for in-process consumers (the visualization id owner rule); it is not part of the API.
	InstalledAt time.Time `json:"-"`
}

type Page struct {
	Items      []Extension `json:"items"`
	NextCursor *string     `json:"nextCursor"`
}

type StoreEntry struct {
	ID                   string   `json:"id"`
	Name                 string   `json:"name,omitempty"`
	Description          string   `json:"description,omitempty"`
	LatestVersion        string   `json:"latestVersion"`
	Publisher            string   `json:"publisher"`
	Verified             bool     `json:"verified"`
	Categories           []string `json:"categories"`
	RequestedPermissions []string `json:"requestedPermissions"`
	Installed            bool     `json:"installed"`
	Core                 bool     `json:"core,omitempty"` // a required core extension (manifest coreExtension)
	// Registry names the registry the entry comes from; empty for the local catalog. Only an administrator is offered registry entries.
	Registry string `json:"registry,omitempty"`
}

// RegistryOffer is one extension a registry offers, as the store search merges it (M2.7).
type RegistryOffer struct {
	Registry, ID, Name, Description, Publisher, LatestVersion string
	Categories, Permissions                                   []string
}

// RegistrySearch asks the registries the tenant can install from for what matches q. It is called only for an administrator (the right that lists
// registries) and must answer from the caller's own tenant; an unreachable registry is left out, not an error.
type RegistrySearch func(ctx context.Context, q string) []RegistryOffer

// SetRegistrySearch lets searchStore include the offers of the registries (nil: the local catalog only).
func (s *Service) SetRegistrySearch(f RegistrySearch) { s.regSearch = f }

type StorePage struct {
	Items      []StoreEntry `json:"items"`
	NextCursor *string      `json:"nextCursor"`
}

type InstallRequest struct {
	ID               string   `json:"id"`
	Version          string   `json:"version"`
	Registry         string   `json:"registry"`
	AllowUnsigned    bool     `json:"allowUnsigned"`
	GrantPermissions []string `json:"grantPermissions"`
	// WithDependencies asks for missing required dependencies to be installed first (blocked, like any install).
	// Confirm must then be the token of the plan (planExtensionChange): it pins every source and digest.
	WithDependencies bool              `json:"withDependencies"`
	Confirm          string            `json:"confirm"`
	Sources          map[string]string `json:"sources"` // extension id -> source to use where several offer it
}

type PolicyPatch struct {
	Policy           *string  `json:"policy"`
	PinVersion       *string  `json:"pinVersion"`
	Channel          *string  `json:"channel"`
	GrantPermissions []string `json:"grantPermissions"`
	Roles            []string `json:"roles"`
	// WithDependencies raises required dependencies to the policy being set (confirms that other extensions change).
	WithDependencies bool `json:"withDependencies"`
	// Cascade and Confirm: blocking an extension that others require also blocks those, when Confirm equals
	// the token the refusal (or a plan) returned.
	Cascade bool   `json:"cascade"`
	Confirm string `json:"confirm"`
}

type Boot struct {
	APIVersion string          `json:"apiVersion"`
	User       BootUser        `json:"user"`
	Tenant     BootTenant      `json:"tenant"`
	ImportMap  ImportMap       `json:"importMap"`
	Extensions []BootExtension `json:"extensions"`
	Features   map[string]bool `json:"features"`
	UI         *BootUI         `json:"ui,omitempty"`
}

// BootExtension is an extension as the shell boot payload carries it: the view plus the provenance verdict (R45-01), so the shell can
// rank first-party help topics above others. It is display and ordering data only; the server still decides what loads. The field is
// not part of GET /v1/extensions.
type BootExtension struct {
	Extension
	FirstParty bool `json:"firstParty,omitempty"`
	// Reserved is the server's verdict that the extension's id is in a reserved namespace (manifest.IsReservedID) and that it got there by the only ways
	// that are allowed (the operator's own catalog, a first-party key signature or an operator registry: guardIdentity at install). The shell uses it for
	// the one registration exemption a bundled first-party page needs (R188-02) and nowhere tests an id prefix itself.
	Reserved bool `json:"reserved,omitempty"`
}

// BootUI is the look and automation policy the shell applies (config keys ui.theme and ui.automation.enabled, per tenant).
type BootUI struct {
	Theme      string       `json:"theme"`
	Automation BootAutomate `json:"automation"`
	// Devtools: config key ui.devtools.enabled. Lets the shell publish window.nebula.diagnostics to administrators.
	Devtools BootDevtools `json:"devtools"`
	// Journey: config key telemetry.journey.mode as it applies to the caller's tenant (X33.2): off, local or server.
	Journey BootJourney `json:"journey"`
}
type BootJourney struct {
	Mode string `json:"mode"`
}
type BootDevtools struct {
	Enabled bool `json:"enabled"`
}
type BootAutomate struct {
	Enabled bool `json:"enabled"`
	// AutoConfirm lets a scripted call pre-approve destructive commands with confirm:true. Test mode only (config ui.automation.auto_confirm).
	AutoConfirm bool `json:"autoConfirm"`
}
type BootUser struct {
	ID     string   `json:"id"`
	Name   string   `json:"name,omitempty"`
	Roles  []string `json:"roles"`
	Scopes []string `json:"scopes"` // effective scopes, so the shell can decide what to show without another call
}
type BootTenant struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}
type ImportMap struct {
	Imports map[string]string `json:"imports"`
}

// ---- helpers ----

func nz(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func principal(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return p, apierr.Unauthorized("no authenticated principal")
	}
	return p, nil
}

func requireAdmin(p tenant.Principal) error {
	if !p.HasScope("admin") {
		return apierr.Forbidden("admin_required", "this operation needs the admin scope", "Use a token or role with the admin scope.")
	}
	return nil
}

// implicitPermissions need no approval: asking for one in the manifest is enough, and the shell is told it is granted. They are limited to
// effects that stay inside what the operator switched on. journey:emit (X33.2) adds an extension's own steps to the activity record when
// telemetry.journey.mode is server; the server marks them ext-unverified and applies its own redaction, so a hostile extension gains nothing it could
// not already do through ctx.api (S-022).
var implicitPermissions = []string{"journey:emit"}

func missing(requested, granted []string) []string {
	var out []string
	for _, r := range requested {
		if !slices.Contains(granted, r) && !slices.Contains(implicitPermissions, r) {
			out = append(out, r)
		}
	}
	return out
}

func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, x := range b {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	slices.Sort(out)
	return out
}

// Catalog returns the runtime catalog (hot-loadable by the extension store).
func (s *Service) Catalog() *manifest.Catalog { return s.cat }

// entryFor resolves the manifest and files this tenant runs for an installed extension.
func (s *Service) entryFor(ctx context.Context, te store.TenantExt) (*manifest.Entry, bool) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return nil, false
	}
	return s.cat.ForTenant(p.TenantID, te.ID, te.Version)
}

// Enabled reports whether the extension is installed and enabled for the calling tenant and user right now:
// the check behind server-side routes, so a disabled, blocked, revoked or uninstalled extension is not reachable.
func (s *Service) Enabled(ctx context.Context, id string) (bool, error) {
	if _, err := principal(ctx); err != nil {
		return false, err
	}
	te, ok, err := s.st.GetExt(ctx, id)
	if err != nil || !ok {
		return false, err
	}
	entry, _ := s.entryFor(ctx, te)
	return s.loads(ctx, te, entry)
}

// loads is effectiveEnabled plus the dependency gate: an extension whose required dependency is not enabled
// for the user (disabled, blocked, revoked, uninstalled, out of range) does not load either.
func (s *Service) loads(ctx context.Context, te store.TenantExt, entry *manifest.Entry) (bool, error) {
	on, err := s.effectiveEnabled(ctx, te, entry)
	if err != nil || !on || entry == nil || s.deps == nil {
		return on, err
	}
	return s.depsEnabled(ctx, entry.Manifest, map[string]bool{te.ID: true})
}

// depsEnabled is true when every required dependency of m is itself enabled for the user (transitively).
func (s *Service) depsEnabled(ctx context.Context, m *manifest.Manifest, seen map[string]bool) (bool, error) {
	for _, d := range m.Dependencies {
		if d.Optional || seen[d.ID] {
			continue
		}
		seen[d.ID] = true
		dte, ok, err := s.st.GetExt(ctx, d.ID)
		if err != nil || !ok {
			return false, err
		}
		de, ok := s.entryFor(ctx, dte)
		if !ok {
			return false, nil
		}
		if d.Range != "" {
			if ok, _ := semver.Satisfies(dte.Version, d.Range); !ok {
				return false, nil
			}
		}
		on, err := s.effectiveEnabled(ctx, dte, de)
		if err != nil || !on {
			return false, err
		}
		if on, err := s.depsEnabled(ctx, de.Manifest, seen); err != nil || !on {
			return false, err
		}
	}
	return true, nil
}

// AssetAllowed says whether the content behind a public /ext URL may still be served (not revoked).
func (s *Service) AssetAllowed(ctx context.Context, id, version string) bool {
	_, r := s.revokedWhy(ctx, id, version)
	return !r
}

// AssetVisible says whether the calling tenant has this extension installed at this version and has not blocked it:
// the tenant check behind /ext/ (S-001). The principal comes from ctx.
func (s *Service) AssetVisible(ctx context.Context, id, version string) bool {
	if _, err := principal(ctx); err != nil {
		return false
	}
	te, ok, err := s.st.GetExt(ctx, id)
	return err == nil && ok && te.Version == version && te.Policy != "blocked"
}

// firstPartyEntry: the claim (coreExtension plus the nebula. id) is never enough, provenance decides (local catalog, first-party key
// signature or operator registry).
func (s *Service) firstPartyEntry(ctx context.Context, te store.TenantExt, entry *manifest.Entry) bool {
	if entry == nil || entry.Manifest == nil {
		return false
	}
	m := entry.Manifest
	if !m.CoreExtension || !strings.HasPrefix(m.ID, "nebula.") {
		return false
	}
	return s.cat.IsLocal(entry) || (s.firstParty != nil && s.firstParty(ctx, te.ID, te.Version))
}

// reservedEntry: the id is reserved and the content is the operator's or first-party signed (no coreExtension claim needed, unlike firstPartyEntry).
func (s *Service) reservedEntry(ctx context.Context, te store.TenantExt, entry *manifest.Entry) bool {
	if entry == nil || entry.Manifest == nil || !manifest.IsReservedID(entry.Manifest.ID) {
		return false
	}
	return s.cat.IsLocal(entry) || (s.firstParty != nil && s.firstParty(ctx, te.ID, te.Version))
}

// AssetFirstParty says whether the content the calling tenant runs for id@version is first-party (R45-02): /ext/ serves decoder-heavy
// media (.webm) only for such extensions. The principal comes from ctx.
func (s *Service) AssetFirstParty(ctx context.Context, id, version string) bool {
	if _, err := principal(ctx); err != nil {
		return false
	}
	te, ok, err := s.st.GetExt(ctx, id)
	if err != nil || !ok || te.Version != version {
		return false
	}
	entry, _ := s.entryFor(ctx, te)
	return s.firstPartyEntry(ctx, te, entry)
}

// CallerGrants returns what the calling tenant granted extension id and whether it loads for the calling user now
// (installed, approved, not revoked, dependencies met). The ext storage API uses it to check kv:read:<id> (S-003).
func (s *Service) CallerGrants(ctx context.Context, id string) ([]string, bool) {
	if _, err := principal(ctx); err != nil {
		return nil, false
	}
	te, ok, err := s.st.GetExt(ctx, id)
	if err != nil || !ok {
		return nil, false
	}
	entry, _ := s.entryFor(ctx, te)
	on, err := s.loads(ctx, te, entry)
	if err != nil || !on {
		return nil, false
	}
	return te.Granted, true
}

// SettingsFor returns the contributes.settings the calling tenant's version of extension id declares, what the tenant granted it, and whether it is
// installed, approved and loading now (G9.1). A nil schema with ok true means the extension declares no settings.
func (s *Service) SettingsFor(ctx context.Context, id string) (schema *manifest.SettingsSchema, granted []string, ok bool) {
	if _, err := principal(ctx); err != nil {
		return nil, nil, false
	}
	te, found, err := s.st.GetExt(ctx, id)
	if err != nil || !found {
		return nil, nil, false
	}
	entry, _ := s.entryFor(ctx, te)
	on, err := s.loads(ctx, te, entry)
	if err != nil || !on || entry == nil {
		return nil, nil, false
	}
	return entry.Manifest.Settings, te.Granted, true
}

// ObjectKindsFor returns the object kinds (contributes.objects, G10.1) the calling tenant's installed version of extension id declares. It answers
// whether the extension is enabled or not, so a key of a declared kind is never stored as a plain document; nil when it is not installed or declares none.
func (s *Service) ObjectKindsFor(ctx context.Context, id string) []*manifest.ObjectKind {
	if _, err := principal(ctx); err != nil {
		return nil
	}
	te, ok, err := s.st.GetExt(ctx, id)
	if err != nil || !ok {
		return nil
	}
	entry, _ := s.entryFor(ctx, te)
	if entry == nil {
		return nil
	}
	return entry.Manifest.Objects
}

// AllObjectKinds returns the kinds of every extension installed for the calling tenant that the caller may see (a blocked extension is seen by an
// administrator only), in extension id order.
func (s *Service) AllObjectKinds(ctx context.Context) []*manifest.ObjectKind {
	p, err := principal(ctx)
	if err != nil {
		return nil
	}
	all, err := s.st.ListExt(ctx)
	if err != nil {
		return nil
	}
	var out []*manifest.ObjectKind
	for _, te := range all {
		if !s.visible(p, te) {
			continue
		}
		if entry, _ := s.entryFor(ctx, te); entry != nil {
			out = append(out, entry.Manifest.Objects...)
		}
	}
	return out
}

// effectiveEnabled says whether the extension loads for the current user.
func (s *Service) effectiveEnabled(ctx context.Context, te store.TenantExt, entry *manifest.Entry) (bool, error) {
	if entry == nil || te.Policy == "blocked" || s.revoked(ctx, te) || len(missing(entry.Manifest.Permissions, te.Granted)) > 0 {
		return false, nil
	}
	switch te.Policy {
	case "required":
		return true, nil
	case "default-on":
		set, en, err := s.st.UserPref(ctx, te.ID)
		return !set || en, err
	default: // opt-in
		set, en, err := s.st.UserPref(ctx, te.ID)
		return set && en, err
	}
}

func (s *Service) view(ctx context.Context, te store.TenantExt) (Extension, error) {
	entry, _ := s.entryFor(ctx, te)
	v := Extension{ID: te.ID, Version: te.Version, Policy: te.Policy, GrantedPermissions: nz(te.Granted),
		RequestedPermissions: []string{}, PendingPermissions: []string{}, State: "installed", InstalledAt: te.InstalledAt}
	if entry != nil {
		m := entry.Manifest
		v.Name, v.Publisher, v.Manifest = m.Name, m.Publisher, m.Raw
		v.VizOnly = manifest.VizOnlyJSON(m.Raw)
		v.PageFrame = manifest.PageFrameJSON(m.Raw)
		v.RequestedPermissions = nz(m.Permissions)
		for _, ip := range implicitPermissions {
			if slices.Contains(m.Permissions, ip) && !slices.Contains(v.GrantedPermissions, ip) {
				v.GrantedPermissions = append(slices.Clone(v.GrantedPermissions), ip)
			}
		}
		v.FirstParty = s.firstPartyEntry(ctx, te, entry)
		v.PendingPermissions = nz(missing(m.Permissions, te.Granted))
		if s.scan != nil && entry.Dir != "" {
			dir := entry.Dir
			v.Security = s.scan.Current(ctx, te.ID, te.Version, "", true, func() (map[string][]byte, error) { return extscan.LoadDir(dir, true) })
		}
	}
	on, err := s.loads(ctx, te, entry)
	if err != nil {
		return v, err
	}
	switch {
	case s.revoked(ctx, te):
		v.State = "revoked"
	case on:
		v.State = "enabled"
	case te.Policy != "blocked":
		v.State = "approved"
	}
	return v, nil
}

func (s *Service) visible(p tenant.Principal, te store.TenantExt) bool {
	return p.HasScope("admin") || te.Policy != "blocked"
}

func clampLimit(n int) int {
	if n <= 0 {
		return 50
	}
	return min(n, 200)
}

// ---- operations ----

func (s *Service) List(ctx context.Context, cursor string, limit int) (Page, error) {
	p, err := principal(ctx)
	if err != nil {
		return Page{}, err
	}
	all, err := s.st.ListExt(ctx)
	if err != nil {
		return Page{}, err
	}
	limit = clampLimit(limit)
	page := Page{Items: []Extension{}}
	for _, te := range all {
		if te.ID <= cursor || !s.visible(p, te) {
			continue
		}
		if len(page.Items) == limit {
			next := page.Items[len(page.Items)-1].ID
			page.NextCursor = &next
			break
		}
		v, err := s.view(ctx, te)
		if err != nil {
			return Page{}, err
		}
		page.Items = append(page.Items, v)
	}
	return page, nil
}

func (s *Service) get(ctx context.Context, id string) (store.TenantExt, tenant.Principal, error) {
	p, err := principal(ctx)
	if err != nil {
		return store.TenantExt{}, p, err
	}
	te, ok, err := s.st.GetExt(ctx, id)
	if err != nil {
		return te, p, err
	}
	if !ok || !s.visible(p, te) {
		return te, p, apierr.NotFound("extension "+id+" is not installed", "List installed extensions with listExtensions, or search the store.")
	}
	return te, p, nil
}

func (s *Service) Get(ctx context.Context, id string) (Extension, error) {
	te, _, err := s.get(ctx, id)
	if err != nil {
		return Extension{}, err
	}
	return s.view(ctx, te)
}

// audited writes the one audit row of an operation (M2.7): tenant and actor from the signed-in principal, the id as the target, the outcome from the
// error (denied for 401 and 403, failed otherwise). Detail holds ids, versions and names of permissions, never a manifest, a file or a secret. Without
// an audit log it is a no-op; an audit failure after a success is returned, like everywhere else in this service.
func (s *Service) audited(ctx context.Context, action, target string, err error, detail map[string]any) error {
	if s.deps == nil {
		return err
	}
	if _, perr := principal(ctx); perr != nil {
		return err // nobody to record the row for
	}
	return s.deps.Record(ctx, action, target, err, detail)
}

func (s *Service) Install(ctx context.Context, req InstallRequest, dryRun bool) (Extension, error) {
	d := map[string]any{}
	if dryRun {
		d["dryRun"] = true // a refused or failed dry run is still worth a row (who tried what), and the row says it changed nothing
	}
	out, err := s.install(ctx, req, dryRun, d)
	if err == nil && dryRun {
		return out, nil // a successful dry run stores nothing, so there is nothing to record
	}
	if rerr := s.audited(ctx, "extension.install", req.ID, err, d); err == nil && rerr != nil {
		return Extension{}, rerr
	}
	return out, err
}

func (s *Service) install(ctx context.Context, req InstallRequest, dryRun bool, d map[string]any) (Extension, error) {
	if req.Version != "" {
		d["requestedVersion"] = req.Version
	}
	if len(req.GrantPermissions) > 0 {
		d["granted"] = req.GrantPermissions
	}
	if req.AllowUnsigned {
		d["allowUnsigned"] = true
	}
	p, err := principal(ctx)
	if err != nil {
		return Extension{}, err
	}
	if err := requireAdmin(p); err != nil {
		return Extension{}, err
	}
	if req.Registry != "" && req.Registry != "local" {
		return Extension{}, apierr.Validation("registry "+req.Registry+" is not available", "Only the 'local' registry is supported until milestone M1b.")
	}
	entry, te, err := s.prepareInstall(ctx, req)
	if err != nil {
		return Extension{}, err
	}
	sum, err := s.admit(ctx, entry)
	if err != nil {
		return Extension{}, err
	}
	var plan extdeps.Plan
	if s.deps != nil {
		u, err := s.deps.Universe(ctx, s.deps.LocalOffers, req.Sources)
		if err != nil {
			return Extension{}, err
		}
		plan = extdeps.PlanInstall(u, req.ID, false)
		if perr := plan.Err(); perr != nil {
			d["problems"] = plan.Problems
			return Extension{}, perr
		}
		if cerr := extdeps.CheckInstallConfirmation(plan, req.WithDependencies, req.Confirm); cerr != nil {
			d["plan"] = plan.Steps
			return Extension{}, cerr
		}
	}
	if !dryRun {
		release, cerr := s.ClaimSurfaces(ctx, entry.Manifest) // R186-04: only a real install holds a claim, and it lets go when it ends (written or failed)
		if cerr != nil {
			return Extension{}, cerr
		}
		defer release()
		if s.deps != nil {
			// Dependencies first, in plan order. Each is installed blocked and without extra grants, like any install,
			// and only if it is still exactly what the plan pinned.
			for _, st := range plan.Steps[:len(plan.Steps)-1] {
				offers := s.deps.LocalOffers(ctx, st.ID)
				if len(offers) != 1 || offers[0].Digest != st.Digest || st.Source != "local" {
					d["step"] = st
					return Extension{}, apierr.Conflict("plan_changed", "the source of "+st.ID+" changed since the plan was made", "Plan again and confirm the new plan.")
				}
				dep, _ := s.cat.Get(st.ID)
				if !s.cfg.AllowUnsigned && !req.AllowUnsigned {
					return Extension{}, apierr.Forbidden("unsigned_extension", st.ID+" is not signed", "An admin can accept the risk with allowUnsigned=true.")
				}
				if err := s.checkInstall(ctx, dep.Manifest); err != nil { // a dependency is an install like any other (S-009)
					return Extension{}, err
				}
				release, cerr := s.ClaimSurfaces(ctx, dep.Manifest) // R186-04: a real install holds its surfaces until it ends
				if cerr != nil {
					return Extension{}, cerr
				}
				defer release()
				dsum, err := s.admit(ctx, dep)
				if err != nil {
					return Extension{}, err
				}
				dte := store.TenantExt{ID: st.ID, Version: dep.Manifest.Version, Policy: "blocked", InstalledAt: s.now().UTC()}
				if err := s.st.PutExt(ctx, dte); err != nil {
					return Extension{}, err
				}
				s.recordScan(ctx, dep, dsum)
			}
		}
		if err := s.st.PutExt(ctx, te); err != nil {
			return Extension{}, err
		}
		s.recordScan(ctx, entry, sum)
		d["version"], d["plan"] = te.Version, plan.Steps
	}
	out, err := s.view(ctx, te)
	if dryRun && sum != nil && err == nil {
		out.Security = sum // nothing is stored on a dry run: the approval data carries the fresh result
	}
	return out, err
}

// checkInstall is the one gate every path that records an extension for a tenant goes through, dependencies included (S-009):
// a revoked version is refused, then every registered install check (the visualization id clash check) runs.
func (s *Service) checkInstall(ctx context.Context, m *manifest.Manifest) error {
	if why, r := s.revokedWhy(ctx, m.ID, m.Version); r {
		return apierr.Forbidden("revoked", m.ID+"@"+m.Version+" is revoked: "+why, "Choose another version.")
	}
	if err := s.CheckSurfaceClash(ctx, m); err != nil { // R184-01
		return err
	}
	if err := m.CheckInstallRules(); err != nil { // R195-01: an icon name that is not a kit icon name; R198-03: the manifest size and nav caps; an extension already installed keeps loading
		return apierr.Validation("manifest invalid: "+err.Error(), "Use a kit icon name (lowercase words joined by hyphens), keep the manifest under 256 KB and the navigation within its caps (24 entries; id 64, title 120, section 60, route 200 characters).")
	}
	for _, chk := range s.installCheck {
		if err := chk(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

// prepareInstall runs the checks every install of a local-registry extension needs and builds the row.
func (s *Service) prepareInstall(ctx context.Context, req InstallRequest) (*manifest.Entry, store.TenantExt, error) {
	entry, ok := s.cat.Get(req.ID)
	if !ok {
		if msg, hint := s.refusedManifest(req.ID); msg != "" { // X25.p38-6: the catalog refused its manifest: say that problem, as `nebula ext validate` does
			return nil, store.TenantExt{}, apierr.NotFound(msg, hint)
		}
		return nil, store.TenantExt{}, apierr.NotFound("extension "+req.ID+" is not in any registry", "Use searchStore to find installable extensions.")
	}
	if req.Version != "" && req.Version != entry.Manifest.Version {
		return nil, store.TenantExt{}, apierr.NotFound("version "+req.Version+" of "+req.ID+" is not available", "Available version: "+entry.Manifest.Version+".")
	}
	if !s.cfg.AllowUnsigned && !req.AllowUnsigned {
		return nil, store.TenantExt{}, apierr.Forbidden("unsigned_extension", req.ID+" is not signed",
			"Signature verification arrives in M1b. An admin can accept the risk with allowUnsigned=true.")
	}
	if _, exists, err := s.st.GetExt(ctx, req.ID); err != nil {
		return nil, store.TenantExt{}, err
	} else if exists {
		return nil, store.TenantExt{}, apierr.Conflict("already_installed", req.ID+" is already installed", "Use updateExtensionPolicy to change it.")
	}
	if err := s.checkInstall(ctx, entry.Manifest); err != nil {
		return nil, store.TenantExt{}, err
	}
	if bad := missing(req.GrantPermissions, entry.Manifest.Permissions); len(bad) > 0 {
		return nil, store.TenantExt{}, apierr.Validation("cannot grant permissions the extension does not request",
			"Requested permissions: "+strings.Join(entry.Manifest.Permissions, ", ")+".")
	}
	te := store.TenantExt{ID: req.ID, Version: entry.Manifest.Version, Policy: "blocked",
		Granted: union(nil, req.GrantPermissions), InstalledAt: s.now().UTC()}
	return entry, te, nil
}

func (s *Service) Patch(ctx context.Context, id string, patch PolicyPatch, dryRun bool) (Extension, error) {
	d := map[string]any{}
	if dryRun {
		d["dryRun"] = true
	}
	out, err := s.patch(ctx, id, patch, dryRun, d)
	if err == nil && dryRun {
		return out, nil
	}
	if rerr := s.audited(ctx, "extension.policy", id, err, d); err == nil && rerr != nil {
		return Extension{}, rerr
	}
	return out, err
}

func (s *Service) patch(ctx context.Context, id string, patch PolicyPatch, dryRun bool, d map[string]any) (Extension, error) {
	if patch.Policy != nil {
		d["policy"] = *patch.Policy
	}
	if patch.PinVersion != nil {
		d["pinVersion"] = *patch.PinVersion
	}
	if len(patch.GrantPermissions) > 0 {
		d["granted"] = patch.GrantPermissions
	}
	te, p, err := s.get(ctx, id)
	if err != nil {
		return Extension{}, err
	}
	if err := requireAdmin(p); err != nil {
		return Extension{}, err
	}
	entry, ok := s.entryFor(ctx, te)
	if !ok {
		entry, ok = s.cat.Get(id)
	}
	if !ok {
		return Extension{}, apierr.Conflict("not_in_registry", id+" is no longer in the registry", "Uninstall it or restore it in the registry.")
	}
	if patch.PinVersion != nil && *patch.PinVersion != entry.Manifest.Version {
		return Extension{}, apierr.Validation("version "+*patch.PinVersion+" is not available", "Available version: "+entry.Manifest.Version+".")
	}
	if bad := missing(patch.GrantPermissions, entry.Manifest.Permissions); len(bad) > 0 {
		return Extension{}, apierr.Validation("cannot grant permissions the extension does not request: "+strings.Join(bad, ", "),
			"Requested permissions: "+strings.Join(entry.Manifest.Permissions, ", ")+".")
	}
	te.Granted = union(te.Granted, patch.GrantPermissions)
	if patch.Policy != nil {
		te.Policy = *patch.Policy
	}
	if patch.PinVersion != nil {
		te.PinVersion = *patch.PinVersion
	}
	if pend := missing(entry.Manifest.Permissions, te.Granted); te.Policy != "blocked" && len(pend) > 0 {
		return Extension{}, apierr.Validation("cannot approve while permissions are not granted: "+strings.Join(pend, ", "),
			"Include them in grantPermissions to approve in one step.")
	}
	var changes []store.TenantExt // other extensions this change moves (dependencies raised, dependents blocked)
	if s.deps != nil && patch.Policy != nil {
		var err error
		if changes, err = s.planPolicy(ctx, te, *patch.Policy, patch, d); err != nil {
			return Extension{}, err
		}
	}
	if !dryRun {
		for _, c := range changes {
			if err := s.st.PutExt(ctx, c); err != nil {
				return Extension{}, err
			}
		}
		if err := s.st.PutExt(ctx, te); err != nil {
			return Extension{}, err
		}
		if len(changes) > 0 {
			ids := []string{}
			for _, c := range changes {
				ids = append(ids, c.ID+"="+c.Policy)
			}
			d["alsoChanged"] = ids
		}
	}
	return s.view(ctx, te)
}

// planPolicy checks a policy change against the dependency graph. It returns the other extensions that must
// change with it: dependencies raised to the new policy (withDependencies) or dependents blocked (cascade).
func (s *Service) planPolicy(ctx context.Context, te store.TenantExt, policy string, patch PolicyPatch, d map[string]any) ([]store.TenantExt, error) {
	if cur, ok, err := s.st.GetExt(ctx, te.ID); err != nil || (ok && cur.Policy == policy) {
		return nil, err // unchanged policy: nothing to resolve (te already carries the new value)
	}
	u, err := s.deps.Universe(ctx, s.deps.Offers, nil)
	if err != nil {
		return nil, err
	}
	plan := extdeps.PlanPolicy(u, te.ID, policy, patch.Cascade, patch.WithDependencies)
	if perr := plan.Err(); perr != nil {
		d["problems"] = plan.Problems
		return nil, perr
	}
	others := plan.Steps[:max(len(plan.Steps)-1, 0)]
	if policy == "blocked" {
		others = plan.Steps[:max(len(plan.Steps)-1, 0)]
	}
	if len(others) > 0 {
		if policy == "blocked" {
			if plan.Confirm == "" || patch.Confirm != plan.Confirm {
				return nil, extdeps.NeedConfirmation(plan, "cascade=true")
			}
		} else if !patch.WithDependencies {
			return nil, extdeps.NeedConfirmation(plan, "withDependencies=true")
		}
	}
	var out []store.TenantExt
	for _, st := range others {
		other, ok, err := s.st.GetExt(ctx, st.ID)
		if err != nil || !ok {
			return nil, err
		}
		if policy == "blocked" {
			other.Policy = "blocked"
		} else {
			other.Policy = st.Policy
			if e, ok := s.cat.ForTenant(tenantOf(ctx), other.ID, other.Version); ok {
				if pend := missing(e.Manifest.Permissions, other.Granted); len(pend) > 0 {
					return nil, apierr.Validation("cannot approve dependency "+other.ID+" while its permissions are not granted: "+strings.Join(pend, ", "),
						"Approve "+other.ID+" first with grantPermissions, then retry.")
				}
			}
		}
		out = append(out, other)
	}
	return out, nil
}

func tenantOf(ctx context.Context) string {
	p, _ := tenant.PrincipalFrom(ctx)
	return p.TenantID
}

// Uninstall removes an extension. Extensions that require it block the removal unless cascade is set and
// confirm equals the token the refusal returned (it names the exact set that would be removed too).
func (s *Service) Uninstall(ctx context.Context, id string) error {
	return s.UninstallCascade(ctx, id, false, "")
}

// UninstallCascade is Uninstall with the cascade option (see Uninstall).
func (s *Service) UninstallCascade(ctx context.Context, id string, cascade bool, confirm string) error {
	_, p, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	if err := requireAdmin(p); err != nil {
		return err
	}
	remove := []string{id}
	if s.deps != nil {
		u, err := s.deps.Universe(ctx, nil, nil)
		if err != nil {
			return err
		}
		plan := extdeps.PlanRemove(u, id, "uninstall", cascade)
		if perr := plan.Err(); perr != nil {
			return s.deps.Record(ctx, "extension.uninstall", id, perr, map[string]any{"problems": plan.Problems})
		}
		if plan.RequiresConfirmation && confirm != plan.Confirm {
			return s.deps.Record(ctx, "extension.uninstall", id, extdeps.NeedConfirmation(plan, "cascade=true"), nil)
		}
		remove = remove[:0]
		for _, st := range plan.Steps {
			remove = append(remove, st.ID)
		}
	}
	for _, x := range remove {
		if err := s.st.DeleteExt(ctx, x); err != nil {
			return err
		}
		s.cat.Unassign(p.TenantID, x)
		for _, f := range s.onUninstall {
			f(ctx, p.TenantID, x)
		}
	}
	if s.deps != nil {
		return s.deps.Record(ctx, "extension.uninstall", id, nil, map[string]any{"removed": remove, "cascade": cascade})
	}
	return nil
}

// SetMine enables or disables an approved extension for the current user only. Enabling also enables the
// required dependencies (they must be approved; a blocked one refuses the request). Disabling refuses while
// other extensions the user has enabled require it, unless cascade is set and confirm names the exact set.
func (s *Service) SetMine(ctx context.Context, id string, enabled bool) (Extension, error) {
	return s.SetMineCascade(ctx, id, enabled, false, "")
}

// SetMineCascade is SetMine with the cascade option for disabling.
func (s *Service) SetMineCascade(ctx context.Context, id string, enabled bool, cascade bool, confirm string) (Extension, error) {
	d := map[string]any{}
	out, err := s.setMine(ctx, id, enabled, cascade, confirm, d)
	action := "extension.disable-mine"
	if enabled {
		action = "extension.enable-mine"
	}
	if rerr := s.audited(ctx, action, id, err, d); err == nil && rerr != nil {
		return Extension{}, rerr
	}
	return out, err
}

func (s *Service) setMine(ctx context.Context, id string, enabled bool, cascade bool, confirm string, d map[string]any) (Extension, error) {
	te, _, err := s.get(ctx, id)
	if err != nil {
		return Extension{}, err
	}
	if te.Policy == "blocked" {
		return Extension{}, apierr.Forbidden("not_approved", id+" is not approved for users", "Ask an admin to approve it.")
	}
	if te.Policy == "required" && !enabled {
		return Extension{}, apierr.Conflict("required_extension", id+" is required by your admin and cannot be disabled", "")
	}
	if s.deps != nil {
		u, err := s.deps.Universe(ctx, nil, nil)
		if err != nil {
			return Extension{}, err
		}
		if enabled {
			seen := map[string]bool{}
			if err := s.enableWithDependencies(ctx, u, id, seen); err != nil {
				return Extension{}, err
			}
			if len(seen) > 1 {
				with := []string{}
				for k := range seen {
					if k != id {
						with = append(with, k)
					}
				}
				slices.Sort(with)
				d["alsoEnabled"] = with
			}
			return s.view(ctx, te)
		}
		var on []string // dependents the user currently runs
		for _, d := range extdeps.PlanRemove(u, id, "disable", true).Dependents {
			if ok, _ := s.Enabled(ctx, d); ok {
				on = append(on, d)
			}
		}
		if len(on) > 0 {
			token := extdeps.ConfirmToken(id, on)
			if !cascade || confirm != token {
				d["dependents"] = on
				return Extension{}, apierr.Conflict("has_dependents", id+" is required by "+strings.Join(on, ", ")+", which you have enabled",
					"Disable them first, or repeat with cascade=true and confirm="+token+".")
			}
			for _, d := range on {
				if dte, ok, _ := s.st.GetExt(ctx, d); ok && dte.Policy == "required" {
					return Extension{}, apierr.Conflict("required_extension", d+" is required by your admin and cannot be disabled, so "+id+" must stay on", "")
				}
				if err := s.st.SetUserPref(ctx, d, false); err != nil {
					return Extension{}, err
				}
			}
			d["cascade"] = on
		}
	}
	if err := s.st.SetUserPref(ctx, id, enabled); err != nil {
		return Extension{}, err
	}
	return s.view(ctx, te)
}

// enableWithDependencies turns the extension and its required dependencies on for the user, dependencies first.
func (s *Service) enableWithDependencies(ctx context.Context, u extdeps.Universe, id string, seen map[string]bool) error {
	if seen[id] {
		return nil
	}
	seen[id] = true
	in, ok := u.Installed[id]
	if !ok {
		return apierr.Conflict(extdeps.CodeMissingDependency, "a required dependency "+id+" is not installed", "Ask an admin to install it.")
	}
	if in.Policy == "blocked" {
		return apierr.Forbidden("not_approved", id+" is not approved for users", "Ask an admin to approve it.")
	}
	if in.Manifest != nil {
		for _, d := range in.Manifest.Dependencies {
			if d.Optional {
				continue
			}
			if err := s.enableWithDependencies(ctx, u, d.ID, seen); err != nil {
				return err
			}
		}
	}
	return s.st.SetUserPref(ctx, id, true)
}

func (s *Service) Search(ctx context.Context, q, category, cursor string, limit int) (StorePage, error) {
	p, err := principal(ctx)
	if err != nil {
		return StorePage{}, err
	}
	installed, err := s.st.ListExt(ctx)
	if err != nil {
		return StorePage{}, err
	}
	have := map[string]bool{}
	for _, te := range installed {
		have[te.ID] = true
	}
	limit = clampLimit(limit)
	var all []StoreEntry // local catalog first, then what the registries offer that the catalog does not already have
	local := map[string]bool{}
	for _, e := range s.cat.All() {
		m := e.Manifest
		if !m.Matches(q) || (category != "" && !slices.Contains(m.Categories, category)) {
			continue
		}
		local[m.ID] = true
		all = append(all, StoreEntry{ID: m.ID, Name: m.Name, Description: m.Description,
			LatestVersion: m.Version, Publisher: m.Publisher, Categories: nz(m.Categories),
			RequestedPermissions: nz(m.Permissions), Installed: have[m.ID], Core: m.CoreExtension})
	}
	if s.regSearch != nil && requireAdmin(p) == nil { // the registries are listed by administrators only: the same right
		for _, o := range s.regSearch(ctx, q) {
			if o.ID == "" || local[o.ID] || (category != "" && !slices.Contains(o.Categories, category)) {
				continue
			}
			local[o.ID] = true // the first registry that offers an id wins
			all = append(all, StoreEntry{ID: o.ID, Name: o.Name, Description: o.Description, LatestVersion: o.LatestVersion, Publisher: o.Publisher,
				Categories: nz(o.Categories), RequestedPermissions: nz(o.Permissions), Installed: have[o.ID], Registry: o.Registry})
		}
		slices.SortStableFunc(all, func(a, b StoreEntry) int { return strings.Compare(a.ID, b.ID) })
	}
	page := StorePage{Items: []StoreEntry{}}
	for _, e := range all {
		if e.ID <= cursor {
			continue
		}
		if len(page.Items) == limit {
			next := page.Items[len(page.Items)-1].ID
			page.NextCursor = &next
			break
		}
		page.Items = append(page.Items, e)
	}
	return page, nil
}

// EntryURL is where the browser imports an extension's web entry from.
func (s *Service) EntryURL(m *manifest.Manifest) string {
	if m.Web == nil {
		return ""
	}
	return s.cfg.BasePath + "/ext/" + m.ID + "/" + m.Version + "/" + path.Clean(m.Web.Entry)
}

// entryURL is the asset URL for resolved content (addressed by rev so store installs are content addressed).
func (s *Service) entryURL(e *manifest.Entry) string {
	if e.Manifest.Web == nil {
		return ""
	}
	return s.cfg.BasePath + "/ext/" + e.Manifest.ID + "/" + e.Rev + "/" + path.Clean(e.Manifest.Web.Entry)
}

// Boot returns what the shell needs on load. Only extensions enabled for this user are included,
// so unused extensions cost nothing in the browser.
func (s *Service) Boot(ctx context.Context) (Boot, error) {
	p, err := principal(ctx)
	if err != nil {
		return Boot{}, err
	}
	all, err := s.st.ListExt(ctx)
	if err != nil {
		return Boot{}, err
	}
	b := Boot{APIVersion: "v1", User: BootUser{ID: p.UserID, Name: p.Name, Roles: nz(p.Roles), Scopes: nz(p.Scopes)},
		Tenant: BootTenant{ID: p.TenantID, Name: p.TenantID}, ImportMap: ImportMap{Imports: map[string]string{}},
		Extensions: []BootExtension{}, Features: map[string]bool{}}
	if s.ui != nil {
		u := s.ui(ctx)
		b.UI = &u
	}
	for _, te := range all {
		entry, ok := s.entryFor(ctx, te)
		if !ok {
			continue
		}
		on, err := s.loads(ctx, te, entry)
		if err != nil {
			return Boot{}, err
		}
		if !on {
			continue
		}
		v, err := s.view(ctx, te)
		if err != nil {
			return Boot{}, err
		}
		b.Extensions = append(b.Extensions, BootExtension{Extension: v, FirstParty: v.FirstParty, Reserved: s.reservedEntry(ctx, te, entry)})
		if u := s.entryURL(entry); u != "" {
			b.ImportMap.Imports["@ext/"+te.ID] = u
		}
	}
	return b, nil
}

// refusedManifest says why the catalog did not keep the extension id: the problem of its manifest, the same words `nebula ext validate` gives (X25.p38-6).
// Only an id the catalog itself refused (Dropped, not a duplicate of one that loaded) gets it; the text is cleaned of control characters and cut, because it can
// quote manifest text. Empty when the id was never refused.
func (s *Service) refusedManifest(id string) (msg, hint string) {
	for _, d := range s.cat.Dropped() {
		if d.ID != id || d.Duplicate || d.Loaded || d.Reason == "" {
			continue
		}
		why := strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return ' '
			}
			return r
		}, d.Reason)
		if r := []rune(why); len(r) > 240 {
			why = string(r[:240]) + "..."
		}
		return "extension " + id + " cannot be installed: its manifest has a problem: " + strings.TrimSpace(why), "Fix the manifest and run `nebula ext validate` on its folder to check it."
	}
	return "", ""
}
