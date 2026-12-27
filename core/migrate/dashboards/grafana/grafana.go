// Package grafana imports Grafana dashboard JSON (the export of a dashboard, with or without the "share
// externally" inputs, a {"dashboard": ...} wrapper, or an array of dashboards). Panels: timeseries (and the legacy
// graph), stat (singlestat, gauge, bargauge), table, barchart, logs and heatmap. Targets for Prometheus,
// ClickHouse and OpenSearch/Elasticsearch datasources are translated through the translator seam. Template
// variables are carried over as data; their $references stay in the query text (Nebula dashboards do not expand
// variables yet) and each such query is reported as converted with warnings.
package grafana

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/dashboards"
)

func init() { _ = migrate.Default.RegisterImporter("builtin", Importer{}) }

type Importer struct{}

func (Importer) Info() migrate.ImporterInfo {
	return migrate.ImporterInfo{ID: "grafana", Label: "Grafana dashboard JSON", Format: "grafana"}
}

type obj = map[string]any

func (Importer) Import(ctx context.Context, req migrate.ImportRequest) (migrate.ImportResult, error) {
	var root any
	dec := json.NewDecoder(strings.NewReader(string(req.Content)))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return migrate.ImportResult{}, fmt.Errorf("grafana: not valid JSON: %w", err)
	}
	var docs []obj
	switch t := root.(type) {
	case obj:
		if d, ok := t["dashboard"].(obj); ok {
			t = mergeInputs(d, t)
		}
		docs = append(docs, t)
	case []any:
		for _, x := range t {
			if o, ok := x.(obj); ok {
				if d, ok := o["dashboard"].(obj); ok {
					o = mergeInputs(d, o)
				}
				docs = append(docs, o)
			}
		}
	}
	if len(docs) == 0 {
		return migrate.ImportResult{}, fmt.Errorf("grafana: no dashboard found")
	}
	res := migrate.ImportResult{}
	for _, d := range docs {
		res.Dashboards = append(res.Dashboards, convert(ctx, req, &res.Report, d))
	}
	return res, nil
}

func mergeInputs(d, wrapper obj) obj {
	if in, ok := wrapper["__inputs"]; ok {
		if _, has := d["__inputs"]; !has {
			d["__inputs"] = in
		}
	}
	return d
}

func str(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		return fmt.Sprint(t)
	}
	return ""
}
func num(v any) int {
	if n, ok := v.(json.Number); ok {
		f, _ := n.Float64()
		return int(f)
	}
	return 0
}
func arr(v any) []any { a, _ := v.([]any); return a }
func mp(v any) obj    { o, _ := v.(obj); return o }

// dsInfo resolves a datasource reference to a Nebula kind and a name.
type dsInfo struct{ kind, name, source string }

type conv struct {
	s      *dashboards.Session
	inputs map[string]string // __inputs name -> plugin id
	vars   map[string]string // datasource variable name -> plugin type
	dashDS any
}

func kindOf(plugin string) string {
	p := strings.ToLower(plugin)
	switch {
	case p == "prometheus" || strings.Contains(p, "prometheus") || strings.Contains(p, "mimir") || strings.Contains(p, "cortex") || strings.Contains(p, "thanos"):
		return "prometheus"
	case strings.Contains(p, "clickhouse"):
		return "clickhouse"
	case strings.Contains(p, "opensearch") || strings.Contains(p, "elasticsearch"):
		return "opensearch"
	}
	return ""
}

var varRef = regexp.MustCompile(`^\$\{?([A-Za-z0-9_]+)\}?$`)

func (c *conv) resolve(ds any) dsInfo {
	switch t := ds.(type) {
	case string:
		if m := varRef.FindStringSubmatch(t); m != nil {
			if p, ok := c.vars[m[1]]; ok {
				return dsInfo{kindOf(p), m[1], p}
			}
			if p, ok := c.inputs[m[1]]; ok {
				return dsInfo{kindOf(p), m[1], p}
			}
			return dsInfo{"", m[1], ""}
		}
		if p, ok := c.inputs[t]; ok {
			return dsInfo{kindOf(p), t, p}
		}
		return dsInfo{kindOf(t), t, t} // a datasource name such as "Prometheus"
	case obj:
		typ, uid := str(t["type"]), str(t["uid"])
		name := uid
		if name == "" {
			name = typ
		}
		if m := varRef.FindStringSubmatch(uid); m != nil {
			if p, ok := c.vars[m[1]]; ok && typ == "" {
				typ = p
			}
			name = m[1]
		}
		return dsInfo{kindOf(typ), name, typ}
	}
	return dsInfo{}
}

