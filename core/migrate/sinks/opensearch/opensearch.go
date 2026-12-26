// Package opensearch is the migration sink that writes OTel logs, traces and metrics into OpenSearch indices
// (otel-logs-*, otel-traces-*, otel-metrics-*), optionally as data streams (docs/MIGRATION.md, section 4.2). It
// imports only core/migrate.
package opensearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"nebula.dev/nebula/core/migrate"
)

// ID is the sink type id.
const ID = "opensearch"

var retryBase = 200 * time.Millisecond

const maxAttempts = 5

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,100}$`)

// Type is the registry entry.
func Type(owner string) migrate.SinkType {
	return migrate.SinkType{
		Descriptor: migrate.Descriptor{ID: ID, Label: "OpenSearch (otel-* indices)", Owner: owner,
			Signals: []migrate.Signal{migrate.Logs, migrate.Traces, migrate.Metrics},
			ConfigSchema: json.RawMessage(`{"type":"object","required":["baseUrl"],"additionalProperties":false,"properties":{
 "baseUrl":{"type":"string"},
 "username":{"type":"string"},
 "namespace":{"type":"string","default":"migrated"},
 "indices":{"type":"object","additionalProperties":{"type":"string"},"description":"index or data stream names by key: logs, traces, metrics"},
 "createIndices":{"type":"boolean","default":true},
 "dataStream":{"type":"boolean","default":false}}}`),
			CredentialSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"password":{"type":"string"},"token":{"type":"string"}}}`)},
		New: New,
	}
}

type sink struct {
	http   *http.Client
	base   string
	user   string
	pass   string
	token  string
	create bool
	ds     bool
	idx    map[string]string
}

// New builds the sink.
func New(_ context.Context, p migrate.Params) (migrate.Sink, error) {
	s := &sink{http: p.HTTP, create: true}
	u, _ := p.Config["baseUrl"].(string)
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
		return nil, fmt.Errorf("config.baseUrl must be an http or https URL")
	}
	s.base = strings.TrimRight(u, "/")
	s.user, _ = p.Config["username"].(string)
	s.pass, _ = p.Secret("password")
	s.token, _ = p.Secret("token")
	if c, ok := p.Config["createIndices"].(bool); ok {
		s.create = c
	}
	s.ds, _ = p.Config["dataStream"].(bool)
	ns := "migrated"
	if n, ok := p.Config["namespace"].(string); ok && n != "" {
		ns = n
	}
	s.idx = map[string]string{"logs": "otel-logs-" + ns, "traces": "otel-traces-" + ns, "metrics": "otel-metrics-" + ns}
	if m, ok := p.Config["indices"].(map[string]any); ok {
		for k, v := range m {
			if _, known := s.idx[k]; !known {
				return nil, fmt.Errorf("config.indices.%s is not one of logs, traces, metrics", k)
			}
			s.idx[k], _ = v.(string)
		}
	}
	for k, n := range s.idx {
		if !nameRe.MatchString(n) {
			return nil, fmt.Errorf("index name for %s (%q) must be lower case letters, digits, _ . -", k, n)
		}
	}
	return s, nil
}

func (s *sink) Close() error { return nil }

type permanent struct{ error }

func (s *sink) once(ctx context.Context, method, path, ctype string, body []byte) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, rd)
	if err != nil {
		return 0, nil, permanent{err}
	}
	if body != nil {
		req.Header.Set("Content-Type", ctype)
	}
	switch {
	case s.token != "":
		req.Header.Set("Authorization", "Bearer "+s.token)
	case s.user != "":
		req.SetBasicAuth(s.user, s.pass)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return 0, nil, errors.New("opensearch request failed: " + scrub(err.Error(), s.pass, s.token))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	return resp.StatusCode, b, nil
}

func scrub(msg string, secrets ...string) string {
	for _, x := range secrets {
		if x != "" {
			msg = strings.ReplaceAll(msg, x, "***")
		}
	}
	return msg
}

