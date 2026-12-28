// Package viz is the server side of the visualization contract (ADR 0002, docs/VISUALIZATIONS.md). Visualization
// types are extension contributions (contributes.visualizations); this package serves the resolved per tenant list,
// lets an admin turn a whole pack or a single type off (kept per tenant in two config keys), checks type ids at
// install and writes the changes to the audit log. It stores nothing of its own: a type's state derives from the
// extension's state plus the two tenant settings.
package viz

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"sort"
	"sync"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/semver"
	"nebula.dev/nebula/core/server/tenant"
)

// APIVersion is the visualization contract version this server and the shell implement (SDK VIZ_API_VERSION).
const APIVersion = "1.0.0"

// Tenant settings (config keys, tenant overridable). Both hold ids: type ids and extension (pack) ids.
const (
	KeyDisabledTypes = "viz.disabled"
	KeyDisabledPacks = "viz.disabled_packs"
)

// Source is what the service needs of the extension service.
type Source interface {
	List(ctx context.Context, cursor string, limit int) (extensions.Page, error)
	EntryURL(m *manifest.Manifest) string
}

// Settings reads and writes the two per tenant lists. config.Config backs it in the server (cmd/nebula/wire_xviz.go).
type Settings interface {
	Disabled(ctx context.Context, key string) []string
	// Set replaces the list for the caller's tenant (an empty list removes the override).
	Set(ctx context.Context, key string, ids []string) error
}

// KeyAllowInRealmPacks is the operator (global, not tenant) config key that lets non-first-party packs mount in the shell realm.
const KeyAllowInRealmPacks = "viz.allow_in_realm_packs"

// MixedManifest is the reason shown for a third-party extension that contributes anything besides visualization types (R49-01).
const MixedManifest = "this extension also contributes pages, commands or points, so it runs in the application with the full session of the person using it and cannot be sandboxed: split the visualizations into their own extension"

// NeedsSandbox is the reason shown for a blocked third-party pack when the sandbox runtime is off (R44-01, S-008).
const NeedsSandbox = "needs sandbox support (the sandbox runtime viz.sandbox is off): packs that are not first-party would run with the full session of the person using them"

// Runtime values of TypeInfo.Runtime.
const (
	RuntimeRealm = "realm" // first-party code, in the shell page
	RuntimeFrame = "frame" // sandboxed iframe with an opaque origin and the message bridge (X32.2, ADR 0002 section 15)
)

// runtimeOf says where the pack's code runs, or "" when it must not run at all. First-party packs run in the realm. Any other pack runs
// in the sandbox frame when the sandbox is available. The development key viz.allow_in_realm_packs still puts a pack in the realm
// (explicit, dev and test only, refused by the server in production); it wins over the frame only because it is a deliberate switch.
func (s *Service) runtimeOf(e extensions.Extension) string {
	switch {
	case e.FirstParty:
		return RuntimeRealm
	case s.o.AllowInRealmPacks != nil && s.o.AllowInRealmPacks():
		return RuntimeRealm
	case !manifest.VizOnlyJSON(e.Manifest):
		return "" // R49-01: a mixed extension runs in the realm with the full session; never label its viz types sandboxed
	case s.o.Sandbox != nil && s.o.Sandbox() != nil:
		return RuntimeFrame
	}
	return ""
}

func (s *Service) inRealmOK(e extensions.Extension) bool { return s.runtimeOf(e) != "" }

// Sandbox is where the shell loads the sandbox document from (VisualizationList.sandbox).
type Sandbox struct {
	FrameURL     string `json:"frameUrl"`
	Rev          string `json:"rev"`
	SeparateSite bool   `json:"separateSite"`
}

// Usage reports how many panels in how many dashboards use a type (the Dashboards module's save path keeps the
// index). Optional: without it the list carries no usage.
type Usage func(ctx context.Context, typeID string) (panels, dashboards int)

