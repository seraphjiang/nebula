package provision

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strings"
)

// Options tune planning.
type Options struct {
	// AllowAllRequested lets `grantPermissions: all-requested` grant whatever the extension asks for. It is a flag so a
	// file edit alone can never widen permissions after a version update.
	AllowAllRequested bool
	// RotateSecrets re-sends the secretRef values of datasources that already match (the server never returns secrets, so it cannot tell).
	RotateSecrets bool
	// AllowUnsignedCore installs the required core extensions (manifest coreExtension) without a signature check.
	AllowUnsignedCore bool
}

// Step is one planned change, or an item that already matches (Change false).
type Step struct {
	Kind, Target, Summary string
	Change                bool
	run                   func(context.Context, *Client) error
}

// Plan is what a run would do.
type Plan struct {
	Steps    []Step
	Warnings []string
	// Skipped are dashboard entries that were refused in dashboardsMode per-entry; the rest of the plan stands and the run reports failure.
	Skipped []string
}

// Changes counts the steps that change something.
func (p *Plan) Changes() int {
	n := 0
	for _, s := range p.Steps {
		if s.Change {
			n++
		}
	}
	return n
}

type extView struct {
	ID, Version, Policy  string
	GrantedPermissions   []string
	RequestedPermissions []string
}

type storeEntry struct {
	ID                   string
	LatestVersion        string
	RequestedPermissions []string
	Core                 bool
}

type srcView struct {
	Name, Type, Scope string
	Settings          map[string]any
}

// planSource subscribes to a source. An existing source with the same name must already match (type and the settings in the file); a
// different one is an error and is never replaced silently: remove it deliberately (removeRegistry) and run again.
func planSource(s Source, cur srcView) (Step, error) {
	if cur.Name == "" {
		body := map[string]any{"name": s.Name, "type": s.Type, "settings": nz(s.Settings)}
		return Step{Kind: "source", Target: s.Name, Summary: "subscribe to " + s.Type + " source (installs nothing)", Change: true, run: func(ctx context.Context, c *Client) error {
			return c.Do(ctx, "POST", "/v1/store/registries", nil, body, nil)
		}}, nil
	}
	if cur.Type != s.Type || !subset(nz(s.Settings), nz(cur.Settings)) {
		return Step{}, fmt.Errorf("a %s source with this name exists with other settings; remove it first (removeRegistry) if the file is right", cur.Scope)
	}
	return Step{Kind: "source", Target: s.Name, Summary: "already subscribed"}, nil
}

type dsView struct {
	ID      string
	Name    string
	Type    string
	Default bool
	Config  map[string]any
}

// ErrNotAdmin is returned when the token is valid but lacks the admin scope.
var ErrNotAdmin = errors.New("the token does not have the admin scope")

// CheckAdmin fails early (before any read or write of provisioned state) when the token is invalid or not an admin.
// It reads an admin-only operation (the store policy), which works with every authenticator.
func (c *Client) CheckAdmin(ctx context.Context) error {
	err := c.Do(ctx, "GET", "/v1/store/policy", nil, nil, nil)
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == 403 {
		return ErrNotAdmin
	}
	return err
}

