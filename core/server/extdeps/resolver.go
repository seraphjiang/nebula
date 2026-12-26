// Package extdeps resolves extension dependencies and extension points (ADR 0001, docs/decisions).
//
// The resolver in this file is pure: it takes the extensions installed in one tenant plus a way to find
// installable candidates, and answers what an install, update, policy change, disable or uninstall would do
// and what it would break. service.go wires it to the tenant store, the catalog and the audit log; the
// extensions and extstore services call it before they change anything.
package extdeps

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/semver"
)

// Problem codes. They are part of the API (enum ExtensionPlanProblem.code).
const (
	CodeMissingDependency   = "missing_dependency"         // required dependency is neither installed nor installable
	CodeVersionOutOfRange   = "version_out_of_range"       // dependency exists but its version, apiVersion or point version is outside the range
	CodeMissingPoint        = "missing_point"              // dependency does not provide a point the dependent requires a version of
	CodeCycle               = "dependency_cycle"           // dependencies form a cycle
	CodePolicyConflict      = "policy_conflict"            // a dependency's policy is weaker than its dependent's
	CodeHasDependents       = "has_dependents"             // others depend on the extension being disabled or removed
	CodeAlreadyInstalled    = "already_installed"          // install of something installed
	CodeNotInstalled        = "not_installed"              // operation on something that is not installed
	CodePointConflict       = "point_conflict"             // two extensions provide the same point id
	CodePointNotDependency  = "point_owner_not_dependency" // contributes to a point whose owner is not a declared dependency
	CodeInvalidContribution = "invalid_contribution"       // a contribution does not match the point schema
	CodeTooManyContribs     = "too_many_contributions"     // more contributions than the point allows
)

// Problem is one reason a plan cannot proceed.
type Problem struct {
	Code    string         `json:"code"`
	ID      string         `json:"id"` // the extension the problem is about
	Message string         `json:"message"`
	Hint    string         `json:"hint,omitempty"`
	Detail  map[string]any `json:"detail,omitempty"`
}

func (p Problem) key() string {
	return p.Code + "|" + p.ID + "|" + fmt.Sprint(p.Detail["dependency"], p.Detail["point"], p.Detail["index"])
}

// Step is one change the plan would make, dependencies first.
type Step struct {
	Action      string   `json:"action"` // install | update | raise-policy | disable | uninstall
	ID          string   `json:"id"`
	Version     string   `json:"version,omitempty"`
	FromVersion string   `json:"fromVersion,omitempty"`
	Policy      string   `json:"policy,omitempty"`
	Reason      string   `json:"reason,omitempty"`
	RequiredBy  []string `json:"requiredBy,omitempty"`
}

// Plan is the answer to "what would happen if". OK is true when there are no problems and the plan can run
// as listed. RequiresConfirmation is true when the plan includes steps on extensions other than the target
// (dependents removed by a cascade, dependencies installed or raised on the caller's behalf).
type Plan struct {
	Action               string    `json:"action"`
	ID                   string    `json:"id"`
	OK                   bool      `json:"ok"`
	Steps                []Step    `json:"steps"`
	Problems             []Problem `json:"problems"`
	Dependents           []string  `json:"dependents"`         // extensions that depend on ID (transitive, required)
	OptionalMissing      []string  `json:"optionalMissing"`    // optional dependencies that are absent
	Inert                []string  `json:"inertContributions"` // "<ext>:<point>" contributions to points nobody provides yet
	RequiresConfirmation bool      `json:"requiresConfirmation"`
	Confirm              string    `json:"confirm,omitempty"` // value the caller must send as `confirm` to run the cascade
}

// Installed is an extension installed in the tenant.
type Installed struct {
	ID       string
	Version  string
	Policy   string // blocked | opt-in | default-on | required
	Manifest *manifest.Manifest
}

// Universe is the state a plan is computed against.
type Universe struct {
	Installed map[string]Installed
	// Candidate returns the manifest an install or update of id would use (the newest installable version).
	Candidate func(id string) (*manifest.Manifest, bool)
}

// PolicyRank orders policies: a dependency must rank at least as high as a dependent that is not blocked.
func PolicyRank(p string) int {
	switch p {
	case "required":
		return 3
	case "default-on":
		return 2
	case "opt-in":
		return 1
	}
	return 0
}

// node is one extension in a hypothetical final state.
type node struct {
	id, version, policy string
	m                   *manifest.Manifest
}

type state map[string]*node

func (u Universe) state() state {
	st := state{}
	for id, in := range u.Installed {
		st[id] = &node{id: id, version: in.Version, policy: in.Policy, m: in.Manifest}
	}
	return st
}

func (s state) clone() state {
	o := state{}
	for k, v := range s {
		c := *v
		o[k] = &c
	}
	return o
}

func sortedIDs(s state) []string {
	ids := make([]string, 0, len(s))
	for id := range s {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (n *node) deps() []manifest.Dependency {
	if n.m == nil {
		return nil
	}
	return n.m.Dependencies
}

// check validates a whole state and returns every problem in it, deterministically ordered.
func (s state) check() []Problem {
	var out []Problem
	add := func(p Problem) { out = append(out, p) }
	owners := map[string]*node{}
	for _, id := range sortedIDs(s) {
		n := s[id]
		if n.m == nil {
			continue
		}
		for _, p := range n.m.Provides.Points {
			if o, dup := owners[p.ID]; dup {
				add(Problem{Code: CodePointConflict, ID: id, Message: fmt.Sprintf("%s and %s both provide the extension point %s", o.id, id, p.ID),
					Hint: "Only one extension can own a point id. Uninstall one of them.", Detail: map[string]any{"point": p.ID, "other": o.id}})
				continue
			}
			owners[p.ID] = n
		}
	}
	for _, id := range sortedIDs(s) {
		n := s[id]
		for _, d := range n.deps() {
			dn, present := s[d.ID]
			if !present {
				if !d.Optional {
					add(Problem{Code: CodeMissingDependency, ID: id, Message: fmt.Sprintf("%s requires %s%s, which is not installed", id, d.ID, rangeSuffix(d.Range)),
						Hint: "Install " + d.ID + " first, or install with its dependencies.", Detail: map[string]any{"dependency": d.ID, "range": d.Range}})
				}
				continue
			}
			add2 := func(code, what, have, want string) {
				add(Problem{Code: code, ID: id, Message: fmt.Sprintf("%s requires %s %s %s but %s is installed", id, d.ID, what, want, have),
					Hint: "Install a version of " + d.ID + " in that range" + optHint(d.Optional), Detail: map[string]any{"dependency": d.ID, "range": want, "have": have, "optional": d.Optional}})
			}
			if d.Range != "" && !okRange(dn.version, d.Range) {
				add2(CodeVersionOutOfRange, "version", dn.version, d.Range)
			}
			if d.API != "" {
				have := ""
				if dn.m != nil {
					have = dn.m.Provides.APIVersion
				}
				if have == "" || !okRange(have, d.API) {
					if have == "" {
						have = "no apiVersion"
					}
					add2(CodeVersionOutOfRange, "apiVersion", have, d.API)
				}
			}
			for _, pid := range sortedKeys(d.Points) {
				pv, found := "", false
				if dn.m != nil {
					for _, p := range dn.m.Provides.Points {
						if p.ID == pid {
							pv, found = p.Version, true
						}
					}
				}
				if !found {
					add(Problem{Code: CodeMissingPoint, ID: id, Message: fmt.Sprintf("%s requires %s to provide the point %s, which it does not", id, d.ID, pid),
						Hint: "Install a version of " + d.ID + " that provides the point.", Detail: map[string]any{"dependency": d.ID, "point": pid, "optional": d.Optional}})
				} else if !okRange(pv, d.Points[pid]) {
					add2(CodeVersionOutOfRange, "point "+pid+" version", pv, d.Points[pid])
				}
			}
			if !d.Optional && n.policy != "blocked" && PolicyRank(dn.policy) < PolicyRank(n.policy) {
				add(Problem{Code: CodePolicyConflict, ID: id, Message: fmt.Sprintf("%s is %s but its dependency %s is %s", id, n.policy, d.ID, dn.policy),
					Hint:   "A dependency cannot be weaker than its dependents. Raise " + d.ID + " first, or lower " + id + ".",
					Detail: map[string]any{"dependency": d.ID, "policy": n.policy, "dependencyPolicy": dn.policy}})
			}
		}
	}
	for _, c := range s.cycles() {
		add(Problem{Code: CodeCycle, ID: c[0], Message: "dependency cycle: " + strings.Join(append(slices.Clone(c), c[0]), " -> "),
			Hint: "Break the cycle: move the shared interface into a third extension both depend on.", Detail: map[string]any{"cycle": c}})
	}
	out = append(out, s.checkContributions(owners)...)
	return out
}

func optHint(opt bool) string {
	if opt {
		return " (optional dependency: contributions to it stay inactive until it is)."
	}
	return "."
}

func rangeSuffix(r string) string {
	if r == "" {
		return ""
	}
	return " (" + r + ")"
}

func okRange(version, rng string) bool {
	ok, err := semver.Satisfies(version, rng)
	return err == nil && ok
}

func sortedKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// cycles returns each strongly connected component with more than one node (or a self loop), once, with the
// smallest id first. Edges are all declared dependencies, optional ones included: a cycle has no install order.
func (s state) cycles() [][]string {
	index, low, onStack := map[string]int{}, map[string]int{}, map[string]bool{}
	var stack []string
	var out [][]string
	next := 0
	var visit func(id string)
	visit = func(id string) {
		index[id], low[id] = next, next
		next++
		stack = append(stack, id)
		onStack[id] = true
		for _, d := range s[id].deps() {
			if _, ok := s[d.ID]; !ok {
				continue
			}
			if _, seen := index[d.ID]; !seen {
				visit(d.ID)
				low[id] = min(low[id], low[d.ID])
			} else if onStack[d.ID] {
				low[id] = min(low[id], index[d.ID])
			}
		}
		if low[id] == index[id] {
			var comp []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp = append(comp, w)
				if w == id {
					break
				}
			}
			if len(comp) > 1 {
				sort.Strings(comp)
				out = append(out, comp)
			}
		}
	}
	for _, id := range sortedIDs(s) {
		if _, seen := index[id]; !seen {
			visit(id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}

// checkContributions validates contributes.points of every node against the owner's point schema.
func (s state) checkContributions(owners map[string]*node) []Problem {
	var out []Problem
	for _, id := range sortedIDs(s) {
		n := s[id]
		if n.m == nil {
			continue
		}
		for _, pid := range sortedPointKeys(n.m.Contributes.Points) {
			own, ok := owners[pid]
			if !ok {
				continue // nobody provides it yet: inert, reported by Plan.Inert
			}
			if own.id != id && !declaresDependency(n.m, own.id) {
				out = append(out, Problem{Code: CodePointNotDependency, ID: id,
					Message: fmt.Sprintf("%s contributes to the point %s owned by %s but does not declare %s as a dependency", id, pid, own.id, own.id),
					Hint:    "Add {\"id\": \"" + own.id + "\", \"optional\": true} to dependencies so installs and updates check compatibility.",
					Detail:  map[string]any{"point": pid, "owner": own.id}})
				continue
			}
			var pt manifest.Point
			for _, p := range own.m.Provides.Points {
				if p.ID == pid {
					pt = p
				}
			}
			items := n.m.Contributes.Points[pid]
			limit := pt.MaxContributions
			if limit == 0 {
				limit = DefaultMaxContributions
			}
			if len(items) > limit {
				out = append(out, Problem{Code: CodeTooManyContribs, ID: id, Message: fmt.Sprintf("%s makes %d contributions to %s; the limit is %d", id, len(items), pid, limit),
					Detail: map[string]any{"point": pid, "limit": limit}})
				continue
			}
			sch, err := manifest.CompilePointSchema(pt.Schema)
			if err != nil {
				continue // reported when the owner's manifest was parsed
			}
			for i, raw := range items {
				if err := validateAgainst(sch, raw); err != nil {
					out = append(out, Problem{Code: CodeInvalidContribution, ID: id,
						Message: fmt.Sprintf("contributes.points.%s[%d] of %s does not match the schema of the point (%s v%s): %s", pid, i, id, own.id, pt.Version, firstLine(err.Error())),
						Hint:    "Fix the contribution; the owner defines the shape in provides.points[].schema.", Detail: map[string]any{"point": pid, "index": i, "owner": own.id}})
				}
			}
		}
	}
	return out
}

// DefaultMaxContributions caps contributions per extension and point unless the point sets maxContributions.
const DefaultMaxContributions = 100

func sortedPointKeys(m map[string][]json.RawMessage) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func declaresDependency(m *manifest.Manifest, id string) bool {
	for _, d := range m.Dependencies {
		if d.ID == id {
			return true
		}
	}
	return false
}

func validateAgainst(sch *jsonschema.Schema, raw json.RawMessage) error {
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	return sch.Validate(inst)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

func inertContributions(s state) []string {
	provided := map[string]bool{}
	for _, n := range s {
		if n.m != nil {
			for _, p := range n.m.Provides.Points {
				provided[p.ID] = true
			}
		}
	}
	var out []string
	for _, id := range sortedIDs(s) {
		if s[id].m == nil {
			continue
		}
		for _, pid := range sortedPointKeys(s[id].m.Contributes.Points) {
			if !provided[pid] {
				out = append(out, id+":"+pid)
			}
		}
	}
	return out
}

// newProblems is the set of problems in `after` that were not already in `before`: an old inconsistency
// elsewhere must not block an unrelated operation.
func newProblems(before, after []Problem) []Problem {
	have := map[string]bool{}
	for _, p := range before {
		have[p.key()] = true
	}
	out := []Problem{}
	for _, p := range after {
		if !have[p.key()] {
			out = append(out, p)
		}
	}
	return out
}

// empty fills the slices a refused plan leaves nil so the JSON always has arrays.
func (p *Plan) empty() {
	p.Steps, p.Dependents, p.OptionalMissing, p.Inert = []Step{}, []string{}, []string{}, []string{}
	if p.Problems == nil {
		p.Problems = []Problem{}
	}
}

func finish(p *Plan, before, after state, extra []Problem) {
	p.Problems = append(extra, newProblems(before.check(), after.check())...)
	if p.Problems == nil {
		p.Problems = []Problem{}
	}
	p.Inert = inertContributions(after)
	if p.Inert == nil {
		p.Inert = []string{}
	}
	p.OK = len(p.Problems) == 0
	if p.Steps == nil {
		p.Steps = []Step{}
	}
	if p.Dependents == nil {
		p.Dependents = []string{}
	}
	if p.OptionalMissing == nil {
		p.OptionalMissing = []string{}
	}
}

// dependentsOf returns the transitive closure of extensions in s that require id (optional edges excluded),
// sorted so that the extension furthest from id comes first (the order a cascade removes them in).
func (s state) dependentsOf(id string, includeBlocked bool) []string {
	rev := map[string][]string{}
	for _, nid := range sortedIDs(s) {
		for _, d := range s[nid].deps() {
			if !d.Optional {
				rev[d.ID] = append(rev[d.ID], nid)
			}
		}
	}
	seen := map[string]bool{id: true}
	var order []string
	var walk func(x string)
	walk = func(x string) {
		for _, y := range rev[x] {
			if seen[y] || (!includeBlocked && s[y].policy == "blocked") {
				continue
			}
			seen[y] = true
			walk(y)
			order = append(order, y) // post-order: dependents of y come before y
		}
	}
	walk(id)
	return order
}

// PlanInstall plans an install of id, with every missing required dependency (and, with
// includeOptional, missing optional ones that are installable) before it. New installs are blocked until an
// admin approves them, so policy ordering is not in play here.
func PlanInstall(u Universe, id string, includeOptional bool) Plan {
	plan := Plan{Action: "install", ID: id}
	before := u.state()
	if _, ok := before[id]; ok {
		plan.Problems = []Problem{{Code: CodeAlreadyInstalled, ID: id, Message: id + " is already installed", Hint: "Use an update to move to a new version."}}
		plan.empty()
		return plan
	}
	m, ok := u.Candidate(id)
	if !ok {
		plan.Problems = []Problem{{Code: "not_found", ID: id, Message: id + " is not in any registry", Hint: "Use searchStore to find installable extensions."}}
		plan.empty()
		return plan
	}
	after := before.clone()
	var steps []Step
	visiting := map[string]bool{}
	var extra []Problem
	var add func(m *manifest.Manifest, requiredBy string)
	add = func(m *manifest.Manifest, requiredBy string) {
		if visiting[m.ID] {
			return
		}
		visiting[m.ID] = true
		after[m.ID] = &node{id: m.ID, version: m.Version, policy: "blocked", m: m}
		for _, d := range m.Dependencies {
			if _, have := after[d.ID]; have {
				continue // installed already, or planned earlier (a diamond; a cycle is reported by check)
			}
			if d.Optional && !includeOptional {
				plan.OptionalMissing = append(plan.OptionalMissing, d.ID)
				continue
			}
			dm, found := u.Candidate(d.ID)
			if !found {
				if !d.Optional {
					extra = append(extra, Problem{Code: CodeMissingDependency, ID: m.ID, Message: fmt.Sprintf("%s requires %s%s, which is neither installed nor available in a registry", m.ID, d.ID, rangeSuffix(d.Range)),
						Hint: "Publish or add " + d.ID + " to a registry, then retry.", Detail: map[string]any{"dependency": d.ID, "range": d.Range}})
				} else {
					plan.OptionalMissing = append(plan.OptionalMissing, d.ID)
				}
				continue
			}
			add(dm, m.ID)
		}
		step := Step{Action: "install", ID: m.ID, Version: m.Version}
		if requiredBy != "" {
			step.RequiredBy = []string{requiredBy}
			step.Reason = "required by " + requiredBy
		}
		steps = append(steps, step) // post-order: dependencies before dependents
	}
	add(m, "")
	// Diamond dependencies: record every dependent on the shared step.
	for i := range steps {
		for _, other := range steps {
			if other.ID == steps[i].ID {
				continue
			}
			if nm := after[other.ID].m; nm != nil && declaresRequired(nm, steps[i].ID) && !slices.Contains(steps[i].RequiredBy, other.ID) {
				steps[i].RequiredBy = append(steps[i].RequiredBy, other.ID)
				sort.Strings(steps[i].RequiredBy)
			}
		}
	}
	plan.Steps = steps
	plan.RequiresConfirmation = len(steps) > 1
	finish(&plan, before, after, extra)
	plan.Problems = dedupe(plan.Problems)
	plan.OK = len(plan.Problems) == 0
	sort.Strings(plan.OptionalMissing)
	plan.OptionalMissing = slices.Compact(plan.OptionalMissing)
	return plan
}

func declaresRequired(m *manifest.Manifest, id string) bool {
	for _, d := range m.Dependencies {
		if d.ID == id && !d.Optional {
			return true
		}
	}
	return false
}

func dedupe(ps []Problem) []Problem {
	seen := map[string]bool{}
	out := []Problem{}
	for _, p := range ps {
		k := p.key()
		if !seen[k] {
			seen[k] = true
			out = append(out, p)
		}
	}
	return out
}

// PlanUpdate plans replacing the installed version of id by next (a candidate manifest). The whole graph is
// re-checked: dependents whose range the new version leaves, the new version's own dependencies (planned as
// installs when missing and available), points that disappeared, cycles and contributions.
func PlanUpdate(u Universe, id string, next *manifest.Manifest) Plan {
	plan := Plan{Action: "update", ID: id}
	before := u.state()
	cur, ok := before[id]
	if !ok {
		plan.Problems = []Problem{{Code: CodeNotInstalled, ID: id, Message: id + " is not installed"}}
		plan.empty()
		return plan
	}
	after := before.clone()
	after[id] = &node{id: id, version: next.Version, policy: cur.policy, m: next}
	var steps []Step
	var extra []Problem
	visiting := map[string]bool{id: true}
	var add func(m *manifest.Manifest)
	add = func(m *manifest.Manifest) {
		for _, d := range m.Dependencies {
			if _, have := after[d.ID]; have || (d.Optional) {
				if d.Optional {
					if _, have := after[d.ID]; !have {
						plan.OptionalMissing = append(plan.OptionalMissing, d.ID)
					}
				}
				continue
			}
			dm, found := u.Candidate(d.ID)
			if !found {
				extra = append(extra, Problem{Code: CodeMissingDependency, ID: m.ID, Message: fmt.Sprintf("%s %s requires %s%s, which is neither installed nor available", m.ID, m.Version, d.ID, rangeSuffix(d.Range)),
					Hint: "Publish or add " + d.ID + ", or stay on the current version.", Detail: map[string]any{"dependency": d.ID, "range": d.Range}})
				continue
			}
			if visiting[dm.ID] {
				continue
			}
			visiting[dm.ID] = true
			// A new dependency of an approved extension is installed and raised to the dependent's policy in one go.
			pol := after[m.ID].policy
			if d.Optional {
				pol = "blocked"
			}
			after[dm.ID] = &node{id: dm.ID, version: dm.Version, policy: pol, m: dm}
			add(dm)
			steps = append(steps, Step{Action: "install", ID: dm.ID, Version: dm.Version, RequiredBy: []string{m.ID}, Reason: "required by " + m.ID + " " + m.Version})
			if pol != "blocked" {
				steps = append(steps, Step{Action: "raise-policy", ID: dm.ID, Policy: pol, RequiredBy: []string{m.ID}, Reason: "required by " + m.ID + " (" + pol + ")"})
			}
		}
	}
	add(next)
	steps = append(steps, Step{Action: "update", ID: id, Version: next.Version, FromVersion: cur.version})
	plan.Steps = steps
	plan.Dependents = before.dependentsOf(id, true)
	plan.RequiresConfirmation = len(steps) > 1
	finish(&plan, before, after, extra)
	plan.Problems = dedupe(plan.Problems)
	plan.OK = len(plan.Problems) == 0
	sort.Strings(plan.OptionalMissing)
	plan.OptionalMissing = slices.Compact(plan.OptionalMissing)
	return plan
}

// PlanRemove plans disabling (policy blocked) or uninstalling id. Without cascade, extensions that require id
// are a problem; with cascade the plan removes them first (dependents before dependencies) and requires the
// caller to confirm the exact list.
func PlanRemove(u Universe, id, action string, cascade bool) Plan {
	plan := Plan{Action: action, ID: id}
	before := u.state()
	target, ok := before[id]
	if !ok {
		plan.Problems = []Problem{{Code: CodeNotInstalled, ID: id, Message: id + " is not installed"}}
		plan.empty()
		return plan
	}
	_ = target
	deps := before.dependentsOf(id, action == "uninstall")
	plan.Dependents = deps
	after := before.clone()
	var extra []Problem
	remove := func(x string) {
		if len(deps) > 0 && !cascade {
			return // refused: the has_dependents problem says it all, do not also report each broken dependent
		}
		if action == "uninstall" {
			delete(after, x)
		} else {
			after[x].policy = "blocked"
		}
	}
	if len(deps) > 0 && !cascade {
		extra = append(extra, Problem{Code: CodeHasDependents, ID: id,
			Message: fmt.Sprintf("%s is required by %s", id, strings.Join(deps, ", ")),
			Hint:    "Remove the dependents first, or repeat the request with cascade=true and confirm=" + ConfirmToken(id, deps) + ".",
			Detail:  map[string]any{"dependents": deps, "confirm": ConfirmToken(id, deps)}})
	}
	if cascade {
		for _, d := range deps {
			plan.Steps = append(plan.Steps, Step{Action: action, ID: d, Reason: "requires " + id, RequiredBy: nil})
			remove(d)
		}
		plan.RequiresConfirmation = len(deps) > 0
		if len(deps) > 0 {
			plan.Confirm = ConfirmToken(id, deps)
		}
	}
	plan.Steps = append(plan.Steps, Step{Action: action, ID: id, FromVersion: before[id].version})
	remove(id)
	finish(&plan, before, after, extra)
	plan.Problems = dedupe(plan.Problems)
	plan.OK = len(plan.Problems) == 0
	return plan
}

// ConfirmToken is what a caller must send as `confirm` to run a cascade: it names the target and the exact set
// of dependents, so a stale approval (the set changed since the caller looked) is refused.
func ConfirmToken(id string, dependents []string) string {
	d := slices.Clone(dependents)
	sort.Strings(d)
	return id + "+" + strings.Join(d, ",")
}

// PlanPolicy plans changing the policy of id. Moving to blocked is a disable (see PlanRemove). Moving to
// a non-blocked policy needs every required dependency (transitively) to rank at least as high; with
// raiseDependencies the plan raises them (they must be installed; an uninstalled dependency is a problem).
// Lowering a dependency below a non-blocked dependent is a policy_conflict.
func PlanPolicy(u Universe, id, policy string, cascade, raiseDependencies bool) Plan {
	if policy == "blocked" {
		return PlanRemove(u, id, "disable", cascade)
	}
	plan := Plan{Action: "policy", ID: id}
	before := u.state()
	n, ok := before[id]
	if !ok {
		plan.Problems = []Problem{{Code: CodeNotInstalled, ID: id, Message: id + " is not installed"}}
		plan.empty()
		return plan
	}
	after := before.clone()
	after[id].policy = policy
	plan.Dependents = before.dependentsOf(id, true)
	if raiseDependencies {
		// Fixpoint: raise required dependencies to at least the dependent's rank.
		var raise func(x string)
		var steps []Step
		raise = func(x string) {
			for _, d := range after[x].deps() {
				dn, have := after[d.ID]
				if d.Optional || !have {
					continue
				}
				if PolicyRank(dn.policy) < PolicyRank(after[x].policy) {
					dn.policy = after[x].policy
					raise(d.ID)
					steps = append(steps, Step{Action: "raise-policy", ID: d.ID, Policy: dn.policy, RequiredBy: []string{x}, Reason: "required by " + x})
				}
			}
		}
		raise(id)
		plan.Steps = steps
		plan.RequiresConfirmation = len(steps) > 0
	}
	if n.policy != policy {
		plan.Steps = append(plan.Steps, Step{Action: "raise-policy", ID: id, Policy: policy, FromVersion: n.version})
	}
	finish(&plan, before, after, nil)
	plan.Problems = dedupe(plan.Problems)
	plan.OK = len(plan.Problems) == 0
	return plan
}
