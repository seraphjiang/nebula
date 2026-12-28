package queryengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/corr"
	"nebula.dev/nebula/core/server/query"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/tenant"
)

// Ceilings are the hard limits of the shell. Zero means "no ceiling of the shell" (the datasource service still applies its own
// row cap, timeout and cost guard under it).
type Ceilings struct {
	MaxRows       int
	MaxBytes      int64
	Timeout       time.Duration
	MaxConcurrent int // in flight requests per tenant
}

// Config wires the shell. Router and Authorize are required.
type Config struct {
	// Router returns the language router of the datasource service. The shell uses its languages and bindings and replaces
	// its executor with the enforcing one, so every source call passes the shell and still ends in datasource.Service.Query.
	Router func() *query.Router
	// Authorize decides whether the principal in ctx may query a datasource: scope, token allowlist, and later the datasource
	// permission of the authorization engine (X36.3e). The error is returned to the caller unchanged.
	Authorize func(ctx context.Context, datasource string) error
	Ceilings  func(ctx context.Context) Ceilings
	Auditor   Auditor
	// Redact is the redaction engine for error text (default redact.Default()).
	Redact *redact.Engine
	// Mode names the server mode in audit rows.
	Mode func(ctx context.Context) Mode
	Log  *slog.Logger
	Now  func() time.Time
}

// Shell is the enforcement shell with the proxy path. It implements Engine.
type Shell struct {
	cfg  Config
	mu   sync.Mutex
	busy map[string]int
}

var _ Engine = (*Shell)(nil)

// New returns a shell.
func New(cfg Config) *Shell {
	if cfg.Redact == nil {
		cfg.Redact = redact.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Shell{cfg: cfg, busy: map[string]int{}}
}

func (s *Shell) ceilings(ctx context.Context) Ceilings {
	if s.cfg.Ceilings == nil {
		return Ceilings{}
	}
	return s.cfg.Ceilings(ctx)
}

type runState struct {
	datasource, dsType, language, text string
	rows                               int
}

// shellExec is the SourceAccess of the proxy path: every source call the router makes passes authorization, the row ceiling and the
// timeout here, then goes to the datasource service, which applies its own guards and audit.
type shellExec struct {
	query.Executor
	s  *Shell
	st *runState
	cl Ceilings
}

func (e shellExec) Datasource(ctx context.Context, id string) (query.DatasourceInfo, error) {
	d, err := e.Executor.Datasource(ctx, id)
	if err == nil {
		e.st.datasource, e.st.dsType = d.ID, d.Type
	}
	return d, err
}

func (e shellExec) Run(ctx context.Context, id string, n query.Native) (*query.NativeResult, error) {
	e.st.datasource = id
	if err := e.s.cfg.Authorize(ctx, id); err != nil {
		return nil, err
	}
	if n.MaxRows < 0 {
		n.MaxRows = 0
	}
	if e.cl.MaxRows > 0 && (n.MaxRows == 0 || n.MaxRows > e.cl.MaxRows) {
		n.MaxRows = e.cl.MaxRows
	}
	if e.cl.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, e.cl.Timeout)
		defer cancel()
	}
	return e.Executor.Run(ctx, id, n)
}

func (s *Shell) acquire(tenantID string, max int) (func(), error) {
	if max <= 0 {
		return func() {}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy[tenantID] >= max {
		return nil, apierr.RateLimited("too many queries are running for this workspace", "Wait for a running query to finish and try again.", time.Second)
	}
	s.busy[tenantID]++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.busy[tenantID]--; s.busy[tenantID] <= 0 {
			delete(s.busy, tenantID)
		}
	}, nil
}

func hashText(t string) (string, int) {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:6]), len(t)
}

// identify takes the principal from the credential in the context and nowhere else.
func identify(ctx context.Context, r *Request) error {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return apierr.Unauthorized("missing or invalid credentials")
	}
	r.Principal = p // overwrites whatever the caller put there
	return nil
}

func (s *Shell) validate(r *Request) (SourceQuery, error) {
	if r.Combine != CombineNone || len(r.Sources) != 1 {
		return SourceQuery{}, apierr.New(http.StatusBadRequest, CodePlanInvalid, "this server runs one source per query", "Send one source. Union and federation come with the planner extension.")
	}
	if err := r.Restrict.Validate(); err != nil {
		return SourceQuery{}, err
	}
	return r.Sources[0], nil
}