func convert(ctx context.Context, req migrate.ImportRequest, rep *migrate.Report, d obj) json.RawMessage {
	title := str(d["title"])
	s := dashboards.NewSession(ctx, req, rep, "grafana", title, str(d["uid"]))
	c := &conv{s: s, inputs: map[string]string{}, vars: map[string]string{}, dashDS: d["datasource"]}
	s.Dash.Description = str(d["description"])
	for _, t := range arr(d["tags"]) {
		if x := str(t); x != "" {
			s.Dash.Tags = append(s.Dash.Tags, x)
		}
	}
	if tm := mp(d["time"]); tm != nil {
		if f, t := str(tm["from"]), str(tm["to"]); f != "" && t != "" {
			s.Dash.TimeRange = dashboards.Range{From: f, To: t}
		}
	}
	for _, in := range arr(d["__inputs"]) {
		o := mp(in)
		if str(o["type"]) == "datasource" {
			c.inputs[str(o["name"])] = str(o["pluginId"])
		}
	}
	for _, v := range arr(mp(d["templating"])["list"]) {
		o := mp(v)
		name := str(o["name"])
		if name == "" {
			continue
		}
		typ := str(o["type"])
		vr := dashboards.Variable{Name: name, Label: str(o["label"]), Type: typ, Multi: o["multi"] == true}
		switch q := o["query"].(type) {
		case string:
			vr.Query = q
		case obj:
			vr.Query = str(q["query"])
		}
		if typ == "datasource" {
			c.vars[name] = str(o["query"])
		}
		if cur := mp(o["current"]); cur != nil {
			vr.Default = str(cur["value"])
			if vr.Default == "" {
				if a := arr(cur["value"]); len(a) > 0 {
					vr.Default = str(a[0])
				}
			}
		}
		for _, op := range arr(o["options"]) {
			if v := str(mp(op)["value"]); v != "" {
				vr.Options = append(vr.Options, v)
			}
		}
		s.Dash.Variables = append(s.Dash.Variables, vr)
	}
	var panels []obj
	var flatten func(list []any)
	flatten = func(list []any) {
		for _, p := range list {
			o := mp(p)
			if o == nil {
				continue
			}
			if str(o["type"]) == "row" {
				flatten(arr(o["panels"])) // a collapsed row keeps its panels inside
				continue
			}
			panels = append(panels, o)
		}
	}
	flatten(arr(d["panels"]))
	legacy := arr(d["rows"]) // schemaVersion < 16
	for _, r := range legacy {
		flatten(arr(mp(r)["panels"]))
	}
	for i, p := range panels {
		c.panel(i, p, len(legacy) > 0)
	}
	if len(s.Dash.Variables) > 0 {
		rep.Add("dashboard:"+s.Dash.Name+"/variables", migrate.StatusApproximate, fmt.Sprintf("%d template variables are carried over as data; Nebula dashboards do not expand them yet", len(s.Dash.Variables)))
	}
	return s.Finish()
}

// vizFor maps a Grafana panel type to an alias of the registry's namespace (grafana:piechart); the session resolves it to a
// registered type id. Types without an equal keep their own alias, so the panel becomes a placeholder that names what to install.
func vizFor(t string) (alias string, opts map[string]any, notes []string) {
	switch t {
	case "timeseries", "graph", "trend":
		return "grafana:timeseries", nil, nil
	case "stat", "singlestat":
		return "grafana:stat", nil, nil
	case "gauge":
		return "grafana:gauge", nil, nil
	case "bargauge":
		return "grafana:gauge", map[string]any{"style": "half"}, []string{"bar gauge is shown as a gauge"}
	case "table", "table-old":
		return "grafana:table", nil, nil
	case "barchart":
		return "grafana:barchart", nil, nil
	case "piechart":
		return "grafana:piechart", nil, nil
	case "logs":
		return "grafana:table", nil, []string{"logs panel is shown as a table"}
	case "heatmap":
		return "grafana:heatmap", nil, nil
	}
	return "grafana:" + t, nil, nil
}

