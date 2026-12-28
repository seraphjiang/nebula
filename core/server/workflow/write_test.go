package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/query"
)

const writeDef = `[
  {"id":"q","type":"query","datasource":"d","language":"promql","query":"up"},
  {"id":"save","type":"write","target":{"kind":"index","datasource":"store","name":"rollup"},"input":"${steps.q.output}","mode":"append","idempotencyKey":"k-${params.batch}"}
]`

func writeWF(e *env, ctx context.Context, id string) {
	e.create(ctx, []byte(fmt.Sprintf(`{"format":1,"id":%q,"title":"W","params":{"batch":{"type":"string","required":true}},"run":{"as":{"kind":"user"},"maxRuntimeMs":30000},"steps":%s,"outputs":{"rows":"${steps.save.rowsWritten}"}}`, id, writeDef)))
}

func TestWriteEffectKeyMakesARetriedRunWriteOnce(t *testing.T) {
	e := newEnv(t)
	ctx := sess("A", "alice")
	writeWF(e, ctx, "wr")
	r1 := e.runWait(ctx, "wr", map[string]any{"batch": "b1"})
	if r1.State != StateSucceeded || e.be.writeCount() != 1 {
		t.Fatalf("%s %+v writes %d", r1.State, r1.Error, e.be.writeCount())
	}
	r2 := e.runWait(ctx, "wr", map[string]any{"batch": "b1"}) // the same key and payload again: the earlier outcome, no second write
	if r2.State != StateSucceeded || e.be.writeCount() != 1 {
		t.Fatalf("replay: %s %+v writes %d", r2.State, r2.Error, e.be.writeCount())
	}
	var out map[string]any
	_ = json.Unmarshal(r2.Output, &out)
	if out["rows"] != 3.0 {
		t.Fatalf("replayed outcome %v", out)
	}
	// the same key with different data is a conflict, never silently dropped
	e.be.queryFn = func(context.Context, query.Request) (*query.Result, error) {
		return &query.Result{Frames: []connector.Frame{series("v", 9, 9)}}, nil
	}
	r3 := e.runWait(ctx, "wr", map[string]any{"batch": "b1"})
	if r3.State != StateFailed || r3.Error.Class != ClassConflict || e.be.writeCount() != 1 {
		t.Fatalf("conflict: %s %+v writes %d", r3.State, r3.Error, e.be.writeCount())
	}
	// a key of another batch writes again; a key is scoped to (tenant, workflow, step, target)
	if r := e.runWait(ctx, "wr", map[string]any{"batch": "b2"}); r.State != StateSucceeded || e.be.writeCount() != 2 {
		t.Fatalf("%s %+v writes %d", r.State, r.Error, e.be.writeCount())
	}
	other := sess("B", "alice")
	writeWF(e, other, "wr")
	if r := e.runWait(other, "wr", map[string]any{"batch": "b1"}); r.State != StateSucceeded || e.be.writeCount() != 3 {
		t.Fatalf("another tenant's key must not collide: %s %+v writes %d", r.State, r.Error, e.be.writeCount())
	}
	if e.aud.count("workflow.write") < 4 {
		t.Fatalf("writes are audited: %v", e.aud.actions())
	}
}

func TestFailedWriteLeavesNoEffectRecordAndIsRetriable(t *testing.T) {
	e := newEnv(t)
	ctx := sess("A", "alice")
	writeWF(e, ctx, "wr")
	fail := true
	e.be.writeFn = func(context.Context, WriteCall) (int64, error) {
		if fail {
			return 0, apierr.New(503, "down", "target down", "")
		}
		return 3, nil
	}
	if r := e.runWait(ctx, "wr", map[string]any{"batch": "x"}); r.State != StateFailed || r.Error.Class != ClassUnavailable {
		t.Fatalf("%s %+v", r.State, r.Error)
	}
	fail = false
	if r := e.runWait(ctx, "wr", map[string]any{"batch": "x"}); r.State != StateSucceeded {
		t.Fatalf("a failed write must not poison its key: %s %+v", r.State, r.Error)
	}
}

