package queryengine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/corr"
	"nebula.dev/nebula/core/server/query"
	"nebula.dev/nebula/core/server/queryengine"
	"nebula.dev/nebula/core/server/tenant"
)

// fakeExec is the datasource service as the router sees it.
type fakeExec struct {
	mu       sync.Mutex
	calls    int
	tenants  []string
	err      error
	frames   []connector.Frame
	hang     bool
	lastNat  query.Native
	datasets map[string]query.DatasourceInfo
}

func newExec() *fakeExec {
	return &fakeExec{datasets: map[string]query.DatasourceInfo{
		"ds1":  {ID: "ds1", Type: "opensearch", Languages: []string{"ppl", "sql"}},
		"prom": {ID: "prom", Type: "prometheus", Languages: []string{"promql"}},
	}, frames: []connector.Frame{{Name: "r", Fields: []connector.Field{{Name: "n", Type: connector.TypeNumber}, {Name: "ssn", Type: connector.TypeString}, {Name: "name", Type: connector.TypeString}},
		Values: [][]any{{1.0, 2.0, 3.0}, {"111", "222", "333"}, {"a", "b", "c"}}}}}
}

func (f *fakeExec) Datasource(_ context.Context, id string) (query.DatasourceInfo, error) {
	d, ok := f.datasets[id]
	if !ok {
		return query.DatasourceInfo{}, apierr.NotFound("no such datasource: "+id, "")
	}
	return d, nil
}
func (f *fakeExec) n() int { f.mu.Lock(); defer f.mu.Unlock(); return f.calls }
func (f *fakeExec) tn(i int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tenants[i]
}
func (f *fakeExec) nat() query.Native                                  { f.mu.Lock(); defer f.mu.Unlock(); return f.lastNat }
func (f *fakeExec) DefaultFor(context.Context, string) (string, error) { return "ds1", nil }
func (f *fakeExec) Run(ctx context.Context, id string, n query.Native) (*query.NativeResult, error) {
	f.mu.Lock()
	f.calls++
	f.lastNat = n
	p, _ := tenant.PrincipalFrom(ctx)
	f.tenants = append(f.tenants, p.TenantID)
	err, hang := f.err, f.hang
	// a copy: the shell may truncate and mask what it gets
	fr := make([]connector.Frame, len(f.frames))
	for i, x := range f.frames {
		fr[i] = x
		fr[i].Fields = append([]connector.Field(nil), x.Fields...)
		fr[i].Values = nil
		for _, c := range x.Values {
			fr[i].Values = append(fr[i].Values, append([]any(nil), c...))
		}
	}
	f.mu.Unlock()
	if hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	return &query.NativeResult{Frames: fr}, nil
}

type audits struct {
	mu sync.Mutex
	ev []queryengine.AuditEvent
}

func (a *audits) Record(_ context.Context, e queryengine.AuditEvent) {
	a.mu.Lock()
	a.ev = append(a.ev, e)
	a.mu.Unlock()
}
func (a *audits) all() []queryengine.AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]queryengine.AuditEvent(nil), a.ev...)
}

type rig struct {
	ex   *fakeExec
	sh   *queryengine.Shell
	aud  *audits
	ceil queryengine.Ceilings
	deny func(id string) error
}

func newRig(t *testing.T) *rig {
	r := &rig{ex: newExec(), aud: &audits{}}
	rt := query.NewRouter(r.ex)
	r.sh = queryengine.New(queryengine.Config{
		Router: func() *query.Router { return rt },
		Authorize: func(ctx context.Context, id string) error {
			p, ok := tenant.PrincipalFrom(ctx)
			if !ok {
				return apierr.Unauthorized("missing or invalid credentials")
			}
			if !p.HasScope("query") {
				return apierr.Forbidden("insufficient_scope", "this operation needs the 'query' scope", "")
			}
			if r.deny != nil {
				return r.deny(id)
			}
			return nil
		},
		Ceilings: func(context.Context) queryengine.Ceilings { return r.ceil },
		Auditor:  r.aud,
		Mode:     func(context.Context) queryengine.Mode { return queryengine.ModeEngine },
	})
	return r
}

func ctxFor(tn string, scopes ...string) context.Context {
	if len(scopes) == 0 {
		scopes = []string{"query"}
	}
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: "u-" + tn, Scopes: scopes})
}

