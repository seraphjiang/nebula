package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// The step runner: the worker side of the RPC contract. It walks the definition (sequence, parallel with bounded concurrency, loop,
// decision), applies retry, backoff and the per attempt timeout, computes transforms in memory under a row and byte cap, and asks the
// control plane for everything else. It never touches a database, a vault or the network. The same code runs in every executor class.

// stepErr is a classified failure of a step.
type stepErr struct {
	Class   string
	Code    string
	Message string
}

func (e *stepErr) Error() string { return e.Class + ": " + e.Message }

var errDied = errors.New("workflow: worker died (fault injection)")

const (
	defaultStepTimeout = 5 * time.Minute
	defaultRows        = 100000
)

type runner struct {
	env    RunEnvelope
	def    *Definition
	conn   Conn
	seq    atomic.Int64
	held   atomic.Int64
	dead   atomic.Bool
	stall  atomic.Bool
	kill   chan struct{}
	flight atomic.Int32
	now    func() time.Time
	sleep  func(ctx context.Context, d time.Duration) error
	rnd    func() float64
	rootSc *scope
	// sendMu serializes the closing of the connection state only; calls from parallel branches are concurrent.
	started time.Time
}

type scope struct {
	parent *scope
	steps  map[string]any
	vars   map[string]any
	suffix string
}

func newRootScope() *scope { return &scope{steps: map[string]any{}, vars: map[string]any{}} }

func (s *scope) child(suffix string) *scope {
	return &scope{parent: s, steps: map[string]any{}, vars: map[string]any{}, suffix: s.suffix + suffix}
}

func (s *scope) flat() map[string]any {
	var chain []*scope
	for c := s; c != nil; c = c.parent {
		chain = append(chain, c)
	}
	out := map[string]any{}
	for i := len(chain) - 1; i >= 0; i-- {
		for k, v := range chain[i].steps {
			out[k] = v
		}
	}
	return out
}

func (s *scope) allVars() map[string]any {
	var chain []*scope
	for c := s; c != nil; c = c.parent {
		chain = append(chain, c)
	}
	out := map[string]any{}
	for i := len(chain) - 1; i >= 0; i-- {
		for k, v := range chain[i].vars {
			out[k] = v
		}
	}
	return out
}

func (r *runner) envOf(sc *scope) Env {
	root := map[string]any{
		"params": r.env.Params,
		"steps":  sc.flat(),
		"run":    map[string]any{"id": r.env.RunID, "startedAt": r.started.UTC().Format(time.RFC3339)},
		"now":    r.now().UTC().Format(time.RFC3339),
	}
	for k, v := range sc.allVars() {
		root[k] = v
	}
	return Env{Root: root}
}

// runWorker is the entry point of every executor: it returns when the run ended or the context was cancelled. A died worker (fault
// injection) returns without a done message.
func runWorker(ctx context.Context, env RunEnvelope, conn Conn, kill chan struct{}) {
	r := &runner{env: env, conn: conn, kill: kill, now: time.Now, rnd: rand.Float64, started: time.Now()}
	r.sleep = func(ctx context.Context, d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-t.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	def, err := ParseDefinition(env.Definition)
	if err != nil {
		return
	}
	r.def = def
	if _, err := r.call(ctx, MsgHello, helloPayload{Version: 1}); err != nil {
		return
	}
	hctx, stopBeat := context.WithCancel(ctx)
	defer stopBeat()
	go r.heartbeat(hctx)
	sc := newRootScope()
	r.rootSc = sc
	err = r.execList(ctx, def.Steps, sc)
	if r.dead.Load() {
		return
	}
	done := donePayload{Status: "succeeded"}
	if err == nil {
		outs := map[string]any{}
		for name, ex := range def.Outputs {
			v, e := Render(ex, r.envOf(sc))
			if e != nil {
				err = &stepErr{Class: ClassInvalid, Message: "output " + name + ": " + errText(e)}
				break
			}
			outs[name] = v
		}
		if err == nil {
			raw, _ := boundOutput(outs, env.Limits.MaxOutput)
			done.Outputs = raw
		}
	}
	if err != nil {
		var se *stepErr
		if !errors.As(err, &se) {
			se = &stepErr{Class: ClassInternal, Message: "the step failed"}
		}
		done.Status, done.Class, done.Message = "failed", se.Class, se.Message
		if se.Class == ClassCancelled {
			done.Status = "cancelled"
		}
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, _ = r.call(cctx, MsgDone, done)
}

func (r *runner) heartbeat(ctx context.Context) {
	iv := r.env.Heartbeat
	if iv <= 0 {
		iv = 2 * time.Second
	}
	t := time.NewTicker(iv)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if r.stall.Load() || r.dead.Load() {
				return
			}
			_, _ = r.call(ctx, MsgHeartbeat, heartbeatPayload{StepsInFlight: int(r.flight.Load()), HeldBytes: r.held.Load()})
		}
	}
}

