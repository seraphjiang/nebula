package dashboards

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// ESMetric and ESBucket describe an Elasticsearch / OpenSearch aggregation as the Grafana OpenSearch plugin and
// OpenSearch Dashboards visualizations store it.
type ESMetric struct {
	Name     string // output column name
	Type     string // count avg sum min max cardinality median percentiles value_count
	Field    string
	Percents []float64
}

type ESBucket struct {
	Type     string // date_histogram terms histogram
	Field    string
	Interval string // "5m", "1h"; empty or "auto" picks 1h with a note
	Size     int
}

// ESSpec is a query against an OpenSearch index.
type ESSpec struct {
	Index     string
	TimeField string
	Text      string // query string
	Lang      string // lucene | kql
	Filters   []map[string]any
	Metrics   []ESMetric
	Buckets   []ESBucket
	Columns   []string
	Sort      [][2]string // field, asc|desc
	Limit     int
}

var nameRe = regexp.MustCompile(`[^A-Za-z0-9_]+`)

// BuildES translates an ESSpec to PPL by composing the Lucene/KQL translator, the DSL translator for filters and
// aggregations, and a few pipe commands. It only needs the translator seam of the session.
func (s *Session) BuildES(sp ESSpec) Translated {
	hints := s.Hints(map[string]string{"index": sp.Index, "timeField": sp.TimeField})
	prefix := "source=" + sp.Index
	var out Translated
	out.OK = true
	text := prefix
	add := func(t Translated) bool {
		out.Notes = append(out.Notes, t.Notes...)
		if !t.OK {
			out.OK, out.Why = false, t.Why
			return false
		}
		return true
	}
	suffix := func(t string) string { return strings.TrimPrefix(t, prefix) }
	if q := strings.TrimSpace(sp.Text); q != "" && q != "*" && q != "*:*" {
		lang := sp.Lang
		if lang == "" {
			lang = "lucene"
		}
		t := s.Translate(lang, "ppl", q, hints)
		if !add(t) {
			return out
		}
		text += suffix(t.Text)
	}
	if len(sp.Filters) > 0 {
		body, _ := json.Marshal(map[string]any{"size": 0, "query": map[string]any{"bool": map[string]any{"filter": sp.Filters}}})
		t := s.Translate("dsl", "ppl", string(body), hints)
		if !add(t) {
			return out
		}
		text += suffix(t.Text)
	}
	if len(sp.Metrics) > 0 || len(sp.Buckets) > 0 {
		aggs, ok := s.esAggs(sp, &out)
		if !ok {
			return out
		}
		body, _ := json.Marshal(map[string]any{"size": 0, "aggs": aggs})
		t := s.Translate("dsl", "ppl", string(body), hints)
		if !add(t) {
			return out
		}
		text += suffix(t.Text)
	} else {
		if len(sp.Sort) > 0 {
			var ks []string
			for _, k := range sp.Sort {
				d := "+"
				if k[1] == "desc" {
					d = "-"
				}
				ks = append(ks, d+k[0])
			}
			text += " | sort " + strings.Join(ks, ", ")
		}
		if len(sp.Columns) > 0 {
			text += " | fields " + strings.Join(sp.Columns, ", ")
		}
		if sp.Limit > 0 {
			text += fmt.Sprintf(" | head %d", sp.Limit)
		}
	}
	out.Text = text
	return out
}

func (s *Session) esAggs(sp ESSpec, out *Translated) (map[string]any, bool) {
	fail := func(f string, a ...any) (map[string]any, bool) {
		out.OK, out.Why = false, fmt.Sprintf(f, a...)
		return nil, false
	}
	metrics := map[string]any{}
	for _, m := range sp.Metrics {
		name := nameRe.ReplaceAllString(m.Name, "_")
		if name == "" {
			name = m.Type
		}
		switch m.Type {
		case "count":
			continue // doc_count is always returned with buckets
		case "avg", "sum", "min", "max", "cardinality", "value_count":
			metrics[name] = map[string]any{m.Type: map[string]any{"field": m.Field}}
		case "median":
			metrics[name] = map[string]any{"percentiles": map[string]any{"field": m.Field, "percents": []float64{50}}}
		case "percentiles":
			p := m.Percents
			if len(p) == 0 {
				p = []float64{50, 95, 99}
			}
			metrics[name] = map[string]any{"percentiles": map[string]any{"field": m.Field, "percents": p}}
		default:
			return fail("metric aggregation %q is not supported", m.Type)
		}
		if m.Field == "" {
			return fail("metric aggregation %q has no field", m.Type)
		}
	}
	if len(sp.Buckets) == 0 {
		if len(metrics) == 0 {
			// only count: stats count()
			return map[string]any{}, true
		}
		return metrics, true
	}
	var build func(i int) map[string]any
	build = func(i int) map[string]any {
		b := sp.Buckets[i]
		var spec map[string]any
		switch b.Type {
		case "date_histogram":
			iv := b.Interval
			if iv == "" || iv == "auto" {
				iv = "1h"
				out.Notes = append(out.Notes, "automatic histogram interval is fixed to 1h")
			}
			f := b.Field
			if f == "" {
				f = sp.TimeField
			}
			spec = map[string]any{"date_histogram": map[string]any{"field": f, "fixed_interval": iv}}
		case "terms":
			size := b.Size
			if size <= 0 {
				size = 10
			}
			spec = map[string]any{"terms": map[string]any{"field": b.Field, "size": size}}
		case "histogram":
			spec = map[string]any{"histogram": map[string]any{"field": b.Field, "interval": b.Interval}}
		default:
			out.OK, out.Why = false, fmt.Sprintf("bucket aggregation %q is not supported", b.Type)
			return nil
		}
		if i+1 < len(sp.Buckets) {
			if sub := build(i + 1); sub != nil {
				spec["aggs"] = sub
			}
		} else if len(metrics) > 0 {
			spec["aggs"] = metrics
		}
		return map[string]any{"b" + fmt.Sprint(i): spec}
	}
	root := build(0)
	if root == nil || !out.OK && out.Why != "" {
		return nil, false
	}
	return root, true
}
