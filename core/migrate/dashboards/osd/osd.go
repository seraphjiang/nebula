// Package osd imports OpenSearch Dashboards (and Kibana 7) saved objects exported as ndjson: dashboards with
// their panelsJSON and gridData, visualizations (every type: the ones a pack registers an osd: alias for become that type, the others placeholder panels), saved searches and
// the index patterns they point to. Queries (Lucene or KQL), filters and aggregations are translated to PPL
// through the translator seam.
package osd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/dashboards"
)

func init() { _ = migrate.Default.RegisterImporter("builtin", Importer{}) }

type Importer struct{}

func (Importer) Info() migrate.ImporterInfo {
	return migrate.ImporterInfo{ID: "opensearch-dashboards", Label: "OpenSearch Dashboards saved objects (ndjson)", Format: "opensearch-dashboards"}
}

type obj = map[string]any

type object struct {
	ID    string
	Type  string
	Attr  obj
	Refs  map[string]ref
	order int
}
type ref struct{ Type, ID string }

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
	switch t := v.(type) {
	case json.Number:
		f, _ := t.Float64()
		return int(f)
	}
	return 0
}
func arr(v any) []any { a, _ := v.([]any); return a }
func mp(v any) obj    { o, _ := v.(obj); return o }

func parseJSON(s string) obj {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var o obj
	if d.Decode(&o) != nil {
		return nil
	}
	return o
}

func (Importer) Import(ctx context.Context, req migrate.ImportRequest) (migrate.ImportResult, error) {
	objs := map[string]*object{}
	var dashes []*object
	sc := bufio.NewScanner(bytes.NewReader(req.Content))
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	n := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var o obj
		d := json.NewDecoder(strings.NewReader(line))
		d.UseNumber()
		if err := d.Decode(&o); err != nil {
			return migrate.ImportResult{}, fmt.Errorf("opensearch-dashboards: line %d is not JSON: %w", n+1, err)
		}
		n++
		if o["exportedCount"] != nil || str(o["type"]) == "" {
			continue // export summary line
		}
		ob := &object{ID: str(o["id"]), Type: str(o["type"]), Attr: mp(o["attributes"]), Refs: map[string]ref{}, order: n}
		for _, r := range arr(o["references"]) {
			rr := mp(r)
			ob.Refs[str(rr["name"])] = ref{str(rr["type"]), str(rr["id"])}
		}
		objs[ob.Type+":"+ob.ID] = ob
		if ob.Type == "dashboard" {
			dashes = append(dashes, ob)
		}
	}
	if err := sc.Err(); err != nil {
		return migrate.ImportResult{}, err
	}
	if len(dashes) == 0 {
		return migrate.ImportResult{}, fmt.Errorf("opensearch-dashboards: the file contains no dashboard objects")
	}
	res := migrate.ImportResult{}
	for _, d := range dashes {
		res.Dashboards = append(res.Dashboards, convert(ctx, req, &res.Report, d, objs))
	}
	return res, nil
}

type converter struct {
	s    *dashboards.Session
	objs map[string]*object
}

func convert(ctx context.Context, req migrate.ImportRequest, rep *migrate.Report, d *object, objs map[string]*object) json.RawMessage {
	s := dashboards.NewSession(ctx, req, rep, "opensearch-dashboards", str(d.Attr["title"]), d.ID)
	c := &converter{s: s, objs: objs}
	s.Dash.Description = str(d.Attr["description"])
	if str(d.Attr["timeRestore"]) == "true" || d.Attr["timeRestore"] == true {
		if f, t := str(d.Attr["timeFrom"]), str(d.Attr["timeTo"]); f != "" && t != "" {
			s.Dash.TimeRange = dashboards.Range{From: f, To: t}
		}
	}
	panels := arr(parseAny(str(d.Attr["panelsJSON"])))
	for i, p := range panels {
		c.panel(i, mp(p), d)
	}
	return s.Finish()
}

func parseAny(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return nil
	}
	return v
}

// pos converts gridData (48 columns, rows of about 20 px) to Nebula cells.
func pos(g obj, idx int, c *converter) (x, y, w, h int) {
	if g == nil {
		return dashboards.FlowLayout(idx, 2)
	}
	return dashboards.Scale(num(g["x"]), num(g["y"]), num(g["w"]), num(g["h"]), 4, 4)
}

func (c *converter) panel(i int, p obj, d *object) {
	s := c.s
	ptype := str(p["type"])
	refName := str(p["panelRefName"])
	id := str(p["id"])
	if refName != "" {
		if r, ok := d.Refs[refName]; ok {
			ptype, id = r.Type, r.ID
		}
	}
	title := str(mp(p["embeddableConfig"])["title"])
	obj, ok := c.objs[ptype+":"+id]
	if !ok {
		name := title
		if name == "" {
			name = fmt.Sprintf("Panel %d", i+1)
		}
		s.Skip(name, ptype, fmt.Sprintf("the %s %q is not in the file; export the dashboard with its related objects", ptype, id), "")
		return
	}
	if title == "" {
		title = str(obj.Attr["title"])
	}
	if title == "" {
		title = fmt.Sprintf("Panel %d", i+1)
	}
	x, y, w, h := pos(mp(p["gridData"]), i, c)
	var panel dashboards.Panel
	var notes []string
	switch obj.Type {
	case "search":
		pn, nt, why := c.search(obj, title)
		if why != "" {
			s.Skip(title, "search", why, str(parseJSON(str(mp(obj.Attr["kibanaSavedObjectMeta"])["searchSourceJSON"]))["query"]))
			return
		}
		panel, notes = pn, nt
	case "visualization":
		pn, nt, why, orig, done := c.visualization(obj, title)
		if done {
			return
		}
		if why != "" {
			s.Skip(title, visType(obj), why, orig)
			return
		}
		panel, notes = pn, nt
	default:
		s.Skip(title, obj.Type, "saved object type "+obj.Type+" is not supported in a dashboard", "")
		return
	}
	panel.Title = title
	panel.X, panel.Y, panel.W, panel.H = x, y, w, h
	s.AddPanel(panel, notes)
}

func visState(o *object) obj   { return parseJSON(str(o.Attr["visState"])) }
func visType(o *object) string { return str(visState(o)["type"]) }

// searchSource reads the query text, language, filters and index of an object.
type source struct {
	text, lang string
	filters    []map[string]any
	index      string
	timeField  string
	notes      []string
}

func (c *converter) source(o *object, extra *source) (source, string) {
	var src source
	ss := parseJSON(str(mp(o.Attr["kibanaSavedObjectMeta"])["searchSourceJSON"]))
	if q := mp(ss["query"]); q != nil {
		src.text = str(q["query"])
		src.lang = str(q["language"])
		if src.lang == "kuery" {
			src.lang = "kql"
		}
		if src.lang == "" {
			src.lang = "lucene"
		}
	}
	for _, f := range arr(ss["filter"]) {
		fo := mp(f)
		meta := mp(fo["meta"])
		if meta["disabled"] == true {
			continue
		}
		cl := mp(fo["query"])
		if cl == nil {
			// range / exists / phrase filters keep the clause at the top level
			cl = obj{}
			for k, v := range fo {
				if k != "meta" && k != "$state" {
					cl[k] = v
				}
			}
		}
		if len(cl) == 0 {
			continue
		}
		if meta["negate"] == true {
			cl = obj{"bool": obj{"must_not": []any{cl}}}
		}
		src.filters = append(src.filters, cl)
	}
	idx := ""
	for name, r := range o.Refs {
		if r.Type == "index-pattern" && strings.Contains(name, "index") {
			if ip, ok := c.objs["index-pattern:"+r.ID]; ok {
				idx = str(ip.Attr["title"])
				src.timeField = str(ip.Attr["timeFieldName"])
			} else {
				idx = r.ID
			}
		}
	}
	if idx == "" && extra != nil {
		idx, src.timeField = extra.index, extra.timeField
	}
	if idx == "" {
		idx = c.s.Req.Options["hint.index"]
		if idx == "" {
			idx = "otel-logs-*"
			src.notes = append(src.notes, "the index pattern is not in the file: otel-logs-* is used, set the import option hint.index")
		}
	}
	if o := c.s.Req.Options["hint.index"]; o != "" {
		idx = o // an explicit option wins: the source pattern names the old store
	}
	if src.timeField == "" {
		src.timeField = "@timestamp"
	}
	src.index = idx
	// a visualization built on a saved search inherits its query
	if r, ok := o.Refs["search_0"]; ok && extra == nil {
		if so, ok := c.objs["search:"+r.ID]; ok {
			inner, _ := c.source(so, &src)
			if src.text == "" {
				src.text, src.lang = inner.text, inner.lang
			} else if inner.text != "" {
				src.text = "(" + inner.text + ") AND (" + src.text + ")"
				if src.lang == "kql" || inner.lang == "kql" {
					src.text = "(" + inner.text + ") and (" + src.text + ")"
				}
			}
			src.filters = append(inner.filters, src.filters...)
			src.index, src.timeField = inner.index, inner.timeField
		}
	}
	return src, ""
}

func (c *converter) search(o *object, title string) (dashboards.Panel, []string, string) {
	src, _ := c.source(o, nil)
	spec := dashboards.ESSpec{Index: src.index, TimeField: src.timeField, Text: src.text, Lang: src.lang, Filters: src.filters, Limit: 100}
	for _, col := range arr(o.Attr["columns"]) {
		if f := str(col); f != "_source" && f != "" {
			spec.Columns = append(spec.Columns, f)
		}
	}
	for _, sr := range arr(o.Attr["sort"]) {
		if a := arr(sr); len(a) == 2 {
			spec.Sort = append(spec.Sort, [2]string{str(a[0]), strings.ToLower(str(a[1]))})
		}
	}
	tr := c.s.BuildES(spec)
	if !tr.OK {
		return dashboards.Panel{}, nil, tr.Why
	}
	p := dashboards.Panel{Title: title, DatasourceID: c.s.Datasource("opensearch", "opensearch", "opensearch-dashboards"),
		Query: map[string]any{"type": "ppl", "query": tr.Text}, MaxRows: 100,
		Migration: &dashboards.PanelMigration{Source: "opensearch-dashboards", OriginalType: "search", Language: src.lang, Original: src.text}}
	notes := c.s.SetViz(&p, "osd:table", nil) // a saved search is a table
	return p, append(append(notes, src.notes...), tr.Notes...), ""
}

func (c *converter) visualization(o *object, title string) (p dashboards.Panel, notes []string, why, orig string, done bool) {
	vs := visState(o)
	typ := str(vs["type"])
	if vs == nil {
		return p, nil, "the visualization state is missing or unreadable", "", false
	}
	// X28.8: the source type is an alias in the registry's namespace (osd:pie); the session maps it to a registered type id.
	alias, opts := "osd:"+typ, map[string]any{}
	switch typ {
	case "area":
		opts["mode"] = "area"
	case "horizontal_bar":
		opts["orientation"] = "horizontal"
	case "pie":
		if mp(vs["params"])["isDonut"] == true {
			opts["donut"] = 0.55
		} else {
			opts["donut"] = 0
		}
	}
	if typ == "markdown" {
		text, stripped := dashboards.SafeMarkdown(str(mp(vs["params"])["markdown"]))
		p = dashboards.Panel{Options: map[string]any{"text": text}}
		notes = c.s.SetViz(&p, alias, p.Options)
		if stripped {
			notes = append(notes, "raw HTML was removed from the markdown text")
		}
		return p, notes, "", "", false
	}
	_, known := c.s.ResolveViz(alias)
	if !known && len(arr(vs["aggs"])) == 0 {
		// vega, timelion, tsvb and similar have no aggregations to translate: a placeholder without a query that names what to install
		p = dashboards.Panel{Migration: &dashboards.PanelMigration{Source: "opensearch-dashboards", OriginalType: typ}}
		return p, c.s.SetViz(&p, alias, nil), "", "", false
	}
	src, _ := c.source(o, nil)
	spec := dashboards.ESSpec{Index: src.index, TimeField: src.timeField, Text: src.text, Lang: src.lang, Filters: src.filters}
	metricCount := 0
	for _, a := range arr(vs["aggs"]) {
		ag := mp(a)
		if ag["enabled"] == false {
			continue
		}
		t, schema, params := str(ag["type"]), str(ag["schema"]), mp(ag["params"])
		switch schema {
		case "metric":
			metricCount++
			if t == "count" {
				spec.Metrics = append(spec.Metrics, dashboards.ESMetric{Type: "count", Name: "count"})
				continue
			}
			name := str(ag["id"])
			if lbl := str(params["customLabel"]); lbl != "" {
				name = lbl
			} else if f := str(params["field"]); f != "" {
				name = t + "_" + f
			}
			m := dashboards.ESMetric{Name: name, Type: t, Field: str(params["field"])}
			if t == "percentiles" {
				for _, p := range arr(params["percents"]) {
					if n, ok := p.(json.Number); ok {
						f, _ := n.Float64()
						m.Percents = append(m.Percents, f)
					}
				}
			}
			spec.Metrics = append(spec.Metrics, m)
		case "segment", "group", "bucket":
			b := dashboards.ESBucket{Type: t, Field: str(params["field"]), Size: num(params["size"])}
			switch t {
			case "date_histogram":
				b.Interval = str(params["interval"])
				if b.Interval == "custom" {
					b.Interval = str(params["customInterval"])
				}
				if b.Interval == "auto" || b.Interval == "" {
					b.Interval = ""
				} else {
					b.Interval = osdInterval(b.Interval)
				}
			case "histogram":
				b.Interval = str(params["interval"])
			}
			spec.Buckets = append(spec.Buckets, b)
		case "split":
			return p, nil, "split charts (split_series, split_rows) are not supported", src.text, false
		default:
			return p, nil, "aggregation schema " + schema + " is not supported", src.text, false
		}
	}
	if len(spec.Metrics) == 0 && len(spec.Buckets) == 0 {
		spec.Metrics = []dashboards.ESMetric{{Type: "count", Name: "count"}}
	}
	tr := c.s.BuildES(spec)
	if !tr.OK {
		return p, nil, tr.Why, src.text, false
	}
	p = dashboards.Panel{Title: title, DatasourceID: c.s.Datasource("opensearch", "opensearch", "opensearch-dashboards"),
		Query:     map[string]any{"type": "ppl", "query": tr.Text},
		Migration: &dashboards.PanelMigration{Source: "opensearch-dashboards", OriginalType: typ, Language: src.lang, Original: src.text}}
	notes = append(notes, c.s.SetViz(&p, alias, opts)...)
	return p, append(append(notes, src.notes...), tr.Notes...), "", "", false
}

// osdInterval converts the interval names of the visualization editor to the DSL's.
func osdInterval(s string) string {
	switch s {
	case "ms":
		return "1ms"
	case "s":
		return "1s"
	case "m":
		return "1m"
	case "h":
		return "1h"
	case "d":
		return "1d"
	case "w":
		return "7d"
	case "M":
		return "30d"
	case "y":
		return "365d"
	}
	return s
}