// call sends one message and maps a refusal to an RPCError.
func (r *runner) call(ctx context.Context, kind string, payload any) (json.RawMessage, error) {
	if r.dead.Load() {
		return nil, errDied
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, &stepErr{Class: ClassInternal, Message: "could not encode a message"}
	}
	return r.send(ctx, Message{Kind: kind, RunID: r.env.RunID, Attempt: r.env.Attempt, Seq: r.seq.Add(1), Cred: r.env.Cred, Payload: raw})
}

func (r *runner) send(ctx context.Context, m Message) (json.RawMessage, error) {
	rep, err := r.conn.Call(ctx, m)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, &stepErr{Class: ClassUnavailable, Message: "the control plane is not reachable"}
	}
	if !rep.OK {
		return nil, &stepErr{Class: rep.Class, Code: rep.Code, Message: rep.Message}
	}
	return rep.Payload, nil
}

// hold accounts memory the run keeps; past the limit the step fails with limit_exceeded (the accounting trip of WORKFLOWS 8).
func (r *runner) hold(n int64) error {
	if n < 0 {
		n = 0
	}
	if r.held.Add(n) > r.env.Limits.MemoryBytes && r.env.Limits.MemoryBytes > 0 {
		return &stepErr{Class: ClassLimit, Code: "memory", Message: "The run needs more memory than its limit."}
	}
	return nil
}

// ---- fault injection (no-op in a release build) ----

func (r *runner) fault(ctx context.Context, point, id string) error {
	f := faultAt(point, id)
	switch f.Kind {
	case FaultNone:
		return nil
	case FaultDie:
		r.dead.Store(true)
		return errDied
	case FaultSpin:
		for {
			select {
			case <-r.kill:
				r.dead.Store(true)
				return errDied
			default:
			}
		}
	case FaultStall:
		r.stall.Store(true)
		<-r.kill
		r.dead.Store(true)
		return errDied
	case FaultOOM:
		return r.hold(max(f.N, 1<<45))
	case FaultGarbage:
		bad := []Message{
			{Kind: "nonsense", RunID: r.env.RunID, Attempt: r.env.Attempt, Seq: r.seq.Add(1), Cred: r.env.Cred},
			{Kind: MsgHeartbeat, RunID: r.env.RunID, Attempt: r.env.Attempt + 7, Seq: r.seq.Add(1), Cred: r.env.Cred, Payload: json.RawMessage(`{}`)},
			{Kind: MsgHeartbeat, RunID: "r_other", Attempt: r.env.Attempt, Seq: r.seq.Add(1), Cred: r.env.Cred, Payload: json.RawMessage(`{}`)},
			{Kind: MsgHeartbeat, RunID: r.env.RunID, Attempt: r.env.Attempt, Seq: r.seq.Add(1), Cred: "wrong", Payload: json.RawMessage(`{}`)},
			{Kind: MsgHeartbeat, RunID: r.env.RunID, Attempt: r.env.Attempt, Seq: r.seq.Add(1), Cred: r.env.Cred, Payload: json.RawMessage(`{"stepsInFlight":"x","extra":1}`)},
			{Kind: MsgHeartbeat, RunID: r.env.RunID, Attempt: r.env.Attempt, Seq: 1, Cred: r.env.Cred, Payload: json.RawMessage(`{}`)}, // replay of seq 1
		}
		for _, m := range bad {
			_, _ = r.send(ctx, m)
		}
		return nil
	case FaultAlloc, FaultFDs, FaultFork, FaultOpenFiles:
		return r.heavyFault(f)
	case FaultHuge:
		big := make([]byte, f.N)
		for i := range big {
			big[i] = 'a'
		}
		raw, _ := json.Marshal(map[string]any{"stepId": id, "key": id, "target": map[string]any{"kind": "index", "name": "x"}, "idempotencyKey": "k", "frames": string(big)})
		_, err := r.send(ctx, Message{Kind: MsgWrite, RunID: r.env.RunID, Attempt: r.env.Attempt, Seq: r.seq.Add(1), Cred: r.env.Cred, Payload: raw})
		return err
	}
	return nil
}

