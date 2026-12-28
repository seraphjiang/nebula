// Package corr carries the correlation id and the W3C trace context of one user action through every hop of the server
// (X43.2, ADR 0008, docs/OBSERVABILITY-E2E.md section 3). It is a leaf package (standard library plus the redaction engine) so
// that the HTTP layer, audit, the query path, the extension host and the scheduler can all use it.
//
// Rules (S-070): a value that arrives from a client is parsed strictly (fixed length, fixed alphabet); a value that does not
// parse is replaced by a fresh one and never copied anywhere, not even into a log line. Ids are identifiers only: they are never
// an input to authorization, the tenant, rate limits or the sampling decision (the sampled flag a client sends is ignored; the
// server decides).
package corr

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"log/slog"
	mrand "math/rand/v2"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/redact"
)

// Header names.
const (
	HeaderCorrelation = "X-Nebula-Correlation"
	HeaderRequestID   = "X-Request-Id"
	HeaderTraceparent = "Traceparent"
	HeaderTraceresp   = "Traceresponse"
)

// Info is the context of one request or one unit of background work.
type Info struct {
	Correlation  string // c_ plus 26 base32 characters
	RequestID    string // 16 hex characters, one per HTTP request
	TraceID      string // 32 lower hex
	SpanID       string // 16 lower hex, the span of the code running now
	ParentSpanID string // the caller's span (a validated client value, or the parent span of a child)
	Sampled      bool   // the server's decision
	// FromClient says the correlation id and the trace id came from the caller (they validated). It never changes behavior.
	FromClient bool
}

type ctxKey struct{}

// With returns a context that carries info.
func With(ctx context.Context, i Info) context.Context { return context.WithValue(ctx, ctxKey{}, i) }

// From returns the info in ctx (the zero Info when there is none).
func From(ctx context.Context) Info { i, _ := ctx.Value(ctxKey{}).(Info); return i }

// CorrelationID returns the correlation id of ctx, or "".
func CorrelationID(ctx context.Context) string { return From(ctx).Correlation }

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewCorrelation mints a correlation id: "c_" and 16 random bytes in lower case base32 (28 characters).
func NewCorrelation() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return "c_" + strings.ToLower(b32.EncodeToString(b[:]))
}

// ParseCorrelation accepts exactly the format NewCorrelation produces.
func ParseCorrelation(s string) (string, bool) {
	if len(s) != 28 || s[0] != 'c' || s[1] != '_' {
		return "", false
	}
	for i := 2; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '2' && c <= '7') {
			return "", false
		}
	}
	return s, true
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// NewRequestID mints a request id (16 hex characters).
func NewRequestID() string { return randHex(8) }

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func allZero(s string) bool { return strings.Trim(s, "0") == "" }

// ParseTraceparent parses a W3C traceparent strictly: exactly "00-<32 lower hex>-<16 lower hex>-<2 lower hex>" (55 characters),
// no all zero ids. Upper case, other versions, extra fields and any other character are refused (a refused header is replaced,
// never echoed). The flags are returned for completeness; the server does not honor them.
func ParseTraceparent(s string) (traceID, parentID string, flags byte, ok bool) {
	if len(s) != 55 || s[2] != '-' || s[35] != '-' || s[52] != '-' || s[:2] != "00" {
		return "", "", 0, false
	}
	t, p, f := s[3:35], s[36:52], s[53:55]
	if !isLowerHex(t) || !isLowerHex(p) || !isLowerHex(f) || allZero(t) || allZero(p) {
		return "", "", 0, false
	}
	fb, _ := hex.DecodeString(f)
	return t, p, fb[0], true
}

// Traceparent formats the W3C header for info (flags 01 when sampled).
func (i Info) Traceparent() string {
	fl := "00"
	if i.Sampled {
		fl = "01"
	}
	return "00-" + i.TraceID + "-" + i.SpanID + "-" + fl
}

var sampleRate atomic.Uint32 // percent, 0 to 100; default 10 (set by SetSampling)

func init() { sampleRate.Store(10) }

// SetSampling sets the head sampling rate in percent (the operator's setting; never the client's).
func SetSampling(percent int) {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	sampleRate.Store(uint32(percent))
}

// sampledNow is the head sampling decision: a fresh random draw per request against the operator's rate. It is never a function
// of an id a client chose (R60-04: a chosen trace id could force "always" or "never"). A client trace id is kept for correlation
// only. Internal hops that must agree on the decision carry it in the server's own traceparent flags (Info.Traceparent); this
// package does not read flags from outside.
func sampledNow() bool {
	p := sampleRate.Load()
	if p == 0 {
		return false
	}
	if p >= 100 {
		return true
	}
	return uint32(mrand.IntN(100)) < p
}

// Begin reads the incoming headers of r, validates them, and returns r with the Info in its context plus the Info. It is
// idempotent: when the context already carries an Info (an outer middleware ran first) that Info is kept. Invalid or absent
// client values are replaced. The server always creates its own span id; a valid client traceparent only supplies the trace id
// and the parent span id.
func Begin(r *http.Request) (*http.Request, Info) {
	if i := From(r.Context()); i.Correlation != "" && i.TraceID != "" {
		return r, i
	}
	var i Info
	if c, ok := ParseCorrelation(r.Header.Get(HeaderCorrelation)); ok {
		i.Correlation, i.FromClient = c, true
	} else {
		i.Correlation = NewCorrelation()
	}
	if t, p, _, ok := ParseTraceparent(r.Header.Get(HeaderTraceparent)); ok {
		i.TraceID, i.ParentSpanID = t, p
		i.FromClient = true
	} else {
		i.TraceID = randHex(16)
		i.FromClient = false
	}
	i.SpanID = randHex(8)
	i.RequestID = NewRequestID()
	i.Sampled = sampledNow()
	return r.WithContext(With(r.Context(), i)), i
}