// BuildPlan compares the file with the server using reads only. Any inconsistency (unknown extension, permissions that
// cannot be approved, a secret reference that does not resolve) is an error here, before anything is changed.
func (c *Client) BuildPlan(ctx context.Context, f *File, o Options) (*Plan, error) {
	p := &Plan{}
	var problems []string
	installed, err := list[extView](ctx, c, "/v1/extensions", nil)
	if err != nil {
		return nil, err
	}
	if len(f.Sources) > 0 {
		cur, err := list[srcView](ctx, c, "/v1/store/registries", nil)
		if err != nil {
			return nil, err
		}
		byName := map[string]srcView{}
		for _, r := range cur {
			byName[r.Name] = r
		}
		for _, s := range f.Sources {
			step, err := planSource(s, byName[s.Name])
			if err != nil {
				problems = append(problems, "source "+s.Name+": "+err.Error())
				continue
			}
			p.Steps = append(p.Steps, step)
		}
	}
	have := map[string]extView{}
	for _, e := range installed {
		have[e.ID] = e
	}
	exts, err := c.withCoreExtensions(ctx, f.Extensions, have, o)
	if err != nil {
		return nil, err
	}
	if len(exts) > 0 {
		for _, e := range exts {
			step, warn, err := c.planExtension(ctx, e, have[e.ID], o)
			if err != nil {
				problems = append(problems, "extension "+e.ID+": "+err.Error())
				continue
			}
			p.Steps = append(p.Steps, step)
			p.Warnings = append(p.Warnings, warn...)
		}
	}
	if len(f.Datasources) > 0 {
		existing, err := list[dsView](ctx, c, "/v1/datasources", nil)
		if err != nil {
			return nil, err
		}
		byName := map[string]dsView{}
		for _, d := range existing {
			byName[d.Name] = d
		}
		for _, d := range f.Datasources {
			step, err := planDatasource(d, byName[d.Name], o)
			if err != nil {
				problems = append(problems, "datasource "+d.Name+": "+err.Error())
				continue
			}
			p.Steps = append(p.Steps, step)
		}
	}
	for _, i := range f.DashboardIssues { // per-entry mode only: all-or-none refused the file when it was read
		p.Skipped = append(p.Skipped, "dashboard "+i.String())
	}
	for _, d := range f.ValidDashboards {
		step, err := c.planDashboard(ctx, d)
		if err != nil {
			var ae *APIError
			if errors.As(err, &ae) || strings.HasPrefix(err.Error(), "the server would refuse") {
				msg := "dashboard " + d.ID + ": " + err.Error()
				if f.DashboardsMode == ModePerEntry {
					p.Skipped = append(p.Skipped, msg)
				} else {
					problems = append(problems, msg)
				}
				continue
			}
			return nil, err
		}
		p.Steps = append(p.Steps, step)
	}
	if len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, "\n"))
	}
	return p, nil
}

// withCoreExtensions adds the required core extensions (manifest coreExtension, flagged in the store listing) that the file does not
// mention: they are installed default-on with the permissions they request (first-party extensions, which ship in the server's own
// extensions directory). An entry in the file wins, so an operator can pin or narrow one. One that is already default-on or required is left alone.
func (c *Client) withCoreExtensions(ctx context.Context, listed []Extension, have map[string]extView, o Options) ([]Extension, error) {
	entries, err := list[storeEntry](ctx, c, "/v1/store/extensions", nil)
	if err != nil {
		return nil, err
	}
	out := slices.Clone(listed)
	for _, e := range entries {
		if !e.Core || slices.ContainsFunc(listed, func(x Extension) bool { return x.ID == e.ID }) {
			continue
		}
		if cur, ok := have[e.ID]; ok && (cur.Policy == "default-on" || cur.Policy == "required") && len(missing(e.RequestedPermissions, cur.GrantedPermissions)) == 0 {
			continue
		}
		out = append(out, Extension{ID: e.ID, Policy: "default-on", GrantPermissions: Grants{List: e.RequestedPermissions}, AllowUnsigned: o.AllowUnsignedCore})
	}
	return out, nil
}

func sorted(s []string) []string { s = slices.Clone(s); sort.Strings(s); return s }

func missing(want, have []string) []string {
	var m []string
	for _, w := range want {
		if !slices.Contains(have, w) {
			m = append(m, w)
		}
	}
	return sorted(m)
}

