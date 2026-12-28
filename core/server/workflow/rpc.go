package workflow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/query"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/tenant"
)

// session is the control plane's end of the RPC for one attempt of one run. Every message is validated before anything happens
// (WORKFLOWS 7.3): the run must be starting or running, the attempt current, the credential right, the sequence number new, the
// kind known and the payload strictly decodable and bounded. Violations are counted; a worker that keeps sending them is killed.
type session struct{ rc *runCtl }

const seqWindow = 4096

var (
	reKey      = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}(\[[0-9]{1,4}\]){0,6}$`)
	reIdemKey  = regexp.MustCompile(`^[A-Za-z0-9_.:@/+=-]{1,200}$`)
	reSafeWord = regexp.MustCompile(`^[A-Za-z0-9_.:@/+-]{0,256}$`)
)

func refuse(class, code, msg string) Reply {
	return Reply{OK: false, Class: class, Code: code, Message: msg}
}

func decodeStrict(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data")
	}
	return nil
}

func (sess *session) Call(ctx context.Context, m Message) (rep Reply, err error) {
	rc := sess.rc
	defer func() {
		if p := recover(); p != nil {
			rc.s.log.Error("workflow: rpc handler panicked", "run", rc.run.ID, "panic", fmt.Sprint(p))
			rc.decide(StateFailed, ClassInternal, "internal", "The run failed unexpectedly.", "")
			rep, err = refuse(ClassInternal, "internal", "The run failed unexpectedly."), nil
		}
	}()
	if bad := rc.admitMessage(m); bad != nil {
		return *bad, nil
	}
	switch m.Kind {
	case MsgHello:
		return rc.onHello(m), nil
	case MsgHeartbeat:
		return rc.onHeartbeat(m), nil
	case MsgStepStarted:
		return rc.onStepStarted(ctx, m), nil
	case MsgStepFinished:
		return rc.onStepFinished(ctx, m), nil
	case MsgQuery:
		return rc.onQuery(ctx, m), nil
	case MsgWrite:
		return rc.onWrite(ctx, m), nil
	case MsgAction:
		return rc.onAction(ctx, m), nil
	case MsgDone:
		return rc.onDone(m), nil
	}
	return refuse(ClassInvalid, "kind", "Unknown message."), nil
}

// violation counts a refused message; past the limit the worker is killed (C7).
func (rc *runCtl) violation(code, msg string) *Reply {
	rc.mu.Lock()
	rc.violations++
	n := rc.violations
	rc.mu.Unlock()
	if n >= max(rc.lim.MaxViolations, 1) {
		rc.decideKill(StateFailed, ClassInternal, "protocol", "The worker broke the protocol and was stopped.", "", true)
	}
	r := refuse(ClassInvalid, code, msg)
	return &r
}

func (rc *runCtl) admitMessage(m Message) *Reply {
	rc.mu.Lock()
	state := rc.run.State
	cred := rc.cred
	attempt := rc.attempt
	rc.mu.Unlock()
	if m.RunID != rc.run.ID {
		return rc.violation("run", "Wrong run.")
	}
	if cred == "" || (state != StateStarting && state != StateRunning) {
		r := refuse(ClassCancelled, "closed", "This run is not accepting messages.")
		return &r
	}
	if m.Attempt != attempt {
		return rc.violation("attempt", "Stale attempt.")
	}
	if subtle.ConstantTimeCompare([]byte(m.Cred), []byte(cred)) != 1 {
		return rc.violation("credential", "Wrong credential.")
	}
	limit := rc.lim.MaxMessageBytes
	if m.Kind == MsgWrite {
		limit = rc.lim.MaxWriteBytes
	}
	if limit > 0 && len(m.Payload) > limit {
		rc.decideKill(StateLimitExceeded, ClassLimit, "output", "The worker sent more data than a message may hold and was stopped.", "", true)
		r := refuse(ClassLimit, "size", "Message too large.")
		return &r
	}
	switch m.Kind {
	case MsgHello, MsgHeartbeat, MsgStepStarted, MsgStepFinished, MsgQuery, MsgWrite, MsgAction, MsgDone:
	default:
		return rc.violation("kind", "Unknown message.")
	}
	if m.Seq <= 0 {
		return rc.violation("seq", "Bad sequence number.")
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if rc.seen[m.Seq] || m.Seq <= rc.maxSeq-seqWindow {
		rc.violations++
		n := rc.violations
		r := refuse(ClassInvalid, "replay", "Repeated or stale sequence number.")
		if n >= max(rc.lim.MaxViolations, 1) && rc.decision == nil {
			rc.decision = &decision{State: StateFailed, Class: ClassInternal, Code: "protocol", Message: "The worker broke the protocol and was stopped.", KillNow: true}
			close(rc.decided)
		}
		return &r
	}
	rc.seen[m.Seq] = true
	if m.Seq > rc.maxSeq {
		rc.maxSeq = m.Seq
		if len(rc.seen) > 2*seqWindow {
			for k := range rc.seen {
				if k <= rc.maxSeq-seqWindow {
					delete(rc.seen, k)
				}
			}
		}
	}
	rc.lastBeat = rc.s.o.Now()
	return nil
}

func ok(v any) Reply {
	if v == nil {
		return Reply{OK: true}
	}
	b, _ := json.Marshal(v)
	return Reply{OK: true, Payload: b}
}

func (rc *runCtl) onHello(m Message) Reply {
	var pl helloPayload
	if decodeStrict(m.Payload, &pl) != nil {
		return *rc.violation("payload", "Bad payload.")
	}
	rc.mu.Lock()
	if rc.hello {
		rc.mu.Unlock()
		return *rc.violation("hello", "Hello twice.")
	}
	rc.hello = true
	rc.lastBeat = rc.s.o.Now() // the first message is the first sign of life; the start timeout ends here
	rc.mu.Unlock()
	ctx := contextTenant(rc.tenant)
	if okk, err := rc.s.db.markState(ctx, rc.tenant, rc.run.ID, []string{StateStarting}, StateRunning, nil, rc.s.o.Now()); err == nil && okk {
		rc.mu.Lock()
		rc.run.State = StateRunning
		t := rc.s.o.Now()
		rc.run.StartedAt = &t
		rc.mu.Unlock()
	}
	return ok(nil)
}

func (rc *runCtl) onHeartbeat(m Message) Reply {
	var pl heartbeatPayload
	if decodeStrict(m.Payload, &pl) != nil || pl.HeldBytes < 0 {
		return *rc.violation("payload", "Bad payload.")
	}
	if rc.memBytes > 0 && pl.HeldBytes > rc.memBytes {
		rc.decideKill(StateLimitExceeded, ClassLimit, "memory", "The run used more memory than its limit.", "", true)
	}
	return ok(nil)
}

func (rc *runCtl) stepTimeout(st Step) time.Duration {
	switch {
	case st.TimeoutMs > 0:
		return time.Duration(st.TimeoutMs) * time.Millisecond
	case isContainer(st.Type):
		return 0
	case rc.def.Run.StepTimeoutMs > 0:
		return time.Duration(rc.def.Run.StepTimeoutMs) * time.Millisecond
	}
	return rc.lim.StepTimeout
}

func (rc *runCtl) onStepStarted(ctx context.Context, m Message) Reply {
	var pl stepStartedPayload
	if decodeStrict(m.Payload, &pl) != nil {
		return *rc.violation("payload", "Bad payload.")
	}
	st, known := rc.steps[pl.StepID]
	if !known || !reKey.MatchString(pl.Key) || !strings.HasPrefix(pl.Key, pl.StepID) || pl.Attempt < 1 || pl.Attempt > 10 {
		return *rc.violation("step", "Unknown step.")
	}
	if st.Retry == nil && pl.Attempt > 1 || st.Retry != nil && pl.Attempt > st.Retry.Attempts {
		return *rc.violation("attempt", "More attempts than the step allows.")
	}
	rc.mu.Lock()
	newKey := !rc.stepKeys[pl.Key]
	rc.stepKeys[pl.Key] = true
	if pl.Attempt > 1 {
		rc.retries++
	}
	over := rc.maxRetries >= 0 && rc.retries > int64(rc.maxRetries)
	records := len(rc.stepKeys)
	rc.mu.Unlock()
	if over {
		rc.decide(StateLimitExceeded, ClassLimit, "retries", "The run used more retries than it may.", pl.StepID)
		return refuse(ClassLimit, "retries", "The run used more retries than it may.")
	}
	if newKey && records > rc.lim.MaxStepRecords {
		rc.decide(StateLimitExceeded, ClassLimit, "step_records", "The run executed more steps than it may.", pl.StepID)
		return refuse(ClassLimit, "step_records", "The run executed more steps than it may.")
	}
	now := rc.s.o.Now()
	rec := &StepRecord{Key: pl.Key, StepID: pl.StepID, State: "running", Attempts: pl.Attempt, StartedAt: &now}
	_ = rc.s.db.upsertStep(contextTenant(rc.tenant), rc.tenant, rc.run.ID, rec)
	// the attempt timer is the control plane's own, independent of the worker's: a worker that ignores its deadline is stopped
	if d := rc.stepTimeout(st); d > 0 {
		step := pl.StepID
		rc.mu.Lock()
		if old := rc.timers[pl.Key]; old != nil {
			old.Stop()
		}
		rc.timers[pl.Key] = time.AfterFunc(d+rc.lim.StepGrace, func() {
			rc.decide(StateTimedOut, ClassTimeout, "step_timeout", "A step took longer than its time limit.", step)
		})
		rc.mu.Unlock()
	}
	return ok(nil)
}

func (rc *runCtl) onStepFinished(ctx context.Context, m Message) Reply {
	var pl stepFinishedPayload
	if decodeStrict(m.Payload, &pl) != nil {
		return *rc.violation("payload", "Bad payload.")
	}
	_, known := rc.steps[pl.StepID]
	state := map[string]string{"succeeded": "succeeded", "failed": "failed", "skipped": "skipped", "timed_out": "timed_out", "cancelled": "cancelled", "retrying": "running"}[pl.Status]
	if !known || !reKey.MatchString(pl.Key) || state == "" {
		return *rc.violation("step", "Unknown step.")
	}
	rc.mu.Lock()
	if t := rc.timers[pl.Key]; t != nil {
		t.Stop()
		delete(rc.timers, pl.Key)
	}
	rc.rowsWritten += pl.RowsWritten
	if state == "succeeded" || state == "failed" || state == "skipped" {
		rc.stepsDone[pl.StepID] = true
	}
	done := len(rc.stepsDone)
	rr, rw, q, rt := rc.rowsRead, rc.rowsWritten, rc.queries, rc.retries
	rc.mu.Unlock()
	now := rc.s.o.Now()
	rec := &StepRecord{Key: pl.Key, StepID: pl.StepID, State: state, Attempts: pl.Attempts, FinishedAt: &now, RowsWritten: pl.RowsWritten}
	if pl.Class != "" {
		rec.Error = &RunError{Class: pl.Class, Message: rc.s.safeMessage(pl.Message)}
	}
	if len(pl.Output) > 0 {
		var v any
		if json.Unmarshal(pl.Output, &v) == nil {
			raw, trunc := boundOutput(v, rc.maxOutput)
			if m, isMap := v.(map[string]any); isMap && m["truncated"] == true { // the worker cut it already
				trunc = true
			}
			rec.Output, rec.OutputTruncated = rc.s.redactJSON(raw), trunc
		}
	}
	dctx := contextTenant(rc.tenant)
	_ = rc.s.db.upsertStep(dctx, rc.tenant, rc.run.ID, rec)
	_ = rc.s.db.setCounters(dctx, rc.tenant, rc.run.ID, rr, rw, q, rt, done)
	return ok(nil)
}

// ---- data access: every call is authorized as the run's identity ----

// principal is the run's identity at this moment. For a person it is re-read when a resolver exists, so a role removed mid run denies
// the next step; for a delegation the authority record is checked again and the creator's current rights are intersected with the ceiling.
func (rc *runCtl) principal(ctx context.Context) (tenant.Principal, error) {
	s := rc.s
	switch rc.kind {
	case "user":
		if s.o.Principals == nil {
			return rc.runPrinc, nil
		}
		cur, found, err := s.o.Principals.Resolve(ctx, rc.tenant, rc.starter.UserID)
		if err != nil {
			return tenant.Principal{}, err
		}
		if !found {
			return tenant.Principal{}, errNoAccess
		}
		np := narrow(cur, rc.allowed, "run:"+rc.run.ID)
		if rc.starter.Datasources != nil { // a token limited to some data sources keeps that limit for the whole run
			np.Datasources = rc.starter.Datasources
		}
		return np, nil
	case "creator":
		x, err := s.checkDelegation(ctx, rc.tenant, rc.run.Workflow.ID, rc.delegation, rc.run.Workflow.Version)
		if err != nil {
			return tenant.Principal{}, errNoAccess
		}
		return s.creatorPrincipal(ctx, rc.tenant, x, rc.def)
	case "service":
		if s.o.Identities == nil {
			return tenant.Principal{}, errNoAccess
		}
		return s.o.Identities.Principal(ctx, rc.tenant, rc.def.Run.As.Identity, rc.def.Run.As.Scopes)
	}
	return tenant.Principal{}, errNoAccess
}

var errNoAccess = errors.New("workflow: the run's identity no longer has access")

// call prepares the context of a backend call: the run principal, the correlation of the run, the step's own deadline.
func (rc *runCtl) callCtx(ctx context.Context, p tenant.Principal, st Step) (context.Context, context.CancelFunc) {
	c := tenant.WithPrincipal(ctx, p)
	if d := rc.stepTimeout(st); d > 0 {
		return context.WithTimeout(c, d)
	}
	return context.WithCancel(c)
}

func (rc *runCtl) deny(st Step, why string) Reply {
	rc.s.auditSystem(contextTenant(rc.tenant), rc.tenant, "workflow.step.denied", "workflow-run/"+rc.run.ID, "denied", map[string]any{"step": st.ID, "type": st.Type, "reason": why, "workflow": rc.run.Workflow.ID})
	return refuse(ClassDenied, "denied", "Your access does not allow this step.")
}

func (rc *runCtl) principalOrDeny(ctx context.Context, st Step) (tenant.Principal, *Reply) {
	p, err := rc.principal(ctx)
	if err != nil {
		var ae *apierr.Error
		r := rc.deny(st, "identity")
		if errors.As(err, &ae) && ae.Status >= 500 {
			r = refuse(ClassUnavailable, "identity", "The run's identity could not be checked. Try again later.")
		}
		return p, &r
	}
	return p, nil
}

// backendErr maps an error of a backend to a step failure class and a plain message.
func (rc *runCtl) backendErr(st Step, err error) Reply {
	var ae *apierr.Error
	switch {
	case errors.Is(err, ErrUnavailable):
		return refuse(ClassUnavailable, "not_connected", rc.s.safeMessage(strings.TrimPrefix(err.Error(), ErrUnavailable.Error()+": ")))
	case errors.Is(err, context.DeadlineExceeded):
		return refuse(ClassTimeout, "timeout", "The step took longer than its time limit.")
	case errors.Is(err, context.Canceled):
		return refuse(ClassCancelled, "cancelled", "The run was cancelled.")
	case errors.As(err, &ae):
		switch {
		case ae.Status == http.StatusUnauthorized || ae.Status == http.StatusForbidden:
			return rc.deny(st, ae.Code)
		case ae.Status == http.StatusNotFound:
			return refuse(ClassInvalid, "not_found", "A resource named in the step was not found, or you do not have access to it.")
		case ae.Status == http.StatusTooManyRequests:
			return refuse(ClassRateLimited, "rate_limited", "The data source is limiting requests. Try again later.")
		case ae.Status == http.StatusRequestTimeout || ae.Status == http.StatusGatewayTimeout:
			return refuse(ClassTimeout, "timeout", "The data source took too long to answer.")
		case ae.Status >= 500:
			return refuse(ClassUnavailable, "unavailable", rc.s.safeMessage(ae.Message))
		case ae.Status >= 400:
			return refuse(ClassInvalid, ae.Code, rc.s.safeMessage(ae.Message))
		}
	}
	return refuse(ClassStepError, "error", "The data source returned an error.")
}

// renderQuery builds the query text, time range and values from the definition's own template: the worker supplies loop variable
// values only. A value must be a plain word (letters, digits and . _ : @ / + -): it can never add a clause, a quote or a comment, so
// a parameter is bound, not interpolated (S-063). A value that is not safe fails the step as invalid.
func (rc *runCtl) renderQuery(st Step, vars map[string]any) (text, from, to string, err error) {
	now := rc.s.o.Now().UTC()
	root := map[string]any{"params": rc.params, "run": map[string]any{"id": rc.run.ID, "startedAt": rc.runStart.UTC().Format(time.RFC3339)}, "now": now.Format(time.RFC3339), "steps": map[string]any{}}
	for k, v := range vars {
		if k == "params" || k == "steps" || k == "run" || k == "now" {
			continue
		}
		root[k] = v
	}
	env := Env{Root: root}
	subst := func(tmpl string, plain bool) (string, error) {
		segs, err := SplitTemplate(tmpl)
		if err != nil {
			return "", err
		}
		var sb strings.Builder
		for _, sg := range segs {
			if !sg.IsEx {
				sb.WriteString(sg.Text)
				continue
			}
			v, err := Eval(sg.Expr, env)
			if err != nil {
				return "", err
			}
			t, okk := safeWord(v)
			if !okk {
				return "", &stepErr{Class: ClassInvalid, Code: "unsafe_value", Message: "A value used in the query is not a plain word, number or name, so it was not put into the query."}
			}
			sb.WriteString(t)
		}
		return sb.String(), nil
	}
	if text, err = subst(st.Query, true); err != nil {
		return
	}
	if st.From != "" {
		if from, err = subst(st.From, true); err != nil {
			return
		}
	}
	if st.To != "" {
		if to, err = subst(st.To, true); err != nil {
			return
		}
	}
	return
}

func safeWord(v any) (string, bool) {
	switch x := v.(type) {
	case float64, bool:
		return text(x), true
	case string:
		if reSafeWord.MatchString(x) && !strings.Contains(x, "--") && !strings.Contains(x, "/*") && !strings.Contains(x, "*/") && !strings.Contains(x, "//") {
			return x, true
		}
	}
	return "", false
}

// resolveTime reads "now", "now-1h", "now+5m" or an RFC 3339 timestamp.
func resolveTime(s string, now time.Time) (time.Time, error) {
	if s == "now" {
		return now, nil
	}
	if strings.HasPrefix(s, "now-") || strings.HasPrefix(s, "now+") {
		d, err := parseDuration(s[4:])
		if err != nil {
			return time.Time{}, err
		}
		if s[3] == '-' {
			return now.Add(-d), nil
		}
		return now.Add(d), nil
	}
	return time.Parse(time.RFC3339, s)
}

func (rc *runCtl) onQuery(ctx context.Context, m Message) Reply {
	var pl queryPayload
	if decodeStrict(m.Payload, &pl) != nil {
		return *rc.violation("payload", "Bad payload.")
	}
	st, known := rc.steps[pl.StepID]
	if !known || st.Type != "query" || !reKey.MatchString(pl.Key) {
		return *rc.violation("step", "Not a query step.")
	}
	rc.mu.Lock()
	rc.queries++
	over := rc.maxQueries > 0 && rc.queries > int64(rc.maxQueries)
	remaining := rc.maxRows - int(rc.rowsRead)
	rc.mu.Unlock()
	if over || remaining <= 0 {
		rc.decide(StateLimitExceeded, ClassLimit, "queries", "The run read more data than it may.", pl.StepID)
		return refuse(ClassLimit, "limit", "The run read more data than it may.")
	}
	p, rep := rc.principalOrDeny(ctx, st)
	if rep != nil {
		return *rep
	}
	if !p.HasScope("query") {
		return rc.deny(st, "scope")
	}
	text, from, to, err := rc.renderQuery(st, pl.Vars)
	if err != nil {
		var se *stepErr
		if errors.As(err, &se) {
			return refuse(se.Class, se.Code, se.Message)
		}
		return refuse(ClassInvalid, "expression", "The query could not be built: "+rc.s.safeMessage(errText(err)))
	}
	req := query.Request{Datasource: st.Datasource, Language: st.Language, Text: text, MaxRows: remaining}
	if st.MaxRows > 0 {
		req.MaxRows = min(req.MaxRows, st.MaxRows)
	}
	if from != "" || to != "" {
		now := rc.s.o.Now().UTC()
		f, e1 := resolveTime(from, now)
		t, e2 := resolveTime(to, now)
		if e1 != nil || e2 != nil || from == "" || to == "" {
			return refuse(ClassInvalid, "time", "The time range needs both from and to, as now, now-1h or a timestamp.")
		}
		req.TimeRange = &query.TimeRange{From: f.Format(time.RFC3339), To: t.Format(time.RFC3339)}
	}
	cctx, cancel := rc.callCtx(ctx, p, st)
	defer cancel()
	res, err := rc.s.o.Backends.Query(cctx, req)
	if err != nil {
		return rc.backendErr(st, err)
	}
	rows := 0
	for _, f := range res.Frames {
		if len(f.Values) > 0 {
			rows += len(f.Values[0])
		}
	}
	rc.mu.Lock()
	rc.rowsRead += int64(rows)
	rc.mu.Unlock()
	return ok(map[string]any{"frames": res.Frames})
}

func targetString(t Target) string { return t.Kind + ":" + t.Datasource + ":" + t.Name }

func (rc *runCtl) onWrite(ctx context.Context, m Message) Reply {
	var pl writePayload
	if decodeStrict(m.Payload, &pl) != nil {
		return *rc.violation("payload", "Bad payload.")
	}
	st, known := rc.steps[pl.StepID]
	if !known || st.Type != "write" || st.Target == nil || !reKey.MatchString(pl.Key) {
		return *rc.violation("step", "Not a write step.")
	}
	// R54-05: the step names its target, and a target it does not name is refused however writable it is for the run's identity
	if pl.Target != *st.Target {
		return rc.deny(st, "target_not_in_definition")
	}
	if !reIdemKey.MatchString(pl.IdempotencyKey) {
		return refuse(ClassInvalid, "idempotency_key", "The idempotency key must be 1 to 200 plain characters.")
	}
	var frames []any
	if err := json.Unmarshal(pl.Frames, &frames); err != nil {
		return *rc.violation("payload", "Bad frames.")
	}
	rows := 0
	for _, f := range frames {
		if fm, okk := f.(map[string]any); okk {
			if vals, _ := fm["values"].([]any); len(vals) > 0 {
				col, _ := vals[0].([]any)
				rows += len(col)
			}
		}
	}
	if st.MaxRows > 0 && rows > st.MaxRows {
		return refuse(ClassLimit, "rows", "The step wrote more rows than it may.")
	}
	p, rep := rc.principalOrDeny(ctx, st)
	if rep != nil {
		return *rep
	}
	if !p.HasScope("write") {
		return rc.deny(st, "scope")
	}
	canon, _ := json.Marshal(frames)
	h := sha256.Sum256(append(canon, []byte(st.Mode+"|"+strings.Join(st.Key, ","))...))
	eff := Effect{Workflow: rc.def.ID, Step: st.ID, Target: targetString(*st.Target), Key: pl.IdempotencyKey, PayloadHash: hex.EncodeToString(h[:])}
	dctx := contextTenant(rc.tenant)
	reserved, err := rc.s.db.reserveEffect(dctx, rc.tenant, rc.run.ID, eff, rc.s.o.Now())
	if err != nil {
		return refuse(ClassInternal, "effect", "The write could not be recorded.")
	}
	if !reserved {
		prev, err := rc.s.db.getEffect(dctx, rc.tenant, eff)
		if err != nil {
			return refuse(ClassInternal, "effect", "The write could not be recorded.")
		}
		if prev.PayloadHash != eff.PayloadHash {
			return refuse(ClassConflict, "conflict", "This idempotency key was already used with different data.")
		}
		if prev.Outcome == EffectOK { // the same write was applied before: return its outcome, write nothing twice
			rc.s.auditSystem(dctx, rc.tenant, "workflow.write", "workflow-run/"+rc.run.ID, "ok", map[string]any{"step": st.ID, "target": eff.Target, "replay": true, "rows": prev.Rows, "payload": eff.PayloadHash[:16]})
			return ok(map[string]any{"rows": prev.Rows, "replayed": true})
		}
		// pending: an earlier attempt died between the record and the answer; the target applies it again (at least once)
	}
	mode := st.Mode
	if mode == "" {
		mode = "append"
	}
	var written int64
	err = rc.s.auditThen(dctx, audit.Entry{Action: "workflow.write", Target: "workflow-run/" + rc.run.ID, Tenant: rc.tenant, Actor: rc.run.starter,
		Detail: map[string]any{"step": st.ID, "target": eff.Target, "mode": mode, "rows": rows, "payload": eff.PayloadHash[:16], "correlation": rc.run.Correlation}}, func() error {
		cctx, cancel := rc.callCtx(ctx, p, st)
		defer cancel()
		n, werr := rc.s.o.Backends.Write(cctx, WriteCall{Target: *st.Target, Mode: mode, KeyColumns: st.Key, IdempotencyKey: pl.IdempotencyKey, Frames: pl.Frames, MaxRows: st.MaxRows})
		if werr != nil {
			rc.s.db.dropEffect(dctx, rc.tenant, eff)
			return werr
		}
		written = n
		return rc.s.db.finishEffect(dctx, rc.tenant, eff, n)
	})
	if err != nil {
		var ae *apierr.Error
		if errors.As(err, &ae) && ae.Code == "audit_unavailable" {
			rc.s.db.dropEffect(dctx, rc.tenant, eff)
			return refuse(ClassUnavailable, "audit_unavailable", "The audit log is not available, so nothing was written.")
		}
		return rc.backendErr(st, err)
	}
	return ok(map[string]any{"rows": written})
}

func (rc *runCtl) onAction(ctx context.Context, m Message) Reply {
	var pl actionPayload
	if decodeStrict(m.Payload, &pl) != nil {
		return *rc.violation("payload", "Bad payload.")
	}
	st, known := rc.steps[pl.StepID]
	if !known || !reKey.MatchString(pl.Key) {
		return *rc.violation("step", "Unknown step.")
	}
	switch st.Type {
	case "visualization.refresh", "metric.refresh", "dashboard.refresh", "report.render", "action.call", "workflow.call":
	default:
		return *rc.violation("step", "Not an action step.")
	}
	if b, _ := json.Marshal(pl.Args); len(b) > 64<<10 {
		return refuse(ClassInvalid, "args", "The arguments are too large.")
	} else {
		for _, re := range secretVal {
			if re.Match(b) {
				return refuse(ClassInvalid, "args", "An argument looks like a credential. Secrets never travel in workflow arguments.")
			}
		}
		var mm map[string]any
		_ = json.Unmarshal(b, &mm)
		if hasSecretKey(mm, 0) {
			return refuse(ClassInvalid, "args", "An argument is named like a credential. Secrets never travel in workflow arguments.")
		}
	}
	p, rep := rc.principalOrDeny(ctx, st)
	if rep != nil {
		return *rep
	}
	if st.Type == "workflow.call" {
		return rc.callChild(ctx, st, p, pl.Args)
	}
	if !p.HasScope("write") {
		return rc.deny(st, "scope")
	}
	cctx, cancel := rc.callCtx(ctx, p, st)
	defer cancel()
	var out any
	var err error
	if st.Type == "action.call" {
		out, err = rc.s.o.Backends.Action(cctx, st.Extension, st.Action, pl.Args)
	} else {
		out, err = rc.s.o.Backends.Refresh(cctx, st.Type, st.Resource, pl.Args)
	}
	if err != nil {
		return rc.backendErr(st, err)
	}
	rc.s.auditSystem(contextTenant(rc.tenant), rc.tenant, "workflow.action", "workflow-run/"+rc.run.ID, "ok", map[string]any{"step": st.ID, "type": st.Type, "correlation": rc.run.Correlation})
	return ok(out)
}

func hasSecretKey(m map[string]any, depth int) bool {
	if depth > 8 {
		return false
	}
	for k, v := range m {
		if secretKey.MatchString(k) {
			return true
		}
		if sub, okk := v.(map[string]any); okk && hasSecretKey(sub, depth+1) {
			return true
		}
	}
	return false
}

// callChild starts a child run as the same identity and, unless wait is false, waits for it (WORKFLOWS 3.3: depth at most 3,
// execute on the child, the child runs as the caller).
func (rc *runCtl) callChild(ctx context.Context, st Step, p tenant.Principal, args map[string]any) Reply {
	s := rc.s
	if rc.depth+1 > MaxCallDepth {
		return refuse(ClassLimit, "depth", "Workflows are called too deeply.")
	}
	ap := rc.authzP
	ap.Session = true // the run credential is the proof: the start of the parent was checked as a session or a run scope
	if d := s.o.Authz.Can(ctx, ap, authz.Execute, s.ref(rc.tenant, st.Workflow)); !d.Allow {
		return rc.deny(st, "execute_on_child")
	}
	w, err := s.db.getDef(ctx, rc.tenant, st.Workflow, 0)
	if err != nil {
		return refuse(ClassInvalid, "not_found", "The workflow to call was not found.")
	}
	cd, err := ParseDefinition(w.Definition)
	if err != nil {
		return refuse(ClassInternal, "definition", "The workflow to call could not be read.")
	}
	if cd.Run.As.Kind != "user" {
		return rc.deny(st, "child_identity")
	}
	params, perr := ResolveParams(cd, args)
	if perr != nil {
		return refuse(ClassInvalid, "params", "The arguments do not fit the workflow to call.")
	}
	child, err := s.startRun(startParams{tenant: rc.tenant, wf: w, def: cd, params: params, starter: rc.starter, authzP: rc.authzP, kind: "user", trigger: "workflow.call",
		parent: rc.run.ID, depth: rc.depth + 1, bypass: true, ctx: rc.baseCtx}, rc.lim)
	if err != nil {
		return refuse(ClassInternal, "start", "The workflow could not be started.")
	}
	child.runPrinc = narrow(p, intersect(child.need, p.Scopes), "run:"+child.run.ID)
	if err := s.auditThen(contextTenant(rc.tenant), audit.Entry{Action: "workflow.run.start", Target: "workflow-run/" + child.run.ID, Tenant: rc.tenant, Actor: rc.run.starter,
		Detail: map[string]any{"workflow": cd.ID, "hash": w.Hash, "trigger": "workflow.call", "parent": rc.run.ID, "identity": "user"}}, func() error { return s.persist(contextTenant(rc.tenant), child) }); err != nil {
		return refuse(ClassUnavailable, "audit_unavailable", "The audit log is not available, so the workflow was not started.")
	}
	if err := s.admit(child); err != nil {
		return refuse(ClassUnavailable, "unavailable", "The server is not accepting runs.")
	}
	if st.Wait != nil && !*st.Wait {
		return ok(map[string]any{"runId": child.run.ID, "state": StateQueued})
	}
	select {
	case <-child.finished:
	case <-ctx.Done():
		child.decide(StateCancelled, ClassCancelled, "cancelled", "The calling step ended.", "")
		return refuse(ClassTimeout, "timeout", "The called workflow took longer than the step's time limit.")
	}
	cr, err := s.db.getRun(contextTenant(rc.tenant), rc.tenant, child.run.ID)
	if err != nil {
		return refuse(ClassInternal, "run", "The called run could not be read.")
	}
	if cr.State != StateSucceeded {
		class := ClassStepError
		msg := "The called workflow did not finish."
		if cr.Error != nil {
			class, msg = cr.Error.Class, cr.Error.Message
		}
		return refuse(class, "child_failed", msg)
	}
	var outv any
	if len(cr.Output) > 0 {
		_ = json.Unmarshal(cr.Output, &outv)
	}
	return ok(map[string]any{"runId": cr.ID, "state": cr.State, "output": outv})
}

func (rc *runCtl) onDone(m Message) Reply {
	var pl donePayload
	if decodeStrict(m.Payload, &pl) != nil {
		return *rc.violation("payload", "Bad payload.")
	}
	switch pl.Status {
	case "succeeded", "failed", "cancelled":
	default:
		return *rc.violation("payload", "Bad status.")
	}
	rc.mu.Lock()
	if rc.doneMsg == nil {
		rc.doneMsg = &pl
	}
	rc.mu.Unlock()
	return ok(nil)
}

// ---- redaction of what is stored ----

// redactJSON passes a value through the redaction engine with the workflow run sink before it is stored or shown (ADR 0008).
func (s *Service) redactJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return json.RawMessage(`{"redacted":true}`)
	}
	out, _ := s.o.Redact.Apply(context.Background(), redact.SinkWorkflowRun, v)
	b, err := json.Marshal(out)
	if err != nil {
		return json.RawMessage(`{"redacted":true}`)
	}
	return b
}

// safeMessage keeps an error message plain: redacted, single line, short.
func (s *Service) safeMessage(msg string) string {
	msg = redact.Hygiene(s.o.Redact.Message(redact.SinkLog, msg))
	msg = redact.Truncate(msg, 300)
	return msg
}
