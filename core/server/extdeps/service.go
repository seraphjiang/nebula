package extdeps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/semver"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// OfferFunc returns every installable version of id this source has (usually zero or one).
type OfferFunc func(ctx context.Context, id string) []Offer

// Source is a place extensions can be installed from.
type Source struct {
	Name   string
	Trust  Trust
	Offers OfferFunc
	// Center marks a center subscription (R92-03): what it offers is flagged so its dependencies stay in that source.
	Center bool
}

// Service computes plans against one tenant's installed set, records audit events and answers dependency and
// extension point queries. It never changes the installed set itself: the extensions and extstore services
// apply a plan after checking it, so there is a single place that writes (and revokes, and audits).
type Service struct {
	st  store.Store
	cat *manifest.Catalog

	mu       sync.RWMutex
	audit    *audit.Log
	enabled  func(ctx context.Context, id string) (bool, error)
	sources  []Source
	provider func(ctx context.Context) []Source
	limits   Limits
	timeout  time.Duration
}

func New(st store.Store, cat *manifest.Catalog) *Service { return &Service{st: st, cat: cat} }

// SetAudit attaches the audit log (admin changes and refusals are recorded there).
func (s *Service) SetAudit(l *audit.Log) { s.mu.Lock(); s.audit = l; s.mu.Unlock() }

// SetEnabled installs the per-user "is this extension loaded for me" check (extensions.Service.Enabled).
func (s *Service) SetEnabled(f func(ctx context.Context, id string) (bool, error)) {
	s.mu.Lock()
	s.enabled = f
	s.mu.Unlock()
}

// SetLimits bounds the graph one plan may walk and how long registry lookups of one request may take.
func (s *Service) SetLimits(l Limits, lookupTimeout time.Duration) {
	s.mu.Lock()
	s.limits, s.timeout = l, lookupTimeout
	s.mu.Unlock()
}

// LocalOffers offers what the local registry (the scanned catalog) has. Its digest is the manifest's.
func (s *Service) LocalOffers(_ context.Context, id string) []Offer {
	e, ok := s.cat.Get(id)
	if !ok {
		return nil
	}
	sum := sha256.Sum256(e.Manifest.Raw)
	return []Offer{{Manifest: e.Manifest, Source: "local", Trust: TrustBuiltin, Digest: "manifest-sha256:" + hex.EncodeToString(sum[:])}}
}

func admin(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return p, apierr.Unauthorized("no authenticated principal")
	}
	if !p.HasScope("admin") {
		return p, apierr.Forbidden("admin_required", "this operation needs the admin scope", "Use a token or role with the admin scope.")
	}
	return p, nil
}

// DefaultLookupTimeout bounds all registry lookups made for one request.
const DefaultLookupTimeout = 15 * time.Second

// Universe reads the calling tenant's installed extensions. offers may be nil (nothing is installable); pick
// names, per id, the source the caller chose where several offer it.
func (s *Service) Universe(ctx context.Context, offers OfferFunc, pick map[string]string) (Universe, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return Universe{}, apierr.Unauthorized("no authenticated principal")
	}
	all, err := s.st.ListExt(ctx)
	if err != nil {
		return Universe{}, err
	}
	s.mu.RLock()
	limits, timeout := s.limits, s.timeout
	s.mu.RUnlock()
	if timeout <= 0 {
		timeout = DefaultLookupTimeout
	}
	u := Universe{Installed: map[string]Installed{}, Pick: pick, Limits: limits}
	for _, te := range all {
		in := Installed{ID: te.ID, Version: te.Version, Policy: te.Policy}
		if e, ok := s.cat.ForTenant(p.TenantID, te.ID, te.Version); ok {
			in.Manifest = e.Manifest
		}
		u.Installed[te.ID] = in
	}
	if offers != nil {
		// One deadline for everything this request asks the registries; offers are memoised per id.
		lctx, cancel := context.WithTimeout(ctx, timeout)
		context.AfterFunc(lctx, cancel)
		cache := map[string][]Offer{}
		u.Expired = func() bool { return lctx.Err() != nil }
		u.Offers = func(id string) []Offer {
			if o, ok := cache[id]; ok {
				return o
			}
			if lctx.Err() != nil {
				return nil
			}
			o := offers(lctx, id)
			cache[id] = o
			return o
		}
	}
	return u, nil
}

// PlanRequest is the body of planExtensionChange.
type PlanRequest struct {
	Action           string `json:"action"` // install | update | enable | disable | uninstall
	ID               string `json:"id"`
	Policy           string `json:"policy"`           // for enable: opt-in, default-on or required (default opt-in)
	Cascade          bool   `json:"cascade"`          // include dependents (disable, uninstall)
	WithDependencies bool   `json:"withDependencies"` // enable: raise dependencies; install: informational
	IncludeOptional  bool   `json:"includeOptional"`  // install: also install optional dependencies
	// Sources picks, per extension id, the source (registry name) to use where several offer it.
	Sources map[string]string `json:"sources"`
}