func src(lang, text string) queryengine.Request {
	return queryengine.Request{Sources: []queryengine.SourceQuery{{Datasource: "ds1", Language: lang, Query: text}}}
}

func code(err error) string {
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	if err == nil {
		return ""
	}
	return "non-apierr"
}

func TestTenantComesFromTheCredentialNeverTheRequest(t *testing.T) {
	r := newRig(t)
	req := src("ppl", "source=logs")
	req.Principal = tenant.Principal{TenantID: "other-tenant", UserID: "root", Scopes: []string{"admin"}} // a caller trying to set it
	if _, err := r.sh.Query(ctxFor("A"), req); err != nil {
		t.Fatal(err)
	}
	if r.ex.tn(0) != "A" {
		t.Fatalf("source call ran as %q", r.ex.tn(0))
	}
	ev := r.aud.all()[0]
	if ev.Tenant != "A" || ev.User != "u-A" {
		t.Fatalf("audit: %+v", ev)
	}
	// no credential in the context: refused, nothing runs
	if _, err := r.sh.Query(context.Background(), req); code(err) != "unauthenticated" {
		t.Fatalf("got %v", err)
	}
	if r.ex.n() != 1 {
		t.Fatal("a source ran without a credential")
	}
	// the Request type has no tenant field a JSON body could fill: the principal is not serialized
	b, _ := json.Marshal(queryengine.Request{Principal: tenant.Principal{TenantID: "x"}})
	if strings.Contains(string(b), "x") && strings.Contains(string(b), "tenant") {
		t.Fatalf("principal serialized: %s", b)
	}
}

func TestAuthorizationRunsBeforeAnySourceCallAndIsAudited(t *testing.T) {
	r := newRig(t)
	r.deny = func(id string) error {
		return apierr.Forbidden("datasource_not_allowed", "this token may not use datasource "+id, "")
	}
	_, err := r.sh.Query(ctxFor("A"), src("ppl", "source=logs"))
	if code(err) != "datasource_not_allowed" || r.ex.n() != 0 {
		t.Fatalf("err=%v calls=%d", err, r.ex.n())
	}
	ev := r.aud.all()[0]
	if ev.Outcome != "denied" || ev.Code != "datasource_not_allowed" || ev.Datasource != "ds1" {
		t.Fatalf("%+v", ev)
	}
	// scope
	r.deny = nil
	if _, err := r.sh.Query(ctxFor("A", "read"), src("ppl", "source=logs")); code(err) != "insufficient_scope" {
		t.Fatalf("%v", err)
	}
	// plan authorizes too and touches no data
	r.deny = func(string) error { return apierr.Forbidden("datasource_not_allowed", "no", "") }
	if _, err := r.sh.Plan(ctxFor("A"), src("ppl", "source=logs")); code(err) != "datasource_not_allowed" {
		t.Fatalf("plan: %v", err)
	}
	r.deny = nil
	pl, err := r.sh.Plan(ctxFor("A"), src("ppl", "source=logs"))
	if err != nil || pl.Mode != "proxy" || pl.Sources[0].DatasourceType != "opensearch" || r.ex.n() != 0 {
		t.Fatalf("plan %+v %v calls=%d", pl, err, r.ex.n())
	}
}

func TestOneAuditRowPerRequestWithoutQueryTextAndWithCorrelation(t *testing.T) {
	r := newRig(t)
	ctx := corr.With(ctxFor("A"), corr.Info{Correlation: "c_01234567890123456789012345", TraceID: strings.Repeat("a", 32), SpanID: strings.Repeat("b", 16)})
	secretText := "source=logs | where token = 'sk-live-ABCDEF0123456789'"
	req := src("ppl", secretText)
	req.Caller = queryengine.Caller{Kind: "workflow", ID: "wf1"}
	if _, err := r.sh.Query(ctx, req); err != nil {
		t.Fatal(err)
	}
	r.ex.seterr(errors.New("boom"))
	_, _ = r.sh.Query(ctx, src("ppl", "source=logs"))
	evs := r.aud.all()
	if len(evs) != 2 {
		t.Fatalf("%d rows", len(evs))
	}
	if evs[0].Outcome != "ok" || evs[0].Rows != 3 || evs[0].Correlation != "c_01234567890123456789012345" || evs[0].Caller.Kind != "workflow" || evs[0].Mode != "engine" || evs[0].Language != "ppl" {
		t.Fatalf("%+v", evs[0])
	}
	if evs[1].Outcome != "error" {
		t.Fatalf("%+v", evs[1])
	}
	raw, _ := json.Marshal(evs)
	if strings.Contains(string(raw), "sk-live") || strings.Contains(string(raw), "where token") {
		t.Fatalf("audit holds query text: %s", raw)
	}
	if evs[0].QueryHash == "" || evs[0].QueryLen != len(secretText) {
		t.Fatalf("hash/len: %+v", evs[0])
	}
}