var (
	rateInt   = regexp.MustCompile(`\$\{?__rate_interval\}?`)
	intervalM = regexp.MustCompile(`\$\{?__interval\}?|\$__interval_ms`)
	rangeM    = regexp.MustCompile(`\$\{?__range\}?`)
	rangeVar  = regexp.MustCompile(`\[\s*\$\{?[A-Za-z0-9_:]+\}?\s*(:\s*(\$\{?[A-Za-z0-9_:]+\}?)?)?\s*\]`)
	anyVar    = regexp.MustCompile(`\$\{?[A-Za-z_][A-Za-z0-9_]*\}?|\[\[[A-Za-z0-9_]+\]\]`)
)

func promMacros(q string) (string, []string) {
	var notes []string
	n := q
	if rateInt.MatchString(n) {
		n = rateInt.ReplaceAllString(n, "5m")
		notes = append(notes, "$__rate_interval is replaced by 5m")
	}
	if intervalM.MatchString(n) {
		n = intervalM.ReplaceAllString(n, "1m")
		notes = append(notes, "$__interval is replaced by 1m")
	}
	if rangeM.MatchString(n) {
		n = rangeM.ReplaceAllString(n, "1h")
		notes = append(notes, "$__range is replaced by 1h")
	}
	if rangeVar.MatchString(n) {
		n = rangeVar.ReplaceAllString(n, "[5m]")
		notes = append(notes, "a template variable used as a duration is replaced by 5m")
	}
	if anyVar.MatchString(n) {
		notes = append(notes, "template variables in the query text are not expanded by Nebula dashboards yet")
	}
	return n, notes
}

var (
	chTimeFilter = regexp.MustCompile(`\$__timeFilter\(\s*([^)]+?)\s*\)`)
	chInterval   = regexp.MustCompile(`\$__timeInterval\(\s*([^)]+?)\s*\)`)
)

func chMacros(q string) (string, []string) {
	var notes []string
	n := q
	if chTimeFilter.MatchString(n) {
		n = chTimeFilter.ReplaceAllString(n, "$1 >= {from:DateTime64(3)} AND $1 <= {to:DateTime64(3)}")
	}
	n = strings.NewReplacer("$__fromTime", "{from:DateTime64(3)}", "$__toTime", "{to:DateTime64(3)}", "${__fromTime}", "{from:DateTime64(3)}", "${__toTime}", "{to:DateTime64(3)}").Replace(n)
	if chInterval.MatchString(n) {
		n = chInterval.ReplaceAllString(n, "toStartOfInterval($1, INTERVAL 1 minute)")
		notes = append(notes, "$__timeInterval is replaced by a fixed 1 minute bucket")
	}
	if strings.Contains(n, "$__interval_s") {
		n = strings.ReplaceAll(n, "$__interval_s", "60")
		notes = append(notes, "$__interval_s is replaced by 60")
	}
	if anyVar.MatchString(strings.NewReplacer("{from:DateTime64(3)}", "", "{to:DateTime64(3)}", "").Replace(n)) {
		notes = append(notes, "template variables in the query text are not expanded by Nebula dashboards yet")
	}
	return n, notes
}

func relTime(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || strings.HasPrefix(v, "now") {
		return v
	}
	if m, _ := regexp.MatchString(`^\d+[smhdwMy]$`, v); m {
		return "now-" + v
	}
	return v
}