// Plan answers planExtensionChange without changing anything. candidate finds installable manifests.
func (s *Service) Plan(ctx context.Context, req PlanRequest, offers OfferFunc) (Plan, error) {
	if _, err := admin(ctx); err != nil {
		return Plan{}, err
	}
	u, err := s.Universe(ctx, offers, req.Sources)
	if err != nil {
		return Plan{}, err
	}
	switch req.Action {
	case "install":
		return PlanInstall(u, req.ID, req.IncludeOptional), nil
	case "update":
		next, prob := u.choose(req.ID, req.ID)
		if prob != nil || next.Manifest == nil {
			p := Plan{Action: "update", ID: req.ID, Problems: []Problem{{Code: "not_found", ID: req.ID, Message: "no newer version of " + req.ID + " is available"}}}
			if prob != nil {
				p.Problems = []Problem{*prob}
			}
			p.empty()
			return p, nil
		}
		return PlanUpdateOffer(u, req.ID, next), nil
	case "enable":
		pol := req.Policy
		if pol == "" {
			pol = "opt-in"
		}
		return PlanPolicy(u, req.ID, pol, false, req.WithDependencies), nil
	case "disable":
		return PlanRemove(u, req.ID, "disable", req.Cascade), nil
	case "uninstall":
		return PlanRemove(u, req.ID, "uninstall", req.Cascade), nil
	}
	return Plan{}, apierr.Validation("unknown action "+req.Action, "Use install, update, enable, disable or uninstall.")
}

// Err turns a refused plan into the API error the caller of a real change gets. The details list every problem.
func (p Plan) Err() *apierr.Error {
	if p.OK || len(p.Problems) == 0 {
		return nil
	}
	first := p.Problems[0]
	status := http.StatusConflict
	if first.Code == CodeInvalidContribution || first.Code == CodeTooManyContribs {
		status = http.StatusUnprocessableEntity
	}
	if first.Code == "not_found" || first.Code == CodeNotInstalled {
		status = http.StatusNotFound
	}
	e := apierr.New(status, first.Code, first.Message, first.Hint)
	for _, pr := range p.Problems {
		e.Details = append(e.Details, apierr.Detail{Path: pr.ID, Issue: pr.Code + ": " + pr.Message})
	}
	return e
}

// NeedConfirmation is the error for a plan that touches other extensions when the caller did not confirm.
func NeedConfirmation(p Plan, flag string) *apierr.Error {
	var ids []string
	for _, st := range p.Steps {
		ids = append(ids, st.Action+" "+st.ID)
	}
	e := apierr.Conflict("confirmation_required", p.Action+" "+p.ID+" also changes: "+strings.Join(ids[:max(len(ids)-1, 0)], ", "), "")
	if p.Confirm != "" {
		e.Hint = "Repeat the request with " + flag + " and confirm=" + p.Confirm + " to confirm this cascade."
	} else {
		e.Hint = "Repeat the request with " + flag + " to confirm."
	}
	for _, st := range p.Steps {
		e.Details = append(e.Details, apierr.Detail{Path: st.ID, Issue: st.Action + " " + st.Version + " " + st.Reason})
	}
	return e
}

// CheckInstallConfirmation is the gate every install that pulls in other extensions goes through. The caller
// must have asked for dependencies (withDependencies) and echo the plan's token, which covers each step's id,
// version, source and digest: a registry that changed after the admin looked invalidates the token.
func CheckInstallConfirmation(p Plan, withDependencies bool, confirm string) *apierr.Error {
	if len(p.Steps) <= 1 {
		return nil
	}
	if withDependencies && confirm == p.Confirm {
		return nil
	}
	var names []string
	for _, st := range p.Steps[:len(p.Steps)-1] {
		names = append(names, st.ID+"@"+st.Version+" from "+st.Source)
	}
	e := apierr.Conflict("dependencies_required", p.ID+" needs other extensions installed first: "+strings.Join(names, ", "),
		"Repeat the request with withDependencies=true and confirm="+p.Confirm+" (planExtensionChange shows the plan and the token). A stale token means a source changed since the plan.")
	for _, st := range p.Steps[:len(p.Steps)-1] {
		e.Details = append(e.Details, apierr.Detail{Path: st.ID, Issue: "install " + st.Version + " from " + st.Source + " (" + st.Digest + ")"})
	}
	return e
}