func (c *Client) planExtension(ctx context.Context, e Extension, cur extView, o Options) (Step, []string, error) {
	installed := cur.ID != ""
	var requested []string
	version := cur.Version
	if installed {
		requested = cur.RequestedPermissions
	} else {
		var page struct{ Items []storeEntry }
		if err := c.Do(ctx, "GET", "/v1/store/extensions", url.Values{"q": {e.ID}, "limit": {"200"}}, nil, &page); err != nil {
			return Step{}, nil, err
		}
		var found *storeEntry
		for i := range page.Items {
			if page.Items[i].ID == e.ID {
				found = &page.Items[i]
			}
		}
		if found == nil {
			return Step{}, nil, errors.New("not found in the store (is it in the server's extensions directory or a configured registry?)")
		}
		requested, version = found.RequestedPermissions, found.LatestVersion
	}
	if e.Version != "" && e.Version != version {
		if installed {
			return Step{}, nil, fmt.Errorf("version %s is installed but the file asks for %s; use the update flow (stage and approve an update), provisioning does not change versions", version, e.Version)
		}
		return Step{}, nil, fmt.Errorf("the store offers version %s, the file asks for %s", version, e.Version)
	}
	var want []string
	switch {
	case e.GrantPermissions.All:
		if !o.AllowAllRequested {
			return Step{}, nil, errors.New("grantPermissions: all-requested needs the --allow-all-requested flag (it grants everything the extension asks for, including permissions added by a later version); list the permissions to pin them")
		}
		want = sorted(requested)
	default:
		want = sorted(e.GrantPermissions.List)
		if bad := missing(want, requested); len(bad) > 0 {
			return Step{}, nil, fmt.Errorf("grantPermissions lists %s, which the extension does not request (it requests: %s)", strings.Join(bad, ", "), orNone(requested))
		}
	}
	// The server only lets an extension out of "blocked" when every requested permission is granted, so a narrower grant is refused
	// here, with the missing names, instead of half way through applying.
	if e.Policy != "blocked" {
		if miss := missing(requested, want); len(miss) > 0 {
			return Step{}, nil, fmt.Errorf("policy %s needs every requested permission to be granted but the file leaves out %s; add them, or set policy blocked", e.Policy, strings.Join(miss, ", "))
		}
	}
	var warns []string
	if installed {
		if extra := missing(cur.GrantedPermissions, want); len(extra) > 0 {
			warns = append(warns, fmt.Sprintf("extension %s: %s granted on the server but not in the file; the API cannot revoke grants (uninstall and reinstall to narrow them)", e.ID, strings.Join(extra, ", ")))
		}
	}
	needGrant := missing(want, cur.GrantedPermissions)
	policyOff := !installed || cur.Policy != e.Policy
	id := e.ID
	if installed && !policyOff && len(needGrant) == 0 {
		return Step{Kind: "extension", Target: id, Summary: fmt.Sprintf("up to date (version %s, policy %s)", cur.Version, cur.Policy)}, warns, nil
	}
	var parts []string
	if !installed {
		parts = append(parts, "install "+version)
	}
	if len(needGrant) > 0 {
		parts = append(parts, "grant "+strings.Join(needGrant, ", "))
	}
	if policyOff {
		from := ""
		if installed {
			from = cur.Policy + " -> "
		}
		parts = append(parts, "policy "+from+e.Policy)
	}
	return Step{Kind: "extension", Target: id, Summary: strings.Join(parts, "; "), Change: true, run: func(ctx context.Context, c *Client) error {
		if !installed {
			body := map[string]any{"id": id, "allowUnsigned": e.AllowUnsigned}
			if e.Version != "" {
				body["version"] = e.Version
			}
			if err := c.Do(ctx, "POST", "/v1/extensions", nil, body, nil); err != nil {
				return err
			}
		}
		patch := map[string]any{"policy": e.Policy}
		if len(needGrant) > 0 {
			patch["grantPermissions"] = needGrant
		}
		if e.Policy == "blocked" && len(needGrant) == 0 && !installed {
			return nil // installed blocked is exactly the wanted state
		}
		return c.Do(ctx, "PATCH", "/v1/extensions/"+url.PathEscape(id), nil, patch, nil)
	}}, warns, nil
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(sorted(s), ", ")
}

// subset reports whether every key of want is present in have with an equal value (server defaults in have are ignored).
func subset(want, have map[string]any) bool {
	for k, w := range want {
		h, ok := have[k]
		if !ok {
			return false
		}
		if !jsonEqual(w, h) {
			return false
		}
	}
	return true
}

func jsonEqual(a, b any) bool {
	am, aok := toMap(a)
	bm, bok := toMap(b)
	if aok && bok {
		return subset(am, bm)
	}
	if af, ok := num(a); ok {
		if bf, ok := num(b); ok {
			return af == bf
		}
	}
	return reflect.DeepEqual(a, b)
}

func toMap(v any) (map[string]any, bool) {
	switch m := v.(type) {
	case map[string]any:
		return m, true
	case map[any]any:
		out := map[string]any{}
		for k, x := range m {
			out[fmt.Sprint(k)] = x
		}
		return out, true
	}
	return nil, false
}

func num(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

func resolveRefs(refs map[string]Ref) (map[string]string, error) {
	out := map[string]string{}
	var errs []string
	names := make([]string, 0, len(refs))
	for k := range refs {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		v, err := refs[k].Resolve()
		if err != nil {
			errs = append(errs, fmt.Sprintf("secret %q (%s): %v", k, refs[k], err))
			continue
		}
		out[k] = v
	}
	if len(errs) > 0 {
		return nil, errors.New(strings.Join(errs, "; "))
	}
	return out, nil
}

func planDatasource(d Datasource, cur dsView, o Options) (Step, error) {
	name := d.Name
	refNames := func() string {
		n := make([]string, 0, len(d.SecretRef))
		for k := range d.SecretRef {
			n = append(n, k)
		}
		return strings.Join(sorted(n), ", ")
	}
	if cur.ID == "" {
		secrets, err := resolveRefs(d.SecretRef) // fail now, in dry-run too, when a reference does not resolve
		if err != nil {
			return Step{}, err
		}
		sum := "create " + d.Type
		if len(secrets) > 0 {
			sum += " with secrets " + refNames()
		}
		return Step{Kind: "datasource", Target: name, Summary: sum, Change: true, run: func(ctx context.Context, c *Client) error {
			body := map[string]any{"name": name, "type": d.Type, "config": nz(d.Config), "default": d.Default}
			if len(secrets) > 0 {
				body["secrets"] = secrets
			}
			return c.Do(ctx, "POST", "/v1/datasources", nil, body, nil)
		}}, nil
	}
	if cur.Type != d.Type {
		return Step{}, fmt.Errorf("exists with type %s but the file says %s; a type cannot change, delete it or use another name", cur.Type, d.Type)
	}
	cfgDiffers := !subset(nz(d.Config), nz(cur.Config))
	defDiffers := d.Default && !cur.Default
	if !cfgDiffers && !defDiffers && !(o.RotateSecrets && len(d.SecretRef) > 0) {
		return Step{Kind: "datasource", Target: name, Summary: "up to date"}, nil
	}
	var secrets map[string]string
	var parts []string
	if cfgDiffers || o.RotateSecrets {
		var err error
		if secrets, err = resolveRefs(d.SecretRef); err != nil {
			return Step{}, err
		}
	}
	body := map[string]any{}
	if cfgDiffers {
		parts = append(parts, "update config")
		body["config"] = nz(d.Config)
		if len(secrets) > 0 {
			parts = append(parts, "re-send secrets "+refNames()+" (the server drops credentials when the connection target changes)")
		}
	} else if o.RotateSecrets && len(secrets) > 0 {
		parts = append(parts, "rotate secrets "+refNames())
	}
	if len(secrets) > 0 {
		body["secrets"] = secrets
	}
	if defDiffers {
		parts = append(parts, "make default")
		body["default"] = true
	}
	id := cur.ID
	return Step{Kind: "datasource", Target: name, Summary: strings.Join(parts, "; "), Change: true, run: func(ctx context.Context, c *Client) error {
		return c.Do(ctx, "PATCH", "/v1/datasources/"+url.PathEscape(id), nil, body, nil)
	}}, nil
}

func nz(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// Apply runs the changing steps in order and stops at the first failure. Steps that already match are skipped.
func (p *Plan) Apply(ctx context.Context, c *Client, progress func(Step)) error {
	for _, s := range p.Steps {
		if !s.Change {
			continue
		}
		if err := s.run(ctx, c); err != nil {
			return fmt.Errorf("%s %s: %w", s.Kind, s.Target, err)
		}
		if progress != nil {
			progress(s)
		}
	}
	return nil
}
