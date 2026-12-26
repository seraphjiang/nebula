// Package datadog implements the read-only connector for Datadog: metrics queries (v1 query and v2
// timeseries) and logs search (v2). Only allowlisted Datadog sites are reachable.
package datadog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
)

func init() { connector.Register(&Connector{}) }

type Connector struct{}

func (*Connector) Type() string  { return "datadog" }
func (*Connector) Title() string { return "Datadog" }

// Capabilities describes the type to GET /v1/datasource-types. It accepts native queries only (no shared language).
func (*Connector) Capabilities() []string   { return []string{"logs", "metrics", "traces"} }
func (*Connector) QueryLanguages() []string { return nil }

func (*Connector) ConfigSchema() json.RawMessage {
	return json.RawMessage(`{
 "$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","additionalProperties":false,
 "properties":{
  "site":{"type":"string","default":"datadoghq.com","enum":["datadoghq.com","us3.datadoghq.com","us5.datadoghq.com","datadoghq.eu","ap1.datadoghq.com","ap2.datadoghq.com","ddog-gov.com"]},
  "timeoutSeconds":{"type":"integer","minimum":1,"maximum":300,"default":60}
 }}`)
}

func (*Connector) SecretsSchema() json.RawMessage {
	return json.RawMessage(`{
 "$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","additionalProperties":false,
 "required":["apiKey","appKey"],
 "properties":{"apiKey":{"type":"string","minLength":1},"appKey":{"type":"string","minLength":1}}}`)
}

func (*Connector) QuerySchema() json.RawMessage {
	return json.RawMessage(`{
 "$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","required":["kind"],
 "oneOf":[
  {"properties":{"kind":{"const":"metrics"},"query":{"type":"string","description":"v1 query, e.g. avg:system.cpu.user{host:web-1} by {host}"}},"required":["query"]},
  {"properties":{"kind":{"const":"metricsV2"},
    "queries":{"type":"array","minItems":1,"maxItems":20,"items":{"type":"object","required":["name","query"],"properties":{"name":{"type":"string","pattern":"^[a-zA-Z][a-zA-Z0-9_]*$"},"query":{"type":"string"}}}},
    "formulas":{"type":"array","maxItems":20,"items":{"type":"string"},"description":"e.g. a / b; default returns each query"},
    "intervalMs":{"type":"integer","minimum":1000}},"required":["queries"]},
  {"properties":{"kind":{"const":"logs"},"query":{"type":"string","default":"*"},"indexes":{"type":"array","items":{"type":"string"},"maxItems":10},
    "sort":{"enum":["timestamp","-timestamp"],"default":"-timestamp"},"maxPages":{"type":"integer","minimum":1,"maximum":50,"default":10}}}
 ]}`)
}

type queryDoc struct {
	Kind    string `json:"kind"`
	Query   string `json:"query"`
	Queries []struct {
		Name  string `json:"name"`
		Query string `json:"query"`
	} `json:"queries"`
	Formulas   []string `json:"formulas"`
	IntervalMs int64    `json:"intervalMs"`
	Indexes    []string `json:"indexes"`
	Sort       string   `json:"sort"`
	MaxPages   int      `json:"maxPages"`
}

// Test validates the API key, then runs a tiny metrics query which also proves the application key.
// MeteredBackend: every call is rate limited by the vendor, so the health probe skips this type unless opted in.
func (*Connector) MeteredBackend() bool { return true }