// hostile worker: it asks the control plane for things the definition does not allow
func TestWriteTargetMustBeTheOneInTheDefinition(t *testing.T) {
	var replies []Reply
	x := scriptExec{fn: func(ctx context.Context, env RunEnvelope, conn Conn, kill <-chan struct{}) {
		c := &rpc{env: env, conn: conn}
		c.hello(ctx)
		frames := json.RawMessage(`[{"fields":[{"name":"v","type":"number"}],"values":[[1]]}]`)
		c.send(ctx, MsgStepStarted, stepStartedPayload{StepID: "save", Key: "save", Attempt: 1})
		// another index the identity could write to, a dataset of the same name, another datasource
		for _, tg := range []Target{{Kind: "index", Datasource: "store", Name: "other"}, {Kind: "dataset", Datasource: "store", Name: "rollup"}, {Kind: "index", Datasource: "elsewhere", Name: "rollup"}} {
			replies = append(replies, c.send(ctx, MsgWrite, writePayload{StepID: "save", Key: "save", Target: tg, IdempotencyKey: "k", Frames: frames}))
		}
		// a step that is not a write step
		replies = append(replies, c.send(ctx, MsgWrite, writePayload{StepID: "q", Key: "q", Target: Target{Kind: "index", Datasource: "store", Name: "rollup"}, IdempotencyKey: "k", Frames: frames}))
		// the right target works
		replies = append(replies, c.send(ctx, MsgWrite, writePayload{StepID: "save", Key: "save", Target: Target{Kind: "index", Datasource: "store", Name: "rollup"}, IdempotencyKey: "k", Frames: frames}))
		c.send(ctx, MsgDone, donePayload{Status: "succeeded"})
	}}
	e := newEnv(t, withExec(x))
	ctx := sess("A", "alice")
	writeWF(e, ctx, "wr")
	r := e.runWait(ctx, "wr", map[string]any{"batch": "x"})
	if r.State != StateSucceeded {
		t.Fatalf("%s %+v", r.State, r.Error)
	}
	for i := 0; i < 3; i++ {
		if replies[i].OK || replies[i].Class != ClassDenied {
			t.Fatalf("target %d: %+v", i, replies[i])
		}
	}
	if replies[3].OK {
		t.Fatalf("a non write step wrote: %+v", replies[3])
	}
	if !replies[4].OK || e.be.writeCount() != 1 {
		t.Fatalf("the right target: %+v writes %d", replies[4], e.be.writeCount())
	}
	if e.aud.count("workflow.step.denied") != 3 {
		t.Fatalf("denials are audited: %v", e.aud.actions())
	}
}

func TestWriteNeedsTheWriteScope(t *testing.T) {
	e := newEnv(t)
	ro := sess("A", "reader", "read", "query") // may create nothing, so alice creates and shares
	alice := sess("A", "alice")
	writeWF(e, alice, "wr")
	e.grant("alice", "wr", "reader", "execute")
	r := e.runWait(ro, "wr", map[string]any{"batch": "x"})
	if r.State != StateFailed || r.Error.Class != ClassDenied || e.be.writeCount() != 0 {
		t.Fatalf("a starter without write cannot write through a workflow: %s %+v writes %d", r.State, r.Error, e.be.writeCount())
	}
}

func TestOutputsAreBoundedAndRedacted(t *testing.T) {
	e := newEnv(t)
	ctx := sess("A", "alice")
	e.be.queryFn = func(context.Context, query.Request) (*query.Result, error) {
		vals := make([]any, 30000)
		for i := range vals {
			vals[i] = fmt.Sprintf("row-%d-%s", i, strings.Repeat("x", 40))
		}
		return &query.Result{Frames: []connector.Frame{
			{Name: "big", Fields: []connector.Field{{Name: "msg", Type: connector.TypeString}}, Values: [][]any{vals}},
			{Name: "secret", Fields: []connector.Field{{Name: "note", Type: connector.TypeString}}, Values: [][]any{{"Authorization: Bearer abcdefghijklmnop1234567890"}}},
		}}, nil
	}
	e.create(ctx, def("big", `[{"id":"q","type":"query","datasource":"d","language":"promql","query":"x"},{"id":"n","type":"transform","input":"${steps.q.output}","op":"limit","args":{"rows":100000}}]`, ""))
	r := e.runWait(ctx, "big", nil)
	if r.State != StateSucceeded {
		t.Fatalf("%s %+v", r.State, r.Error)
	}
	p, err := e.s.StepOutput(ctx, r.ID, "q", 0, 5)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := e.s.db.getStep(ctx, "A", r.ID, "q")
	if len(st.Output) > MaxStepOutputBytes {
		t.Fatalf("stored %d bytes, over the 1 MiB cap", len(st.Output))
	}
	if !p.Truncated {
		t.Fatal("an output over the cap is stored with truncated: true and the run continues")
	}
	if strings.Contains(string(st.Output), "abcdefghijklmnop1234567890") {
		t.Fatal("a credential must be redacted before storage")
	}
}