// ---- execution ----

func (r *runner) execList(ctx context.Context, steps []Step, sc *scope) error {
	for _, st := range steps {
		if err := ctx.Err(); err != nil {
			return ctxStepErr(err)
		}
		if err := r.exec(ctx, st, sc); err != nil {
			return err
		}
	}
	return nil
}

func ctxStepErr(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return &stepErr{Class: ClassTimeout, Message: "The step took longer than its time limit."}
	}
	return &stepErr{Class: ClassCancelled, Message: "The run was cancelled."}
}

func (r *runner) stepTimeout(st Step) time.Duration {
	switch {
	case st.TimeoutMs > 0:
		return time.Duration(st.TimeoutMs) * time.Millisecond
	case isContainer(st.Type):
		return 0
	case r.def.Run.StepTimeoutMs > 0:
		return time.Duration(r.def.Run.StepTimeoutMs) * time.Millisecond
	case r.env.Limits.StepTimeoutMs > 0:
		return time.Duration(r.env.Limits.StepTimeoutMs) * time.Millisecond
	}
	return defaultStepTimeout
}

func isContainer(t string) bool {
	return t == "sequence" || t == "parallel" || t == "loop" || t == "decision"
}

func classify(err error, stepCtx context.Context) *stepErr {
	var se *stepErr
	if errors.As(err, &se) {
		return se
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(stepCtx.Err(), context.DeadlineExceeded) {
		return &stepErr{Class: ClassTimeout, Message: "The step took longer than its time limit."}
	}
	if errors.Is(err, context.Canceled) {
		return &stepErr{Class: ClassCancelled, Message: "The run was cancelled."}
	}
	return &stepErr{Class: ClassStepError, Message: "The step failed."}
}

func (r *runner) exec(ctx context.Context, st Step, sc *scope) error {
	key := st.ID + sc.suffix
	attempts := 1
	if st.Retry != nil {
		attempts = st.Retry.Attempts
	}
	for attempt := 1; ; attempt++ {
		if _, err := r.call(ctx, MsgStepStarted, stepStartedPayload{StepID: st.ID, Key: key, Attempt: attempt}); err != nil {
			if r.dead.Load() {
				return errDied
			}
			return classify(err, ctx)
		}
		if err := r.fault(ctx, "step.started", st.ID); err != nil {
			return err
		}
		sctx, cancel := ctx, context.CancelFunc(func() {})
		if d := r.stepTimeout(st); d > 0 {
			sctx, cancel = context.WithTimeout(ctx, d)
		}
		r.flight.Add(1)
		out, rows, err := r.body(sctx, st, sc, key)
		r.flight.Add(-1)
		cancel()
		if r.dead.Load() {
			return errDied
		}
		if err == nil {
			view := map[string]any{"status": "ok", "output": out, "rowsWritten": float64(rows), "error": nil}
			if m, ok := out.(map[string]any); ok && (st.Type == "loop") {
				for k, v := range m {
					view[k] = v
				}
			}
			sc.steps[st.ID] = view
			raw, trunc := boundOutput(out, r.env.Limits.MaxOutput)
			if _, e := r.call(ctx, MsgStepFinished, stepFinishedPayload{StepID: st.ID, Key: key, Status: "succeeded", RowsWritten: rows, Attempts: attempt, Output: raw}); e != nil {
				if r.dead.Load() {
					return errDied
				}
				return classify(e, ctx)
			}
			_ = trunc
			return nil
		}
		if errors.Is(err, errDied) {
			return err
		}
		se := classify(err, sctx)
		if ctx.Err() == nil && attempt < attempts && st.Retry != nil && retryable(se.Class) && retryOn(st.Retry, se.Class) {
			// the attempt ended: the control plane stops its attempt timer for the time of the backoff
			_, _ = r.call(ctx, MsgStepFinished, stepFinishedPayload{StepID: st.ID, Key: key, Status: "retrying", Class: se.Class, Message: se.Message, Attempts: attempt})
			if err := r.sleep(ctx, r.backoff(st.Retry, attempt)); err != nil {
				return ctxStepErr(err)
			}
			continue
		}
		status := "failed"
		switch se.Class {
		case ClassTimeout:
			status = "timed_out"
		case ClassCancelled:
			status = "cancelled"
		}
		_, ferr := r.call(context.WithoutCancel(ctx), MsgStepFinished, stepFinishedPayload{StepID: st.ID, Key: key, Status: status, Class: se.Class, Message: se.Message, Attempts: attempt})
		if r.dead.Load() {
			return errDied
		}
		if ferr != nil && se.Class != ClassCancelled {
			// a refusal of the finish message (for example the retry or step record limit) is the real reason
			var fe *stepErr
			if errors.As(ferr, &fe) && fe.Class == ClassLimit {
				return fe
			}
		}
		if st.OnError == "continue" && se.Class != ClassCancelled && se.Class != ClassLimit && ctx.Err() == nil {
			sc.steps[st.ID] = map[string]any{"status": "failed", "output": nil, "rowsWritten": float64(0), "error": map[string]any{"class": se.Class, "message": se.Message}}
			return nil
		}
		return se
	}
}

func retryOn(rt *Retry, class string) bool {
	if len(rt.On) == 0 {
		return class == ClassTimeout || class == ClassUnavailable || class == ClassRateLimited
	}
	for _, c := range rt.On {
		if c == class {
			return true
		}
	}
	return false
}

// backoff is the delay before attempt n+1: fixed or exponential, capped, with jitter in [50%, 100%] of the delay.
func (r *runner) backoff(rt *Retry, attempt int) time.Duration {
	b := rt.Backoff
	if b == nil {
		return 200 * time.Millisecond
	}
	d := float64(b.InitialMs)
	if b.Kind == "exponential" {
		f := b.Factor
		if f < 1 {
			f = 2
		}
		d *= math.Pow(f, float64(attempt-1))
	}
	if b.MaxMs > 0 && d > float64(b.MaxMs) {
		d = float64(b.MaxMs)
	}
	if d > 300000 {
		d = 300000
	}
	if b.Jitter == nil || *b.Jitter {
		d *= 0.5 + 0.5*r.rnd()
	}
	return time.Duration(d) * time.Millisecond
}

// body runs one attempt of one step.
func (r *runner) body(ctx context.Context, st Step, sc *scope, key string) (any, int64, error) {
	switch st.Type {
	case "sequence":
		return nil, 0, r.execList(ctx, st.Steps, sc)
	case "decision":
		for i, c := range st.Cases {
			ok, err := EvalBool(mustTemplateExpr(c.When), r.envOf(sc))
			if err != nil {
				return nil, 0, &stepErr{Class: ClassInvalid, Message: "when: " + errText(err)}
			}
			if ok {
				return map[string]any{"branch": float64(i)}, 0, r.execList(ctx, c.Steps, sc)
			}
		}
		if len(st.Otherwise) > 0 {
			return map[string]any{"branch": "otherwise"}, 0, r.execList(ctx, st.Otherwise, sc)
		}
		return map[string]any{"branch": nil}, 0, nil
	case "parallel":
		return r.parallel(ctx, st, sc)
	case "loop":
		return r.loop(ctx, st, sc)
	case "wait":
		if err := r.sleep(ctx, time.Duration(st.DurationMs)*time.Millisecond); err != nil {
			return nil, 0, err
		}
		return nil, 0, nil
	case "fail":
		return nil, 0, &stepErr{Class: ClassStepError, Code: "assertion", Message: st.Message}
	case "query":
		return r.query(ctx, st, sc, key)
	case "transform":
		return r.transform(ctx, st, sc)
	case "write":
		return r.write(ctx, st, sc, key)
	case "visualization.refresh", "metric.refresh", "dashboard.refresh", "report.render", "action.call", "workflow.call":
		args, err := r.renderArgs(st.Args, sc)
		if err != nil {
			return nil, 0, err
		}
		raw, err := r.call(ctx, MsgAction, actionPayload{StepID: st.ID, Key: key, Args: args})
		if err != nil {
			return nil, 0, err
		}
		var out any
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &out)
		}
		_ = r.hold(estimate(out))
		return out, 0, nil
	}
	return nil, 0, &stepErr{Class: ClassInvalid, Message: "unknown step type"}
}

