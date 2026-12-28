package datasource_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/query"
	"nebula.dev/nebula/core/server/queryengine"
)

// X42.2a M0: golden captures of today's POST /v1/query for the explorer, metrics and trace query shapes, and the equivalence of the
// engine facade (modes engine and shadow) with them: same status, same body, same errors. Regenerate with
// go test ./core/server/datasource -run TestQueryEngineGolden -update-golden (review the diff: a golden changes only on purpose).

var updateGolden = flag.Bool("update-golden", false, "rewrite the query engine golden files")

// leaky is a datasource type whose backend errors carry a connection string with a credential, like a driver error does.
type leaky struct{ langFake }

func (l *leaky) Query(context.Context, connector.Instance, connector.Request) ([]connector.Frame, error) {
	return nil, errors.New("dial postgres://app:hunter2hunter2@db.internal:5432/prod failed: password authentication failed")
}

type qeEnv struct {
	*env
	os, prom, ch *langFake
	ids          map[string]string
	mode         atomic.Value
	diffs        chan queryengine.Diff
	seen         []queryengine.Diff
	aud          *qeAudits
}

type qeAudits struct {
	mu sync.Mutex
	ev []queryengine.AuditEvent
}

func (a *qeAudits) Record(_ context.Context, e queryengine.AuditEvent) {
	a.mu.Lock()
	a.ev = append(a.ev, e)
	a.mu.Unlock()
}
func (a *qeAudits) all() []queryengine.AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]queryengine.AuditEvent(nil), a.ev...)
}

func newQEEnv(t *testing.T, mode queryengine.Mode, ceil queryengine.Ceilings, opts ...func(*datasource.Config)) *qeEnv {
	q := &qeEnv{ids: map[string]string{}, diffs: make(chan queryengine.Diff, 64), aud: &qeAudits{}}
	q.mode.Store(mode)
	q.env = newEnv(t, func(c *datasource.Config) {
		q.os, q.prom, q.ch = addLangFakes(c)
		c.Registry.Register(&leaky{langFake{typ: "leaky", langs: []string{"sql"}}})
		for _, o := range opts {
			o(c)
		}
	})
	for name, typ := range map[string]string{"logs": "opensearch", "prom": "prometheus", "ch": "clickhouse", "leak": "leaky"} {
		r := mk(q.env, "admin-a", typ, name, nil)
		q.want(r, 201, "")
		q.ids[name] = r.JSON["id"].(string)
	}
	svc := q.svc
	getMode := func(context.Context) queryengine.Mode { return q.mode.Load().(queryengine.Mode) }
	shell := queryengine.New(queryengine.Config{Router: svc.Router, Authorize: svc.AuthorizeQuery, Auditor: q.aud, Mode: getMode,
		Ceilings: func(context.Context) queryengine.Ceilings { return ceil }})
	fac := &queryengine.Facade{Shell: shell, Mode: getMode,
		Legacy: func(ctx context.Context, req query.Request, now time.Time) (*query.Result, error) {
			rt := svc.Router()
			if !now.IsZero() {
				c := *rt
				c.Now = func() time.Time { return now }
				rt = &c
			}
			return rt.Run(ctx, req)
		},
		Shadow: func(context.Context) queryengine.ShadowSettings {
			return queryengine.ShadowSettings{Percent: 100, MaxInFlight: 64}
		},
		ShadowContext: datasource.WithShadow,
		OnDiff:        func(d queryengine.Diff) { q.diffs <- d }}
	svc.SetQueryRunner(fac.Run)
	return q
}

type qeCase struct {
	name  string
	token string
	body  map[string]any
	setup func(q *qeEnv)
	// httpOnly: the HTTP layer refuses before the handler runs (scope check of the operation), so no engine run follows
	httpOnly bool
}

func frames(fields []connector.Field, cols ...[]any) []connector.Frame {
	return []connector.Frame{{Name: "r", Fields: fields, Values: cols}}
}

