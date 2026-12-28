// Package telemetry emits OpenTelemetry-compatible request traces over OTLP/HTTP (JSON encoding) with no
// third-party dependencies. It is opt-in (`nebula serve --telemetry`).
//
// Privacy: spans carry only the HTTP method, a normalized route (identifier-looking path segments collapsed to
// ":id", query string dropped), the status code and the tenant id. No user id, name, IP address, header,
// query value or body is ever recorded. The tenant id is a customer identifier, not an end-user one; operators
// who do not want it in their collector can turn it off with --telemetry-no-tenant.
package telemetry

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nebula.dev/nebula/core/server/corr"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

type Config struct {
	Endpoint      string // OTLP/HTTP base, e.g. http://collector:4318 ; "/v1/traces" is appended
	ServiceName   string
	Version       string
	OmitTenant    bool
	FlushInterval time.Duration // default 5s
	MaxQueue      int           // spans buffered before dropping, default 2048
	Client        *http.Client  // default: 5s timeout
}

type kv struct {
	Key   string `json:"key"`
	Value val    `json:"value"`
}
type val struct {
	S *string `json:"stringValue,omitempty"`
	I *string `json:"intValue,omitempty"`
}

func sv(k, v string) kv { return kv{k, val{S: &v}} }
func iv(k string, v int) kv {
	s := strconv.Itoa(v)
	return kv{k, val{I: &s}}
}

type span struct {
	TraceID           string `json:"traceId"`
	SpanID            string `json:"spanId"`
	ParentSpanID      string `json:"parentSpanId,omitempty"`
	Name              string `json:"name"`
	Kind              int    `json:"kind"` // 2 = SERVER
	StartTimeUnixNano string `json:"startTimeUnixNano"`
	EndTimeUnixNano   string `json:"endTimeUnixNano"`
	Attributes        []kv   `json:"attributes"`
	Status            struct {
		Code int `json:"code"` // 0 unset, 2 error
	} `json:"status"`
}

// Exporter batches spans and posts them to the collector. Export failures never affect requests.
type Exporter struct {
	cfg     Config
	url     string
	mu      sync.Mutex
	queue   []span
	dropped atomic.Int64
	stop    chan struct{}
	done    chan struct{}
	once    sync.Once
}

func New(cfg Config) (*Exporter, error) {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("telemetry: endpoint must be an http(s) URL, got %q", cfg.Endpoint)
	}
	if u.User != nil {
		return nil, errors.New("telemetry: credentials in the endpoint URL are not allowed")
	}
	if cfg.ServiceName == "" {
		cfg.ServiceName = "nebula"
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = 5 * time.Second
	}
	if cfg.MaxQueue <= 0 {
		cfg.MaxQueue = 2048
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: 5 * time.Second}
	}
	e := &Exporter{cfg: cfg, url: strings.TrimRight(cfg.Endpoint, "/") + "/v1/traces", stop: make(chan struct{}), done: make(chan struct{})}
	go e.loop()
	return e, nil
}

func (e *Exporter) loop() {
	defer close(e.done)
	t := time.NewTicker(e.cfg.FlushInterval)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			_ = e.Flush(context.Background())
		case <-e.stop:
			return
		}
	}
}

func (e *Exporter) add(s span) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.queue) >= e.cfg.MaxQueue {
		e.dropped.Add(1)
		return
	}
	e.queue = append(e.queue, s)
}

// Dropped is the number of spans discarded because the queue was full.
func (e *Exporter) Dropped() int64 { return e.dropped.Load() }

// Flush sends everything queued. On failure the batch is discarded (telemetry is best effort).
func (e *Exporter) Flush(ctx context.Context) error {
	e.mu.Lock()
	batch := e.queue
	e.queue = nil
	e.mu.Unlock()
	if len(batch) == 0 {
		return nil
	}
	body := map[string]any{"resourceSpans": []any{map[string]any{
		"resource": map[string]any{"attributes": []kv{sv("service.name", e.cfg.ServiceName), sv("service.version", e.cfg.Version)}},
		"scopeSpans": []any{map[string]any{
			"scope": map[string]any{"name": "nebula.dev/nebula/telemetry"},
			"spans": batch,
		}},
	}}}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.cfg.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("telemetry: collector returned %d", resp.StatusCode)
	}
	return nil
}

// Close stops the background loop and flushes remaining spans.
func (e *Exporter) Close() error {
	e.once.Do(func() { close(e.stop) })
	<-e.done
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return e.Flush(ctx)
}

type holderKey struct{}

// holder carries the tenant from the authenticator (inside the server) back out to the tracing middleware.
type holder struct{ tenant atomic.Pointer[string] }