func backoff(ctx context.Context, a int) error {
	d := retryBase << (a - 1)
	d += time.Duration(rand.Int64N(int64(d)/4 + 1))
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// do retries network errors, 429 and 5xx; other statuses are returned to the caller.
func (s *sink) do(ctx context.Context, method, path, ctype string, body []byte) (int, []byte, error) {
	var last error
	for a := 0; a < maxAttempts; a++ {
		if a > 0 {
			if err := backoff(ctx, a); err != nil {
				return 0, nil, err
			}
		}
		code, b, err := s.once(ctx, method, path, ctype, body)
		if err != nil {
			var pe permanent
			if errors.As(err, &pe) {
				return 0, nil, err
			}
			last = err
			continue
		}
		if code == 429 || code >= 500 {
			last = fmt.Errorf("opensearch answered %d: %s", code, scrub(trunc(b), s.pass, s.token))
			continue
		}
		return code, b, nil
	}
	return 0, nil, fmt.Errorf("giving up after %d attempts: %w", maxAttempts, last)
}

func trunc(b []byte) string { return strings.TrimSpace(string(b[:min(len(b), 300)])) }

func mapping(sig string) map[string]any {
	str := map[string]any{"type": "keyword", "ignore_above": 1024}
	props := map[string]any{"@timestamp": map[string]any{"type": "date_nanos"}, "trace_id": str, "span_id": str, "service": str, "host": str,
		"resource": map[string]any{"type": "object", "dynamic": true}, "attributes": map[string]any{"type": "object", "dynamic": true}}
	switch sig {
	case "logs":
		props["severity_text"], props["severity_number"] = str, map[string]any{"type": "integer"}
		props["body"], props["scope_name"] = map[string]any{"type": "text"}, str
	case "traces":
		props["end_time"] = map[string]any{"type": "date_nanos"}
		props["parent_span_id"], props["name"], props["kind"], props["status_code"] = str, str, str, str
		props["status_message"], props["duration_ms"] = map[string]any{"type": "text"}, map[string]any{"type": "double"}
	default:
		props["name"], props["type"], props["unit"], props["temporality"] = str, str, str, str
		props["description"] = map[string]any{"type": "text"}
		props["value"], props["sum"] = map[string]any{"type": "double"}, map[string]any{"type": "double"}
		props["count"], props["monotonic"] = map[string]any{"type": "long"}, map[string]any{"type": "boolean"}
		props["bounds"], props["bucket_counts"] = map[string]any{"type": "double"}, map[string]any{"type": "long"}
	}
	return map[string]any{"dynamic_templates": []any{map[string]any{"strings": map[string]any{"path_match": "*attributes.*", "match_mapping_type": "string",
		"mapping": map[string]any{"type": "keyword", "ignore_above": 1024}}}}, "properties": props}
}

func (s *sink) Prepare(ctx context.Context) error {
	code, b, err := s.do(ctx, "GET", "/", "", nil)
	if err != nil {
		return fmt.Errorf("cannot reach OpenSearch: %w", err)
	}
	if code != 200 {
		return fmt.Errorf("opensearch answered %d: %s", code, scrub(trunc(b), s.pass, s.token))
	}
	if !s.create {
		return nil
	}
	for _, sig := range []string{"logs", "traces", "metrics"} {
		name := s.idx[sig]
		var body []byte
		var code int
		if s.ds {
			t, _ := json.Marshal(map[string]any{"index_patterns": []string{name}, "data_stream": map[string]any{}, "priority": 200,
				"template": map[string]any{"mappings": mapping(sig)}})
			if code, b, err = s.do(ctx, "PUT", "/_index_template/"+name, "application/json", t); err != nil || code >= 300 {
				return fmt.Errorf("create index template %s: %v %s", name, err, trunc(b))
			}
			code, b, err = s.do(ctx, "PUT", "/_data_stream/"+name, "application/json", nil)
		} else {
			body, _ = json.Marshal(map[string]any{"mappings": mapping(sig)})
			code, b, err = s.do(ctx, "PUT", "/"+name, "application/json", body)
		}
		if err != nil {
			return err
		}
		if code >= 300 && !strings.Contains(string(b), "already_exists") {
			return fmt.Errorf("create %s: %d %s", name, code, trunc(b))
		}
	}
	return nil
}

func tstr(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func clean(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

type item struct {
	index string
	id    string
	doc   map[string]any
}

func (s *sink) items(b migrate.Batch) []item {
	var out []item
	for _, r := range b.Logs {
		out = append(out, item{s.idx["logs"], r.ID, map[string]any{"@timestamp": tstr(r.Time), "trace_id": r.TraceID, "span_id": r.SpanID,
			"severity_text": r.SeverityText, "severity_number": r.SeverityNumber, "body": r.Body, "scope_name": r.ScopeName,
			"service": r.Resource["service.name"], "host": r.Resource["host.name"], "resource": clean(r.Resource), "attributes": clean(r.Attributes)}})
	}
	for _, r := range b.Spans {
		end := r.End
		if end.IsZero() {
			end = r.Start
		}
		out = append(out, item{s.idx["traces"], r.ID, map[string]any{"@timestamp": tstr(r.Start), "end_time": tstr(end), "duration_ms": float64(end.Sub(r.Start).Nanoseconds()) / 1e6,
			"trace_id": r.TraceID, "span_id": r.SpanID, "parent_span_id": r.ParentSpanID, "name": r.Name, "kind": r.Kind, "status_code": r.StatusCode,
			"status_message": r.StatusMessage, "service": r.Resource["service.name"], "host": r.Resource["host.name"], "resource": clean(r.Resource), "attributes": clean(r.Attributes)}})
	}
	for _, r := range b.Points {
		d := map[string]any{"@timestamp": tstr(r.Time), "name": r.Name, "type": r.Type, "unit": r.Unit, "description": r.Description,
			"service": r.Resource["service.name"], "host": r.Resource["host.name"], "resource": clean(r.Resource), "attributes": clean(r.Attributes)}
		switch r.Type {
		case migrate.MetricHistogram:
			d["count"], d["sum"], d["bounds"], d["bucket_counts"] = r.Count, r.Sum, r.Bounds, r.BucketCounts
		case migrate.MetricSum:
			d["value"], d["monotonic"], d["temporality"] = r.Value, r.Monotonic, r.Temporality
		default:
			d["value"] = r.Value
		}
		out = append(out, item{s.idx["metrics"], r.ID, d})
	}
	return out
}

func (s *sink) Write(ctx context.Context, b migrate.Batch) error {
	pending := s.items(b)
	var permFail []string
	nperm := 0
	for a := 0; len(pending) > 0 && a < maxAttempts; a++ {
		if a > 0 {
			if err := backoff(ctx, a); err != nil {
				return err
			}
		}
		var buf bytes.Buffer
		op := "index"
		if s.ds {
			op = "create"
		}
		for _, it := range pending {
			meta, _ := json.Marshal(map[string]any{op: map[string]any{"_index": it.index, "_id": it.id}})
			doc, _ := json.Marshal(it.doc)
			buf.Write(meta)
			buf.WriteByte('\n')
			buf.Write(doc)
			buf.WriteByte('\n')
		}
		code, resp, err := s.do(ctx, "POST", "/_bulk", "application/x-ndjson", buf.Bytes())
		if err != nil {
			return err
		}
		if code != 200 {
			return fmt.Errorf("bulk request refused with %d: %s", code, scrub(trunc(resp), s.pass, s.token))
		}
		var r struct {
			Errors bool                         `json:"errors"`
			Items  []map[string]json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(resp, &r); err != nil {
			return fmt.Errorf("bulk response unreadable: %w", err)
		}
		if !r.Errors {
			pending = nil
			break
		}
		var retry []item
		for i, m := range r.Items {
			if i >= len(pending) {
				break
			}
			for _, raw := range m {
				var st struct {
					Status int `json:"status"`
					Error  struct {
						Type   string `json:"type"`
						Reason string `json:"reason"`
					} `json:"error"`
				}
				_ = json.Unmarshal(raw, &st)
				switch {
				case st.Status < 300, s.ds && st.Status == 409: // stored, or a replay into a data stream
				case st.Status == 429 || st.Status >= 500:
					retry = append(retry, pending[i])
				default:
					nperm++
					if len(permFail) < 3 {
						permFail = append(permFail, fmt.Sprintf("%d %s: %s", st.Status, st.Error.Type, st.Error.Reason))
					}
				}
			}
		}
		pending = retry
	}
	if len(pending) > 0 {
		nperm += len(pending)
		permFail = append(permFail, fmt.Sprintf("%d documents still rejected as overloaded after %d attempts", len(pending), maxAttempts))
	}
	if nperm > 0 {
		return fmt.Errorf("%d documents were not stored, first reasons: %s", nperm, strings.Join(permFail, "; "))
	}
	return nil
}

func (s *sink) Count(ctx context.Context, q migrate.CountQuery) (int64, error) {
	key := string(q.Signal)
	idx := s.idx[key]
	_, _, _ = s.do(ctx, "POST", "/"+idx+"/_refresh", "", nil)
	filter := []any{map[string]any{"range": map[string]any{"@timestamp": map[string]any{"gte": tstr(q.Window.From), "lt": tstr(q.Window.To)}}}}
	if q.Name != "" {
		filter = append(filter, map[string]any{"term": map[string]any{"name": q.Name}})
	}
	body, _ := json.Marshal(map[string]any{"query": map[string]any{"bool": map[string]any{"filter": filter}}})
	code, b, err := s.do(ctx, "POST", "/"+idx+"/_count", "application/json", body)
	if err != nil {
		return 0, err
	}
	if code != 200 {
		return 0, fmt.Errorf("count answered %d: %s", code, scrub(trunc(b), s.pass, s.token))
	}
	var r struct {
		Count int64 `json:"count"`
	}
	return r.Count, json.Unmarshal(b, &r)
}

func ptime(v any) time.Time {
	s, _ := v.(string)
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t.UTC()
}

func smap(v any) map[string]string {
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, x := range m {
		out[k], _ = x.(string)
	}
	return out
}

func fnum(v any) float64 { f, _ := v.(float64); return f }
func fstr(v any) string  { s, _ := v.(string); return s }

func (s *sink) Fetch(ctx context.Context, sig migrate.Signal, ids []string) (migrate.Batch, error) {
	var out migrate.Batch
	if len(ids) == 0 {
		return out, nil
	}
	idx := s.idx[string(sig)]
	body, _ := json.Marshal(map[string]any{"size": len(ids), "query": map[string]any{"ids": map[string]any{"values": ids}}})
	code, b, err := s.do(ctx, "POST", "/"+idx+"/_search", "application/json", body)
	if err != nil {
		return out, err
	}
	if code != 200 {
		return out, fmt.Errorf("search answered %d: %s", code, scrub(trunc(b), s.pass, s.token))
	}
	var r struct {
		Hits struct {
			Hits []struct {
				ID  string         `json:"_id"`
				Src map[string]any `json:"_source"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return out, err
	}
	for _, h := range r.Hits.Hits {
		m := h.Src
		switch sig {
		case migrate.Logs:
			out.Logs = append(out.Logs, migrate.LogRecord{ID: h.ID, Time: ptime(m["@timestamp"]), TraceID: fstr(m["trace_id"]), SpanID: fstr(m["span_id"]),
				SeverityText: fstr(m["severity_text"]), SeverityNumber: int(fnum(m["severity_number"])), Body: fstr(m["body"]), ScopeName: fstr(m["scope_name"]),
				Resource: smap(m["resource"]), Attributes: smap(m["attributes"])})
		case migrate.Traces:
			out.Spans = append(out.Spans, migrate.Span{ID: h.ID, TraceID: fstr(m["trace_id"]), SpanID: fstr(m["span_id"]), ParentSpanID: fstr(m["parent_span_id"]),
				Name: fstr(m["name"]), Kind: fstr(m["kind"]), Start: ptime(m["@timestamp"]), End: ptime(m["end_time"]), StatusCode: fstr(m["status_code"]),
				StatusMessage: fstr(m["status_message"]), Resource: smap(m["resource"]), Attributes: smap(m["attributes"])})
		default:
			p := migrate.MetricPoint{ID: h.ID, Name: fstr(m["name"]), Type: fstr(m["type"]), Unit: fstr(m["unit"]), Description: fstr(m["description"]), Time: ptime(m["@timestamp"]),
				Value: fnum(m["value"]), Count: uint64(fnum(m["count"])), Sum: fnum(m["sum"]), Resource: smap(m["resource"]), Attributes: smap(m["attributes"])}
			p.Monotonic, _ = m["monotonic"].(bool)
			if a, ok := m["bounds"].([]any); ok {
				for _, x := range a {
					p.Bounds = append(p.Bounds, fnum(x))
				}
			}
			if a, ok := m["bucket_counts"].([]any); ok {
				for _, x := range a {
					p.BucketCounts = append(p.BucketCounts, uint64(fnum(x)))
				}
			}
			out.Points = append(out.Points, p)
		}
	}
	return out, nil
}