func qeCases() []qeCase {
	tr := map[string]any{"from": "2026-01-02T03:04:05Z", "to": "2026-01-02T04:04:05Z"}
	return []qeCase{
		{name: "explorer-ppl-table", token: "user-a", body: map[string]any{"datasource": "@logs", "language": "ppl", "text": "source=logs-*   |  where level='error' |  stats count() by service",
			"timeRange": tr, "timeField": "@timestamp", "maxRows": 50, "shape": "table"},
			setup: func(q *qeEnv) {
				q.os.out = frames([]connector.Field{{Name: "service", Type: connector.TypeString}, {Name: "count", Type: connector.TypeNumber}}, []any{"api", "db"}, []any{12.0, 3.0})
			}},
		{name: "explorer-ppl-histogram-inferred", token: "user-a", body: map[string]any{"datasource": "@logs", "language": "ppl", "text": "source=logs-* | stats count() by span(@timestamp, 1h)", "timeRange": tr, "timeField": "@timestamp", "maxRows": 2000},
			setup: func(q *qeEnv) {
				q.os.out = frames([]connector.Field{{Name: "time", Type: connector.TypeTime}, {Name: "count", Type: connector.TypeNumber}}, []any{"2026-01-02T03:00:00Z", "2026-01-02T04:00:00Z"}, []any{4.0, 9.0})
			}},
		{name: "explorer-sql-opensearch", token: "user-a", body: map[string]any{"datasource": "@logs", "language": "sql", "text": "SELECT level, message FROM logs LIMIT 5;"}},
		{name: "explorer-truncated", token: "user-a", body: map[string]any{"datasource": "@logs", "language": "ppl", "text": "source=logs-*", "maxRows": 1},
			setup: func(q *qeEnv) {
				q.os.out = frames([]connector.Field{{Name: "n", Type: connector.TypeNumber}}, []any{1.0, 2.0, 3.0})
			}},
		{name: "metrics-promql-range-default-datasource", token: "user-a", body: map[string]any{"language": "promql", "text": "sum(rate(http_requests_total[5m])) by (job)", "timeRange": tr, "step": "1m"},
			setup: func(q *qeEnv) {
				q.prom.out = frames([]connector.Field{{Name: "time", Type: connector.TypeTime}, {Name: "value", Type: connector.TypeNumber, Labels: map[string]string{"job": "api"}}},
					[]any{"2026-01-02T03:04:05Z", "2026-01-02T03:05:05Z"}, []any{1.5, 2.5})
			}},
		{name: "metrics-promql-instant", token: "user-a", body: map[string]any{"datasource": "@prom", "language": "promql", "text": "up", "mode": "instant"}},
		{name: "trace-sql-clickhouse-trace-shape", token: "user-a", body: map[string]any{"datasource": "@ch", "language": "sql",
			"text":   "SELECT trace_id, span_id, parent_span_id, service, name, ts, duration FROM spans WHERE trace_id = {tid:String} LIMIT 100;",
			"params": map[string]any{"tid": "t1"}, "shape": "trace"},
			setup: func(q *qeEnv) {
				q.ch.out = []connector.Frame{{Fields: []connector.Field{{Name: "trace_id", Type: connector.TypeString}, {Name: "span_id", Type: connector.TypeString}, {Name: "parent_span_id", Type: connector.TypeString},
					{Name: "service", Type: connector.TypeString}, {Name: "name", Type: connector.TypeString}, {Name: "ts", Type: connector.TypeTime}, {Name: "duration", Type: connector.TypeNumber}},
					Values: [][]any{{"t1", "t1"}, {"s1", "s2"}, {"", "s1"}, {"api", "db"}, {"GET /", "select"}, {"2026-01-01T00:00:00Z", "2026-01-01T00:00:00.010Z"}, {120.0, 30.0}}}}
			}},
		{name: "trace-bad-shape", token: "user-a", body: map[string]any{"datasource": "@ch", "language": "sql", "text": "select 1", "shape": "trace"},
			setup: func(q *qeEnv) { q.ch.out = nil }},
		{name: "err-unknown-language", token: "user-a", body: map[string]any{"datasource": "@logs", "language": "klingon", "text": "x"}},
		{name: "err-invalid-text", token: "user-a", body: map[string]any{"datasource": "@logs", "language": "ppl", "text": "source=logs-* | where (level = 'x'"}},
		{name: "err-unknown-datasource", token: "user-a", body: map[string]any{"datasource": "ds_deadbeefdeadbeef", "language": "ppl", "text": "source=logs-*"}},
		{name: "err-language-not-accepted", token: "user-a", body: map[string]any{"datasource": "@prom", "language": "ppl", "text": "source=logs-*"}},
		{name: "err-bad-time-range", token: "user-a", body: map[string]any{"datasource": "@logs", "language": "ppl", "text": "source=logs-*", "timeRange": map[string]any{"from": "yesterday", "to": "now"}}},
		{name: "err-token-allowlist-denies", token: "tok-none", body: map[string]any{"datasource": "@logs", "language": "ppl", "text": "source=logs-*"}},
		{name: "err-missing-query-scope", httpOnly: true, token: "ro-a", body: map[string]any{"datasource": "@logs", "language": "ppl", "text": "source=logs-*"}},
		{name: "err-cross-tenant-id-looks-missing", token: "admin-b", body: map[string]any{"datasource": "@logs", "language": "ppl", "text": "source=logs-*"}},
		{name: "err-no-default-datasource", token: "admin-b", body: map[string]any{"language": "promql", "text": "up"}},
	}
}