// WrapAuth wraps authenticators so the tenant of a successfully authenticated request is visible to the span.
func WrapAuth(in []httpapi.Authenticator) []httpapi.Authenticator {
	out := make([]httpapi.Authenticator, len(in))
	for i, a := range in {
		out[i] = obsAuth{a}
	}
	return out
}

type obsAuth struct{ inner httpapi.Authenticator }

func (o obsAuth) Authenticate(r *http.Request) (tenant.Principal, bool) {
	p, ok := o.inner.Authenticate(r)
	if ok {
		if h, _ := r.Context().Value(holderKey{}).(*holder); h != nil {
			t := p.TenantID
			h.tenant.Store(&t)
		}
	}
	return p, ok
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(c int)           { w.status = c; w.ResponseWriter.WriteHeader(c) }
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Middleware records one server span per request and honors an incoming W3C traceparent header.
func (e *Exporter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		h := &holder{}
		// X43.2: ids come from corr (strict parsing, invalid values replaced); httpapi continues the same context.
		r, info := corr.Begin(r)
		sp := span{SpanID: info.SpanID, Kind: 2, TraceID: info.TraceID, ParentSpanID: info.ParentSpanID}
		sw := &statusWriter{ResponseWriter: w, status: 200}
		func() {
			defer func() {
				if v := recover(); v != nil {
					sw.status = 500
					e.finish(&sp, r, sw.status, h, start)
					panic(v)
				}
			}()
			next.ServeHTTP(sw, r.WithContext(context.WithValue(r.Context(), holderKey{}, h)))
		}()
		e.finish(&sp, r, sw.status, h, start)
	})
}

func (e *Exporter) finish(sp *span, r *http.Request, status int, h *holder, start time.Time) {
	route := NormalizeRoute(r.URL.Path)
	sp.Name = r.Method + " " + route
	sp.StartTimeUnixNano = strconv.FormatInt(start.UnixNano(), 10)
	sp.EndTimeUnixNano = strconv.FormatInt(time.Now().UnixNano(), 10)
	sp.Attributes = []kv{sv("http.request.method", r.Method), sv("nebula.op", sp.Name), sv("http.route", route), iv("http.response.status_code", status)}
	if t := h.tenant.Load(); t != nil && !e.cfg.OmitTenant {
		sp.Attributes = append(sp.Attributes, sv("nebula.tenant", *t))
	}
	if status >= 500 {
		sp.Status.Code = 2
	}
	e.add(*sp)
}

// NormalizeRoute keeps spans low-cardinality and free of identifiers: segments that are numeric, contain digits
// mixed with other characters, or are long (uuids, hashes, tokens) become ":id". Query strings never reach it.
func NormalizeRoute(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		if looksLikeID(s) {
			segs[i] = ":id"
		}
	}
	out := strings.Join(segs, "/")
	if len(out) > 120 {
		out = out[:120]
	}
	return out
}

func looksLikeID(s string) bool {
	if len(s) > 20 {
		return true
	}
	digits := 0
	for _, c := range s {
		if c >= '0' && c <= '9' {
			digits++
		}
	}
	return digits > 0 && (digits == len(s) || len(s) >= 8) || strings.ContainsAny(s, "@%")
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Record exports a finished child span from the corr package (query path, extension host calls, scheduler). Attribute values
// already passed the redaction engine; keys are on the allow list. Install with corr.SetSpanSink(exp.Record).
func (e *Exporter) Record(r corr.SpanRecord) {
	sp := span{TraceID: r.TraceID, SpanID: r.SpanID, ParentSpanID: r.ParentSpanID, Name: r.Name, Kind: 1,
		StartTimeUnixNano: strconv.FormatInt(r.Start.UnixNano(), 10), EndTimeUnixNano: strconv.FormatInt(r.End.UnixNano(), 10)}
	sp.Attributes = append(sp.Attributes, sv("nebula.correlation", r.Correlation))
	keys := make([]string, 0, len(r.Attrs))
	for k := range r.Attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch v := r.Attrs[k].(type) {
		case string:
			sp.Attributes = append(sp.Attributes, sv(k, v))
		case int:
			sp.Attributes = append(sp.Attributes, iv(k, v))
		case float64:
			sp.Attributes = append(sp.Attributes, iv(k, int(v)))
		case bool:
			sp.Attributes = append(sp.Attributes, sv(k, strconv.FormatBool(v)))
		}
	}
	if r.ErrorClass != "" {
		sp.Status.Code = 2
		sp.Attributes = append(sp.Attributes, sv("error.class", r.ErrorClass))
	}
	e.add(sp)
}