func TestSpanCarriesAllowListedAttributesOnly(t *testing.T) {
	var got []corr.SpanRecord
	var mu sync.Mutex
	corr.SetSampling(100)
	corr.SetSpanSink(func(s corr.SpanRecord) { mu.Lock(); got = append(got, s); mu.Unlock() })
	defer corr.SetSpanSink(nil)
	r := newRig(t)
	req, _ := http.NewRequest("GET", "/", nil)
	_, info := corr.Begin(req)
	ctx := corr.With(ctxFor("A"), info)
	if _, err := r.sh.Query(ctx, src("ppl", "source=logs | where pw='hunter2hunter2'")); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	var sp *corr.SpanRecord
	for i := range got {
		if got[i].Name == "queryengine.query" {
			sp = &got[i]
		}
	}
	if sp == nil {
		t.Fatalf("no span: %+v", got)
	}
	if sp.Attrs["datasource.id"] != "ds1" || sp.Attrs["language"] != "ppl" || sp.Attrs["rows"] != 3 || sp.Attrs["outcome"] != "ok" {
		t.Fatalf("attrs: %v", sp.Attrs)
	}
	raw, _ := json.Marshal(sp)
	if strings.Contains(string(raw), "hunter2") {
		t.Fatalf("span holds query text: %s", raw)
	}
}

func TestLimits(t *testing.T) {
	r := newRig(t)
	// rows: the shell clamps what it passes down and what it returns
	r.ceil = queryengine.Ceilings{MaxRows: 2}
	res, err := r.sh.Query(ctxFor("A"), src("ppl", "source=logs"))
	if err != nil || len(res.Frames[0].Values[0]) != 2 || res.Truncated != "rows" || !res.Frames[0].Meta.Truncated || res.Frames[0].Meta.RowLimit != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	if r.ex.nat().MaxRows != 2 {
		t.Fatalf("the source was asked for %d rows", r.ex.nat().MaxRows)
	}
	// a caller can only lower the ceiling
	req := src("ppl", "source=logs")
	req.Limits.MaxRows = 1
	res, _ = r.sh.Query(ctxFor("A"), req)
	if len(res.Frames[0].Values[0]) != 1 {
		t.Fatal("request limit ignored")
	}
	req.Limits.MaxRows = 1000
	res, _ = r.sh.Query(ctxFor("A"), req)
	if len(res.Frames[0].Values[0]) != 2 {
		t.Fatal("request raised the ceiling")
	}
	// bytes
	r.ceil = queryengine.Ceilings{MaxBytes: 10}
	_, err = r.sh.Query(ctxFor("A"), src("ppl", "source=logs"))
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Code != "limit_exceeded" || ae.Status != 413 || ae.Details[0].Path != "limits/bytes" {
		t.Fatalf("%v", err)
	}
	if last := r.aud.all(); last[len(last)-1].Outcome != "limit" {
		t.Fatalf("%+v", last[len(last)-1])
	}
	// timeout, even when the source ignores nothing but hangs until its context ends
	r.ceil = queryengine.Ceilings{Timeout: 50 * time.Millisecond}
	r.ex.set(true)
	t0 := time.Now()
	_, err = r.sh.Query(ctxFor("A"), src("ppl", "source=logs"))
	if code(err) != "source_timeout" || time.Since(t0) > 2*time.Second {
		t.Fatalf("%v after %v", err, time.Since(t0))
	}
	r.ex.set(false)
	// concurrency per tenant
	r.ceil = queryengine.Ceilings{MaxConcurrent: 1}
	r.ex.set(true)
	started := make(chan struct{})
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(ctxFor("A"))
	go func() { close(started); _, err := r.sh.Query(ctx, src("ppl", "source=logs")); done <- err }()
	<-started
	time.Sleep(50 * time.Millisecond)
	if _, err := r.sh.Query(ctxFor("A"), src("ppl", "source=logs")); code(err) != "rate_limited" {
		t.Fatalf("second concurrent: %v", err)
	}
	bctx, bcancel := context.WithTimeout(ctxFor("B"), 100*time.Millisecond)
	defer bcancel()
	if _, err := r.sh.Query(bctx, src("ppl", "source=logs")); code(err) == "rate_limited" {
		t.Fatal("tenant B was limited by tenant A")
	}
	cancel()
	<-done
	r.ex.set(false)
	if _, err := r.sh.Query(ctxFor("A"), src("ppl", "source=logs")); err != nil {
		t.Fatalf("slot not released: %v", err)
	}
}

