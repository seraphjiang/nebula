// Package splunk imports Splunk dashboards: classic Simple XML (<dashboard> and <form>, rows of panels with
// chart, table, single, event and html elements, base searches) and Dashboard Studio JSON (definition with
// dataSources, visualizations and layout). Searches are SPL, translated to PPL through the translator seam.
// The format is detected from the content.
package splunk

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"regexp"
	"strings"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/dashboards"
)

func init() { _ = migrate.Default.RegisterImporter("builtin", Importer{}) }

type Importer struct{}

func (Importer) Info() migrate.ImporterInfo {
	return migrate.ImporterInfo{ID: "splunk-dashboard", Label: "Splunk dashboard (classic XML or Dashboard Studio JSON)", Format: "splunk-dashboard"}
}

func (Importer) Import(ctx context.Context, req migrate.ImportRequest) (migrate.ImportResult, error) {
	trim := bytes.TrimSpace(req.Content)
	if len(trim) == 0 {
		return migrate.ImportResult{}, fmt.Errorf("splunk: empty file")
	}
	res := migrate.ImportResult{}
	switch trim[0] {
	case '<':
		d, err := parseXML(trim)
		if err != nil {
			return res, err
		}
		res.Dashboards = append(res.Dashboards, convertXML(ctx, req, &res.Report, d))
	case '{':
		raw, err := parseStudio(trim)
		if err != nil {
			return res, err
		}
		res.Dashboards = append(res.Dashboards, convertStudio(ctx, req, &res.Report, raw))
	default:
		return res, fmt.Errorf("splunk: the file is neither XML nor JSON")
	}
	return res, nil
}

// ---- shared ----

var tokenRe = regexp.MustCompile(`\$[A-Za-z0-9_.:|-]+\$`)

// splunkTime converts earliest/latest values to Nebula's range syntax.
func splunkTime(v string) (string, string) {
	v = strings.TrimSpace(v)
	note := ""
	if i := strings.IndexByte(v, '@'); i >= 0 {
		note = "snap-to " + v[i:] + " is ignored in the time range"
		v = v[:i]
	}
	switch {
	case v == "" || v == "now":
		return "now", note
	case strings.HasPrefix(v, "-"):
		return "now" + v, note
	case strings.HasPrefix(v, "+"):
		return "now" + v, note
	case v == "0":
		return "now-10y", "earliest=0 (all time) is written as now-10y"
	}
	return v, note
}

// vizFor maps a classic element name plus its charting option, or a Studio visualization type.
func vizFor(kind, chart string) (viz, hint string, notes []string, ok bool) {
	switch kind {
	case "single", "splunk.singlevalue", "splunk.singlevalueicon", "splunk.singlevalueradial", "splunk.markergauge", "splunk.fillergauge":
		if kind == "splunk.markergauge" || kind == "splunk.fillergauge" {
			return "stat", "gauge", []string{"gauge is shown as a single value"}, true
		}
		return "stat", "", nil, true
	case "table", "splunk.table":
		return "table", "", nil, true
	case "event", "splunk.events":
		return "table", "logs", []string{"events are shown as a table"}, true
	case "splunk.line", "splunk.area":
		return "timeseries", "", nil, true
	case "splunk.column", "splunk.bar", "splunk.pie", "splunk.scatter", "splunk.bubble":
		h := strings.TrimPrefix(kind, "splunk.")
		if h == "column" {
			h = "bar"
		}
		return "table", h, []string{h + " chart is shown as a table until the dashboards extension can draw it"}, true
	case "chart":
		switch chart {
		case "line", "area", "":
			return "timeseries", "", nil, true
		case "column", "bar":
			return "timeseries", "bar", []string{"bars are shown as a time series until the dashboards extension can draw bars"}, true
		case "pie":
			return "table", "pie", []string{"pie is shown as a table"}, true
		case "radialGauge", "fillerGauge", "markerGauge":
			return "stat", "gauge", []string{"gauge is shown as a single value"}, true
		case "scatter", "bubble":
			return "table", chart, []string{chart + " chart is shown as a table"}, true
		}
	}
	return "", "", nil, false
}

