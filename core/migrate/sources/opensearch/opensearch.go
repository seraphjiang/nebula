// Package opensearch is the migration source that reads OTel-style, ECS or generic OpenSearch indices with the scroll
// API and maps documents to OTel logs and spans (docs/MIGRATION.md, section 3.4). It imports only core/migrate.
package opensearch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/migrate"
)

// ID is the source type id.
const ID = "opensearch"

const pageSize = 1000

// Type is the registry entry.
func Type(owner string) migrate.SourceType {
	return migrate.SourceType{
		Descriptor: migrate.Descriptor{ID: ID, Label: "OpenSearch", Owner: owner, QueryLanguage: "lucene",
			Signals: []migrate.Signal{migrate.Logs, migrate.Traces},
			ConfigSchema: json.RawMessage(`{"type":"object","required":["baseUrl"],"additionalProperties":false,"properties":{
 "baseUrl":{"type":"string"},
 "username":{"type":"string"}}}`),
			CredentialSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"password":{"type":"string"},"token":{"type":"string"}}}`)},
		New: New,
	}
}

type indexMap struct {
	Schema string            `json:"schema"` // otel, ecs, generic
	Signal string            `json:"signal"` // logs, traces
	Fields map[string]string `json:"fields"`
}

type source struct {
	http    *http.Client
	base    string
	user    string
	pass    string
	token   string
	sel     migrate.Selection
	indices map[string]indexMap
}

// New builds the source.
func New(_ context.Context, p migrate.Params) (migrate.Source, error) {
	s := &source{http: p.HTTP, sel: p.Selection, indices: map[string]indexMap{}}
	u, _ := p.Config["baseUrl"].(string)
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
		return nil, fmt.Errorf("config.baseUrl must be an http or https URL")
	}
	s.base = strings.TrimRight(u, "/")
	s.user, _ = p.Config["username"].(string)
	s.pass, _ = p.Secret("password")
	s.token, _ = p.Secret("token")
	if m, ok := p.Selection.Options["mapping"]; ok {
		b, _ := json.Marshal(m)
		var mm struct {
			Indices map[string]indexMap `json:"indices"`
		}
		if err := json.Unmarshal(b, &mm); err != nil {
			return nil, fmt.Errorf("source mapping: %w", err)
		}
		s.indices = mm.Indices
	}
	return s, nil
}

func (s *source) Close() error { return nil }

func (s *source) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch {
	case s.token != "":
		req.Header.Set("Authorization", "Bearer "+s.token)
	case s.user != "":
		req.SetBasicAuth(s.user, s.pass)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("opensearch request failed: %s", strings.ReplaceAll(err.Error(), s.pass, "***"))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("opensearch answered %d: %s", resp.StatusCode, strings.TrimSpace(string(b[:min(len(b), 300)])))
	}
	return b, nil
}

// mappingFor returns the configured mapping of an index (first matching glob, longest key preferred by order of map is not stable, so exact match first).
func (s *source) mappingFor(index string) indexMap {
	if m, ok := s.indices[index]; ok {
		return m
	}
	for g, m := range s.indices {
		if migrate.Match([]string{g}, index) {
			return m
		}
	}
	return indexMap{}
}

func flattenProps(prefix string, props map[string]any, out map[string]bool) {
	for k, v := range props {
		m, _ := v.(map[string]any)
		name := prefix + k
		if sub, ok := m["properties"].(map[string]any); ok {
			flattenProps(name+".", sub, out)
		} else {
			out[name] = true
		}
	}
}

func (s *source) Discover(ctx context.Context) ([]migrate.Stream, error) {
	b, err := s.do(ctx, "GET", "/_cat/indices/*?format=json&h=index,docs.count&expand_wildcards=open", nil)
	if err != nil {
		return nil, err
	}
	var cat []struct {
		Index string `json:"index"`
		Docs  string `json:"docs.count"`
	}
	if err := json.Unmarshal(b, &cat); err != nil {
		return nil, err
	}
	var out []migrate.Stream
	for _, c := range cat {
		if strings.HasPrefix(c.Index, ".") || !s.sel.Selected(c.Index) {
			continue
		}
		im := s.mappingFor(c.Index)
		mb, err := s.do(ctx, "GET", "/"+url.PathEscape(c.Index)+"/_mapping", nil)
		if err != nil {
			return nil, err
		}
		var mp map[string]struct {
			Mappings struct {
				Properties map[string]any `json:"properties"`
			} `json:"mappings"`
		}
		if err := json.Unmarshal(mb, &mp); err != nil {
			return nil, err
		}
		props := map[string]bool{}
		for _, e := range mp {
			flattenProps("", e.Mappings.Properties, props)
		}
		schema := im.Schema
		if schema == "" {
			switch {
			case props["ecs.version"] || props["log.level"]:
				schema = "ecs"
			case props["trace_id"] || props["severity_text"] || props["body"]:
				schema = "otel"
			default:
				schema = "generic"
			}
		}
		sig := migrate.Signal(im.Signal)
		if sig == "" {
			sig = migrate.Logs
			if schema == "otel" && props["span_id"] && (props["parent_span_id"] || props["end_time"] || props["duration_ms"]) {
				sig = migrate.Traces
			}
		}
		if !sig.Valid() || sig == migrate.Metrics {
			return nil, fmt.Errorf("index %s: signal %q is not supported (logs or traces)", c.Index, im.Signal)
		}
		tf := "@timestamp"
		if f := im.Fields["time"]; f != "" {
			tf = f
		}
		if schema == "generic" && im.Fields["time"] == "" && !props["@timestamp"] {
			return nil, fmt.Errorf("index %s has no @timestamp; set mapping.indices.%s.fields.time", c.Index, c.Index)
		}
		st := migrate.Stream{ID: "index:" + c.Index, Signal: sig, Name: c.Index, Meta: map[string]string{"schema": schema, "timeField": tf}}
		st.Est, _ = strconv.ParseInt(c.Docs, 10, 64)
		ab, err := s.do(ctx, "POST", "/"+url.PathEscape(c.Index)+"/_search?size=0", map[string]any{"aggs": map[string]any{
			"lo": map[string]any{"min": map[string]any{"field": tf}}, "hi": map[string]any{"max": map[string]any{"field": tf}}}})
		if err == nil {
			var ar struct {
				Aggs struct {
					Lo struct{ Value *float64 } `json:"lo"`
					Hi struct{ Value *float64 } `json:"hi"`
				} `json:"aggregations"`
			}
			if json.Unmarshal(ab, &ar) == nil && ar.Aggs.Lo.Value != nil && ar.Aggs.Hi.Value != nil {
				st.Min, st.Max = time.UnixMilli(int64(*ar.Aggs.Lo.Value)).UTC(), time.UnixMilli(int64(*ar.Aggs.Hi.Value)).UTC()
			}
		}
		out = append(out, st)
	}
	return out, nil
}

func (s *source) query(tf string, w migrate.Window) map[string]any {
	filter := []any{map[string]any{"range": map[string]any{tf: map[string]any{
		"gte": w.From.UTC().Format(time.RFC3339Nano), "lt": w.To.UTC().Format(time.RFC3339Nano), "format": "strict_date_optional_time_nanos"}}}}
	if s.sel.Filter != "" {
		filter = append(filter, map[string]any{"query_string": map[string]any{"query": s.sel.Filter}})
	}
	return map[string]any{"bool": map[string]any{"filter": filter}}
}

func (s *source) Count(ctx context.Context, st migrate.Stream, w migrate.Window) (int64, error) {
	b, err := s.do(ctx, "POST", "/"+url.PathEscape(st.Name)+"/_count", map[string]any{"query": s.query(st.Meta["timeField"], w)})
	if err != nil {
		return 0, err
	}
	var r struct {
		Count int64 `json:"count"`
	}
	return r.Count, json.Unmarshal(b, &r)
}

type hit struct {
	ID  string         `json:"_id"`
	Src map[string]any `json:"_source"`
}

type page struct {
	ScrollID string `json:"_scroll_id"`
	Hits     struct {
		Hits []hit `json:"hits"`
	} `json:"hits"`
}

func (s *source) Read(ctx context.Context, st migrate.Stream, w migrate.Window, emit func(migrate.Batch) error) error {
	im := s.mappingFor(st.Name)
	b, err := s.do(ctx, "POST", "/"+url.PathEscape(st.Name)+"/_search?scroll=2m", map[string]any{"size": pageSize, "sort": []any{"_doc"}, "query": s.query(st.Meta["timeField"], w)})
	var pg page
	var scrollID string
	defer func() {
		if scrollID != "" {
			_, _ = s.do(context.WithoutCancel(ctx), "DELETE", "/_search/scroll", map[string]any{"scroll_id": scrollID})
		}
	}()
	for {
		if err != nil {
			return err
		}
		pg = page{}
		if err := json.Unmarshal(b, &pg); err != nil {
			return err
		}
		if pg.ScrollID != "" {
			scrollID = pg.ScrollID
		}
		if len(pg.Hits.Hits) == 0 {
			return nil
		}
		var batch migrate.Batch
		for _, h := range pg.Hits.Hits {
			if cerr := convert(&batch, st, im, h); cerr != nil {
				return cerr
			}
		}
		if eerr := emit(batch); eerr != nil {
			if eerr == migrate.ErrStop {
				return nil
			}
			return eerr
		}
		b, err = s.do(ctx, "POST", "/_search/scroll", map[string]any{"scroll": "2m", "scroll_id": pg.ScrollID})
	}
}

// field candidates per schema.
var cands = map[string]map[string][]string{
	"otel": {"body": {"body", "message"}, "sevText": {"severity_text"}, "sevNum": {"severity_number"}, "traceId": {"trace_id"}, "spanId": {"span_id"},
		"service": {"service", "resource.service.name", "service.name"}, "host": {"host", "resource.host.name", "host.name"}, "scope": {"scope_name"},
		"parent": {"parent_span_id"}, "name": {"name"}, "kind": {"kind"}, "status": {"status_code"}, "statusMsg": {"status_message"}, "end": {"end_time"}, "durMs": {"duration_ms"}},
	"ecs": {"body": {"message"}, "sevText": {"log.level"}, "traceId": {"trace.id"}, "spanId": {"span.id"}, "service": {"service.name"}, "host": {"host.name", "host.hostname"},
		"name": {"span.name"}, "parent": {"parent.id"}},
	"generic": {"body": {"message", "body"}, "sevText": {"level", "severity", "log_level"}, "traceId": {"trace_id", "traceId"}, "spanId": {"span_id", "spanId"},
		"service": {"service", "service.name"}, "host": {"host", "host.name", "hostname"}, "parent": {"parent_span_id"}, "name": {"name"}, "kind": {"kind"}, "status": {"status_code"}},
}

var overrideKey = map[string]string{"body": "body", "severity": "sevText", "traceId": "traceId", "spanId": "spanId", "service": "service", "host": "host",
	"name": "name", "parentSpanId": "parent", "kind": "kind", "status": "status", "end": "end", "durationMs": "durMs"}

type flat map[string]string

func (f flat) pick(c []string) string {
	for _, k := range c {
		if v, ok := f[k]; ok {
			delete(f, k)
			return v
		}
	}
	return ""
}

func convert(b *migrate.Batch, st migrate.Stream, im indexMap, h hit) error {
	f := flat{}
	migrate.Flatten(f, "", h.Src)
	schema := st.Meta["schema"]
	c := map[string][]string{}
	for k, v := range cands[schema] {
		c[k] = v
	}
	for src, key := range overrideKey {
		if v := im.Fields[src]; v != "" {
			c[key] = append([]string{v}, c[key]...)
		}
	}
	tf := st.Meta["timeField"]
	ts, ok := f[tf]
	if !ok {
		return fmt.Errorf("index %s document %s has no %s", st.Name, h.ID, tf)
	}
	delete(f, tf)
	t, err := migrate.ParseTime(ts)
	if err != nil {
		if n, e2 := strconv.ParseFloat(ts, 64); e2 == nil {
			t = time.UnixMilli(int64(n)).UTC()
		} else {
			return fmt.Errorf("index %s document %s: %v", st.Name, h.ID, err)
		}
	}
	id := migrate.ID("opensearch", st.Name, h.ID)
	res := map[string]string{}
	svc, host := f.pick(c["service"]), f.pick(c["host"])
	if svc != "" {
		res["service.name"] = svc
	}
	if host != "" {
		res["host.name"] = host
	}
	var attr map[string]string
	rest := func() {
		attr = map[string]string{}
		for k, v := range f {
			switch {
			case strings.HasPrefix(k, "resource."):
				if _, dup := res[k[9:]]; !dup {
					res[k[9:]] = v
				}
			case strings.HasPrefix(k, "attributes."):
				attr[k[11:]] = v
			case strings.HasPrefix(k, "labels."):
				attr[k[7:]] = v
			case schema == "ecs" && (strings.HasPrefix(k, "service.") || strings.HasPrefix(k, "host.") || strings.HasPrefix(k, "cloud.") ||
				strings.HasPrefix(k, "container.") || strings.HasPrefix(k, "kubernetes.")):
				if _, dup := res[k]; !dup {
					res[k] = v
				}
			case k == "ecs.version" || k == "@version":
			default:
				attr[k] = v
			}
		}
	}
	if st.Signal == migrate.Traces {
		sp := migrate.Span{ID: id, Start: t, TraceID: migrate.NormTraceID(f.pick(c["traceId"])), SpanID: migrate.NormSpanID(f.pick(c["spanId"])),
			ParentSpanID: migrate.NormSpanID(f.pick(c["parent"])), Name: f.pick(c["name"]), Kind: migrate.NormKind(f.pick(c["kind"])),
			StatusCode: migrate.NormStatus(f.pick(c["status"])), StatusMessage: f.pick(c["statusMsg"])}
		if e := f.pick(c["end"]); e != "" {
			if et, err := migrate.ParseTime(e); err == nil {
				sp.End = et
			}
		}
		if d := f.pick(c["durMs"]); d != "" && sp.End.IsZero() {
			if ms, err := strconv.ParseFloat(d, 64); err == nil {
				sp.End = t.Add(time.Duration(ms * float64(time.Millisecond)))
			}
		}
		rest()
		sp.Resource, sp.Attributes = res, attr
		b.Spans = append(b.Spans, sp)
		return nil
	}
	txt, num := migrate.NormSeverity(f.pick(c["sevText"]))
	if n, err := strconv.Atoi(f.pick(c["sevNum"])); err == nil && n >= 1 && n <= 24 {
		num = n
		if txt == "" {
			txt = migrate.SeverityFromNumber(n)
		}
	}
	lr := migrate.LogRecord{ID: id, Time: t, Body: f.pick(c["body"]), SeverityText: txt, SeverityNumber: num, ScopeName: f.pick(c["scope"]),
		TraceID: migrate.NormTraceID(f.pick(c["traceId"])), SpanID: migrate.NormSpanID(f.pick(c["spanId"]))}
	rest()
	lr.Resource, lr.Attributes = res, attr
	b.Logs = append(b.Logs, lr)
	return nil
}
