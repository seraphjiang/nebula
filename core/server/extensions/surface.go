package extensions

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/manifest"
)

// surfaceHold is a claim a real install made and has not written yet. Two installs started together (an administrator and the store path) would otherwise both
// read the installed list before either wrote it and both pass (R185-04), so the claim is taken under surfaceState.mu together with a last check and the second
// install sees it. Only an install that really writes takes one (ClaimSurfaces; a dry run and a plain check never do), and the install releases it when it ends,
// written or failed (R186-04); the expiry is only the backstop for a process that dies in between.
type surfaceHold struct {
	ext     string
	cmds    []string
	routes  []string
	navs    []string
	ids     []string
	expires time.Time
}

const surfaceHoldFor = 20 * time.Second

// surfaceState lives in the Service (zero value ready), so the claims of one workspace store never touch another.
type surfaceState struct {
	mu   sync.Mutex
	held map[string]surfaceHold // key: tenant + "/" + extension id
	now  func() time.Time
}

// surfaceView is what one installed extension (or claim) declares: its id, command ids, canonical routes and shell automation ids.
type surfaceView struct {
	id     string
	name   string // the display name, for the words of a refusal (X25.p39-6)
	reserv bool
	cmds   []string
	routes []string
	navs   []string
	autos  []string
}

// label names an extension for a person: its display name with the id in brackets ("When demo (acme.when-demo)"); just the id when it has no name (a claim being installed).
func (o surfaceView) label() string {
	if o.name == "" || o.name == o.id {
		return o.id
	}
	return o.name + " (" + o.id + ")"
}

// refusalOf leads a manifest rule refusal with its plain sentence and moves the manifest path ("contributes.commands:") to the detail (X25.p39-6).
func refusalOf(err error) *apierr.Error {
	msg := err.Error()
	hint := "Name your command ids <extension id>.<name>, for example \"acme.reports.export\" for the extension \"acme.reports\"; pages use plain paths such as /reports."
	if strings.HasPrefix(msg, "contributes.nav: the nav id ") { // X25.p41-3
		hint = "Give each nav entry an id of your own that does not start with nebula. or core., for example \"reports\" or \"acme.reports.home\" for the extension \"acme.reports\"."
	}
	if m := manifestPath.FindStringSubmatch(msg); m != nil {
		rest := strings.TrimPrefix(msg, m[0])
		if rest != "" {
			return apierr.Validation(strings.ToUpper(rest[:1])+rest[1:]+".", hint, apierr.Detail{Path: m[1], Issue: rest})
		}
	}
	return apierr.Validation(msg, hint)
}

func labelOf(labels map[string]string, id string) string {
	if l, ok := labels[id]; ok {
		return l
	}
	return id
}

var manifestPath = regexp.MustCompile(`^(contributes(?:\.[A-Za-z0-9_\[\]]+)*): `)

func viewOf(m *manifest.Manifest) surfaceView {
	c, r := m.Surfaces()
	return surfaceView{id: m.ID, name: m.Name, reserv: manifest.IsReservedID(m.ID), cmds: c, routes: r, navs: m.NavIDs(), autos: m.AutomationIDs()}
}

// CheckSurfaceClash refuses a manifest that breaks the surface rules (manifest.CheckSurfaceRules) or declares something another installed extension already has
// (R184-01, R185-01, R186-02..04): the same command id; a page route that can answer the same addresses as another extension's (manifest.RoutesOverlap: the same
// page in another spelling, a parent or child, a literal under a parameter; a first-party extension is only held to equality); a command id inside the namespace
// of an installed extension with a longer id (the most specific id owns a key, manifest.Owner); an automation id the shell would also compute for another
// extension. The extension being replaced (the same id) is skipped, so an update that keeps its own declarations passes. An installed extension whose own version
// is not in the catalog any more (it cannot load) still counts, by the version the catalog has. Registered on every install path (checkInstall, and the
// extension store's hook in the wiring). It only checks; ClaimSurfaces is the real install's version that also holds the claim.
func (s *Service) CheckSurfaceClash(ctx context.Context, m *manifest.Manifest) error {
	s.surf.mu.Lock()
	defer s.surf.mu.Unlock()
	_, err := s.surfaceCheck(ctx, m)
	return err
}

// ClaimSurfaces is CheckSurfaceClash for an install that is about to write: it checks and, in the same locked step, holds the claim until the returned release
// is called (on success and on every failure path; call it with defer).
func (s *Service) ClaimSurfaces(ctx context.Context, m *manifest.Manifest) (func(), error) {
	s.surf.mu.Lock()
	defer s.surf.mu.Unlock()
	v, err := s.surfaceCheck(ctx, m)
	if err != nil {
		return func() {}, err
	}
	tid := tenantOf(ctx)
	key := tid + "/" + m.ID
	if s.surf.held == nil {
		s.surf.held = map[string]surfaceHold{}
	}
	h := surfaceHold{ext: m.ID, cmds: v.cmds, routes: v.routes, navs: v.navs, ids: append([]string{m.ID}, v.autos...), expires: s.surfNow().Add(surfaceHoldFor)}
	s.surf.held[key] = h
	return func() {
		s.surf.mu.Lock()
		defer s.surf.mu.Unlock()
		if cur, ok := s.surf.held[key]; ok && cur.expires.Equal(h.expires) {
			delete(s.surf.held, key)
		}
	}, nil
}

