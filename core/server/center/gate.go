package center

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/extscan"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/semver"
)

// ReviewDiff is what changed against the previous published version, shown to the reviewer first (EXTENSION-CENTER 5.2 step 7).
// Anything in the Added fields or NewServer needs a human, whatever the review mode.
type ReviewDiff struct {
	First              bool     `json:"first"`
	Previous           string   `json:"previous,omitempty"`
	AddedPermissions   []string `json:"addedPermissions"`
	RemovedPermissions []string `json:"removedPermissions"`
	AddedHosts         []string `json:"addedHosts"`
	NewServer          bool     `json:"newServer"`
	AddedProvides      []string `json:"addedProvides"`
	AddedDependencies  []string `json:"addedDependencies"`
	// SafeActions are the agent actions this version lists as running without a click (contributes.agent.safeActions); AddedSafeActions are the
	// ones the previous published version did not list (R116-04). A new no-click action is something the reviewer should read.
	SafeActions      []string `json:"safeActions"`
	AddedSafeActions []string `json:"addedSafeActions"`
	// R144-01: the other trust bearing things a version can change. EgressHosts are the hosts the notification channel types send to
	// (a changed host is one removed and one added); AddedContributions are new datasource types, query languages, notification
	// types, detectors, visualization types and contributions to other extensions' points, as kind:id; RaisedLimits are server.limits
	// that went up or appeared. Like an added permission each needs a human, whatever the review mode.
	AddedEgressHosts   []string `json:"addedEgressHosts"`
	RemovedEgressHosts []string `json:"removedEgressHosts"`
	AddedContributions []string `json:"addedContributions"`
	RaisedLimits       []string `json:"raisedLimits"`
}

// NeedsHuman is true when the diff holds anything a reviewer must read: a first version, or any added permission, host, server part,
// provided point, dependency, no-click action, egress host, contribution or raised limit.
func (d ReviewDiff) NeedsHuman() bool {
	return d.First || len(d.AddedPermissions) > 0 || len(d.AddedHosts) > 0 || d.NewServer || len(d.AddedProvides) > 0 || len(d.AddedDependencies) > 0 ||
		len(d.AddedSafeActions) > 0 || len(d.AddedEgressHosts) > 0 || len(d.AddedContributions) > 0 || len(d.RaisedLimits) > 0
}

// egressHosts lists the hosts the notification channel types of m send to.
func egressHosts(m *manifest.Manifest) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, n := range m.Contributes.Notifications {
		for _, h := range n.Egress.Hosts {
			if !seen[h] {
				seen[h] = true
				out = append(out, h)
			}
		}
	}
	sort.Strings(out)
	return out
}

// contributionsOf lists what m contributes that core acts on, as kind:id (points as points:<point id>, one per contributed object).
func contributionsOf(m *manifest.Manifest) []string {
	out := []string{}
	for _, x := range m.Contributes.DatasourceTypes {
		out = append(out, "datasourceType:"+x.ID)
	}
	for _, x := range m.Contributes.QueryLanguages {
		out = append(out, "queryLanguage:"+x.ID)
	}
	for _, x := range m.Contributes.Notifications {
		out = append(out, "notification:"+x.ID)
	}
	for _, x := range m.Contributes.Detectors {
		out = append(out, "detector:"+x.ID)
	}
	for _, x := range m.Contributes.Visualizations {
		out = append(out, "visualization:"+x.ID)
	}
	for pt, objs := range m.Contributes.Points {
		for _, o := range objs {
			out = append(out, "points:"+pt+" "+shortHash(o))
		}
	}
	sort.Strings(out)
	return out
}

func shortHash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:4])
}

// raisedLimits names the server.limits of now that are higher than before (a limit that was not declared counts as zero).
func raisedLimits(now, before *manifest.Manifest) []string {
	out := []string{}
	if now.Server == nil {
		return out
	}
	var b manifest.Server
	if before.Server != nil {
		b = *before.Server
	}
	for _, c := range []struct {
		name string
		n, o int
	}{{"memoryMb", now.Server.Limits.MemoryMb, b.Limits.MemoryMb}, {"timeoutMs", now.Server.Limits.TimeoutMs, b.Limits.TimeoutMs},
		{"maxConcurrent", now.Server.Limits.MaxConcurrent, b.Limits.MaxConcurrent}, {"maxResponseKb", now.Server.Limits.MaxResponseKb, b.Limits.MaxResponseKb}} {
		if c.n > c.o {
			out = append(out, fmt.Sprintf("%s %d -> %d", c.name, c.o, c.n))
		}
	}
	return out
}

