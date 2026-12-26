package cloudwatch

import (
	"context"
	"encoding/xml"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
)

const (
	maxPages           = 10
	maxMetricQueries   = 500
	defaultMetricRows  = 10000
	hardMetricRows     = 100000
	listMetricsMaxRows = 5000
	targetDatapoints   = 1440
)

var idRE = regexp.MustCompile(`^[a-z][a-zA-Z0-9_]{0,254}$`)

type metricQuery struct {
	ID            string            `json:"id"`
	Namespace     string            `json:"namespace"`
	MetricName    string            `json:"metricName"`
	Dimensions    map[string]string `json:"dimensions"`
	Stat          string            `json:"stat"`
	PeriodSeconds int               `json:"periodSeconds"`
	Unit          string            `json:"unit"`
	Expression    string            `json:"expression"`
	Label         string            `json:"label"`
}

func (q *metricQuery) validate() error {
	if !idRE.MatchString(q.ID) {
		return vErr("metric query id must start with a lowercase letter and use letters, digits, underscore", "")
	}
	if q.Expression != "" {
		if q.Namespace != "" || q.MetricName != "" {
			return vErr("query "+q.ID+": expression excludes namespace/metricName", "")
		}
		return nil
	}
	if q.Namespace == "" || q.MetricName == "" || q.Stat == "" {
		return vErr("query "+q.ID+": namespace, metricName and stat are required (or an expression)", "")
	}
	if len(q.Dimensions) > 30 {
		return vErr("query "+q.ID+": at most 30 dimensions", "")
	}
	if q.PeriodSeconds < 0 {
		return vErr("periodSeconds must be positive", "")
	}
	return nil
}

func autoPeriod(from, to time.Time) int {
	secs := int(math.Ceil(to.Sub(from).Seconds() / targetDatapoints))
	p := ((secs + 59) / 60) * 60
	if p < 60 {
		p = 60
	}
	return p
}

func capRows(req int, def, hard int, warns *[]string) int {
	n := req
	if n <= 0 {
		n = def
	}
	if n > hard {
		n = hard
		*warns = append(*warns, fmt.Sprintf("maxRows capped at %d", hard))
	}
	return n
}

// ---- GetMetricData ----

type xmlMetricResult struct {
	ID         string   `xml:"Id"`
	Label      string   `xml:"Label"`
	Timestamps []string `xml:"Timestamps>member"`
	Values     []string `xml:"Values>member"`
	StatusCode string   `xml:"StatusCode"`
	Messages   []struct {
		Code  string `xml:"Code"`
		Value string `xml:"Value"`
	} `xml:"Messages>member"`
}

type xmlGetMetricData struct {
	Results   []xmlMetricResult `xml:"GetMetricDataResult>MetricDataResults>member"`
	NextToken string            `xml:"GetMetricDataResult>NextToken"`
}

func buildMetricForm(qs []metricQuery, from, to time.Time, maxPoints int, token string) url.Values {
	v := url.Values{}
	v.Set("Action", "GetMetricData")
	v.Set("Version", "2010-08-01")
	v.Set("StartTime", from.UTC().Format(time.RFC3339))
	v.Set("EndTime", to.UTC().Format(time.RFC3339))
	v.Set("ScanBy", "TimestampAscending")
	v.Set("MaxDatapoints", strconv.Itoa(maxPoints))
	if token != "" {
		v.Set("NextToken", token)
	}
	period := autoPeriod(from, to)
	for i, q := range qs {
		p := fmt.Sprintf("MetricDataQueries.member.%d.", i+1)
		v.Set(p+"Id", q.ID)
		if q.Label != "" {
			v.Set(p+"Label", q.Label)
		}
		if q.Expression != "" {
			v.Set(p+"Expression", q.Expression)
			if q.PeriodSeconds > 0 {
				v.Set(p+"Period", strconv.Itoa(q.PeriodSeconds))
			}
			continue
		}
		m := p + "MetricStat.Metric."
		v.Set(m+"Namespace", q.Namespace)
		v.Set(m+"MetricName", q.MetricName)
		names := make([]string, 0, len(q.Dimensions))
		for k := range q.Dimensions {
			names = append(names, k)
		}
		sort.Strings(names)
		for j, k := range names {
			v.Set(fmt.Sprintf("%sDimensions.member.%d.Name", m, j+1), k)
			v.Set(fmt.Sprintf("%sDimensions.member.%d.Value", m, j+1), q.Dimensions[k])
		}
		per := q.PeriodSeconds
		if per == 0 {
			per = period
		}
		v.Set(p+"MetricStat.Period", strconv.Itoa(per))
		v.Set(p+"MetricStat.Stat", q.Stat)
		if q.Unit != "" {
			v.Set(p+"MetricStat.Unit", q.Unit)
		}
	}
	return v
}