func (c *conv) panel(i int, p obj, legacy bool) {
	s := c.s
	typ := str(p["type"])
	title := str(p["title"])
	if title == "" {
		title = fmt.Sprintf("Panel %d", i+1)
	}
	if typ == "text" {
		if opt := mp(p["options"]); opt != nil && str(opt["content"]) != "" {
			// a text panel is a markdown panel (no query). Grafana text may be HTML: tags are removed, the markdown panel renders none.
			text, stripped := dashboards.SafeMarkdown(str(opt["content"]))
			tp := dashboards.Panel{Title: title, Description: str(p["description"]), Migration: &dashboards.PanelMigration{Source: "grafana", OriginalType: typ}}
			notes := s.SetViz(&tp, "grafana:text", map[string]any{"text": text})
			if stripped || str(opt["mode"]) == "html" {
				notes = append(notes, "raw HTML was removed from the text panel")
			}
			if gp := mp(p["gridPos"]); gp != nil && !legacy {
				tp.X, tp.Y, tp.W, tp.H = dashboards.Scale(num(gp["x"]), num(gp["y"]), num(gp["w"]), num(gp["h"]), 2, 2)
			} else {
				tp.X, tp.Y, tp.W, tp.H = dashboards.FlowLayout(len(s.Dash.Panels), 2)
			}
			s.AddPanel(tp, notes)
			return
		}
	}
	if typ == "news" || typ == "dashlist" || typ == "alertlist" || typ == "annolist" || typ == "welcome" || typ == "text" {
		s.Skip(title, typ, typ+" panels have no Nebula equivalent", "")
		return
	}
	if p["libraryPanel"] != nil {
		s.Skip(title, typ, "library panels are stored outside the dashboard; export them with the dashboard", "")
		return
	}
	alias, vopts, vnotes := vizFor(typ)
	var targets []obj
	for _, t := range arr(p["targets"]) {
		o := mp(t)
		if o != nil && o["hide"] != true {
			targets = append(targets, o)
		}
	}
	if len(targets) == 0 {
		s.Skip(title, typ, "the panel has no query", "")
		return
	}
	pds := c.resolve(p["datasource"])
	if pds.kind == "" && p["datasource"] == nil {
		pds = c.resolve(c.dashDS)
	}
	type result struct {
		query map[string]any
		lang  string
		orig  string
		notes []string
		ds    dsInfo
		err   string
	}
	run := func(t obj) result {
		ds := pds
		if tds := t["datasource"]; tds != nil {
			if x := c.resolve(tds); x.kind != "" || x.name != "" {
				ds = x
			}
		}
		if ds.kind == "" && (ds.source == "" || strings.Contains(strings.ToLower(ds.name), "mixed")) {
			ds.kind = inferKind(t) // an unknown or mixed datasource: decide from the shape of the target
		}
		r := result{ds: ds}
		switch ds.kind {
		case "prometheus":
			expr := str(t["expr"])
			r.orig, r.lang = expr, "promql"
			if expr == "" {
				r.err = "the target has no expression"
				return r
			}
			text, notes := promMacros(expr)
			tr := s.Translate("promql", "promql", text, s.Hints(nil))
			r.notes = append(notes, tr.Notes...)
			if !tr.OK {
				r.err = tr.Why
				return r
			}
			q := map[string]any{"type": "range", "expr": tr.Text}
			if t["instant"] == true && t["range"] != true {
				q["type"] = "instant"
			}
			if iv := str(t["interval"]); iv != "" && regexp.MustCompile(`^\d+(ms|s|m|h|d)$`).MatchString(iv) {
				q["step"] = iv
			}
			r.query = q
		case "clickhouse":
			sql := str(t["rawSql"])
			if sql == "" {
				sql = str(t["query"])
			}
			r.orig, r.lang = sql, "clickhouse"
			if strings.TrimSpace(sql) == "" {
				r.err = "the target uses the query builder and has no SQL text"
				return r
			}
			text, notes := chMacros(sql)
			tr := s.Translate("clickhouse", "sql", text, s.Hints(nil))
			r.notes = append(notes, tr.Notes...)
			if !tr.OK {
				r.err = tr.Why
				return r
			}
			r.query = map[string]any{"sql": tr.Text}
		case "opensearch":
			r = c.esTarget(t, ds)
		default:
			r.err = "the datasource type is not Prometheus, ClickHouse or OpenSearch/Elasticsearch"
		}
		return r
	}
	first := run(targets[0])
	if first.err != "" {
		s.Skip(title, typ, first.err, first.orig)
		return
	}
	notes := append(append([]string{}, vnotes...), first.notes...)
	var extra []map[string]any
	for _, t := range targets[1:] {
		r := run(t)
		if r.err == "" && r.ds.kind == first.ds.kind {
			extra = append(extra, r.query)
		} else if r.err != "" {
			notes = append(notes, "additional query not converted: "+r.err)
		}
	}
	if len(targets) > 1 {
		notes = append(notes, fmt.Sprintf("%d queries: the panel shows the first, the others are kept in migration.extraQueries", len(targets)))
	}
	panel := dashboards.Panel{Title: title, Description: str(p["description"]), DatasourceID: s.Datasource(first.ds.name, first.ds.kind, first.ds.source),
		Query: first.query, Migration: &dashboards.PanelMigration{Source: "grafana", OriginalType: typ, Language: first.lang, Original: first.orig, ExtraQueries: extra}}
	if gp := mp(p["gridPos"]); gp != nil && !legacy {
		panel.X, panel.Y, panel.W, panel.H = dashboards.Scale(num(gp["x"]), num(gp["y"]), num(gp["w"]), num(gp["h"]), 2, 2)
	} else {
		span := num(p["span"])
		per := 2
		if span > 0 && span <= 12 {
			per = 12 / span
		}
		panel.X, panel.Y, panel.W, panel.H = dashboards.FlowLayout(len(s.Dash.Panels), per)
	}
	if tf := str(p["timeFrom"]); tf != "" {
		panel.TimeRange = &dashboards.Range{From: relTime(tf), To: "now"}
	}
	opts := obj{}
	if fc := mp(mp(p["fieldConfig"])["defaults"]); fc != nil {
		for _, k := range []string{"unit", "min", "max", "decimals"} {
			if v, ok := fc[k]; ok {
				opts[k] = v
			}
		}
	}
	if lf := str(targets[0]["legendFormat"]); lf != "" {
		opts["legendFormat"] = lf
	}
	if lf := opts["legendFormat"]; lf != nil {
		notes = append(notes, fmt.Sprintf("the legend format %q is not applied", lf))
	}
	notes = append(notes, s.SetViz(&panel, alias, dashboards.MergeOptions(vopts, opts))...)
	s.AddPanel(panel, notes)
}

