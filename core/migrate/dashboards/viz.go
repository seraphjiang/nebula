package dashboards

import (
	"fmt"
	"regexp"
	"sort"
)

// X28.8: source visualization types map to registered type ids through the aliases of the registry. The server hands the
// resolver in (ImportRequest.Viz, built from GET /v1/visualizations: ids and aliases of every pack that is not blocked).
// Without one (tests, the CLI) DefaultVizAliases is used; it lists the aliases of the wave 1 packs and a test keeps it equal
// to their manifests, so it never drifts.

// DefaultVizAliases is the alias to type id table of the wave 1 packs (nebula.viz-basic, nebula.viz-text, nebula.viz-controls).
var DefaultVizAliases = map[string]string{
	"osd:line": "nebula.viz.timeseries", "osd:area": "nebula.viz.timeseries", "grafana:timeseries": "nebula.viz.timeseries",
	"osd:histogram": "nebula.viz.bar", "osd:horizontal_bar": "nebula.viz.bar", "grafana:barchart": "nebula.viz.bar",
	"osd:pie": "nebula.viz.pie", "grafana:piechart": "nebula.viz.pie",
	"osd:metric": "nebula.viz.stat", "grafana:stat": "nebula.viz.stat",
	"osd:gauge": "nebula.viz.gauge", "grafana:gauge": "nebula.viz.gauge",
	"osd:goal":  "nebula.viz.goal",
	"osd:table": "nebula.viz.table", "grafana:table": "nebula.viz.table",
	"osd:heatmap": "nebula.viz.heatmap", "grafana:heatmap": "nebula.viz.heatmap",
	"osd:markdown": "nebula.viz.markdown", "grafana:text": "nebula.viz.markdown",
	"osd:tagcloud":          "nebula.viz.tagcloud",
	"osd:input_control_vis": "nebula.viz.controls", "grafana:variable": "nebula.viz.controls",
}

var typeIDRe = regexp.MustCompile(`^nebula\.viz\.[a-z0-9-]+$`)

// defaultResolve answers from DefaultVizAliases; a registered type id answers itself.
func defaultResolve(alias string) (string, bool) {
	if id, ok := DefaultVizAliases[alias]; ok {
		return id, true
	}
	for _, id := range DefaultVizAliases {
		if id == alias {
			return id, true
		}
	}
	return "", false
}

// ResolveViz maps a source alias (osd:pie, grafana:piechart) or a type id to a registered type id.
func (s *Session) ResolveViz(alias string) (string, bool) {
	if s.Req.Viz != nil {
		return s.Req.Viz(alias)
	}
	return defaultResolve(alias)
}

// SetViz decides the visualization of a panel. alias is the source type in the registry's alias namespace
// ("osd:pie", "grafana:piechart"); opts are options of the mapped type and are kept only when the type is resolved
// (a placeholder has no schema to validate them against). When no pack knows the alias the panel becomes a placeholder:
// Viz is the alias itself and a note tells the person which type to install. Returns the notes to add to the panel.
func (s *Session) SetViz(p *Panel, alias string, opts map[string]any) []string {
	if id, ok := s.ResolveViz(alias); ok {
		p.Viz = id
		if o := filterOptions(id, opts); len(o) > 0 {
			p.Options = o
		}
		return nil
	}
	p.Viz = alias
	return []string{fmt.Sprintf("no installed visualization pack provides %q: the panel keeps its query and shows the data as a table until you install a pack that offers this type (Extensions, search %q)", alias, alias)}
}

// optionKeys are the source settings a type's options schema accepts (additionalProperties is false there), so only
// these are carried over when a source panel carries unit, min or max. Other settings stay in migration notes.
var optionKeys = map[string][]string{
	"nebula.viz.timeseries": {"unit", "min", "max"}, "nebula.viz.gauge": {"unit", "min", "max"}, "nebula.viz.stat": {"unit"},
	"nebula.viz.bar": {"unit"}, "nebula.viz.pie": {"unit"}, "nebula.viz.heatmap": {"unit", "min", "max"},
}

// MergeOptions overlays source settings (unit, min, max, ...) on options the importer chose; SetViz drops the keys the
// resolved type does not accept.
func MergeOptions(base, extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		if _, set := out[k]; !set {
			out[k] = v
		}
	}
	return out
}

func filterOptions(id string, opts map[string]any) map[string]any {
	allowed := map[string]bool{}
	for _, k := range optionKeys[id] {
		allowed[k] = true
	}
	// options chosen by the importer itself (orientation, donut, text, mode, style) are always valid for the wave 1 type they are made for
	out := map[string]any{}
	for k, v := range opts {
		switch k {
		case "unit", "min", "max":
			if allowed[k] {
				out[k] = v
			}
		case "decimals", "legendFormat":
		default:
			out[k] = v
		}
	}
	return out
}

// requiresOf lists the distinct viz types of the panels, sorted: the dashboard's requires.
func requiresOf(ps []Panel) []Requirement {
	seen := map[string]bool{}
	out := []Requirement{}
	for _, p := range ps {
		if p.Viz != "" && !seen[p.Viz] {
			seen[p.Viz] = true
			out = append(out, Requirement{ID: p.Viz})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

var htmlTag = regexp.MustCompile(`(?s)<[^>]*>`)

// SafeMarkdown removes raw HTML from imported markdown (the markdown panel renders no HTML, an import must not smuggle any in).
func SafeMarkdown(text string) (string, bool) {
	out := htmlTag.ReplaceAllString(text, "")
	return out, out != text
}