// SetResponseHeaders sends the ids back: the shell and the journey recorder store them. Values are server minted or validated.
func SetResponseHeaders(h http.Header, i Info) {
	h.Set(HeaderRequestID, i.RequestID)
	h.Set(HeaderCorrelation, i.Correlation)
	h.Set(HeaderTraceresp, i.Traceparent())
}

// Detached starts a unit of background work (a scheduled job, a probe, a signed trigger): a fresh correlation id and a fresh
// trace. The caller's id is not kept (no link yet; a workflow run will carry its starter's id in its own record).
func Detached(ctx context.Context) context.Context {
	i := Info{Correlation: NewCorrelation(), TraceID: randHex(16), SpanID: randHex(8), RequestID: NewRequestID()}
	i.Sampled = sampledNow()
	return With(ctx, i)
}

// Inject writes the context onto an outgoing request that stays inside Nebula (a workflow envelope, an executor RPC). Never
// call it for a datasource or any third party unless that datasource opted in (OBSERVABILITY-E2E 3.1).
func Inject(h http.Header, ctx context.Context) {
	i := From(ctx)
	if i.Correlation == "" {
		return
	}
	h.Set(HeaderCorrelation, i.Correlation)
	h.Set(HeaderTraceparent, i.Traceparent())
}

// LogAttrs is what the log handler adds to every record made with ctx: ids minted or validated by the server.
func LogAttrs(ctx context.Context) []slog.Attr {
	i := From(ctx)
	if i.Correlation == "" {
		return nil
	}
	a := []slog.Attr{slog.String("correlationId", i.Correlation), slog.String("traceId", i.TraceID), slog.String("spanId", i.SpanID)}
	return a
}

// ---- spans ----

// SpanRecord is a finished span handed to the sink. Names come from templates; attribute keys are on the allow list.
type SpanRecord struct {
	Name         string
	Correlation  string
	TraceID      string
	SpanID       string
	ParentSpanID string
	Start, End   time.Time
	Attrs        map[string]any
	ErrorClass   string // "" when the span ended without an error
	Sampled      bool
}

var sink atomic.Pointer[func(SpanRecord)]

// SetSpanSink installs the exporter (nil removes it). Spans are produced only when a sink is set and the trace is sampled.
func SetSpanSink(f func(SpanRecord)) {
	if f == nil {
		sink.Store(nil)
		return
	}
	sink.Store(&f)
}

// AllowedAttrs is the allow list of span attribute keys (OBSERVABILITY-E2E 3.1). Unknown keys are dropped, not redacted.
var AllowedAttrs = map[string]bool{
	"tenant": true, "principal.kind": true, "operation.id": true, "http.method": true, "http.route": true, "http.status": true,
	"datasource.id": true, "datasource.type": true, "language": true, "rows": true, "bytes": true, "cache": true, "limit": true,
	"query.hash": true, "query.len": true, "extension.id": true, "host.call": true, "workflow.id": true, "workflow.version": true,
	"run.id": true, "step.id": true, "step.type": true, "attempt": true, "state": true, "executor.class": true, "job.id": true,
	"run.key": true, "decision": true, "action": true, "resource.type": true, "component": true, "outcome": true,
}

// Span is a child span in progress. A nil *Span is valid and does nothing (no sink, not sampled).
type Span struct {
	rec   SpanRecord
	attrs map[string]any
}

// Start begins a child span of the span in ctx and returns a context for the work below it. name must be a template
// ("queryengine.source", "wasm.host_call"), never user input; anything else is replaced by "invalid.name".
func Start(ctx context.Context, name string) (context.Context, *Span) {
	i := From(ctx)
	if i.TraceID == "" {
		return ctx, nil
	}
	child := i
	child.ParentSpanID, child.SpanID = i.SpanID, randHex(8)
	ctx = With(ctx, child)
	if sink.Load() == nil || !i.Sampled {
		return ctx, nil
	}
	if !validName(name) {
		name = "invalid.name"
	}
	return ctx, &Span{rec: SpanRecord{Name: name, Correlation: i.Correlation, TraceID: i.TraceID, SpanID: child.SpanID, ParentSpanID: i.SpanID, Start: time.Now(), Sampled: true}, attrs: map[string]any{}}
}

func validName(n string) bool {
	if n == "" || len(n) > 96 {
		return false
	}
	for i := 0; i < len(n); i++ {
		c := n[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == ' ' || c == '/' || c == ':' || c == '-') {
			return false
		}
	}
	return true
}

// Set records an attribute when its key is on the allow list and the span is live (at most 32 attributes).
func (s *Span) Set(key string, v any) *Span {
	if s == nil || !AllowedAttrs[key] || len(s.attrs) >= 32 {
		return s
	}
	s.attrs[key] = v
	return s
}

// End finishes the span; err (when not nil) only contributes its class, never its text.
func (s *Span) End(err error) {
	if s == nil {
		return
	}
	s.rec.End = time.Now()
	if err != nil {
		s.rec.ErrorClass = errorClass(err)
	}
	// values pass the engine on their way out (sink "trace.attr"): capped, secrets and personal data masked
	out, _ := redact.Default().Apply(context.Background(), redact.SinkTraceAttr, s.attrs)
	s.rec.Attrs, _ = out.(map[string]any)
	if f := sink.Load(); f != nil {
		(*f)(s.rec)
	}
}

func errorClass(err error) string {
	var ae *apierr.Error
	if errors.As(err, &ae) && validName(ae.Code) {
		return ae.Code
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return "error"
}