// Plan validates the request, checks restrictions and authorizes an explicitly named datasource. It runs nothing.
func (s *Shell) Plan(ctx context.Context, r Request) (*PlanSummary, error) {
	if err := identify(ctx, &r); err != nil {
		return nil, err
	}
	src, err := s.validate(&r)
	if err != nil {
		return nil, s.safeErr(err)
	}
	if _, err := r.Restrict.checkSource(src); err != nil {
		return nil, s.safeErr(err)
	}
	sp := SourcePlan{Alias: src.Alias, Datasource: src.Datasource, Language: src.Language}
	if src.Datasource != "" {
		rt := s.cfg.Router()
		info, err := rt.Exec.Datasource(ctx, src.Datasource)
		if err != nil {
			return nil, s.safeErr(err)
		}
		if err := s.cfg.Authorize(ctx, src.Datasource); err != nil {
			return nil, s.safeErr(err)
		}
		sp.DatasourceType = info.Type
	}
	return &PlanSummary{Mode: "proxy", Sources: []SourcePlan{sp}}, nil
}

// Query runs one request through the shell.
func (s *Shell) Query(ctx context.Context, r Request) (res *Result, err error) {
	start := s.cfg.Now()
	ctx, span := corr.Start(ctx, "queryengine.query")
	if err := identify(ctx, &r); err != nil {
		span.End(err)
		return nil, err
	}
	st := &runState{}
	ev := AuditEvent{Time: start.UTC(), Tenant: r.Principal.TenantID, User: r.Principal.UserID, Correlation: corr.CorrelationID(ctx), Caller: r.Caller,
		RestrictionFP: r.Restrict.Fingerprint()}
	if s.cfg.Mode != nil {
		ev.Mode = string(s.cfg.Mode(ctx))
	}
	defer func() {
		ev.Duration = s.cfg.Now().Sub(start)
		ev.Datasource, ev.DatasourceType, ev.Language = st.datasource, st.dsType, st.language
		if res != nil {
			for _, f := range res.Frames {
				if len(f.Values) > 0 && len(f.Values[0]) > ev.Rows {
					ev.Rows = len(f.Values[0])
				}
			}
		}
		ev.Outcome, ev.Code = outcome(err)
		span.Set("datasource.id", ev.Datasource).Set("datasource.type", ev.DatasourceType).Set("language", ev.Language).
			Set("rows", ev.Rows).Set("bytes", ev.Bytes).Set("query.hash", ev.QueryHash).Set("query.len", ev.QueryLen).Set("outcome", ev.Outcome)
		span.End(err)
		if s.cfg.Auditor != nil {
			s.cfg.Auditor.Record(ctx, ev)
		}
	}()

	src, err := s.validate(&r)
	if err != nil {
		return nil, s.safeErr(err)
	}
	st.language = src.Language
	text := src.Query
	if text == "" {
		text = string(src.Native)
	}
	ev.QueryHash, ev.QueryLen = hashText(text)
	aliases, err := r.Restrict.checkSource(src)
	if err != nil {
		return nil, s.safeErr(err)
	}
	cl := s.ceilings(ctx)
	release, err := s.acquire(r.Principal.TenantID, cl.MaxConcurrent)
	if err != nil {
		return nil, s.safeErr(err)
	}
	defer release()

	rt := *s.cfg.Router() // a copy: shares languages and bindings, owns its executor
	rt.Exec = shellExec{Executor: rt.Exec, s: s, st: st, cl: cl}
	if !r.Now.IsZero() {
		now := r.Now
		rt.Now = func() time.Time { return now }
	}
	qr := toQuery(src, r)
	if cl.Timeout > 0 || r.Limits.Timeout > 0 {
		// the whole request, not only the source call: language analysis and shaping count too
		d := cl.Timeout
		if r.Limits.Timeout > 0 && (d == 0 || r.Limits.Timeout < d) {
			d = r.Limits.Timeout
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	out, err := rt.Run(ctx, qr)
	if err != nil {
		return nil, s.safeErr(err)
	}
	res = &Result{Frames: out.Frames, Warnings: out.Warnings,
		Plan: PlanSummary{Mode: "proxy", Sources: []SourcePlan{{Alias: src.Alias, Datasource: out.Datasource, DatasourceType: out.DatasourceType, Language: out.Language, Text: out.Text}}}}
	st.datasource, st.dsType = out.Datasource, out.DatasourceType

	// restriction on the way out, then the check of the shell itself
	if !r.Restrict.Empty() {
		res.Restricted = r.Restrict.applyToFrames(res.Frames, aliases)
		if !r.Restrict.verify(res.Frames) {
			return nil, s.safeErr(unsupported())
		}
	}
	// row ceiling of the shell (the service already applied its own cap), then bytes
	maxRows := cl.MaxRows
	if r.Limits.MaxRows > 0 && (maxRows == 0 || r.Limits.MaxRows < maxRows) {
		maxRows = r.Limits.MaxRows
	}
	if maxRows > 0 {
		for i := range res.Frames {
			f := &res.Frames[i]
			for j, col := range f.Values {
				if len(col) > maxRows {
					f.Values[j] = col[:maxRows]
					f.Meta.Truncated, f.Meta.RowLimit = true, maxRows
					res.Truncated = "rows"
				}
			}
		}
	}
	maxBytes := cl.MaxBytes
	if r.Limits.MaxBytes > 0 && (maxBytes == 0 || r.Limits.MaxBytes < maxBytes) {
		maxBytes = r.Limits.MaxBytes
	}
	ev.Bytes = frameBytes(res.Frames)
	if maxBytes > 0 && ev.Bytes > maxBytes {
		res = nil
		return nil, limitErr("bytes")
	}
	return res, nil
}

func toQuery(src SourceQuery, r Request) query.Request {
	qr := query.Request{Datasource: src.Datasource, Language: src.Language, Text: src.Query, Params: src.Params, Step: src.Step, Mode: src.Mode,
		MaxRows: r.Limits.MaxRows, TimeField: src.TimeField, Shape: src.Shape, TraceColumns: src.TraceColumns}
	if r.Time != nil {
		qr.TimeRange = &query.TimeRange{From: r.Time.From, To: r.Time.To}
	}
	return qr
}

func limitErr(which string) *apierr.Error {
	e := apierr.New(http.StatusRequestEntityTooLarge, CodeLimitExceeded, "the result is larger than this server allows", "Narrow the time range or the query, or select fewer columns.")
	e.Details = []apierr.Detail{{Path: "limits/" + which, Issue: "exceeded"}}
	return e
}

func frameBytes(fs []connector.Frame) int64 {
	var n int64
	for _, f := range fs {
		for _, col := range f.Values {
			for _, v := range col {
				switch x := v.(type) {
				case string:
					n += int64(len(x)) + 2
				case nil, bool:
					n += 4
				case float64, int64, int, uint64, float32, int32:
					n += 8
				case []byte:
					n += int64(len(x))
				default:
					n += int64(len(fmt.Sprint(x)))
				}
			}
		}
	}
	return n
}

// outcome classifies an error for the audit row and the span.
func outcome(err error) (string, string) {
	if err == nil {
		return "ok", ""
	}
	var ae *apierr.Error
	if !errors.As(err, &ae) {
		return "error", "error"
	}
	switch ae.Code {
	case "datasource_not_allowed", "insufficient_scope", "unauthenticated", CodeRestrictionUnsupported, "forbidden":
		return "denied", ae.Code
	case CodeLimitExceeded, "rate_limited", "query_timeout", CodeSourceTimeout:
		return "limit", ae.Code
	}
	return "error", ae.Code
}

// safeErr is the only way an error leaves the shell: an apierr keeps its status, code and details but its text passes the
// redaction library (credentials, connection strings, tokens); any other error becomes a fixed sentence, never its own text.
func (s *Shell) safeErr(err error) error {
	if err == nil {
		return nil
	}
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return s.scrub(ae)
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return apierr.New(http.StatusGatewayTimeout, CodeSourceTimeout, "the datasource did not answer in time", "Narrow the time range or the query.")
	case errors.Is(err, context.Canceled):
		return apierr.New(499, "canceled", "the request was canceled", "")
	}
	return apierr.New(http.StatusBadGateway, CodeSourceUnavailable, "the query could not be completed", "Try again; an administrator can find the cause in the server log under the request id.")
}

func (s *Shell) scrub(in *apierr.Error) *apierr.Error {
	msg, hint := s.cfg.Redact.Message(redact.SinkLog, in.Message), s.cfg.Redact.Message(redact.SinkLog, in.Hint)
	changed := msg != in.Message || hint != in.Hint
	det, copied := in.Details, false
	for i, d := range in.Details {
		if iss := s.cfg.Redact.Message(redact.SinkLog, d.Issue); iss != d.Issue {
			if !copied {
				det, copied = append([]apierr.Detail(nil), in.Details...), true
			}
			det[i].Issue, changed = iss, true
		}
	}
	if !changed {
		return in
	}
	out := *in
	out.Message, out.Hint, out.Details = msg, hint, det
	return &out
}
