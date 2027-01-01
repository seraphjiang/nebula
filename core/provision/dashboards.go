package provision

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"nebula.dev/nebula/core/server/dashformat"
	"nebula.dev/nebula/core/server/extkv"
	"nebula.dev/nebula/core/server/redact"
)

// Dashboards (G7.1). An entry of `dashboards:` is the Nebula dashboard document (schema version 2, docs/adr/0012-dashboard-format.md) written inline, or
// `{file: path}` pointing at a JSON export (a bare dashboard or the `nebula.dashboard` envelope). Every entry is checked offline by the strict
// write-path validator (core/server/dashformat) when the file is read, before the server is contacted. The documents are written as workspace
// documents (scope tenant) of the Dashboards extension through the public storage API, with the rights of the token; there is no other way in.
const (
	// dashboardsExt and dashboardsScope say where a provisioned dashboard lives: the managed key dashboards:<id> of the Dashboards extension, as a
	// workspace document (everyone reads, admins change), because the token of a provisioning run belongs to no person whose private space it could be.
	dashboardsScope = "tenant"
	dashboardsKey   = "dashboards:"

	// ModeAllOrNone (the default) refuses the whole file when one dashboard entry is invalid, and plans nothing when the server would refuse one.
	ModeAllOrNone = "all-or-none"
	// ModePerEntry skips an invalid entry (it is reported and the run exits 1) and applies the others.
	ModePerEntry = "per-entry"

	maxDashboards = 500
	maxShownPaths = 12
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,80}$`)

// DashboardEntry is one element of `dashboards:`.
type DashboardEntry struct {
	// File names a JSON export, relative to the directory of the provisioning file. Empty for an inline document.
	File string
	// Doc is the inline document as JSON.
	Doc  []byte
	Line int
	err  error // a problem found while decoding the entry; reported with the others by resolve
}

// Dashboard is a validated entry: the bare dashboard object, canonical JSON.
type Dashboard struct {
	ID     string
	Label  string // where it came from, for messages: dashboards[2]
	Raw    []byte
	Parsed any
}

// DashboardIssue is an entry that was refused, with what is wrong. It never contains a value of the document.
type DashboardIssue struct {
	Target   string
	Problems []string
}

func (i DashboardIssue) String() string { return i.Target + ": " + strings.Join(i.Problems, "; ") }

func (e *DashboardEntry) UnmarshalYAML(n *yaml.Node) error {
	e.Line = n.Line
	if n.Kind != yaml.MappingNode {
		e.err = errors.New("an entry must be a dashboard document (a mapping) or {file: path}")
		return nil
	}
	if depth(n) > dashformat.MaxDepth+2 {
		e.err = fmt.Errorf("nesting is deeper than %d levels", dashformat.MaxDepth)
		return nil
	}
	if len(n.Content) == 2 && n.Content[0].Value == "file" && n.Content[1].Kind == yaml.ScalarNode {
		e.File = n.Content[1].Value
		if e.File == "" {
			e.err = errors.New("file is empty")
		}
		return nil
	}
	var v any
	if err := n.Decode(&v); err != nil {
		e.err = errors.New("the entry is not a plain document (duplicate keys or an unsupported YAML construct)")
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		e.err = errors.New("the entry cannot be written as JSON (keys must be strings)")
		return nil
	}
	e.Doc = b
	return nil
}

func depth(n *yaml.Node) int {
	d := 0
	for _, c := range n.Content {
		if x := depth(c); x > d {
			d = x
		}
	}
	return d + 1
}

// resolve reads the files, validates every entry and finds duplicates. It returns the valid dashboards and one issue per refused entry.
func resolveDashboards(entries []DashboardEntry, dir string) ([]Dashboard, []DashboardIssue) {
	var out []Dashboard
	var issues []DashboardIssue
	if len(entries) > maxDashboards {
		return nil, []DashboardIssue{{"dashboards", []string{fmt.Sprintf("at most %d dashboards in one file", maxDashboards)}}}
	}
	seen := map[string]string{}
	for i, e := range entries {
		label := fmt.Sprintf("dashboards[%d]", i)
		bad := func(ps ...string) { issues = append(issues, DashboardIssue{label, ps}) }
		if e.err != nil {
			bad(e.err.Error())
			continue
		}
		raw := e.Doc
		if e.File != "" {
			var err error
			if raw, err = readDashboardFile(dir, e.File); err != nil {
				bad("file: " + err.Error())
				continue
			}
			label += " (" + shownName(e.File) + ")"
		}
		label = withID(label, raw)
		if ps := dashformat.Validate(raw); len(ps) > 0 {
			var lines []string
			for _, p := range ps {
				lines = append(lines, p.String())
			}
			issues = append(issues, DashboardIssue{label, lines})
			continue
		}
		d, err := canonical(raw)
		if err != nil {
			bad(err.Error())
			continue
		}
		d.Label = label
		if !idPattern.MatchString(d.ID) { // the schema checks it; this guards the key built from it
			bad("id: is not a valid dashboard id")
			continue
		}
		if prev, dup := seen[d.ID]; dup {
			bad(fmt.Sprintf("id: is already used by %s", prev))
			continue
		}
		seen[d.ID] = label
		out = append(out, d)
	}
	return out, issues
}

func readDashboardFile(dir, name string) ([]byte, error) {
	if dir == "" {
		return nil, errors.New("a file reference needs the provisioning file to be read from a path")
	}
	if !filepath.IsLocal(name) {
		return nil, errors.New("the path must be relative to the provisioning file and stay inside its directory")
	}
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return nil, fmt.Errorf("cannot read %s: %v", shownName(name), err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, dashformat.MaxDocBytes+1))
	if err != nil {
		return nil, errors.New("cannot read the file")
	}
	return b, nil // dashformat.Validate refuses one that is too large
}

// canonical returns the bare dashboard of a validated document with its keys in a fixed order (numbers keep their text).
func canonical(raw []byte) (Dashboard, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var top map[string]any
	if err := dec.Decode(&top); err != nil {
		return Dashboard{}, errors.New("the document is not a JSON object")
	}
	if d, ok := top["dashboard"].(map[string]any); ok {
		top = d
	}
	id, _ := top["id"].(string)
	b, err := json.Marshal(top)
	if err != nil {
		return Dashboard{}, errors.New("the document cannot be written as JSON")
	}
	return Dashboard{ID: id, Raw: b, Parsed: top}, nil
}

func shownName(s string) string { return dashformat.Shown(s, 40) } // R176-04

type storedItem struct {
	Value json.RawMessage `json:"value"`
}

// dashboardsExt is the extension that owns the managed key prefix. Core never names an extension id (tests/vanilla/guard.test.mjs): it asks the
// one table that knows, in core/server/extkv.
func dashboardsExt() string {
	ext, _ := extkv.ManagedExtFor(dashboardsKey)
	return ext
}

func dashPath(id string) string {
	return "/v1/ext-storage/" + dashboardsExt() + "/" + dashboardsScope + "/" + url.PathEscape(dashboardsKey+id)
}

// planDashboard compares one dashboard with the server. The server is asked (GET) what is stored, and for a change the write is rehearsed with
// dryRun, so a refusal (a document the token may not change, a full store) is found while planning, before anything is written.
func (c *Client) planDashboard(ctx context.Context, d Dashboard) (Step, error) {
	if dashboardsExt() == "" {
		return Step{}, errors.New("this build has no managed dashboard storage to write to")
	}
	var cur storedItem
	err := c.Do(ctx, "GET", dashPath(d.ID), nil, nil, &cur)
	var ae *APIError
	exists := true
	if errors.As(err, &ae) && ae.Status == 404 {
		exists, err = false, nil
	}
	if err != nil {
		return Step{}, err
	}
	n := panelCount(d.Parsed)
	var summary string
	if !exists {
		summary = fmt.Sprintf("create (%d panel%s)", n, plural(n))
	} else {
		have, derr := decodeDoc(cur.Value)
		if derr == nil {
			ps := diffDoc(have, d.Parsed)
			if len(ps) == 0 {
				if c.workspaceCanRead(ctx, d.ID) {
					return Step{Kind: "dashboard", Target: d.ID, Summary: "up to date"}, nil
				}
				summary = "sharing: give the workspace read access back" // R180-03: the content is the file's but the sharing was changed
			} else {
				summary = "update: " + strings.Join(limitPaths(ps), ", ")
			}
		} else {
			summary = "update: the stored document is not readable, replace it"
		}
	}
	body := map[string]any{"value": json.RawMessage(d.Raw)}
	if err := c.Do(ctx, "PUT", dashPath(d.ID), url.Values{"dryRun": {"true"}}, body, nil); err != nil {
		return Step{}, fmt.Errorf("the server would refuse the write: %w", err)
	}
	return Step{Kind: "dashboard", Target: d.ID, Summary: summary, Change: true, run: func(ctx context.Context, c *Client) error {
		return c.Do(ctx, "PUT", dashPath(d.ID), nil, body, nil)
	}}, nil
}

// workspaceCanRead reports whether the workspace still holds a grant on a stored dashboard. A provisioned dashboard is shared with the workspace
// and nothing in the file says otherwise, so a missing grant is a difference to put right (R180-03). When the access cannot be read, the answer is
// "yes": the plan does not invent a change it cannot check.
func (c *Client) workspaceCanRead(ctx context.Context, id string) bool {
	typ, ok := extkv.ManagedTypeFor(dashboardsKey)
	if !ok {
		return true
	}
	var a struct {
		Mine   []string `json:"mine"`
		Grants []struct {
			Kind string `json:"kind"`
		} `json:"grants"`
	}
	if err := c.Do(ctx, "GET", "/v1/resources/"+typ+"/"+url.PathEscape(dashboardsKey+id)+"/access", nil, nil, &a); err != nil {
		return true
	}
	mayShare := false
	for _, x := range a.Mine {
		mayShare = mayShare || x == "share"
	}
	if !mayShare {
		return true // the list of grants is shown only to someone who may share: without it nothing is known
	}
	for _, g := range a.Grants {
		if g.Kind == "everyone" {
			return true
		}
	}
	return false
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func panelCount(v any) int {
	m, _ := v.(map[string]any)
	p, _ := m["panels"].([]any)
	return len(p)
}

func decodeDoc(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("not an object")
	}
	return m, nil
}

// diffDoc lists the places where the stored document differs from the wanted one, ignoring the top level updatedAt (the editor sets it on every
// save and a file that does not carry it must not look different). It names paths only, never values: a query can hold a credential.
func diffDoc(have, want any) []string {
	var out []string
	diffAt("", have, want, true, &out)
	sort.Strings(out)
	return out
}

func diffAt(path string, have, want any, top bool, out *[]string) {
	hm, hok := have.(map[string]any)
	wm, wok := want.(map[string]any)
	if hok && wok {
		keys := map[string]bool{}
		for k := range hm {
			keys[k] = true
		}
		for k := range wm {
			keys[k] = true
		}
		for k := range keys {
			if top && k == "updatedAt" {
				continue
			}
			p := join(path, k)
			h, inH := hm[k]
			w, inW := wm[k]
			switch {
			case !inH:
				*out = append(*out, "added "+p)
			case !inW:
				*out = append(*out, "removed "+p)
			default:
				diffAt(p, h, w, false, out)
			}
		}
		return
	}
	ha, hok := have.([]any)
	wa, wok := want.([]any)
	if hok && wok {
		for i := 0; i < len(ha) || i < len(wa); i++ {
			p := fmt.Sprintf("%s[%d]", path, i)
			switch {
			case i >= len(ha):
				*out = append(*out, "added "+p)
			case i >= len(wa):
				*out = append(*out, "removed "+p)
			default:
				diffAt(p, ha[i], wa[i], false, out)
			}
		}
		return
	}
	if !scalarEqual(have, want) {
		*out = append(*out, "changed "+path)
	}
}

func scalarEqual(a, b any) bool {
	an, aok := a.(json.Number)
	bn, bok := b.(json.Number)
	if aok && bok {
		af, e1 := an.Float64()
		bf, e2 := bn.Float64()
		return e1 == nil && e2 == nil && af == bf
	}
	return reflect.DeepEqual(a, b)
}

func join(path, k string) string {
	k = shownName(k)
	if path == "" {
		return k
	}
	return path + "." + k
}

func limitPaths(ps []string) []string {
	if len(ps) <= maxShownPaths {
		return ps
	}
	return append(ps[:maxShownPaths:maxShownPaths], fmt.Sprintf("and %d more", len(ps)-maxShownPaths))
}

// withID adds the dashboard's id to a label when the document has a plain one,
// so a problem names the dashboard and not only its place in the file. Only an
// id of the safe id form is echoed; anything else keeps the position alone.
// echoableID reports whether a dashboard id may be named in an error: the safe id form, and not the shape of a credential (AKIA..., ghp_...,
// a long hex run), because the text goes to CI logs (R178-02). The id of a dashboard is a name; a file that carries a key there is not echoed.
func echoableID(id string) bool {
	if !idPattern.MatchString(id) || redact.Credentials(id) != id {
		return false
	}
	run := 0
	for _, r := range id {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') {
			if run++; run >= 32 {
				return false
			}
		} else {
			run = 0
		}
	}
	return !regexp.MustCompile(`^(AKIA|ASIA|ghp_|gho_|ghs_|github_pat_|glpat-|xox[abp]-|sk-|eyJ)`).MatchString(id)
}

func withID(label string, raw []byte) string {
	var probe struct {
		ID        any `json:"id"`
		Dashboard *struct {
			ID any `json:"id"`
		} `json:"dashboard"`
	}
	if json.Unmarshal(raw, &probe) != nil {
		return label
	}
	v := probe.ID
	if probe.Dashboard != nil {
		v = probe.Dashboard.ID
	}
	if id, ok := v.(string); ok && echoableID(id) {
		return label + " id " + id
	}
	return label
}