func (c *common) searchPanel(title, typ, spl, earliest, latest string) (dashboards.Panel, []string, string) {
	s := c.s
	var notes []string
	if strings.TrimSpace(spl) == "" {
		return dashboards.Panel{}, nil, "the panel has no search"
	}
	text := spl
	if tokenRe.MatchString(text) {
		notes = append(notes, "dashboard tokens ($name$) in the search are not expanded by Nebula dashboards yet")
	}
	tr := s.Translate("spl", "ppl", text, s.Hints(c.hint()))
	if !tr.OK {
		return dashboards.Panel{}, nil, tr.Why
	}
	notes = append(notes, tr.Notes...)
	p := dashboards.Panel{Title: title, DatasourceID: s.Datasource("splunk", "opensearch", "splunk"), Query: map[string]any{"type": "ppl", "query": tr.Text},
		Migration: &dashboards.PanelMigration{Source: "splunk", OriginalType: typ, Language: "spl", Original: spl}}
	if earliest != "" || latest != "" {
		f, n1 := splunkTime(earliest)
		t, n2 := splunkTime(latest)
		if earliest == "" {
			f = "now-24h"
		}
		p.TimeRange = &dashboards.Range{From: f, To: t}
		for _, n := range []string{n1, n2} {
			if n != "" {
				notes = append(notes, n)
			}
		}
	}
	return p, notes, ""
}

type common struct{ s *dashboards.Session }

func (c *common) hint() map[string]string {
	if c.s.Req.Options["hint.index"] == "" {
		return map[string]string{"index": "otel-logs-*"}
	}
	return nil
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

func stripTags(s string) string { return strings.TrimSpace(tagRe.ReplaceAllString(s, " ")) }

// ---- classic XML ----

type xDashboard struct {
	XMLName     xml.Name
	Label       string    `xml:"label"`
	Description string    `xml:"description"`
	Searches    []xSearch `xml:"search"`
	Fieldset    xFieldset `xml:"fieldset"`
	Rows        []xRow    `xml:"row"`
}
type xFieldset struct {
	Inputs []xInput `xml:"input"`
}
type xInput struct {
	Type    string `xml:"type,attr"`
	Token   string `xml:"token,attr"`
	Label   string `xml:"label"`
	Default string `xml:"default"`
	Choices []struct {
		Value string `xml:"value,attr"`
	} `xml:"choice"`
	Search xSearch `xml:"search"`
}
type xRow struct {
	Panels []xPanel `xml:"panel"`
}
type xPanel struct {
	Title string  `xml:"title"`
	Items []xItem `xml:",any"`
}
type xItem struct {
	XMLName xml.Name
	Title   string    `xml:"title"`
	Search  xSearch   `xml:"search"`
	Options []xOption `xml:"option"`
	Body    string    `xml:",innerxml"`
}
type xOption struct {
	Name  string `xml:"name,attr"`
	Value string `xml:",chardata"`
}
type xSearch struct {
	ID       string `xml:"id,attr"`
	Base     string `xml:"base,attr"`
	Ref      string `xml:"ref,attr"`
	Query    string `xml:"query"`
	Earliest string `xml:"earliest"`
	Latest   string `xml:"latest"`
}

func parseXML(b []byte) (*xDashboard, error) {
	var d xDashboard
	dec := xml.NewDecoder(bytes.NewReader(b))
	dec.Strict = false
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("splunk: not valid XML: %w", err)
	}
	if d.XMLName.Local != "dashboard" && d.XMLName.Local != "form" {
		return nil, fmt.Errorf("splunk: the root element is <%s>, expected <dashboard> or <form>", d.XMLName.Local)
	}
	return &d, nil
}