func TestOnlyOneSourceUntilThePlannerExists(t *testing.T) {
	r := newRig(t)
	two := queryengine.Request{Sources: []queryengine.SourceQuery{{Datasource: "ds1", Language: "ppl", Query: "source=a"}, {Datasource: "ds1", Language: "ppl", Query: "source=b"}}}
	for _, req := range []queryengine.Request{two, {}, {Combine: queryengine.CombineUnion, Sources: two.Sources[:1]}} {
		if _, err := r.sh.Query(ctxFor("A"), req); code(err) != "plan_invalid" {
			t.Fatalf("%v", err)
		}
	}
	if r.ex.n() != 0 {
		t.Fatal("ran")
	}
}

func TestErrorsNeverEchoCredentialsOrConnectionStrings(t *testing.T) {
	r := newRig(t)
	leaks := []string{"postgres://app:hunter2hunter2@db.internal:5432/prod", "Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijklmnop", "AKIAIOSFODNN7EXAMPLE",
		"https://user:p4ssw0rd-long@host.example/path"}
	for _, l := range leaks {
		for name, err := range map[string]error{
			"plain":    errors.New("driver said: " + l),
			"apierr":   apierr.New(502, "datasource_error", "backend answered: "+l, "hint "+l),
			"validate": apierr.Validation("bad", "", apierr.Detail{Path: "x", Issue: l}),
			"wrapped":  errors.Join(errors.New("outer"), apierr.New(502, "datasource_error", l, "")),
		} {
			r.ex.seterr(err)
			_, got := r.sh.Query(ctxFor("A"), src("ppl", "source=logs"))
			if got == nil {
				t.Fatal("no error")
			}
			b, _ := json.Marshal(got)
			full := string(b) + got.Error()
			for _, bad := range []string{"hunter2hunter2", "p4ssw0rd-long", "AKIAIOSFODNN7EXAMPLE", "eyJhbGciOiJIUzI1NiJ9"} {
				if strings.Contains(full, bad) {
					t.Fatalf("%s/%s: error echoes %q: %s", name, l, bad, full)
				}
			}
			ev := r.aud.all()
			raw, _ := json.Marshal(ev[len(ev)-1])
			if strings.Contains(string(raw), "hunter2") {
				t.Fatalf("audit: %s", raw)
			}
		}
	}
	// an error that is not an apierr never lends its text
	r.ex.seterr(errors.New("totally custom text"))
	_, got := r.sh.Query(ctxFor("A"), src("ppl", "source=logs"))
	if code(got) != "source_unavailable" || strings.Contains(got.Error(), "custom") {
		t.Fatalf("%v", got)
	}
	// a plain error keeps its status, code and hint when nothing needs redacting
	want := apierr.New(502, "datasource_error", "the backend is down", "Try later.")
	r.ex.seterr(want)
	_, got = r.sh.Query(ctxFor("A"), src("ppl", "source=logs"))
	if got != error(want) {
		t.Fatalf("an error without secrets was rewritten: %#v", got)
	}
}