// mustTemplateExpr turns "${expr}" (the form `when` is written in) into expr; a bare expression is accepted too.
func mustTemplateExpr(s string) string {
	segs, err := SplitTemplate(s)
	if err == nil && len(segs) == 1 && segs[0].IsEx {
		return segs[0].Expr
	}
	if err == nil && len(segs) > 1 {
		// a condition written as text around expressions, for example "${a} > ${b}": join the parts into one expression
		out := ""
		for _, sg := range segs {
			if sg.IsEx {
				out += "(" + sg.Expr + ")"
			} else {
				out += sg.Text
			}
		}
		return out
	}
	return s
}

func (r *runner) renderArgs(args map[string]any, sc *scope) (map[string]any, error) {
	if args == nil {
		return nil, nil
	}
	v, err := r.renderAny(args, sc, 0)
	if err != nil {
		return nil, err
	}
	m, _ := v.(map[string]any)
	return m, nil
}

func (r *runner) renderAny(v any, sc *scope, depth int) (any, error) {
	if depth > 16 {
		return nil, &stepErr{Class: ClassInvalid, Message: "arguments are nested too deeply"}
	}
	switch x := v.(type) {
	case string:
		out, err := Render(x, r.envOf(sc))
		if err != nil {
			return nil, &stepErr{Class: ClassInvalid, Message: errText(err)}
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			o, err := r.renderAny(e, sc, depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = o
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			o, err := r.renderAny(e, sc, depth+1)
			if err != nil {
				return nil, err
			}
			out[k] = o
		}
		return out, nil
	}
	return v, nil
}

func (r *runner) query(ctx context.Context, st Step, sc *scope, key string) (any, int64, error) {
	if err := r.fault(ctx, "query.begin", st.ID); err != nil {
		return nil, 0, err
	}
	raw, err := r.call(ctx, MsgQuery, queryPayload{StepID: st.ID, Key: key, Vars: sc.allVars()})
	if err != nil {
		return nil, 0, err
	}
	var res struct {
		Frames []any `json:"frames"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, 0, &stepErr{Class: ClassInternal, Message: "the query answer could not be read"}
	}
	out := frameOutput(res.Frames)
	if err := r.hold(estimate(out)); err != nil {
		return nil, 0, err
	}
	return out, 0, nil
}

func (r *runner) tablesOf(st Step, sc *scope) ([]*table, error) {
	max := r.env.Limits.MaxRows
	if max <= 0 {
		max = defaultRows
	}
	var tabs []*table
	for _, ref := range st.InputRefs() {
		v, err := Render(ref, r.envOf(sc))
		if err != nil {
			return nil, &stepErr{Class: ClassInvalid, Message: "input: " + errText(err)}
		}
		fs, err := framesOf(v)
		if err != nil {
			return nil, &stepErr{Class: ClassInvalid, Message: "input: " + err.Error()}
		}
		for _, f := range fs {
			t, err := tableOf(f, max)
			if err != nil {
				return nil, err
			}
			tabs = append(tabs, t)
		}
	}
	return tabs, nil
}

func (r *runner) transform(ctx context.Context, st Step, sc *scope) (any, int64, error) {
	tabs, err := r.tablesOf(st, sc)
	if err != nil {
		return nil, 0, err
	}
	args, err := r.renderArgs(st.Args, sc)
	if err != nil {
		return nil, 0, err
	}
	if args == nil {
		args = map[string]any{}
	}
	max := r.env.Limits.MaxRows
	if max <= 0 {
		max = defaultRows
	}
	// operations that take several inputs get one table per input frame; the others use the first
	in := tabs
	if st.Op != "union" && st.Op != "join" && len(in) > 1 {
		in = in[:1]
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	out, err := transform(ctx, st.Op, in, args, max)
	if err != nil {
		return nil, 0, err
	}
	res := tableOutput(out)
	if err := r.hold(estimate(res)); err != nil {
		return nil, 0, err
	}
	return res, 0, nil
}

func (r *runner) write(ctx context.Context, st Step, sc *scope, key string) (any, int64, error) {
	tabs, err := r.tablesOf(st, sc)
	if err != nil {
		return nil, 0, err
	}
	kv, err := Render(st.IdempotencyKey, r.envOf(sc))
	if err != nil {
		return nil, 0, &stepErr{Class: ClassInvalid, Message: "idempotencyKey: " + errText(err)}
	}
	frames := make([]any, 0, len(tabs))
	for _, t := range tabs {
		frames = append(frames, t.frame(""))
	}
	raw, _ := json.Marshal(frames)
	tgt := Target{}
	if st.Target != nil {
		tgt = *st.Target
	}
	rep, err := r.call(ctx, MsgWrite, writePayload{StepID: st.ID, Key: key, Target: tgt, IdempotencyKey: text(kv), Frames: raw})
	if err != nil {
		return nil, 0, err
	}
	if err := r.fault(ctx, "write.accepted", st.ID); err != nil {
		return nil, 0, err
	}
	var res struct {
		Rows int64 `json:"rows"`
	}
	_ = json.Unmarshal(rep, &res)
	return map[string]any{"rowsWritten": float64(res.Rows)}, res.Rows, nil
}

func (r *runner) parallel(ctx context.Context, st Step, sc *scope) (any, int64, error) {
	n := len(st.Branches)
	conc := st.MaxConcurrency
	if conc <= 0 || conc > n {
		conc = n
	}
	bctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make([]error, n)
	scopes := make([]*scope, n)
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup
	var won atomic.Bool
	for i, b := range st.Branches {
		scopes[i] = sc.child("")
		wg.Add(1)
		go func(i int, b Branch) {
			defer wg.Done()
			defer func() {
				if p := recover(); p != nil {
					errs[i] = &stepErr{Class: ClassInternal, Message: "a branch failed unexpectedly"}
				}
			}()
			select {
			case sem <- struct{}{}:
			case <-bctx.Done():
				errs[i] = ctxStepErr(bctx.Err())
				return
			}
			defer func() { <-sem }()
			err := r.execList(bctx, b.Steps, scopes[i])
			errs[i] = err
			if err != nil && st.OnBranchError != "collect" && st.Join != "any" {
				cancel()
			}
			if err == nil && st.Join == "any" && won.CompareAndSwap(false, true) {
				cancel()
			}
		}(i, b)
	}
	wg.Wait()
	for _, s := range scopes {
		for k, v := range s.steps {
			sc.steps[k] = v
		}
	}
	if r.dead.Load() {
		return nil, 0, errDied
	}
	if ctx.Err() != nil {
		return nil, 0, ctxStepErr(ctx.Err())
	}
	ok, failed := 0, 0
	var first error
	results := make([]any, n)
	for i, e := range errs {
		if e == nil {
			ok++
			results[i] = map[string]any{"status": "ok"}
			continue
		}
		results[i] = map[string]any{"status": "failed"}
		var se *stepErr
		if errors.As(e, &se) && se.Class == ClassCancelled && (won.Load() || first != nil) {
			continue
		}
		failed++
		if first == nil {
			first = e
		}
	}
	out := map[string]any{"branches": results}
	if st.Join == "any" {
		if ok > 0 {
			return out, 0, nil
		}
		return nil, 0, first
	}
	if first != nil {
		if st.OnBranchError == "collect" {
			return nil, 0, &stepErr{Class: ClassStepError, Message: fmt.Sprintf("%d of %d branches failed.", failed, n)}
		}
		return nil, 0, first
	}
	return out, 0, nil
}

func (r *runner) loop(ctx context.Context, st Step, sc *scope) (any, int64, error) {
	v, err := Render(st.ForEach, r.envOf(sc))
	if err != nil {
		return nil, 0, &stepErr{Class: ClassInvalid, Message: "forEach: " + errText(err)}
	}
	list, ok := v.([]any)
	if !ok {
		return nil, 0, &stepErr{Class: ClassInvalid, Message: "forEach must be a list."}
	}
	if len(list) > st.MaxIterations {
		return nil, 0, &stepErr{Class: ClassLimit, Code: "iterations", Message: fmt.Sprintf("The list has %d items, more than the loop allows (%d).", len(list), st.MaxIterations)}
	}
	conc := st.MaxConcurrency
	if conc <= 0 {
		conc = 1
	}
	lctx, cancel := context.WithCancel(ctx)
	defer cancel()
	items := make([]any, len(list))
	errs := make([]error, len(list))
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup
	var count atomic.Int64
	for i, el := range list {
		select {
		case sem <- struct{}{}:
		case <-lctx.Done():
		}
		if lctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(i int, el any) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if p := recover(); p != nil {
					errs[i] = &stepErr{Class: ClassInternal, Message: "an iteration failed unexpectedly"}
				}
			}()
			isc := sc.child("[" + strconv.Itoa(i) + "]")
			isc.vars[st.As] = el
			isc.vars["loop"] = map[string]any{"index": float64(i)}
			err := r.execList(lctx, st.Steps, isc)
			count.Add(1)
			if err != nil {
				errs[i] = err
				cancel()
				return
			}
			items[i] = isc.steps
		}(i, el)
	}
	wg.Wait()
	if r.dead.Load() {
		return nil, 0, errDied
	}
	var first error
	for _, e := range errs {
		var se *stepErr
		if e != nil && (first == nil || (errors.As(first, &se) && se.Class == ClassCancelled)) {
			first = e
		}
	}
	if first != nil {
		return nil, 0, first
	}
	if ctx.Err() != nil {
		return nil, 0, ctxStepErr(ctx.Err())
	}
	_ = r.hold(estimate(items))
	return map[string]any{"count": float64(count.Load()), "items": items}, 0, nil
}

// boundOutput marshals an output within max bytes; an oversized frame set loses rows from the end until it fits, anything else
// becomes a marker. The flag says the value was cut (stored with truncated: true, the run continues).
func boundOutput(v any, max int) (json.RawMessage, bool) {
	if max <= 0 {
		max = MaxStepOutputBytes
	}
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{"truncated":true}`), true
	}
	if len(b) <= max {
		return b, false
	}
	if m, ok := v.(map[string]any); ok {
		if fs, ok := m["frames"].([]any); ok {
			cut := make([]any, len(fs))
			copy(cut, fs)
			for keep := 1 << 20; keep >= 1; keep /= 2 {
				for i, f := range fs {
					cut[i] = truncFrame(f, keep)
				}
				nm := map[string]any{"frames": cut, "rows": m["rows"], "last": m["last"], "truncated": true}
				if b, err = json.Marshal(nm); err == nil && len(b) <= max {
					return b, true
				}
			}
		}
	}
	return json.RawMessage(`{"truncated":true}`), true
}

func truncFrame(f any, rows int) any {
	fm, ok := f.(map[string]any)
	if !ok {
		return f
	}
	vals, _ := fm["values"].([]any)
	nv := make([]any, len(vals))
	for i, c := range vals {
		col, _ := c.([]any)
		if len(col) > rows {
			col = col[:rows]
		}
		nv[i] = col
	}
	out := map[string]any{}
	for k, v := range fm {
		out[k] = v
	}
	out["values"] = nv
	return out
}