type Options struct {
	Source   Source
	Settings Settings
	Audit    *audit.Log
	Usage    Usage
	// AllowInRealmPacks reports the operator key viz.allow_in_realm_packs (R44-01). False (the default, and the answer when the
	// hook is nil) blocks every pack that is not first-party: a pack's code runs inside the shell realm with the person's full
	// session until the frame runtime (X32.9) exists. Dev and test only; production refuses to start with it on.
	AllowInRealmPacks func() bool
	// Sandbox returns the sandbox frame location when the runtime is on (viz.sandbox, default on), nil when it is off. With it, packs that are
	// not first-party run in the frame (X32.2) instead of being blocked.
	Sandbox func() *Sandbox
	// Log receives operational warnings (an audit write that failed). Optional; without it they go to the standard logger.
	Log func(msg string, args ...any)
}

type Service struct {
	o Options
	// mu serialises the read-modify-write of the two settings lists inside this process. It does not protect two server
	// nodes that share one database: there the last writer wins and a concurrent disable can be lost. The settings are
	// idempotent sets an admin can repeat, and every change is audited, so the loss is visible; a compare-and-swap on the
	// config key is the fix if multi-node writes of these lists become common (documented in docs/INTERFACES.md).
	mu sync.Mutex
}

func New(o Options) *Service { return &Service{o: o} }

// TypeInfo is one visualization type for the caller's tenant (api/openapi.yaml VisualizationType).
type TypeInfo struct {
	manifest.Visualization
	Extension        string `json:"extension"`
	ExtensionVersion string `json:"extensionVersion"`
	// State is enabled, disabled (an admin turned the pack or the type off, or the pack is not on for the caller) or blocked
	// (blocked or revoked extension, or an id clash).
	State      string `json:"state"`
	DisabledBy string `json:"disabledBy,omitempty"` // pack | type, when State is disabled
	Bundle     string `json:"bundle,omitempty"`
	// Incompatible says why the type cannot be mounted (built for another contract major, id clash); empty when it can.
	Incompatible string     `json:"incompatible,omitempty"`
	Usage        *TypeUsage `json:"usage,omitempty"`
	// Runtime is where the code runs: realm (first-party) or frame (sandboxed, X32.2). Empty for a blocked pack.
	Runtime string `json:"runtime,omitempty"`
}

// TypeUsage is how much saved content uses a type.
type TypeUsage struct {
	Panels     int `json:"panels"`
	Dashboards int `json:"dashboards"`
}

// Pack is an extension that provides visualization types.
type Pack struct {
	Extension string   `json:"extension"`
	Name      string   `json:"name,omitempty"`
	Version   string   `json:"version"`
	State     string   `json:"state"` // enabled | disabled | blocked
	Types     []string `json:"types"`
	// Sandboxed is the server's verdict (R49-01): true only when every type of the pack runs in the sandbox frame and the extension has
	// no other contribution. The shell never decides this from the manifest.
	Sandboxed bool `json:"sandboxed"`
}

type List struct {
	APIVersion string     `json:"apiVersion"`
	Items      []TypeInfo `json:"items"`
	Packs      []Pack     `json:"packs"`
	// Sandbox is set when packs can run in the frame runtime.
	Sandbox *Sandbox `json:"sandbox,omitempty"`
}

func principal(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return p, apierr.Unauthorized("authentication required")
	}
	return p, nil
}

func requireAdmin(p tenant.Principal) error {
	if !p.HasScope("admin") {
		return apierr.Forbidden("forbidden", "turning visualization types on or off needs the admin scope", "Ask a tenant admin.")
	}
	return nil
}

func set(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// installed returns the extensions of the tenant that declare visualization types, with their parsed manifests.
func (s *Service) installed(ctx context.Context) ([]extensions.Extension, []*manifest.Manifest, error) {
	var exts []extensions.Extension
	var ms []*manifest.Manifest
	cursor := ""
	for {
		pg, err := s.o.Source.List(ctx, cursor, 200)
		if err != nil {
			return nil, nil, err
		}
		for _, e := range pg.Items {
			if len(e.Manifest) == 0 {
				continue
			}
			var m manifest.Manifest
			if json.Unmarshal(e.Manifest, &m) != nil || len(m.Contributes.Visualizations) == 0 {
				continue
			}
			exts, ms = append(exts, e), append(ms, &m)
		}
		if pg.NextCursor == nil {
			break
		}
		cursor = *pg.NextCursor
	}
	return exts, ms, nil
}

// ownerOrder sorts extensions the way id clashes are decided: first-party or signed (Verified) before the rest, then the
// earlier installed, then by id only to make the order total. The owner of a clashing id is the first in this order, never
// the alphabetical one (R41-03).
func (s *Service) ownerOrder(exts []extensions.Extension) []int {
	idx := make([]int, len(exts))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		x, y := exts[idx[a]], exts[idx[b]]
		if xb, yb := s.cannotOwn(x), s.cannotOwn(y); xb != yb { // a revoked or blocked extension never outranks a working one (S-009)
			return yb
		}
		if x.Verified != y.Verified {
			return x.Verified
		}
		if !x.InstalledAt.Equal(y.InstalledAt) {
			return x.InstalledAt.Before(y.InstalledAt)
		}
		return x.ID < y.ID
	})
	return idx
}

// cannotOwn: a revoked, blocked or ungranted extension must not hold an id or alias, or a hostile pack that got itself revoked would
// keep the legitimate replacement out (a denial of service on the id).
func (s *Service) cannotOwn(e extensions.Extension) bool {
	return !s.inRealmOK(e) || e.Policy == "blocked" || e.State == "revoked" || !slices.Contains(e.GrantedPermissions, manifest.VizRenderPermission)
}

// List resolves every type for the caller's tenant, in id order, and the packs that provide them.
func (s *Service) List(ctx context.Context) (List, error) {
	if _, err := principal(ctx); err != nil {
		return List{}, err
	}
	exts, ms, err := s.installed(ctx)
	if err != nil {
		return List{}, err
	}
	offTypes, offPacks := set(s.o.Settings.Disabled(ctx, KeyDisabledTypes)), set(s.o.Settings.Disabled(ctx, KeyDisabledPacks))
	out := List{APIVersion: APIVersion, Items: []TypeInfo{}, Packs: []Pack{}}
	if s.o.Sandbox != nil {
		out.Sandbox = s.o.Sandbox()
	}
	owner := map[string]string{}      // type id -> extension that owns it
	aliasOwner := map[string]string{} // alias -> extension that claimed it first
	for _, i := range s.ownerOrder(exts) {
		e, m := exts[i], ms[i]
		packState, by, why := "enabled", "", ""
		switch {
		case e.Policy == "blocked" || e.State == "revoked":
			packState = "blocked"
		case !s.inRealmOK(e):
			packState, why = "blocked", NeedsSandbox
			if (s.o.Sandbox != nil && s.o.Sandbox() != nil) && !manifest.VizOnlyJSON(e.Manifest) {
				why = MixedManifest
			}
		case !slices.Contains(e.GrantedPermissions, manifest.VizRenderPermission):
			// Its code would receive the data of every panel of its types: never without the grant.
			packState, why = "blocked", "the extension has not been granted "+manifest.VizRenderPermission
		case offPacks[e.ID] || e.State != "enabled":
			packState, by = "disabled", "pack"
		}
		pack := Pack{Extension: e.ID, Name: e.Name, Version: e.Version, State: packState, Types: []string{}, Sandboxed: packState != "blocked" && s.runtimeOf(e) == RuntimeFrame}
		for _, v := range m.Contributes.Visualizations {
			ti := TypeInfo{Visualization: v, Extension: e.ID, ExtensionVersion: e.Version, State: packState, DisabledBy: by, Bundle: s.o.Source.EntryURL(m), Incompatible: why}
			if packState != "blocked" {
				ti.Runtime = s.runtimeOf(e)
			}
			if packState == "enabled" && offTypes[v.ID] {
				ti.State, ti.DisabledBy = "disabled", "type"
			}
			if first, dup := owner[v.ID]; dup {
				ti.State, ti.DisabledBy, ti.Incompatible = "blocked", "", fmt.Sprintf("id %s is already provided by %s", v.ID, first)
			} else {
				if packState != "blocked" {
					owner[v.ID] = e.ID // a blocked pack is listed (so the admin sees why) but never holds the id
				}
				if v.Engines != nil && v.Engines.Viz != "" && why == "" {
					if ok, _ := semver.Satisfies(APIVersion, v.Engines.Viz); !ok {
						ti.Incompatible = fmt.Sprintf("built for visualization contract %s, this server offers %s", v.Engines.Viz, APIVersion)
					}
				}
			}
			// Aliases that equal an id or were claimed by another pack are dropped from the answer (the install check refuses
			// them; this covers content that was installed before the check existed). Resolution stays deterministic.
			if len(v.Aliases) > 0 {
				kept := []string{}
				for _, al := range v.Aliases {
					if _, isID := owner[al]; isID && owner[al] != e.ID {
						continue
					}
					if first, taken := aliasOwner[al]; taken && first != e.ID {
						continue
					}
					if packState == "blocked" {
						continue // a blocked pack does not hold aliases either
					}
					aliasOwner[al] = e.ID
					kept = append(kept, al)
				}
				ti.Aliases = kept
			}
			if s.o.Usage != nil && ti.Incompatible == "" {
				if pn, dn := s.o.Usage(ctx, v.ID); pn > 0 {
					ti.Usage = &TypeUsage{Panels: pn, Dashboards: dn}
				}
			}
			out.Items = append(out.Items, ti)
			pack.Types = append(pack.Types, v.ID)
		}
		out.Packs = append(out.Packs, pack)
	}
	sort.SliceStable(out.Items, func(a, b int) bool { return out.Items[a].ID < out.Items[b].ID })
	sort.SliceStable(out.Packs, func(a, b int) bool { return out.Packs[a].Extension < out.Packs[b].Extension })
	return out, nil
}