func TestShadowIsBoundedAndNeverReturnsTheEngineAnswer(t *testing.T) {
	r := newRig(t)
	var legacyCalls []string
	var mu sync.Mutex
	diffs := make(chan queryengine.Diff, 16)
	logs := &bytes.Buffer{}
	fac := &queryengine.Facade{Shell: r.sh, Log: slog.New(slog.NewJSONHandler(logs, nil)),
		Mode: func(context.Context) queryengine.Mode { return queryengine.ModeShadow },
		Legacy: func(ctx context.Context, req query.Request, now time.Time) (*query.Result, error) {
			p, _ := tenant.PrincipalFrom(ctx)
			mu.Lock()
			legacyCalls = append(legacyCalls, p.TenantID)
			mu.Unlock()
			return &query.Result{Frames: []connector.Frame{{Fields: []connector.Field{{Name: "secret-column", Type: connector.TypeString}}, Values: [][]any{{"row-value-LEGACY"}}}}, Language: "ppl", Datasource: "ds1"}, nil
		},
		Shadow: func(context.Context) queryengine.ShadowSettings {
			return queryengine.ShadowSettings{Percent: 100, MaxInFlight: 1}
		},
		OnDiff: func(d queryengine.Diff) { diffs <- d }}
	r.ex.set(false)
	res, err := fac.Run(ctxFor("A"), query.Request{Datasource: "ds1", Language: "ppl", Text: "source=logs"})
	if err != nil || res.Frames[0].Values[0][0] != "row-value-LEGACY" {
		t.Fatalf("shadow returned %+v %v", res, err)
	}
	d := <-diffs
	if d.Equal || d.Legacy.Rows != 1 || d.Engine.Rows != 3 {
		t.Fatalf("diff: %+v", d)
	}
	if r.ex.tn(0) != "A" {
		t.Fatalf("engine shadow ran as %q", r.ex.tn(0))
	}
	// the log line of the diff holds codes, counts and hashes: no row value, no column name
	for _, bad := range []string{"row-value", "secret-column", "ssn", "111"} {
		if strings.Contains(logs.String(), bad) {
			t.Fatalf("shadow log leaks %q: %s", bad, logs.String())
		}
	}
	if !strings.Contains(logs.String(), "shadow diff") {
		t.Fatalf("no diff logged: %s", logs.String())
	}
	// bounded: percent 0 never runs the engine; a busy slot skips the comparison
	calls := r.ex.n()
	fac.Shadow = func(context.Context) queryengine.ShadowSettings { return queryengine.ShadowSettings{Percent: 0} }
	_, _ = fac.Run(ctxFor("A"), query.Request{Datasource: "ds1", Language: "ppl", Text: "source=logs"})
	time.Sleep(50 * time.Millisecond)
	if r.ex.n() != calls {
		t.Fatal("percent 0 still ran the engine")
	}
	fac.Shadow = func(context.Context) queryengine.ShadowSettings {
		return queryengine.ShadowSettings{Percent: 100, MaxInFlight: 1}
	}
	r.ex.set(true)
	_, _ = fac.Run(ctxFor("A"), query.Request{Datasource: "ds1", Language: "ppl", Text: "source=logs"}) // takes the only slot
	time.Sleep(50 * time.Millisecond)
	before := r.ex.n()
	_, _ = fac.Run(ctxFor("A"), query.Request{Datasource: "ds1", Language: "ppl", Text: "source=logs"}) // skipped
	time.Sleep(50 * time.Millisecond)
	if r.ex.n() != before {
		t.Fatal("the in flight bound was not enforced")
	}
	r.ex.set(false)
}

func TestModeParsingFallsBackToLegacy(t *testing.T) {
	for in, want := range map[string]queryengine.Mode{"legacy": "legacy", "shadow": "shadow", "engine": "engine", "": "legacy", "ENGINE": "legacy", "x": "legacy"} {
		if got := queryengine.ParseMode(in); got != want {
			t.Errorf("%q -> %q", in, got)
		}
	}
}

func TestLegacyModeRunsOnlyTheLegacyPath(t *testing.T) {
	r := newRig(t)
	n := 0
	fac := &queryengine.Facade{Shell: r.sh, Mode: func(context.Context) queryengine.Mode { return queryengine.ModeLegacy },
		Legacy: func(context.Context, query.Request, time.Time) (*query.Result, error) {
			n++
			return &query.Result{}, nil
		}}
	if _, err := fac.Run(ctxFor("A"), query.Request{Language: "ppl", Text: "x"}); err != nil || n != 1 || r.ex.n() != 0 || len(r.aud.all()) != 0 {
		t.Fatal("legacy mode touched the engine")
	}
}

func (f *fakeExec) set(h bool)     { f.mu.Lock(); f.hang = h; f.mu.Unlock() }
func (f *fakeExec) seterr(e error) { f.mu.Lock(); f.err = e; f.mu.Unlock() }

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }
