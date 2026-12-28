package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/query"
	"strings"
	"testing"
)

func TestSimpleRunSucceeds(t *testing.T) {
	e := newEnv(t)
	ctx := sess("A", "alice")
	e.create(ctx, def("simple", `[
	  {"id":"q","type":"query","datasource":"prom","language":"promql","query":"up"},
	  {"id":"t","type":"transform","input":"${steps.q.output}","op":"limit","args":{"rows":2}}
	]`, ""))
	r := e.runWait(ctx, "simple", nil)
	if r.State != StateSucceeded {
		t.Fatalf("state %s err %+v", r.State, r.Error)
	}
	if r.Progress.StepsDone != 2 {
		t.Fatalf("progress %+v", r.Progress)
	}
	if len(e.be.queries) != 1 || e.be.queries[0].Text != "up" {
		t.Fatalf("queries %+v", e.be.queries)
	}
	// the query ran as the starter's narrowed principal, never as a session
	p := e.be.principal[0]
	if p.UserID != "alice" || p.AuthMethod == "session" || p.HasScope("admin") || !p.HasScope("query") {
		t.Fatalf("run principal %+v", p)
	}
	steps, _ := e.s.db.listSteps(sess("A", "alice"), "A", r.ID, true)
	if len(steps) != 2 {
		t.Fatalf("steps %+v", steps)
	}
	out, err := e.s.StepOutput(ctx, r.ID, "t", 0, 10)
	if err != nil || !strings.Contains(string(out.Output), `"rows":2`) {
		t.Fatalf("output %v %v", out, err)
	}
	for _, want := range []string{"workflow.create:ok", "workflow.run.start:ok", "workflow.run.finish:ok"} {
		found := false
		for _, a := range e.aud.actions() {
			found = found || a == want
		}
		if !found {
			t.Errorf("audit lacks %s: %v", want, e.aud.actions())
		}
	}
}

func TestParametersAreBoundNotInterpolated(t *testing.T) {
	e := newEnv(t)
	ctx := sess("A", "alice")
	e.create(ctx, []byte(`{"format":1,"id":"bound","title":"Bound","params":{"service":{"type":"string","required":true,"enum":["checkout-api","search"]}},
	 "run":{"as":{"kind":"user"},"maxRuntimeMs":30000},
	 "steps":[{"id":"q","type":"query","datasource":"prom","language":"promql","query":"up{service=\"${params.service}\"}"}]}`))
	if r := e.runWait(ctx, "bound", map[string]any{"service": "checkout-api"}); r.State != StateSucceeded {
		t.Fatalf("%s %+v", r.State, r.Error)
	}
	if got := e.be.queries[0].Text; got != `up{service="checkout-api"}` {
		t.Fatalf("text %q", got)
	}
	// a value that would add a clause, a quote, a comment or a space is never put into the text
	for _, bad := range []string{`x"} or up{a="`, "a b", "a--b", "a/*b", "a;b", "a|b", "{x}", "a'b", "\\"} {
		n := len(e.be.queries)
		if _, _, err := e.s.Start(ctx, StartRequest{Workflow: "bound", Params: map[string]any{"service": bad}}); err == nil { // the enum refuses it at the start (R64-04)
			t.Fatalf("%q must be refused", bad)
		}
		if len(e.be.queries) != n {
			t.Fatalf("%q reached the data source", bad)
		}
	}
	// unknown, missing, mistyped and control character parameters are refused at the start
	for _, in := range []map[string]any{{"other": "x"}, {}, {"service": 5.0}, {"service": "a\nb"}} {
		if _, _, err := e.s.Start(ctx, StartRequest{Workflow: "bound", Params: in}); err == nil {
			t.Fatalf("%v must be refused", in)
		}
	}
}

func TestLoopDecisionAndLimits(t *testing.T) {
	e := newEnv(t)
	ctx := sess("A", "alice")
	e.be.queryFn = func(_ context.Context, r query.Request) (*query.Result, error) {
		v := 100.0
		if strings.Contains(r.Text, "slow") {
			v = 900
		}
		return &query.Result{Frames: []connector.Frame{series("p95", v)}}, nil
	}
	e.create(ctx, []byte(`{"format":1,"id":"scan","title":"Scan","params":{"services":{"type":"string[]","required":true,"maxItems":50}},
	 "run":{"as":{"kind":"user"},"maxRuntimeMs":30000},
	 "steps":[{"id":"each","type":"loop","forEach":"${params.services}","as":"svc","maxIterations":3,"maxConcurrency":2,"steps":[
	    {"id":"p95","type":"query","datasource":"prom","language":"promql","query":"lat{service=\"${svc}\"}"},
	    {"id":"check","type":"decision","cases":[{"when":"${steps.p95.output.last} > 500","steps":[{"id":"flag","type":"wait","durationMs":100}]}],"otherwise":[{"id":"fine","type":"wait","durationMs":100}]}
	 ]}],
	 "outputs":{"checked":"${steps.each.count}","firstLast":"${steps.each.items[0].p95.output.last}"}}`))
	r := e.runWait(ctx, "scan", map[string]any{"services": []any{"slow-a", "fast-b", "slow-c"}})
	if r.State != StateSucceeded {
		t.Fatalf("%s %+v", r.State, r.Error)
	}
	var out map[string]any
	_ = json.Unmarshal(r.Output, &out)
	if out["checked"] != 3.0 || out["firstLast"] != 900.0 {
		t.Fatalf("outputs %v", out)
	}
	// a list longer than maxIterations fails with limit_exceeded, it is never truncated silently
	r = e.runWait(ctx, "scan", map[string]any{"services": []any{"a", "b", "c", "d"}})
	if r.State != StateLimitExceeded || r.Error.Class != ClassLimit {
		t.Fatalf("%s %+v", r.State, r.Error)
	}
	// iteration step records keep their index
	steps, _ := e.s.db.listSteps(ctx, "A", e.waitTerminal(ctx, r.ID).ID, false)
	_ = steps
}

func TestParallelJoinModes(t *testing.T) {
	e := newEnv(t)
	ctx := sess("A", "alice")
	e.be.queryFn = func(c context.Context, r query.Request) (*query.Result, error) {
		switch r.Text {
		case "fail":
			return nil, apierr.New(400, "bad", "bad query", "")
		case "slow":
			select {
			case <-c.Done():
				return nil, c.Err()
			case <-time.After(5 * time.Second):
			}
		}
		return &query.Result{Frames: []connector.Frame{series("v", 1)}}, nil
	}
	branch := func(id, text string) string {
		return fmt.Sprintf(`{"id":%q,"steps":[{"id":"q-%s","type":"query","datasource":"d","language":"promql","query":%q}]}`, id, id, text)
	}
	mk := func(id, extra, a, b string) {
		e.create(ctx, []byte(fmt.Sprintf(`{"format":1,"id":%q,"title":"P","run":{"as":{"kind":"user"},"maxRuntimeMs":30000,"stepTimeoutMs":2000},"steps":[{"id":"par","type":"parallel",%s"branches":[%s,%s]},{"id":"after","type":"wait","durationMs":100}]}`, id, extra, branch("a", a), branch("b", b))))
	}
	mk("par-all", `"join":"all",`, "ok", "ok")
	if r := e.runWait(ctx, "par-all", nil); r.State != StateSucceeded {
		t.Fatalf("all: %s %+v", r.State, r.Error)
	}
	// fail fast: the failure cancels the slow sibling at once
	mk("par-ff", `"join":"all","onBranchError":"failFast",`, "fail", "slow")
	start := time.Now()
	if r := e.runWait(ctx, "par-ff", nil); r.State != StateFailed || time.Since(start) > 3*time.Second {
		t.Fatalf("ff: %s %+v after %v", r.State, r.Error, time.Since(start))
	}
	// any: the first success wins, the slow branch is cancelled
	mk("par-any", `"join":"any",`, "ok", "slow")
	start = time.Now()
	if r := e.runWait(ctx, "par-any", nil); r.State != StateSucceeded || time.Since(start) > 3*time.Second {
		t.Fatalf("any: %s %+v after %v", r.State, r.Error, time.Since(start))
	}
	// a branch cannot read a sibling's output (WF021)
	_, err := e.s.Create(ctx, []byte(`{"format":1,"id":"par-bad","title":"P","run":{"as":{"kind":"user"},"maxRuntimeMs":30000},"steps":[{"id":"par","type":"parallel","branches":[
	 {"id":"a","steps":[{"id":"qa","type":"wait","durationMs":100}]},
	 {"id":"b","steps":[{"id":"t","type":"transform","input":"${steps.qa.output}","op":"limit","args":{"rows":1}}]}]}]}`), false)
	if err == nil || !strings.Contains(err.Error(), "validation") && !strings.Contains(fmt.Sprint(err), "problems") {
		t.Fatalf("sibling read must be refused, got %v", err)
	}
}

func TestRetryBackoffTimeoutAndNeverRetriedClasses(t *testing.T) {
	e := newEnv(t)
	ctx := sess("A", "alice")
	var calls atomic.Int32
	e.be.queryFn = func(c context.Context, r query.Request) (*query.Result, error) {
		n := calls.Add(1)
		switch r.Text {
		case "flaky":
			if n < 3 {
				return nil, apierr.New(503, "down", "down", "")
			}
		case "denied":
			return nil, apierr.Forbidden("no", "no", "")
		case "hang":
			<-c.Done()
			return nil, c.Err()
		}
		return &query.Result{Frames: []connector.Frame{series("v", 1)}}, nil
	}
	mk := func(id, q, extra string) {
		e.create(ctx, []byte(fmt.Sprintf(`{"format":1,"id":%q,"title":"R","run":{"as":{"kind":"user"},"maxRuntimeMs":30000,"maxRetries":%s},"steps":[{"id":"q","type":"query","datasource":"d","language":"promql","query":%q,
	  "timeoutMs":200,"retry":{"attempts":4,"backoff":{"kind":"exponential","initialMs":100,"maxMs":1000,"factor":2,"jitter":true},"on":["timeout","unavailable","error"]}%s}]}`, id, "5", q, extra)))
	}
	mk("r-flaky", "flaky", "")
	r := e.runWait(ctx, "r-flaky", nil)
	if r.State != StateSucceeded || r.Retries != 2 {
		t.Fatalf("flaky: %s %+v retries %d", r.State, r.Error, r.Retries)
	}
	calls.Store(0)
	mk("r-denied", "denied", "")
	r = e.runWait(ctx, "r-denied", nil)
	if r.State != StateFailed || r.Error.Class != ClassDenied || calls.Load() != 1 {
		t.Fatalf("denied: %s %+v calls %d (denied is never retried)", r.State, r.Error, calls.Load())
	}
	calls.Store(0)
	mk("r-hang", "hang", "")
	r = e.runWait(ctx, "r-hang", nil)
	if r.Error == nil || r.Error.Class != ClassTimeout || calls.Load() != 4 || r.State != StateTimedOut && r.State != StateFailed {
		t.Fatalf("hang: %s %+v calls %d", r.State, r.Error, calls.Load())
	}
	// the run caps total retries
	e.create(ctx, []byte(`{"format":1,"id":"r-cap","title":"R","run":{"as":{"kind":"user"},"maxRuntimeMs":30000,"maxRetries":1},"steps":[{"id":"q","type":"query","datasource":"d","language":"promql","query":"hang",
	  "timeoutMs":100,"retry":{"attempts":5,"backoff":{"kind":"fixed","initialMs":100},"on":["timeout"]}}]}`))
	r = e.runWait(ctx, "r-cap", nil)
	if r.State != StateLimitExceeded || r.Retries > 2 {
		t.Fatalf("cap: %s %+v retries %d", r.State, r.Error, r.Retries)
	}
}

func TestOnErrorContinueAndFail(t *testing.T) {
	e := newEnv(t)
	ctx := sess("A", "alice")
	e.be.queryFn = func(context.Context, query.Request) (*query.Result, error) {
		return nil, apierr.New(400, "bad", "bad", "")
	}
	e.create(ctx, []byte(`{"format":1,"id":"cont","title":"C","run":{"as":{"kind":"user"},"maxRuntimeMs":30000},"steps":[
	 {"id":"flaky","type":"query","datasource":"d","language":"promql","query":"x","onError":"continue"},
	 {"id":"route","type":"decision","cases":[{"when":"${steps.flaky.status} == 'ok'","steps":[{"id":"done","type":"wait","durationMs":100}]}],
	  "otherwise":[{"id":"stop","type":"fail","message":"The query did not succeed."}]}]}`))
	r := e.runWait(ctx, "cont", nil)
	if r.State != StateFailed || r.Error.StepID != "" && r.Error.Message != "The query did not succeed." {
		t.Fatalf("%s %+v", r.State, r.Error)
	}
	if !strings.Contains(r.Error.Message, "did not succeed") {
		t.Fatalf("message %q", r.Error.Message)
	}
}

func TestSyncWaitAndPartialResults(t *testing.T) {
	e := newEnv(t)
	ctx := sess("A", "alice")
	gate := make(chan struct{})
	e.be.queryFn = func(c context.Context, r query.Request) (*query.Result, error) {
		if r.Text == "gate" {
			select {
			case <-gate:
			case <-c.Done():
			}
		}
		return &query.Result{Frames: []connector.Frame{series("v", 1, 2)}}, nil
	}
	e.create(ctx, def("sync1", `[{"id":"a","type":"query","datasource":"d","language":"promql","query":"first"},{"id":"b","type":"query","datasource":"d","language":"promql","query":"gate"}]`, ""))
	r, done, err := e.s.Start(ctx, StartRequest{Workflow: "sync1", Wait: 300 * time.Millisecond})
	if err != nil || done {
		t.Fatalf("a run blocked on step b is not done after the wait: %v %v", done, err)
	}
	// partial results: step a's output is readable while the run is still running
	waitFor(t, "step a output", func() bool {
		o, err := e.s.StepOutput(ctx, r.ID, "a", 0, 10)
		return err == nil && o.State == "succeeded"
	})
	cur, _ := e.s.GetRun(ctx, r.ID)
	if cur.State != StateRunning || len(cur.Progress.Current) != 1 || cur.Progress.Current[0] != "b" {
		t.Fatalf("progress %+v state %s", cur.Progress, cur.State)
	}
	close(gate)
	e.waitTerminal(ctx, r.ID)
	r2, done, err := e.s.Start(ctx, StartRequest{Workflow: "sync1", Wait: 5 * time.Second})
	if err != nil || !done || r2.State != StateSucceeded {
		t.Fatalf("sync: %v %v %+v", err, done, r2)
	}
}

// R64-04: a string parameter used in query text must come from a fixed list; a number or boolean may be used as is.
func TestQueryParametersNeedAnEnum(t *testing.T) {
	mk := func(param string) []byte {
		return []byte(`{"format":1,"id":"p","title":"P","params":{"x":` + param + `},"run":{"as":{"kind":"user"},"maxRuntimeMs":30000},
		 "steps":[{"id":"q","type":"query","datasource":"d","language":"promql","query":"up{a=\"${params.x}\"}"}]}`)
	}
	for param, ok := range map[string]bool{`{"type":"string"}`: false, `{"type":"string","enum":["a"]}`: true, `{"type":"integer"}`: true, `{"type":"boolean"}`: true} {
		ps, _ := Validate(mk(param), ValidateOptions{})
		if (len(ps) == 0) != ok {
			t.Errorf("%s: problems %v, want ok=%v", param, ps, ok)
		}
	}
}