// Get returns one type, or a 404.
func (s *Service) Get(ctx context.Context, id string) (TypeInfo, error) {
	l, err := s.List(ctx)
	if err != nil {
		return TypeInfo{}, err
	}
	for _, t := range l.Items {
		if t.ID == id {
			return t, nil
		}
	}
	return TypeInfo{}, apierr.NotFound("visualization type "+id+" is not provided by any installed extension", "Use listVisualizations to see what is installed.")
}

// SetType turns one type on or off for the tenant (admin).
func (s *Service) SetType(ctx context.Context, id string, enabled, dryRun bool) (TypeInfo, error) {
	p, err := principal(ctx)
	if err != nil {
		return TypeInfo{}, err
	}
	if err := requireAdmin(p); err != nil {
		return TypeInfo{}, err
	}
	t, err := s.Get(ctx, id)
	if err != nil {
		return TypeInfo{}, err
	}
	if t.State == "blocked" {
		return TypeInfo{}, apierr.Conflict("viz_blocked", "visualization type "+id+" is blocked: "+nz(t.Incompatible, "its extension is blocked or revoked"), "Fix that first; an admin cannot turn a blocked type on.")
	}
	if !dryRun {
		if err := s.update(ctx, KeyDisabledTypes, id, !enabled); err != nil {
			return TypeInfo{}, err
		}
		s.record(ctx, "viz.type."+word(enabled), id, map[string]any{"extension": t.Extension, "usage": t.Usage})
	}
	if dryRun {
		return t, nil
	}
	return s.Get(ctx, id)
}