func inferKind(t obj) string {
	switch {
	case t["expr"] != nil:
		return "prometheus"
	case t["rawSql"] != nil:
		return "clickhouse"
	case t["bucketAggs"] != nil || t["metrics"] != nil || t["timeField"] != nil:
		return "opensearch"
	}
	return ""
}

func (c *conv) esTarget(t obj, ds dsInfo) (r struct {
	query map[string]any
	lang  string
	orig  string
	notes []string
	ds    dsInfo
	err   string
}) {
	s := c.s
	r.ds, r.lang = ds, "lucene"
	q := str(t["query"])
	r.orig = q
	index := s.Req.Options["hint.index"]
	var notes []string
	if index == "" {
		index = "otel-logs-*"
		notes = append(notes, "the index is not part of a Grafana dashboard: otel-logs-* is used, set the import option hint.index")
	}
	tf := str(t["timeField"])
	if tf == "" {
		tf = "@timestamp"
	}
	spec := dashboards.ESSpec{Index: index, TimeField: tf, Text: q, Lang: "lucene", Limit: 100}
	logs := false
	for i, m := range arr(t["metrics"]) {
		o := mp(m)
		typ := str(o["type"])
		switch typ {
		case "logs", "raw_data", "raw_document":
			logs = true
		default:
			spec.Metrics = append(spec.Metrics, dashboards.ESMetric{Name: fmt.Sprintf("%s_%s_%d", typ, str(o["field"]), i), Type: typ, Field: str(o["field"])})
		}
	}
	if !logs {
		for _, b := range arr(t["bucketAggs"]) {
			o := mp(b)
			st := mp(o["settings"])
			size := 0
			if st != nil {
				size = num(json.Number(str(st["size"])))
			}
			spec.Buckets = append(spec.Buckets, dashboards.ESBucket{Type: str(o["type"]), Field: str(o["field"]), Interval: str(st["interval"]), Size: size})
		}
		if len(spec.Metrics) == 0 && len(spec.Buckets) == 0 {
			spec.Metrics = []dashboards.ESMetric{{Type: "count"}}
		}
	}
	tr := s.BuildES(spec)
	r.notes = append(notes, tr.Notes...)
	if !tr.OK {
		r.err = tr.Why
		return
	}
	r.query = map[string]any{"type": "ppl", "query": tr.Text}
	return
}