type gateResult struct {
	scan []byte
	diff []byte
	deps []string
}

func setOf(v []string) map[string]bool {
	m := map[string]bool{}
	for _, x := range v {
		m[x] = true
	}
	return m
}

func added(now, before []string) []string {
	b := setOf(before)
	out := []string{}
	for _, x := range now {
		if !b[x] {
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

func hostsOf(perms []string) []string {
	out := []string{}
	for _, p := range perms {
		if strings.HasPrefix(p, "http:") {
			out = append(out, p)
		}
	}
	return out
}

func pointIDs(p *pkg.Package) []string {
	out := []string{}
	for _, pt := range p.Manifest.Provides.Points {
		out = append(out, pt.ID)
	}
	return out
}

func depIDs(p *pkg.Package) []string {
	out := []string{}
	for _, d := range p.Manifest.Dependencies {
		out = append(out, d.ID)
	}
	return out
}

// gate runs the steps of 5.2 that need the package: the scan (high or critical findings refuse it; a skipped scan refuses it too), the
// dependency check against what this center published plus the first party, and the diff against the previous published version.
func (s *Service) gate(ctx context.Context, tn string, pk *pkg.Package) (*gateResult, error) {
	m := pk.Manifest
	sum := s.o.Scanner.Scan(extscan.Input{ID: m.ID, Version: m.Version, Digest: pk.Digest, Files: pk.Files})
	if sum.Status == "skipped" {
		return nil, apierr.New(503, "scan_unavailable", "the center could not scan the package", "An operator has to turn the extension scan on (extensions.scan.mode).")
	}
	var blocking []string
	for _, f := range sum.Findings {
		if f.Severity == "high" || f.Severity == "critical" {
			at := f.File
			if f.Line > 0 {
				at = fmt.Sprintf("%s:%d", f.File, f.Line)
			}
			blocking = append(blocking, f.Rule+" in "+at)
		}
	}
	if len(blocking) > 0 {
		if len(blocking) > 5 {
			blocking = blocking[:5]
		}
		return nil, apierr.Forbidden("scan_blocked", "the security scan found problems that stop a publication: "+strings.Join(blocking, "; "), "Fix them and submit a new version.")
	}
	scan, _ := json.Marshal(sum)
	// dependencies: every required one is first party or published here in a version inside the range, and nothing closes a cycle
	for _, d := range m.Dependencies {
		if d.Optional || strings.HasPrefix(d.ID, "nebula.") {
			continue
		}
		ok, err := s.dependencySatisfied(ctx, tn, d.ID, d.Range)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, apierr.Forbidden("dependency_unresolved", "the required extension "+d.ID+" "+d.Range+" is not published at this center", "Publish it first, or mark the dependency optional.")
		}
	}
	if err := s.noCycle(ctx, tn, m.ID, depIDs(pk)); err != nil {
		return nil, err
	}
	d := s.reviewDiff(ctx, tn, m, pk, "")
	db, _ := json.Marshal(d)
	return &gateResult{scan: scan, diff: db, deps: depIDs(pk)}, nil
}

// reviewDiff compares a package with the highest published version of the same id as it is now; with before set (a version that is itself published, X25.p22-3) only older published versions count, and none means it is the first. The submit gate stores it; an open submission is compared again when it is shown (X25.p21-4).
func (s *Service) reviewDiff(ctx context.Context, tn string, m *manifest.Manifest, pk *pkg.Package, before string) ReviewDiff {
	d := ReviewDiff{AddedPermissions: []string{}, RemovedPermissions: []string{}, AddedHosts: []string{}, AddedProvides: []string{}, AddedDependencies: []string{}, SafeActions: m.SafeActions(), AddedSafeActions: []string{}, AddedEgressHosts: []string{}, RemovedEgressHosts: []string{}, AddedContributions: []string{}, RaisedLimits: []string{}}
	prev, perr := s.previousPackage(ctx, tn, m.ID, before)
	if perr != nil || prev == nil {
		d.First = true
		d.AddedPermissions = append([]string{}, m.Permissions...)
		d.AddedHosts = hostsOf(m.Permissions)
		d.NewServer = m.Server != nil
		d.AddedProvides = pointIDs(pk)
		d.AddedDependencies = depIDs(pk)
		d.AddedSafeActions = append([]string{}, d.SafeActions...)
		d.AddedEgressHosts = egressHosts(m)
		d.AddedContributions = contributionsOf(m)
		d.RaisedLimits = raisedLimits(m, &manifest.Manifest{})
	} else {
		d.Previous = prev.Manifest.Version
		d.AddedPermissions = added(m.Permissions, prev.Manifest.Permissions)
		d.RemovedPermissions = added(prev.Manifest.Permissions, m.Permissions)
		d.AddedHosts = added(hostsOf(m.Permissions), hostsOf(prev.Manifest.Permissions))
		d.NewServer = m.Server != nil && prev.Manifest.Server == nil
		d.AddedProvides = added(pointIDs(pk), pointIDs(prev))
		d.AddedDependencies = added(depIDs(pk), depIDs(prev))
		d.AddedSafeActions = added(d.SafeActions, prev.Manifest.SafeActions())
		d.AddedEgressHosts = added(egressHosts(m), egressHosts(prev.Manifest))
		d.RemovedEgressHosts = added(egressHosts(prev.Manifest), egressHosts(m))
		d.AddedContributions = added(contributionsOf(m), contributionsOf(prev.Manifest))
		d.RaisedLimits = raisedLimits(m, prev.Manifest)
	}
	return d
}

func (s *Service) dependencySatisfied(ctx context.Context, tn, id, rng string) (bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT version FROM published WHERE tenant=? AND ext_id=? AND revoked_at=0`, tn, id)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return false, err
		}
		if ok, err := semver.Satisfies(v, rng); err == nil && ok {
			return true, nil
		}
	}
	return false, rows.Err()
}

// noCycle refuses a package whose dependencies lead back to its own id through what is already known (published or still open).
func (s *Service) noCycle(ctx context.Context, tn, self string, deps []string) error {
	rows, err := s.db.QueryContext(ctx, `SELECT ext_id, deps FROM submissions WHERE tenant=? AND state IN ('submitted','approved','published')`, tn)
	if err != nil {
		return err
	}
	graph := map[string][]string{}
	for rows.Next() {
		var id, dj string
		if err := rows.Scan(&id, &dj); err != nil {
			rows.Close()
			return err
		}
		var ds []string
		_ = json.Unmarshal([]byte(dj), &ds)
		graph[id] = append(graph[id], ds...)
	}
	rows.Close()
	seen := map[string]bool{}
	var walk func(string) bool
	walk = func(n string) bool {
		if n == self {
			return true
		}
		if seen[n] {
			return false
		}
		seen[n] = true
		for _, d := range graph[n] {
			if walk(d) {
				return true
			}
		}
		return false
	}
	for _, d := range deps {
		if walk(d) {
			return apierr.Forbidden("dependency_cycle", "the dependencies of "+self+" lead back to "+self, "")
		}
	}
	return nil
}

// previousPackage reads the highest published, unrevoked version of an id from the stored objects.
func (s *Service) previousPackage(ctx context.Context, tn, id, before string) (*pkg.Package, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT version, digest FROM published WHERE tenant=? AND ext_id=? AND revoked_at=0`, tn, id)
	if err != nil {
		return nil, err
	}
	best, bestDigest := "", ""
	for rows.Next() {
		var v, d string
		if err := rows.Scan(&v, &d); err != nil {
			rows.Close()
			return nil, err
		}
		if before != "" && registry.CompareVersions(v, before) >= 0 {
			continue
		}
		if best == "" || registry.CompareVersions(v, best) > 0 {
			best, bestDigest = v, d
		}
	}
	rows.Close()
	if best == "" {
		return nil, sql.ErrNoRows
	}
	b, err := s.readObject(tn, bestDigest)
	if err != nil {
		return nil, err
	}
	return pkg.Read(b, pkg.Limits{MaxArchive: s.lims.MaxPackage})
}