func (*Connector) Test(ctx context.Context, in connector.Instance) error {
	s, err := newSession(in.Config, in.Secrets)
	if err != nil {
		return err
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if _, err := s.do(ctx, "GET", "/api/v1/validate", nil, nil); err != nil {
		return timeoutErr(parent, err, "connectivity test")
	}
	to := now()
	q := url.Values{"from": {itoa(to.Add(-time.Minute).Unix())}, "to": {itoa(to.Unix())}, "query": {"avg:datadog.agent.running{*}"}}
	_, err = s.do(ctx, "GET", "/api/v1/query", q, nil)
	return timeoutErr(parent, err, "connectivity test")
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

const (
	defaultRows = 1000
	hardRows    = 100000
	logPageSize = 1000
	hardPages   = 50
)

func (*Connector) Query(ctx context.Context, in connector.Instance, req connector.Request) ([]connector.Frame, error) {
	s, err := newSession(in.Config, in.Secrets)
	if err != nil {
		return nil, err
	}
	var q queryDoc
	dec := json.NewDecoder(bytes.NewReader(req.Query))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil {
		return nil, vErr("invalid query: "+err.Error(), "See the connector query schema.")
	}
	maxRows, warns := req.MaxRows, []string(nil)
	if maxRows <= 0 {
		maxRows = defaultRows
	}
	if maxRows > hardRows {
		maxRows = hardRows
		warns = append(warns, fmt.Sprintf("maxRows capped at %d", hardRows))
	}
	if req.From.IsZero() || req.To.IsZero() || !req.To.After(req.From) {
		return nil, vErr("a time range (from < to) is required", "")
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	var frames []connector.Frame
	switch q.Kind {
	case "metrics":
		frames, err = s.metricsV1(ctx, q.Query, req.From, req.To, maxRows)
	case "metricsV2":
		frames, err = s.metricsV2(ctx, q, req.From, req.To, maxRows)
	case "logs":
		frames, err = s.logs(ctx, q, req.From, req.To, maxRows)
	default:
		return nil, vErr(`query.kind must be "metrics", "metricsV2" or "logs"`, "")
	}
	if err != nil {
		return nil, timeoutErr(parent, err, "query")
	}
	for i := range frames {
		frames[i].Meta.Warnings = append(frames[i].Meta.Warnings, warns...)
	}
	return frames, nil
}

// tagLabels turns Datadog tags ("env:prod", "bare") into series labels.
func tagLabels(tags []string) map[string]string {
	if len(tags) == 0 {
		return nil
	}
	m := make(map[string]string, len(tags))
	for _, t := range tags {
		if k, v, ok := strings.Cut(t, ":"); ok && k != "" {
			if old, dup := m[k]; dup {
				v = old + "," + v
			}
			m[k] = v
		} else if t != "" {
			m[t] = ""
		}
	}
	return m
}

// ---- metrics v1 ----

type v1Resp struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Series []struct {
		Metric      string       `json:"metric"`
		DisplayName string       `json:"display_name"`
		Expression  string       `json:"expression"`
		Scope       string       `json:"scope"`
		TagSet      []string     `json:"tag_set"`
		Pointlist   [][]*float64 `json:"pointlist"`
		Unit        []*struct {
			ShortName string `json:"short_name"`
		} `json:"unit"`
	} `json:"series"`
}

func (s *session) metricsV1(ctx context.Context, query string, from, to time.Time, maxRows int) ([]connector.Frame, error) {
	if strings.TrimSpace(query) == "" {
		return nil, vErr("query is required", "")
	}
	q := url.Values{"from": {itoa(from.Unix())}, "to": {itoa(to.Unix())}, "query": {query}}
	body, err := s.do(ctx, "GET", "/api/v1/query", q, nil)
	if err != nil {
		return nil, err
	}
	var r v1Resp
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, apierr.New(502, "upstream_error", "malformed Datadog response", "")
	}
	if r.Status == "error" {
		return nil, vErr("Datadog rejected the query: "+truncate(r.Error, 300), "")
	}
	total := 0
	truncated := false
	frames := make([]connector.Frame, 0, len(r.Series))
	for _, sr := range r.Series {
		ts, vs := []any{}, []any{}
		for _, p := range sr.Pointlist {
			if len(p) < 2 || p[0] == nil {
				continue
			}
			if total >= maxRows {
				truncated = true
				break
			}
			ts = append(ts, time.UnixMilli(int64(*p[0])).UTC().Format(time.RFC3339))
			if p[1] == nil {
				vs = append(vs, nil)
			} else {
				vs = append(vs, *p[1])
			}
			total++
		}
		labels := tagLabels(sr.TagSet)
		if labels == nil {
			labels = map[string]string{}
		}
		labels["__name__"] = sr.Metric
		unit := ""
		if len(sr.Unit) > 0 && sr.Unit[0] != nil {
			unit = sr.Unit[0].ShortName
		}
		name := sr.DisplayName
		if name == "" {
			name = sr.Expression
		}
		frames = append(frames, connector.Frame{
			Name:   name,
			Fields: []connector.Field{{Name: "time", Type: connector.TypeTime}, {Name: "value", Type: connector.TypeNumber, Labels: labels, Unit: unit}},
			Values: [][]any{ts, vs},
			Meta:   connector.Meta{ExecutedQuery: sr.Expression, Truncated: truncated, RowLimit: maxRows},
		})
	}
	return frames, nil
}

// ---- metrics v2 ----

type v2Resp struct {
	Data struct {
		Attributes struct {
			Series []struct {
				GroupTags  []string `json:"group_tags"`
				QueryIndex int      `json:"query_index"`
				Unit       []*struct {
					ShortName string `json:"short_name"`
				} `json:"unit"`
			} `json:"series"`
			Times  []int64      `json:"times"`
			Values [][]*float64 `json:"values"`
		} `json:"attributes"`
	} `json:"data"`
}

func (s *session) metricsV2(ctx context.Context, q queryDoc, from, to time.Time, maxRows int) ([]connector.Frame, error) {
	if len(q.Queries) == 0 || len(q.Queries) > 20 || len(q.Formulas) > 20 {
		return nil, vErr("queries must contain 1 to 20 entries (and at most 20 formulas)", "")
	}
	var queries, formulas []map[string]any
	names := make([]string, len(q.Queries))
	for i, x := range q.Queries {
		if x.Name == "" || strings.TrimSpace(x.Query) == "" {
			return nil, vErr("every query needs a name and a query", "")
		}
		names[i] = x.Name
		queries = append(queries, map[string]any{"data_source": "metrics", "name": x.Name, "query": x.Query})
	}
	for _, f := range q.Formulas {
		formulas = append(formulas, map[string]any{"formula": f})
	}
	if len(formulas) == 0 {
		for _, n := range names {
			formulas = append(formulas, map[string]any{"formula": n})
		}
	}
	attrs := map[string]any{"from": from.UnixMilli(), "to": to.UnixMilli(), "queries": queries, "formulas": formulas}
	if q.IntervalMs > 0 {
		attrs["interval"] = q.IntervalMs
	}
	body, err := s.do(ctx, "POST", "/api/v2/query/timeseries", nil, map[string]any{"data": map[string]any{"type": "timeseries_request", "attributes": attrs}})
	if err != nil {
		return nil, err
	}
	var r v2Resp
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, apierr.New(502, "upstream_error", "malformed Datadog response", "")
	}
	a := r.Data.Attributes
	n := len(a.Times)
	truncated := false
	if n > maxRows {
		n, truncated = maxRows, true
	}
	ts := make([]any, n)
	for i := 0; i < n; i++ {
		ts[i] = time.UnixMilli(a.Times[i]).UTC().Format(time.RFC3339)
	}
	frames := make([]connector.Frame, 0, len(a.Series))
	for i, sr := range a.Series {
		if i >= len(a.Values) {
			break
		}
		vs := make([]any, n)
		for j := 0; j < n && j < len(a.Values[i]); j++ {
			if a.Values[i][j] != nil {
				vs[j] = *a.Values[i][j]
			}
		}
		labels := tagLabels(sr.GroupTags)
		if labels == nil {
			labels = map[string]string{}
		}
		labels["__formula__"] = strconv.Itoa(sr.QueryIndex)
		unit := ""
		if len(sr.Unit) > 0 && sr.Unit[0] != nil {
			unit = sr.Unit[0].ShortName
		}
		name := "series" + strconv.Itoa(i)
		if sr.QueryIndex >= 0 && sr.QueryIndex < len(q.Formulas) {
			name = q.Formulas[sr.QueryIndex]
		} else if len(q.Formulas) == 0 && sr.QueryIndex >= 0 && sr.QueryIndex < len(names) {
			name = names[sr.QueryIndex]
		}
		keys := make([]string, 0, len(labels))
		for k := range labels {
			if !strings.HasPrefix(k, "__") {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			name += " " + k + ":" + labels[k]
		}
		frames = append(frames, connector.Frame{
			Name:   name,
			Fields: []connector.Field{{Name: "time", Type: connector.TypeTime}, {Name: "value", Type: connector.TypeNumber, Labels: labels, Unit: unit}},
			Values: [][]any{ts, vs},
			Meta:   connector.Meta{ExecutedQuery: name, Truncated: truncated, RowLimit: maxRows},
		})
	}
	return frames, nil
}

// ---- logs ----

type logsResp struct {
	Data []struct {
		ID         string `json:"id"`
		Attributes struct {
			Timestamp  string         `json:"timestamp"`
			Status     string         `json:"status"`
			Host       string         `json:"host"`
			Service    string         `json:"service"`
			Message    string         `json:"message"`
			Tags       []string       `json:"tags"`
			Attributes map[string]any `json:"attributes"`
		} `json:"attributes"`
	} `json:"data"`
	Meta struct {
		Page struct {
			After string `json:"after"`
		} `json:"page"`
	} `json:"meta"`
}

func (s *session) logs(ctx context.Context, q queryDoc, from, to time.Time, maxRows int) ([]connector.Frame, error) {
	query := q.Query
	if strings.TrimSpace(query) == "" {
		query = "*"
	}
	sortOrder := q.Sort
	if sortOrder == "" {
		sortOrder = "-timestamp"
	}
	if sortOrder != "timestamp" && sortOrder != "-timestamp" {
		return nil, vErr(`sort must be "timestamp" or "-timestamp"`, "")
	}
	pages := q.MaxPages
	if pages <= 0 {
		pages = 10
	}
	if pages > hardPages {
		pages = hardPages
	}
	if len(q.Indexes) > 10 {
		return nil, vErr("at most 10 indexes", "")
	}
	filter := map[string]any{"query": query, "from": from.UTC().Format(time.RFC3339), "to": to.UTC().Format(time.RFC3339)}
	if len(q.Indexes) > 0 {
		filter["indexes"] = q.Indexes
	}
	var ids, ts, status, host, service, msg, tags, attrs []any
	cursor := ""
	truncated := false
	for page := 0; ; page++ {
		if page >= pages {
			truncated = true
			break
		}
		size := logPageSize
		if rem := maxRows - len(ids); rem < size {
			size = rem
		}
		pg := map[string]any{"limit": size}
		if cursor != "" {
			pg["cursor"] = cursor
		}
		body, err := s.do(ctx, "POST", "/api/v2/logs/events/search", nil, map[string]any{"filter": filter, "sort": sortOrder, "page": pg})
		if err != nil {
			return nil, err
		}
		var r logsResp
		if err := json.Unmarshal(body, &r); err != nil {
			return nil, apierr.New(502, "upstream_error", "malformed Datadog response", "")
		}
		for _, e := range r.Data {
			if len(ids) >= maxRows {
				truncated = true
				break
			}
			a := e.Attributes
			ids = append(ids, e.ID)
			ts = append(ts, a.Timestamp)
			status = append(status, a.Status)
			host = append(host, a.Host)
			service = append(service, a.Service)
			msg = append(msg, a.Message)
			tags = append(tags, tagLabels(a.Tags))
			attrs = append(attrs, a.Attributes)
		}
		if r.Meta.Page.After == "" || len(r.Data) == 0 {
			break
		}
		if len(ids) >= maxRows {
			truncated = true
			break
		}
		cursor = r.Meta.Page.After
	}
	col := func(c []any) []any {
		if c == nil {
			return []any{}
		}
		return c
	}
	return []connector.Frame{{
		Name: "logs",
		Fields: []connector.Field{
			{Name: "timestamp", Type: connector.TypeTime}, {Name: "status", Type: connector.TypeString},
			{Name: "host", Type: connector.TypeString}, {Name: "service", Type: connector.TypeString},
			{Name: "message", Type: connector.TypeString}, {Name: "tags", Type: connector.TypeJSON},
			{Name: "attributes", Type: connector.TypeJSON}, {Name: "id", Type: connector.TypeString},
		},
		Values: [][]any{col(ts), col(status), col(host), col(service), col(msg), col(tags), col(attrs), col(ids)},
		Meta:   connector.Meta{ExecutedQuery: query, Truncated: truncated, RowLimit: maxRows},
	}}, nil
}
