// Package extensions implements the extension lifecycle for one tenant:
// available (catalog) -> installed (admin) -> approved (admin policy) -> enabled (user).
package extensions

import (
	"context"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/manifest"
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
	gate Gate
	st   store.Store
	cat  *manifest.Catalog
	cfg  Config
	now  func() time.Time
	ui   func(ctx context.Context) BootUI

	onUninstall []func(ctx context.Context, tenantID, id string)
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

// SetGate installs the revocation gate. Call it before the server starts handling requests.
func (s *Service) SetGate(g Gate) { s.gate = g }

func (s *Service) revoked(te store.TenantExt) bool {
	if s.gate == nil {
		return false
	}
	_, r := s.gate.Revoked(te.ID, te.Version)
	return r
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
}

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
}

type PolicyPatch struct {
	Policy           *string  `json:"policy"`
	PinVersion       *string  `json:"pinVersion"`
	Channel          *string  `json:"channel"`
	GrantPermissions []string `json:"grantPermissions"`
	Roles            []string `json:"roles"`
}

type Boot struct {
	APIVersion string          `json:"apiVersion"`
	User       BootUser        `json:"user"`
	Tenant     BootTenant      `json:"tenant"`
	ImportMap  ImportMap       `json:"importMap"`
	Extensions []Extension     `json:"extensions"`
	Features   map[string]bool `json:"features"`
	UI         *BootUI         `json:"ui,omitempty"`
}

// BootUI is the look and automation policy the shell applies (config keys ui.theme and ui.automation.enabled, per tenant).
type BootUI struct {
	Theme      string       `json:"theme"`
	Automation BootAutomate `json:"automation"`
	// Devtools: config key ui.devtools.enabled. Lets the shell publish window.nebula.diagnostics to administrators.
	Devtools BootDevtools `json:"devtools"`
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

func missing(requested, granted []string) []string {
	var out []string
	for _, r := range requested {
		if !slices.Contains(granted, r) {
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
	return s.effectiveEnabled(ctx, te, entry)
}

// AssetAllowed says whether the content behind a public /ext URL may still be served (not revoked).
func (s *Service) AssetAllowed(id, version string) bool {
	if s.gate == nil {
		return true
	}
	_, r := s.gate.Revoked(id, version)
	return !r
}

// effectiveEnabled says whether the extension loads for the current user.
func (s *Service) effectiveEnabled(ctx context.Context, te store.TenantExt, entry *manifest.Entry) (bool, error) {
	if entry == nil || te.Policy == "blocked" || s.revoked(te) || len(missing(entry.Manifest.Permissions, te.Granted)) > 0 {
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
		RequestedPermissions: []string{}, PendingPermissions: []string{}, State: "installed"}
	if entry != nil {
		m := entry.Manifest
		v.Name, v.Publisher, v.Manifest = m.Name, m.Publisher, m.Raw
		v.RequestedPermissions = nz(m.Permissions)
		v.PendingPermissions = nz(missing(m.Permissions, te.Granted))
	}
	on, err := s.effectiveEnabled(ctx, te, entry)
	if err != nil {
		return v, err
	}
	switch {
	case s.revoked(te):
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

func (s *Service) Install(ctx context.Context, req InstallRequest, dryRun bool) (Extension, error) {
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
	entry, ok := s.cat.Get(req.ID)
	if !ok {
		return Extension{}, apierr.NotFound("extension "+req.ID+" is not in any registry", "Use searchStore to find installable extensions.")
	}
	if req.Version != "" && req.Version != entry.Manifest.Version {
		return Extension{}, apierr.NotFound("version "+req.Version+" of "+req.ID+" is not available", "Available version: "+entry.Manifest.Version+".")
	}
	if !s.cfg.AllowUnsigned && !req.AllowUnsigned {
		return Extension{}, apierr.Forbidden("unsigned_extension", req.ID+" is not signed",
			"Signature verification arrives in M1b. An admin can accept the risk with allowUnsigned=true.")
	}
	if _, exists, err := s.st.GetExt(ctx, req.ID); err != nil {
		return Extension{}, err
	} else if exists {
		return Extension{}, apierr.Conflict("already_installed", req.ID+" is already installed", "Use updateExtensionPolicy to change it.")
	}
	if bad := missing(req.GrantPermissions, entry.Manifest.Permissions); len(bad) > 0 {
		return Extension{}, apierr.Validation("cannot grant permissions the extension does not request",
			"Requested permissions: "+strings.Join(entry.Manifest.Permissions, ", ")+".")
	}
	te := store.TenantExt{ID: req.ID, Version: entry.Manifest.Version, Policy: "blocked",
		Granted: union(nil, req.GrantPermissions), InstalledAt: s.now().UTC()}
	if !dryRun {
		if err := s.st.PutExt(ctx, te); err != nil {
			return Extension{}, err
		}
	}
	return s.view(ctx, te)
}

func (s *Service) Patch(ctx context.Context, id string, patch PolicyPatch, dryRun bool) (Extension, error) {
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
	if !dryRun {
		if err := s.st.PutExt(ctx, te); err != nil {
			return Extension{}, err
		}
	}
	return s.view(ctx, te)
}

func (s *Service) Uninstall(ctx context.Context, id string) error {
	_, p, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	if err := requireAdmin(p); err != nil {
		return err
	}
	if err := s.st.DeleteExt(ctx, id); err != nil {
		return err
	}
	s.cat.Unassign(p.TenantID, id)
	for _, f := range s.onUninstall {
		f(ctx, p.TenantID, id)
	}
	return nil
}

// SetMine enables or disables an approved extension for the current user only.
func (s *Service) SetMine(ctx context.Context, id string, enabled bool) (Extension, error) {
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
	if err := s.st.SetUserPref(ctx, id, enabled); err != nil {
		return Extension{}, err
	}
	return s.view(ctx, te)
}

func (s *Service) Search(ctx context.Context, q, category, cursor string, limit int) (StorePage, error) {
	if _, err := principal(ctx); err != nil {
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
	page := StorePage{Items: []StoreEntry{}}
	for _, e := range s.cat.All() {
		m := e.Manifest
		if m.ID <= cursor || !m.Matches(q) || (category != "" && !slices.Contains(m.Categories, category)) {
			continue
		}
		if len(page.Items) == limit {
			next := page.Items[len(page.Items)-1].ID
			page.NextCursor = &next
			break
		}
		page.Items = append(page.Items, StoreEntry{ID: m.ID, Name: m.Name, Description: m.Description,
			LatestVersion: m.Version, Publisher: m.Publisher, Categories: nz(m.Categories),
			RequestedPermissions: nz(m.Permissions), Installed: have[m.ID], Core: m.CoreExtension})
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
		Extensions: []Extension{}, Features: map[string]bool{}}
	if s.ui != nil {
		u := s.ui(ctx)
		b.UI = &u
	}
	for _, te := range all {
		entry, ok := s.entryFor(ctx, te)
		if !ok {
			continue
		}
		on, err := s.effectiveEnabled(ctx, te, entry)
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
		b.Extensions = append(b.Extensions, v)
		if u := s.entryURL(entry); u != "" {
			b.ImportMap.Imports["@ext/"+te.ID] = u
		}
	}
	return b, nil
}