var idRe = regexp.MustCompile(`ds_[0-9a-f]{16}`)

// capture runs every case on q and returns the normalized records (request, what the connector received, status and body).
func capture(t *testing.T, q *qeEnv) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for _, c := range qeCases() {
		for _, f := range []*langFake{q.os, q.prom, q.ch} {
			f.mu.Lock()
			f.out, f.last = nil, nil
			f.mu.Unlock()
		}
		if c.setup != nil {
			c.setup(q)
		}
		body := map[string]any{}
		for k, v := range c.body {
			body[k] = v
		}
		if s, _ := body["datasource"].(string); strings.HasPrefix(s, "@") {
			body["datasource"] = q.ids[s[1:]]
		}
		r := q.do("POST", "/v1/query", c.token, body)
		raw := idRe.ReplaceAllStringFunc(string(r.Raw), func(id string) string {
			for n, v := range q.ids {
				if v == id {
					return "<ds:" + n + ">"
				}
			}
			return "<ds>"
		})
		var resp any
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatalf("%s: %v: %s", c.name, err, raw)
		}
		if m, ok := resp.(map[string]any); ok { // ids minted per request
			delete(m, "requestId")
			delete(m, "correlationId")
		}
		var seen []string
		for _, f := range []*langFake{q.os, q.prom, q.ch} {
			f.mu.Lock()
			if f.last != nil {
				seen = append(seen, string(f.last))
			}
			f.mu.Unlock()
		}
		if q.mode.Load().(queryengine.Mode) == queryengine.ModeShadow && !c.httpOnly {
			// the shadow run reads the same fakes: let it finish before the next case changes them
			select {
			case d := <-q.diffs:
				q.seen = append(q.seen, d)
				if !d.Equal {
					t.Errorf("%s: shadow diff %+v", c.name, d)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("%s: no shadow comparison", c.name)
			}
		}
		rec, _ := json.MarshalIndent(map[string]any{"case": c.name, "request": c.body, "connectorSaw": seen, "status": r.Status, "response": resp}, "", "  ")
		out[c.name] = rec
	}
	return out
}