func convertXML(ctx context.Context, req migrate.ImportRequest, rep *migrate.Report, d *xDashboard) json.RawMessage {
	s := dashboards.NewSession(ctx, req, rep, "splunk", strings.TrimSpace(d.Label), strings.TrimSpace(d.Label))
	c := &common{s: s}
	s.Dash.Description = strings.TrimSpace(d.Description)
	base := map[string]xSearch{}
	for _, b := range d.Searches {
		if b.ID != "" {
			base[b.ID] = b
		}
	}
	for _, in := range d.Fieldset.Inputs {
		if in.Token == "" {
			continue
		}
		v := dashboards.Variable{Name: in.Token, Label: strings.TrimSpace(in.Label), Type: in.Type, Default: strings.TrimSpace(in.Default), Query: strings.TrimSpace(in.Search.Query)}
		for _, ch := range in.Choices {
			v.Options = append(v.Options, ch.Value)
		}
		s.Dash.Variables = append(s.Dash.Variables, v)
	}
	if len(s.Dash.Variables) > 0 {
		rep.Add("dashboard:"+s.Dash.Name+"/variables", migrate.StatusApproximate, fmt.Sprintf("%d form inputs are carried over as data; Nebula dashboards do not expand tokens yet", len(s.Dash.Variables)))
	}
	y := 0
	for _, row := range d.Rows {
		n := len(row.Panels)
		if n == 0 {
			continue
		}
		for pi, pn := range row.Panels {
			// a panel may hold several elements; each becomes a panel of its own
			for _, it := range pn.Items {
				kind := it.XMLName.Local
				if kind == "title" || kind == "input" {
					continue
				}
				title := strings.TrimSpace(it.Title)
				if title == "" {
					title = strings.TrimSpace(pn.Title)
				}
				if title == "" {
					title = fmt.Sprintf("%s %d", kind, len(s.Dash.Panels)+len(s.Dash.Migration.Skipped)+1)
				}
				if kind == "html" {
					s.Dash.Description = strings.TrimSpace(s.Dash.Description + "\n\n" + stripTags(it.Body))
					rep.Add("dashboard:"+s.Dash.Name+"/panel:"+title, migrate.StatusApproximate, "html panel has no Nebula equivalent; its text was appended to the dashboard description")
					continue
				}
				chart := ""
				for _, o := range it.Options {
					if o.Name == "charting.chart" {
						chart = strings.TrimSpace(o.Value)
					}
				}
				viz, hint, vn, ok := vizFor(kind, chart)
				if !ok {
					s.Skip(title, kind, fmt.Sprintf("element <%s> (chart type %q) is not supported", kind, chart), it.Search.Query)
					continue
				}
				se := it.Search
				if se.Base != "" {
					if b, ok := base[se.Base]; ok {
						se.Query = strings.TrimSpace(b.Query) + " " + strings.TrimSpace(se.Query)
						if se.Earliest == "" {
							se.Earliest, se.Latest = b.Earliest, b.Latest
						}
					}
				} else if se.Query == "" && se.Ref != "" {
					s.Skip(title, kind, "the search is a reference to a saved report ("+se.Ref+"), which is not in the file", "")
					continue
				}
				p, notes, why := c.searchPanel(title, kind, strings.TrimSpace(se.Query), strings.TrimSpace(se.Earliest), strings.TrimSpace(se.Latest))
				if why != "" {
					s.Skip(title, kind, why, strings.TrimSpace(se.Query))
					continue
				}
				p.Viz, p.VizHint = viz, hint
				p.W = dashboards.Cols / n
				p.X = pi * p.W
				p.Y, p.H = y, 4
				s.AddPanel(p, append(vn, notes...))
			}
		}
		y += 4
	}
	return s.Finish()
}

// ---- Dashboard Studio ----

type studio struct {
	Title       string                    `json:"title"`
	Description string                    `json:"description"`
	DataSources map[string]studioDS       `json:"dataSources"`
	Viz         map[string]studioViz      `json:"visualizations"`
	Inputs      map[string]map[string]any `json:"inputs"`
	Layout      struct {
		Type      string                          `json:"type"`
		Options   struct{ Width, Height float64 } `json:"options"`
		Structure []struct {
			Item     string                       `json:"item"`
			Position struct{ X, Y, W, H float64 } `json:"position"`
		} `json:"structure"`
	} `json:"layout"`
	Defaults struct {
		DataSources map[string]map[string]any `json:"dataSources"`
	} `json:"defaults"`
}
type studioDS struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	Options struct {
		Query           string            `json:"query"`
		Extend          string            `json:"extend"`
		QueryParameters map[string]string `json:"queryParameters"`
		Ref             string            `json:"ref"`
	} `json:"options"`
}
type studioViz struct {
	Type        string            `json:"type"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	DataSources map[string]string `json:"dataSources"`
	Options     map[string]any    `json:"options"`
}

func parseStudio(b []byte) (*studio, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return nil, fmt.Errorf("splunk: not valid JSON: %w", err)
	}
	// an export wraps the definition: {"definition": "<json string>", "label": ...} or {"definition": {...}}
	if def, ok := top["definition"]; ok {
		var asStr string
		if json.Unmarshal(def, &asStr) == nil {
			def = json.RawMessage(asStr)
		}
		var s studio
		if err := json.Unmarshal(def, &s); err != nil {
			return nil, fmt.Errorf("splunk: the dashboard definition is not valid: %w", err)
		}
		if s.Title == "" {
			var lbl string
			json.Unmarshal(top["label"], &lbl)
			s.Title = lbl
		}
		return &s, nil
	}
	var s studio
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("splunk: not a Dashboard Studio definition: %w", err)
	}
	if s.Viz == nil && s.DataSources == nil {
		return nil, fmt.Errorf("splunk: no dataSources or visualizations in the definition")
	}
	return &s, nil
}

func (st *studio) query(id string, depth int) (q, earliest, latest, why string) {
	ds, ok := st.DataSources[id]
	if !ok {
		return "", "", "", "data source " + id + " is not defined"
	}
	if depth > 5 {
		return "", "", "", "data source chain is too deep"
	}
	switch ds.Type {
	case "ds.search":
		return ds.Options.Query, ds.Options.QueryParameters["earliest"], ds.Options.QueryParameters["latest"], ""
	case "ds.chain":
		bq, e, l, why := st.query(ds.Options.Extend, depth+1)
		if why != "" {
			return "", "", "", why
		}
		if ds.Options.QueryParameters["earliest"] != "" {
			e, l = ds.Options.QueryParameters["earliest"], ds.Options.QueryParameters["latest"]
		}
		return strings.TrimSpace(bq) + " " + strings.TrimSpace(ds.Options.Query), e, l, ""
	case "ds.savedSearch":
		return "", "", "", "saved searches (" + ds.Options.Ref + ") are not in the file"
	}
	return "", "", "", "data source type " + ds.Type + " is not supported"
}

func convertStudio(ctx context.Context, req migrate.ImportRequest, rep *migrate.Report, st *studio) json.RawMessage {
	s := dashboards.NewSession(ctx, req, rep, "splunk", st.Title, st.Title)
	c := &common{s: s}
	s.Dash.Description = st.Description
	for id, in := range st.Inputs {
		v := dashboards.Variable{Name: id, Type: fmt.Sprint(in["type"]), Label: fmt.Sprint(in["title"])}
		if o, ok := in["options"].(map[string]any); ok {
			if t, ok := o["token"].(string); ok {
				v.Name = t
			}
			if d, ok := o["defaultValue"]; ok {
				v.Default = fmt.Sprint(d)
			}
		}
		s.Dash.Variables = append(s.Dash.Variables, v)
	}
	if len(s.Dash.Variables) > 0 {
		rep.Add("dashboard:"+s.Dash.Name+"/variables", migrate.StatusApproximate, fmt.Sprintf("%d inputs are carried over as data; Nebula dashboards do not expand tokens yet", len(s.Dash.Variables)))
	}
	type place struct{ x, y, w, h float64 }
	pos := map[string]place{}
	for _, it := range st.Layout.Structure {
		pos[it.Item] = place{it.Position.X, it.Position.Y, it.Position.W, it.Position.H}
	}
	width := st.Layout.Options.Width
	if width <= 0 {
		width = 1200
	}
	ids := make([]string, 0, len(st.Viz))
	for _, it := range st.Layout.Structure {
		if _, ok := st.Viz[it.Item]; ok {
			ids = append(ids, it.Item)
		}
	}
	for id := range st.Viz { // visualizations that are not in the layout still convert
		if _, ok := pos[id]; !ok {
			ids = append(ids, id)
		}
	}
	for i, id := range ids {
		v := st.Viz[id]
		title := v.Title
		if title == "" {
			title = id
		}
		if v.Type == "splunk.markdown" || v.Type == "splunk.rectangle" || v.Type == "splunk.ellipse" || v.Type == "splunk.image" {
			if v.Type == "splunk.markdown" {
				if md, ok := v.Options["markdown"].(string); ok {
					s.Dash.Description = strings.TrimSpace(s.Dash.Description + "\n\n" + md)
					rep.Add("dashboard:"+s.Dash.Name+"/panel:"+title, migrate.StatusApproximate, "markdown has no Nebula panel type; its text was appended to the dashboard description")
					continue
				}
			}
			s.Skip(title, v.Type, "decoration "+v.Type+" has no Nebula equivalent", "")
			continue
		}
		viz, hint, vn, ok := vizFor(v.Type, "")
		if !ok {
			s.Skip(title, v.Type, "visualization type "+v.Type+" is not supported", "")
			continue
		}
		dsID := v.DataSources["primary"]
		if dsID == "" {
			s.Skip(title, v.Type, "the visualization has no primary data source", "")
			continue
		}
		q, e, l, why := st.query(dsID, 0)
		if e == "" && st.Defaults.DataSources != nil {
			if d, ok := st.Defaults.DataSources["ds.search"]; ok {
				if o, ok := d["options"].(map[string]any); ok {
					if qp, ok := o["queryParameters"].(map[string]any); ok {
						e, l = fmt.Sprint(qp["earliest"]), fmt.Sprint(qp["latest"])
					}
				}
			}
		}
		if why != "" {
			s.Skip(title, v.Type, why, q)
			continue
		}
		p, notes, why := c.searchPanel(title, v.Type, strings.TrimSpace(q), strings.TrimSpace(e), strings.TrimSpace(l))
		if why != "" {
			s.Skip(title, v.Type, why, q)
			continue
		}
		p.Viz, p.VizHint, p.Description = viz, hint, v.Description
		if pl, ok := pos[id]; ok {
			// pixels: 12 columns over the width, a row is about 75 px
			p.X, p.Y, p.W, p.H = dashboards.Scale(int(pl.x), int(pl.y), int(pl.w), int(pl.h), width/12, 75)
		} else {
			p.X, p.Y, p.W, p.H = dashboards.FlowLayout(i, 2)
		}
		s.AddPanel(p, append(vn, notes...))
	}
	return s.Finish()
}