func (s *Service) surfNow() time.Time {
	if s.surf.now != nil {
		return s.surf.now()
	}
	return time.Now()
}

// surfaceCheck runs with surf.mu held.
func (s *Service) surfaceCheck(ctx context.Context, m *manifest.Manifest) (surfaceView, error) {
	if err := m.CheckSurfaceRules(); err != nil {
		return surfaceView{}, refusalOf(err)
	}
	me := viewOf(m)
	if len(me.cmds) == 0 && len(me.routes) == 0 && len(me.autos) == 0 && len(me.navs) == 0 {
		return me, nil
	}
	all, err := s.st.ListExt(ctx)
	if err != nil {
		return me, err
	}
	var others []surfaceView
	var ids []string
	labels := map[string]string{} // id -> "Name (id)" for the words of a refusal
	for _, te := range all {
		if te.ID == m.ID {
			continue
		}
		ids = append(ids, te.ID)
		entry, ok := s.entryFor(ctx, te)
		if !ok || entry == nil || entry.Manifest == nil {
			entry, ok = s.cat.Get(te.ID) // installed but not loadable as installed: its claims still count
			if !ok || entry == nil || entry.Manifest == nil {
				continue
			}
		}
		ov := viewOf(entry.Manifest)
		labels[te.ID] = ov.label()
		others = append(others, ov)
	}
	if !me.reserv { // R187-03: a third party's pages and ids are held against every first-party extension the catalog ships, installed or not
		seen := map[string]bool{m.ID: true}
		for _, o := range others {
			seen[o.id] = true
		}
		for _, e := range s.cat.All() {
			if e.Manifest == nil || seen[e.Manifest.ID] || !manifest.IsReservedID(e.Manifest.ID) {
				continue
			}
			ids = append(ids, e.Manifest.ID)
			v := viewOf(e.Manifest)
			v.id += " (a first-party extension)"
			v.cmds, v.autos = nil, nil // pages and navigation ids only: a third party's command ids are in its own namespace anyway
			others = append(others, v)
		}
	}
	tid, now := tenantOf(ctx), s.surfNow()
	for k, h := range s.surf.held {
		if !h.expires.After(now) {
			delete(s.surf.held, k)
			continue
		}
		if k != tid+"/"+m.ID && len(k) > len(tid) && k[:len(tid)+1] == tid+"/" {
			ids = append(ids, h.ext)
			others = append(others, surfaceView{id: h.ext + " (being installed)", cmds: h.cmds, routes: h.routes, navs: h.navs, autos: h.ids[1:], reserv: manifest.IsReservedID(h.ext)})
		}
	}
	for _, o := range others {
		for _, c := range me.cmds {
			if slices.Contains(o.cmds, c) {
				return me, apierr.Conflict("surface_clash", "the command "+c+" is already declared by "+o.label(),
					"Command ids are unique per workspace. Remove "+o.label()+" first, or pick an id in your own namespace.")
			}
		}
		for _, r := range me.routes {
			for _, or := range o.routes {
				if r == or || (!(me.reserv && o.reserv) && manifest.RoutesOverlap(r, or)) {
					return me, apierr.Conflict("surface_clash", "the page "+r+" overlaps the page "+or+" of "+o.label(),
						"A page cannot answer addresses another extension's page answers (the same page, its parent or child, or a fixed address under a :parameter page). Remove "+o.label()+" first, or pick another route.")
				}
			}
		}
		for _, a := range me.autos {
			if slices.Contains(o.autos, a) {
				return me, apierr.Conflict("surface_clash", "the shell would give the id "+a+" to a command or action of "+m.ID+" and of "+o.label(),
					"Rename the command or action so its automation id is its own.")
			}
		}
	}
	if !me.reserv {
		for _, n := range me.navs { // R187-01: a navigation id is held like a command id: in the extension's own namespace, or unique and in nobody else's
			own := manifest.InNamespace(m.ID, n)
			if o := manifest.Owner(n, ids); o != "" && (!own || len(o) > len(m.ID)) {
				return me, apierr.Conflict("surface_clash", "the navigation id "+n+" lies in the namespace of "+o,
					"A navigation id is in your own namespace, or a name nobody else uses. Pick another id, or remove "+o+" first.")
			}
			for _, ot := range others {
				if slices.Contains(ot.navs, n) || slices.Contains(ot.cmds, n) {
					return me, apierr.Conflict("surface_clash", "the navigation id "+n+" is already used by "+ot.id,
						"A navigation id is in your own namespace, or a name nobody else uses. Pick another id.")
				}
			}
		}
		for _, c := range me.cmds { // the most specific extension id owns a key (R186-03)
			if o := manifest.Owner(c, ids); o != "" && len(o) > len(m.ID) {
				return me, apierr.Conflict("surface_clash", "the command "+c+" lies in the namespace of "+labelOf(labels, o)+", which is installed",
					"The extension with the longest id owns a command id. Pick an id in your own namespace, or remove "+labelOf(labels, o)+" first.")
			}
		}
	}
	return me, nil
}