// SetPack turns every type of an extension on or off for the tenant (admin). Saved dashboards are never changed;
// they show the fallback panel until the pack is back.
func (s *Service) SetPack(ctx context.Context, extID string, enabled, dryRun bool) (Pack, error) {
	p, err := principal(ctx)
	if err != nil {
		return Pack{}, err
	}
	if err := requireAdmin(p); err != nil {
		return Pack{}, err
	}
	find := func() (Pack, error) {
		l, err := s.List(ctx)
		if err != nil {
			return Pack{}, err
		}
		for _, pk := range l.Packs {
			if pk.Extension == extID {
				return pk, nil
			}
		}
		return Pack{}, apierr.NotFound("extension "+extID+" provides no visualization types", "Use listVisualizations to see the packs.")
	}
	pk, err := find()
	if err != nil {
		return Pack{}, err
	}
	if pk.State == "blocked" {
		return Pack{}, apierr.Conflict("viz_blocked", "extension "+extID+" is blocked or revoked", "Change its policy in Extensions first.")
	}
	if dryRun {
		return pk, nil
	}
	if err := s.update(ctx, KeyDisabledPacks, extID, !enabled); err != nil {
		return Pack{}, err
	}
	s.record(ctx, "viz.pack."+word(enabled), extID, map[string]any{"types": pk.Types})
	return find()
}

func word(enabled bool) string {
	if enabled {
		return "enable"
	}
	return "disable"
}

func nz(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// update adds or removes id in the tenant's list under key.
func (s *Service) update(ctx context.Context, key, id string, add bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.o.Settings.Disabled(ctx, key)
	next := make([]string, 0, len(cur)+1)
	for _, c := range cur {
		if c != id {
			next = append(next, c)
		}
	}
	if add {
		next = append(next, id)
	}
	sort.Strings(next)
	return s.o.Settings.Set(ctx, key, next)
}

func (s *Service) record(ctx context.Context, action, target string, detail map[string]any) {
	if s.o.Audit == nil {
		return
	}
	if err := s.o.Audit.Record(ctx, audit.Entry{Action: action, Target: target, Outcome: "ok", Detail: detail}); err != nil {
		// The change itself was made; a lost audit entry must not be silent.
		if s.o.Log != nil {
			s.o.Log("visualization audit write failed", "action", action, "target", target, "err", err)
		} else {
			log.Printf("nebula: visualization audit write failed: action=%s target=%s err=%v", action, target, err)
		}
	}
}

// CheckInstall is the one id and alias clash hook. extensions.Service runs it on install and extstore.Service on every
// install, upload review, update (stage and approve) and rollback (R41-03). It refuses, with code viz_id_clash, a manifest
// whose type id equals a type id or alias of another installed extension, or whose alias equals another type's id or
// another pack's alias (R41-04). Ids are unique per tenant (ADR 0002 section 3); the extension being replaced (same id) is
// skipped, so an update that keeps its own ids passes. An update that introduces a clash is a refusal, not a blocked state.
func (s *Service) CheckInstall(ctx context.Context, m *manifest.Manifest) error {
	if len(m.Contributes.Visualizations) == 0 {
		return nil
	}
	exts, ms, err := s.installed(ctx)
	if err != nil {
		return err
	}
	clash := func(what, other string) error {
		return apierr.Conflict("viz_id_clash", what+" is already provided by "+other,
			"Type ids and aliases are unique per tenant. Remove that extension or pick another id.")
	}
	for i, e := range exts {
		if e.ID == m.ID {
			continue
		}
		for _, have := range ms[i].Contributes.Visualizations {
			for _, want := range m.Contributes.Visualizations {
				if have.ID == want.ID {
					return clash("visualization type "+want.ID, e.ID)
				}
				for _, al := range want.Aliases {
					if al == have.ID {
						return clash("alias "+al+" of "+want.ID+" is the id of a type", e.ID)
					}
					if slices.Contains(have.Aliases, al) {
						return clash("alias "+al+" of "+want.ID, e.ID)
					}
				}
				for _, al := range have.Aliases {
					if al == want.ID {
						return clash("visualization type "+want.ID+" (an alias of "+have.ID+")", e.ID)
					}
				}
			}
		}
	}
	return nil
}