func TestQueryEngineGolden(t *testing.T) {
	q := newQEEnv(t, queryengine.ModeLegacy, queryengine.Ceilings{})
	got := capture(t, q)
	dir := filepath.Join("testdata", "queryengine")
	for name, rec := range got {
		p := filepath.Join(dir, name+".json")
		if *updateGolden {
			if err := os.WriteFile(p, append(rec, '\n'), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("%s: no golden file (run with -update-golden): %v", name, err)
		}
		if !bytes.Equal(bytes.TrimSpace(want), bytes.TrimSpace(rec)) {
			t.Errorf("%s differs from its golden file\n got: %s\nwant: %s", name, rec, want)
		}
	}
}

func TestQueryEngineEquivalence(t *testing.T) {
	legacy := capture(t, newQEEnv(t, queryengine.ModeLegacy, queryengine.Ceilings{}))
	for _, mode := range []queryengine.Mode{queryengine.ModeEngine, queryengine.ModeShadow} {
		t.Run(string(mode), func(t *testing.T) {
			q := newQEEnv(t, mode, queryengine.Ceilings{})
			got := capture(t, q)
			for name, want := range legacy {
				if !bytes.Equal(got[name], want) {
					t.Errorf("%s: %s answers differently than legacy\n got: %s\nwant: %s", name, mode, got[name], want)
				}
			}
			if mode == queryengine.ModeShadow && len(q.seen) != len(qeCases())-1 {
				t.Errorf("%d shadow comparisons for %d cases", len(q.seen), len(qeCases()))
			}
		})
	}
}

// S-078 (found by X42.2a): the legacy path used to return a backend error text with only the datasource's own stored secrets removed,
// so a driver error carrying a connection string reached the caller. Now the legacy path and the engine both redact it, and both
// answer with the same status and code.
func TestQueryEngineAndLegacyBothRedactBackendErrors(t *testing.T) {
	body := func(q *qeEnv) map[string]any {
		return map[string]any{"datasource": q.ids["leak"], "language": "sql", "text": "select 1"}
	}
	legacy := newQEEnv(t, queryengine.ModeLegacy, queryengine.Ceilings{})
	lr := legacy.do("POST", "/v1/query", "user-a", body(legacy))
	eng := newQEEnv(t, queryengine.ModeEngine, queryengine.Ceilings{})
	er := eng.do("POST", "/v1/query", "user-a", body(eng))
	for name, r := range map[string]resp{"legacy": lr, "engine": er} {
		if strings.Contains(string(r.Raw), "hunter2hunter2") {
			t.Fatalf("%s echoes the connection string: %s", name, r.Raw)
		}
		if r.Status != 502 || r.JSON["code"] != "datasource_error" || !strings.Contains(r.JSON["message"].(string), "password authentication failed") {
			t.Fatalf("%s: the code or the useful text is gone: %d %s", name, r.Status, r.Raw)
		}
	}
	if lr.JSON["message"] != er.JSON["message"] {
		t.Fatalf("different text: %v vs %v", lr.JSON["message"], er.JSON["message"])
	}
	if a := eng.aud.all(); len(a) != 1 || a[0].Outcome != "error" || a[0].Datasource != eng.ids["leak"] {
		t.Fatalf("audit: %+v", a)
	}
}

func TestQueryEngineAuditsEveryEngineRequestOncePerCall(t *testing.T) {
	q := newQEEnv(t, queryengine.ModeEngine, queryengine.Ceilings{})
	for _, tok := range []string{"user-a", "tok-none", "admin-b"} {
		q.do("POST", "/v1/query", tok, map[string]any{"datasource": q.ids["logs"], "language": "ppl", "text": "source=logs-*"})
	}
	ev := q.aud.all()
	if len(ev) != 3 || ev[0].Outcome != "ok" || ev[0].Tenant != "A" || ev[2].Tenant != "B" || ev[2].Outcome != "error" {
		t.Fatalf("%+v", ev)
	}
	for _, e := range ev {
		if e.QueryHash == "" || e.Mode != "engine" {
			t.Fatalf("%+v", e)
		}
	}
}

// R63-04: the shadow run is a second execution of a request the person already made. It must not spend the person's cost guard budget
// a second time, and its audit rows say shadow (the datasource row and the engine row).
func TestShadowRunsSpendNoBudgetAndAreMarked(t *testing.T) {
	q := newQEEnv(t, queryengine.ModeShadow, queryengine.Ceilings{}, func(c *datasource.Config) {
		c.Guard = datasource.NewGuard(func(context.Context) datasource.GuardLimits { return datasource.GuardLimits{TenantPerMinute: 2} })
	})
	body := map[string]any{"datasource": q.ids["logs"], "language": "ppl", "text": "source=logs-*", "maxRows": 10}
	for i := 0; i < 2; i++ { // a budget of two queries: spent twice by shadow runs would refuse the second one
		r := q.do("POST", "/v1/query", "user-a", body)
		q.want(r, 200, "")
		select {
		case d := <-q.diffs:
			if !d.Equal {
				t.Fatalf("diff %+v", d)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no shadow comparison")
		}
	}
	q.want(q.do("POST", "/v1/query", "user-a", body), 429, "rate_limited") // the budget is really two
	var dsShadow, dsUser int
	for _, e := range q.env.aud.snapshot() {
		if e.Action != "query" {
			continue
		}
		if e.Source == "shadow" {
			dsShadow++
		} else {
			dsUser++
		}
	}
	if dsShadow != 2 || dsUser < 2 {
		t.Fatalf("datasource audit rows: shadow %d user %d", dsShadow, dsUser)
	}
	engShadow := 0
	for _, e := range q.aud.all() {
		if e.Shadow {
			engShadow++
		}
	}
	if engShadow != 2 {
		t.Fatalf("engine audit rows marked shadow: %d", engShadow)
	}
}