// Record writes an audit event (nil log: no-op). The error passes through so callers can `return s.Record(...)`.
func (s *Service) Record(ctx context.Context, action, target string, err error, detail map[string]any) error {
	s.mu.RLock()
	l := s.audit
	s.mu.RUnlock()
	if l == nil {
		return err
	}
	out := "ok"
	if err != nil {
		out = "failed"
		var ae *apierr.Error
		if errors.As(err, &ae) && (ae.Status == http.StatusForbidden || ae.Status == http.StatusUnauthorized) {
			out = "denied"
		}
		if detail == nil {
			detail = map[string]any{}
		}
		detail["error"] = err.Error()
	}
	e := audit.Entry{Action: action, Target: target, Outcome: out, Detail: detail}
	if p, ok := tenant.PrincipalFrom(ctx); ok { // tenant and actor are written explicitly, from the same principal the log would take (M2.7)
		e.Tenant, e.Actor = p.TenantID, p.UserID
	}
	if aerr := l.Record(ctx, e); aerr != nil && err == nil {
		return aerr
	}
	return err
}

// ---- dependency view ----

// DependencyInfo is one declared dependency with its state in the tenant.
type DependencyInfo struct {
	ID        string `json:"id"`
	Range     string `json:"range,omitempty"`
	API       string `json:"api,omitempty"`
	Optional  bool   `json:"optional"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	Satisfied bool   `json:"satisfied"`
}

// PointInfo describes a point an extension provides.
type PointInfo struct {
	ID               string          `json:"id"`
	Version          string          `json:"version"`
	Title            string          `json:"title,omitempty"`
	Description      string          `json:"description,omitempty"`
	Schema           json.RawMessage `json:"schema"`
	MaxContributions int             `json:"maxContributions"`
}

// Dependencies is what the store and settings UI show for one extension.
type Dependencies struct {
	ID           string           `json:"id"`
	Version      string           `json:"version"`
	APIVersion   string           `json:"apiVersion,omitempty"`
	Dependencies []DependencyInfo `json:"dependencies"`
	Dependents   []DependentInfo  `json:"dependents"`
	Provides     []PointInfo      `json:"providesPoints"`
	Contributes  []string         `json:"contributesTo"`
}

// DependentInfo is an installed extension that declares a dependency on the subject.
type DependentInfo struct {
	ID       string `json:"id"`
	Version  string `json:"version"`
	Policy   string `json:"policy"`
	Range    string `json:"range,omitempty"`
	Optional bool   `json:"optional"`
}

// Describe reports dependencies, dependents and points of an installed extension, or of an installable one
// (candidate) when it is not installed yet.
func (s *Service) Describe(ctx context.Context, id string, offers OfferFunc) (Dependencies, error) {
	u, err := s.Universe(ctx, offers, nil)
	if err != nil {
		return Dependencies{}, err
	}
	var m *manifest.Manifest
	version := ""
	if in, ok := u.Installed[id]; ok {
		m, version = in.Manifest, in.Version
	} else if os := u.offers(id); len(os) > 0 {
		best := os[0] // read-only view: the most trusted offer
		for _, o := range os[1:] {
			if o.Trust > best.Trust {
				best = o
			}
		}
		m, version = best.Manifest, best.Manifest.Version
	} else {
		return Dependencies{}, apierr.NotFound("extension "+id+" is neither installed nor available", "List installed extensions with listExtensions, or search the store.")
	}
	out := Dependencies{ID: id, Version: version, Dependencies: []DependencyInfo{}, Dependents: []DependentInfo{}, Provides: []PointInfo{}, Contributes: []string{}}
	if m == nil {
		return out, nil
	}
	out.APIVersion = m.Provides.APIVersion
	for _, d := range m.Dependencies {
		di := DependencyInfo{ID: d.ID, Range: d.Range, API: d.API, Optional: d.Optional}
		if in, ok := u.Installed[d.ID]; ok {
			di.Installed, di.Version = true, in.Version
			di.Satisfied = d.Range == "" || okRange(in.Version, d.Range)
			if di.Satisfied && d.API != "" {
				di.Satisfied = in.Manifest != nil && in.Manifest.Provides.APIVersion != "" && okRange(in.Manifest.Provides.APIVersion, d.API)
			}
		}
		out.Dependencies = append(out.Dependencies, di)
	}
	for _, p := range m.Provides.Points {
		out.Provides = append(out.Provides, PointInfo{ID: p.ID, Version: p.Version, Title: p.Title, Description: p.Description, Schema: p.Schema, MaxContributions: limitOf(p)})
	}
	for pid := range m.Contributes.Points {
		out.Contributes = append(out.Contributes, pid)
	}
	sort.Strings(out.Contributes)
	ids := make([]string, 0, len(u.Installed))
	for x := range u.Installed {
		ids = append(ids, x)
	}
	sort.Strings(ids)
	for _, x := range ids {
		in := u.Installed[x]
		if in.Manifest == nil {
			continue
		}
		for _, d := range in.Manifest.Dependencies {
			if d.ID == id {
				out.Dependents = append(out.Dependents, DependentInfo{ID: x, Version: in.Version, Policy: in.Policy, Range: d.Range, Optional: d.Optional})
			}
		}
	}
	return out, nil
}

func limitOf(p manifest.Point) int {
	if p.MaxContributions > 0 {
		return p.MaxContributions
	}
	return DefaultMaxContributions
}

// ---- extension points ----

// Contribution is one validated contribution delivered to the owner of a point.
type Contribution struct {
	Extension string          `json:"extension"`
	Version   string          `json:"version"`
	Index     int             `json:"index"`
	Data      json.RawMessage `json:"data"`
}

// ResolvedPoint is a point with the contributions active for the calling user.
type ResolvedPoint struct {
	ID            string          `json:"id"`
	Version       string          `json:"version"`
	Owner         string          `json:"owner"`
	OwnerVersion  string          `json:"ownerVersion"`
	Title         string          `json:"title,omitempty"`
	Description   string          `json:"description,omitempty"`
	Schema        json.RawMessage `json:"schema"`
	Contributions []Contribution  `json:"contributions"`
}

// Points resolves every extension point of the tenant (or only pointID when set) for the calling user: the
// owner and each contributor must be enabled for the user, the contributor must declare the owner as a
// dependency and its version must be inside the range it declared. Contributions are re-validated against the
// owner's schema here, so what an owner receives is always valid for the version of the point installed now,
// whatever happened at install time. This is also the server-side API for backend code that needs the
// contributions (for example an engine hosted by the server).
func (s *Service) Points(ctx context.Context, pointID string) ([]ResolvedPoint, error) {
	u, err := s.Universe(ctx, nil, nil)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	en := s.enabled
	s.mu.RUnlock()
	on := func(id string) bool {
		in, ok := u.Installed[id]
		if !ok || in.Manifest == nil || in.Policy == "blocked" {
			return false
		}
		if en == nil {
			return true
		}
		ok, err := en(ctx, id)
		return err == nil && ok
	}
	ids := make([]string, 0, len(u.Installed))
	for id := range u.Installed {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := []ResolvedPoint{}
	for _, oid := range ids {
		if !on(oid) {
			continue
		}
		owner := u.Installed[oid]
		for _, pt := range owner.Manifest.Provides.Points {
			if pointID != "" && pt.ID != pointID {
				continue
			}
			rp := ResolvedPoint{ID: pt.ID, Version: pt.Version, Owner: oid, OwnerVersion: owner.Version, Title: pt.Title, Description: pt.Description, Schema: pt.Schema, Contributions: []Contribution{}}
			sch, err := manifest.CompilePointSchema(pt.Schema)
			if err != nil {
				continue
			}
			for _, cid := range ids {
				c := u.Installed[cid]
				if !on(cid) || len(c.Manifest.Contributes.Points[pt.ID]) == 0 {
					continue
				}
				if cid != oid && !contributorAllowed(c.Manifest, owner, pt) {
					continue
				}
				items := c.Manifest.Contributes.Points[pt.ID]
				if len(items) > limitOf(pt) {
					continue
				}
				for i, raw := range items {
					if validateAgainst(sch, raw) != nil {
						continue
					}
					rp.Contributions = append(rp.Contributions, Contribution{Extension: cid, Version: c.Version, Index: i, Data: raw})
				}
			}
			out = append(out, rp)
		}
	}
	return out, nil
}

// contributorAllowed re-checks the dependency declaration and version ranges the installer enforced.
func contributorAllowed(c *manifest.Manifest, owner Installed, pt manifest.Point) bool {
	for _, d := range c.Dependencies {
		if d.ID != owner.ID {
			continue
		}
		if d.Range != "" && !okRange(owner.Version, d.Range) {
			return false
		}
		if d.API != "" && !okRange(owner.Manifest.Provides.APIVersion, d.API) {
			return false
		}
		if r, ok := d.Points[pt.ID]; ok && !okRange(pt.Version, r) {
			return false
		}
		return true
	}
	return false
}

// SatisfiedRequirements reports whether every required dependency of m is present in enabled (used by Boot to
// drop an extension whose dependency is not loaded for the user).
func SatisfiedRequirements(m *manifest.Manifest, enabled map[string]string) bool {
	for _, d := range m.Dependencies {
		if d.Optional {
			continue
		}
		v, ok := enabled[d.ID]
		if !ok {
			return false
		}
		if d.Range != "" {
			if sv, err := semver.Parse(v); err != nil || !okRange(sv.String(), d.Range) {
				return false
			}
		}
	}
	return true
}