func (s *session) getMetricData(ctx context.Context, qs []metricQuery, from, to time.Time, maxRows int) ([]connector.Frame, error) {
	if from.IsZero() || to.IsZero() || !to.After(from) {
		return nil, vErr("a time range (from < to) is required for metric queries", "")
	}
	if len(qs) == 0 || len(qs) > maxMetricQueries {
		return nil, vErr("queries must contain 1 to 500 entries", "")
	}
	seen := map[string]bool{}
	byID := map[string]metricQuery{}
	for i := range qs {
		if err := qs[i].validate(); err != nil {
			return nil, err
		}
		if seen[qs[i].ID] {
			return nil, vErr("duplicate query id "+qs[i].ID, "")
		}
		seen[qs[i].ID] = true
		byID[qs[i].ID] = qs[i]
	}

	type acc struct {
		label string
		ts    []any
		vals  []any
		warns []string
	}
	accs := map[string]*acc{}
	var order []string
	total := 0
	truncated := false
	token := ""
	for page := 0; ; page++ {
		if page >= maxPages {
			truncated = true
			break
		}
		form := buildMetricForm(qs, from, to, maxRows, token)
		body, err := s.post(ctx, "monitoring", "application/x-www-form-urlencoded; charset=utf-8", "", []byte(form.Encode()))
		if err != nil {
			return nil, err
		}
		var out xmlGetMetricData
		if err := xml.Unmarshal(body, &out); err != nil {
			return nil, apierr.New(502, "upstream_error", "malformed GetMetricData response", "")
		}
		for _, r := range out.Results {
			a := accs[r.ID]
			if a == nil {
				a = &acc{label: r.Label}
				accs[r.ID] = a
				order = append(order, r.ID)
			}
			for _, m := range r.Messages {
				a.warns = append(a.warns, m.Code+": "+m.Value)
			}
			if r.StatusCode == "PartialData" {
				a.warns = append(a.warns, "PartialData")
			}
			for i := range r.Timestamps {
				if i >= len(r.Values) {
					break
				}
				if total >= maxRows {
					truncated = true
					break
				}
				t, err := time.Parse(time.RFC3339, r.Timestamps[i])
				f, err2 := strconv.ParseFloat(r.Values[i], 64)
				if err != nil || err2 != nil {
					continue
				}
				a.ts = append(a.ts, t.UTC().Format(time.RFC3339))
				a.vals = append(a.vals, f)
				total++
			}
		}
		if out.NextToken == "" || truncated {
			break
		}
		token = out.NextToken
	}

	frames := make([]connector.Frame, 0, len(order))
	for _, id := range order {
		a := accs[id]
		q := byID[id]
		labels := map[string]string{"__id__": id}
		if q.Expression == "" {
			labels["__name__"] = q.MetricName
			labels["__namespace__"] = q.Namespace
			labels["__stat__"] = q.Stat
			for k, v := range q.Dimensions {
				labels[k] = v
			}
		}
		name := a.label
		if name == "" {
			name = id
		}
		ts, vals := a.ts, a.vals
		if ts == nil {
			ts, vals = []any{}, []any{}
		}
		frames = append(frames, connector.Frame{
			Name:   name,
			Fields: []connector.Field{{Name: "time", Type: connector.TypeTime}, {Name: "value", Type: connector.TypeNumber, Labels: labels, Unit: q.Unit}},
			Values: [][]any{ts, vals},
			Meta: connector.Meta{ExecutedQuery: describeMetric(q), Truncated: truncated, RowLimit: maxRows,
				Warnings: a.warns},
		})
	}
	return frames, nil
}

func describeMetric(q metricQuery) string {
	if q.Expression != "" {
		return q.Expression
	}
	var d []string
	for k, v := range q.Dimensions {
		d = append(d, k+"="+v)
	}
	sort.Strings(d)
	return fmt.Sprintf("%s %s/%s{%s}", q.Stat, q.Namespace, q.MetricName, strings.Join(d, ","))
}

// ---- ListMetrics ----

type xmlListMetrics struct {
	Metrics []struct {
		Namespace  string `xml:"Namespace"`
		MetricName string `xml:"MetricName"`
		Dimensions []struct {
			Name  string `xml:"Name"`
			Value string `xml:"Value"`
		} `xml:"Dimensions>member"`
	} `xml:"ListMetricsResult>Metrics>member"`
	NextToken string `xml:"ListMetricsResult>NextToken"`
}

func (s *session) listMetrics(ctx context.Context, namespace, metricName string, maxRows int) ([]connector.Frame, error) {
	var ns, names []any
	var dims []any
	truncated := false
	token := ""
	for page := 0; ; page++ {
		if page >= maxPages {
			truncated = true
			break
		}
		v := url.Values{"Action": {"ListMetrics"}, "Version": {"2010-08-01"}}
		if namespace != "" {
			v.Set("Namespace", namespace)
		}
		if metricName != "" {
			v.Set("MetricName", metricName)
		}
		if token != "" {
			v.Set("NextToken", token)
		}
		body, err := s.post(ctx, "monitoring", "application/x-www-form-urlencoded; charset=utf-8", "", []byte(v.Encode()))
		if err != nil {
			return nil, err
		}
		var out xmlListMetrics
		if err := xml.Unmarshal(body, &out); err != nil {
			return nil, apierr.New(502, "upstream_error", "malformed ListMetrics response", "")
		}
		for _, m := range out.Metrics {
			if len(ns) >= maxRows {
				truncated = true
				break
			}
			d := map[string]string{}
			for _, x := range m.Dimensions {
				d[x.Name] = x.Value
			}
			ns = append(ns, m.Namespace)
			names = append(names, m.MetricName)
			dims = append(dims, d)
		}
		if out.NextToken == "" || truncated {
			break
		}
		token = out.NextToken
	}
	if ns == nil {
		ns, names, dims = []any{}, []any{}, []any{}
	}
	return []connector.Frame{{
		Name: "metrics",
		Fields: []connector.Field{{Name: "namespace", Type: connector.TypeString},
			{Name: "metricName", Type: connector.TypeString}, {Name: "dimensions", Type: connector.TypeJSON}},
		Values: [][]any{ns, names, dims},
		Meta:   connector.Meta{ExecutedQuery: "ListMetrics " + namespace + " " + metricName, Truncated: truncated, RowLimit: maxRows},
	}}, nil
}
