package alerting

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/notify"
	"nebula.dev/nebula/core/server/tenant"
)

// The evaluator of X34.2e (ALERTING 3). One call evaluates one rule group: it checks the authority of every rule against the live rights of its
// author, runs the queries (identical ones once), turns the frames into observations, lets the state machine decide (Observe) and sends what the
// routing policy says. It never sends a notification for a silenced change and never turns a failure into "no data".

// QueryRequest is one query of a rule. Language is empty for a rule written inline: the adapter takes the language of the data source.
type QueryRequest struct {
	Datasource string
	Language   string
	Text       string
	Params     map[string]any
	// From and To are the time range (zero: the query's own default, an instant query).
	From, To time.Time
	MaxRows  int
}

// QueryFunc runs a query as the principal that is in ctx (the effective principal of the rule) and returns frames.
type QueryFunc func(ctx context.Context, q QueryRequest) ([]connector.Frame, error)

// Notifier is the part of the notification service the evaluator uses; *notify.Service is one.
type Notifier interface {
	SendCore(ctx context.Context, tenantID, sender string, req notify.SendRequest) (*notify.SendResult, error)
	Signal(ctx context.Context, tn, name, template string, vars map[string]any, about string) int
}

const (
	evalMaxRows   = 10000 // rows read by one alert query; a truncated answer is an error, never evaluated
	maxLabels     = 16
	maxLabelValue = 256
	evalSender    = "_alerting"
)

// Errors of EvaluateGroup.
var (
	ErrEvalUnavailable = errors.New("alerting: evaluation is not wired on this server")
	ErrGroupGone       = errors.New("alerting: the group does not exist")
	ErrNoRunPrincipal  = errors.New("alerting: the run has no service identity principal")
	// ErrSuperseded: the job that runs the round is not the group's current job (R96-01): the group was approved again and has a newer job.
	ErrSuperseded       = errors.New("alerting: the job is not the current evaluation job of the group")
	ErrIdentityMismatch = errors.New("alerting: the job identity is not the identity the group was approved with")
)

// GroupResult is what one evaluation of a group did; it is the (small, label free) result of the scheduler run.
type GroupResult struct {
	Skipped   string `json:"skipped,omitempty"` // why nothing ran: not_approved, paused, disabled
	Rules     int    `json:"rules"`
	Evaluated int    `json:"evaluated"`
	Errors    int    `json:"errors"`
	Denied    int    `json:"denied"`
	Budget    int    `json:"budgetSkipped"`
	Changes   int    `json:"changes"`
	Notified  int    `json:"notified"`
	Silenced  int    `json:"silenced"`
	Merged    int    `json:"mergedQueries"`
	Paused    int    `json:"autoPaused"`
	Lagging   bool   `json:"lagging"`
}

// evalState is the in-memory part of the evaluator: the per tenant query budget, the error streaks and the lagging flags. A restart resets
// it, which is safe: the budget is a brake, a streak starts over, and lagging is recomputed by the next round.
type evalState struct {
	mu      sync.Mutex
	budget  map[string]*minuteCount
	streak  map[string]int  // rule -> consecutive error rounds
	lagging map[string]bool // group -> the last round skipped evaluations
	skipped map[string]int  // tenant -> skipped evaluations since the last notice
	noticed map[string]time.Time
	total   int64
	stale   map[string]time.Time    // tn|group|job -> last audit row of a refused superseded job (R96-01)
	quiet   map[string]*quietRounds // group -> routine rounds not yet summarised in the audit log (X25.p13-9)
}

// quietRounds counts the routine rounds of a group since its last audit row.
type quietRounds struct {
	last time.Time
	n    int
}

// auditSummaryEvery is how often a group's routine rounds are summarised into one audit row. A round with an error, a denial, skipped queries or a
// state change is always written at once (ALERTING 3.1: "hourly summary rows plus state changes, denials and effects").
const auditSummaryEvery = time.Hour

type minuteCount struct {
	start time.Time
	n     int
}

func (e *evalState) init() {
	if e.budget == nil {
		e.budget = map[string]*minuteCount{}
		e.streak = map[string]int{}
		e.lagging = map[string]bool{}
		e.skipped = map[string]int{}
		e.noticed = map[string]time.Time{}
	}
}

// take counts one query execution against the tenant's budget of the current minute; false means over budget.
func (s *Service) takeBudget(tn string, limit int, now time.Time) bool {
	e := &s.ev
	e.mu.Lock()
	defer e.mu.Unlock()
	e.init()
	c := e.budget[tn]
	if c == nil || now.Sub(c.start) >= time.Minute || now.Before(c.start) {
		c = &minuteCount{start: now}
		e.budget[tn] = c
	}
	if limit > 0 && c.n >= limit {
		return false
	}
	c.n++
	return true
}

// SkippedEvaluations is the total of evaluations skipped for the budget (the metric alerting.evaluations_skipped_total).
func (s *Service) SkippedEvaluations() int64 {
	s.ev.mu.Lock()
	defer s.ev.mu.Unlock()
	return s.ev.total
}

func (s *Service) isLagging(group string) bool {
	s.ev.mu.Lock()
	defer s.ev.mu.Unlock()
	return s.ev.lagging[group]
}

// ---- authority ----

// intersectScopes keeps the scopes of a that the person b really holds, the ones "admin" implies included (X25.p15-1): a person whose only role is
// admin has the scope list ["admin"] and still holds read, write and query. Nothing is added to a: the result is never wider than a.
func intersectScopes(a []string, b tenant.Principal) []string {
	out := []string{}
	for _, x := range a {
		if b.HasScope(x) && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// intersectDS: nil is unrestricted and "*" is all; the result is never nil (a run principal always has an allowlist).
func intersectDS(a, b []string) []string {
	switch {
	case a == nil:
		return append([]string{}, b...)
	case b == nil:
		return append([]string{}, a...)
	case slices.Contains(a, "*"):
		return append([]string{}, b...)
	case slices.Contains(b, "*"):
		return append([]string{}, a...)
	}
	out := []string{}
	for _, x := range a {
		if slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

// effective is the principal a rule queries as: the run principal of the service identity narrowed to what the rule's author can do now
// (R72-05, S-095). ap is the author as the people resolver sees them now; why is empty when the rule may run.
func (s *Service) effective(ctx context.Context, tn string, rp tenant.Principal, author string) (eff, ap tenant.Principal, why string) {
	if s.o.Principals == nil {
		return rp, ap, "principal_unavailable"
	}
	p, ok, err := s.o.Principals.Resolve(ctx, tn, author)
	if err != nil || !ok {
		return rp, p, "author_gone"
	}
	eff = rp
	eff.Scopes = intersectScopes(rp.Scopes, p)
	eff.Datasources = intersectDS(rp.Datasources, p.Datasources)
	if !eff.HasScope("query") {
		return rp, p, "query_scope_lost"
	}
	return eff, p, ""
}

// ---- frames to observations ----

type series struct {
	labels map[string]string
	points []float64
	times  []time.Time // parallel to points when the frame had a time column, else nil
}

func asFloat(v any) (float64, bool) {
	var f float64
	switch x := v.(type) {
	case float64:
		f = x
	case float32:
		f = float64(x)
	case int:
		f = float64(x)
	case int32:
		f = float64(x)
	case int64:
		f = float64(x)
	case uint64:
		f = float64(x)
	case json.Number:
		var err error
		if f, err = x.Float64(); err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func asTime(v any) (time.Time, bool) {
	switch x := v.(type) {
	case time.Time:
		return x, true
	case string:
		if t, err := time.Parse(time.RFC3339Nano, x); err == nil {
			return t, true
		}
	case float64: // epoch milliseconds
		return time.UnixMilli(int64(x)), true
	case int64:
		return time.UnixMilli(x), true
	}
	return time.Time{}, false
}

var errTruncated = errors.New("the result was cut")
var errUntimed = errors.New("a point of the series has no usable time")

// sortByTime puts the points in time order (stable), so `last` is the latest point whatever order the data source listed them in.
func sortByTime(sr *series) {
	idx := make([]int, len(sr.points))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return sr.times[idx[a]].Before(sr.times[idx[b]]) })
	pts, ts := make([]float64, len(idx)), make([]time.Time, len(idx))
	for i, j := range idx {
		pts[i], ts[i] = sr.points[j], sr.times[j]
	}
	sr.points, sr.times = pts, ts
}

var errLabels = errors.New("a series has too many or too long labels")

// framesToSeries reads the one result shape: a time field with number fields is one series per number field (labels from the field); a table
// with number columns is one series per row (the string columns are its labels, the first number column its value). A truncated frame is
// refused, because a cut answer would give a wrong state.
func framesToSeries(frames []connector.Frame) ([]series, error) {
	var out []series
	for _, f := range frames {
		if f.Meta.Truncated {
			return nil, errTruncated
		}
		ti := slices.IndexFunc(f.Fields, func(x connector.Field) bool { return x.Type == connector.TypeTime })
		if ti >= 0 && ti < len(f.Values) {
			for i, fl := range f.Fields {
				if fl.Type != connector.TypeNumber || i >= len(f.Values) {
					continue
				}
				sr := series{labels: map[string]string{}}
				for k, v := range fl.Labels {
					sr.labels[k] = v
				}
				for r, v := range f.Values[i] {
					x, ok := asFloat(v)
					if !ok {
						continue
					}
					if r >= len(f.Values[ti]) {
						return nil, errUntimed
					}
					t, ok := asTime(f.Values[ti][r])
					if !ok {
						return nil, errUntimed // a point without a usable time would silently change the window: the rule gets an error, not a guess
					}
					sr.points = append(sr.points, x)
					sr.times = append(sr.times, t)
				}
				sortByTime(&sr)
				if len(sr.points) > 0 {
					out = append(out, sr)
				}
			}
			continue
		}
		vi := slices.IndexFunc(f.Fields, func(x connector.Field) bool { return x.Type == connector.TypeNumber })
		if vi < 0 || vi >= len(f.Values) {
			continue
		}
		for r := range f.Values[vi] {
			x, ok := asFloat(f.Values[vi][r])
			if !ok {
				continue
			}
			sr := series{labels: map[string]string{}, points: []float64{x}}
			for i, fl := range f.Fields {
				if fl.Type != connector.TypeString || i >= len(f.Values) || r >= len(f.Values[i]) {
					continue
				}
				if str, ok := f.Values[i][r].(string); ok {
					sr.labels[fl.Name] = str
				}
			}
			out = append(out, sr)
		}
	}
	for _, sr := range out {
		if len(sr.labels) > maxLabels {
			return nil, errLabels
		}
		for _, v := range sr.labels {
			if len(v) > maxLabelValue {
				return nil, errLabels
			}
		}
	}
	return out, nil
}

// reduce applies the condition's reducer over the points inside the window (all points when there is no window or no time).
func reduce(sr series, c Condition, now time.Time) (float64, bool) {
	pts := sr.points
	if c.Window > 0 && len(sr.times) == len(sr.points) {
		from := now.Add(-time.Duration(c.Window))
		pts = nil
		for i, t := range sr.times {
			if !t.Before(from) {
				pts = append(pts, sr.points[i])
			}
		}
	}
	if len(pts) == 0 {
		return 0, false
	}
	switch c.Reduce {
	case "avg":
		var sum float64
		for _, x := range pts {
			sum += x
		}
		return sum / float64(len(pts)), true
	case "min":
		return slices.Min(pts), true
	case "max":
		return slices.Max(pts), true
	case "sum":
		var sum float64
		for _, x := range pts {
			sum += x
		}
		return sum, true
	case "count":
		return float64(len(pts)), true
	}
	return pts[len(pts)-1], true // last
}

func breaches(op string, v, threshold float64) bool {
	switch op {
	case "gt":
		return v > threshold
	case "gte":
		return v >= threshold
	case "lt":
		return v < threshold
	case "lte":
		return v <= threshold
	case "eq":
		return v == threshold
	case "ne":
		return v != threshold
	}
	return false
}

// observations turns series into the observations of one round. Rule labels are laid over the series labels (the rule's win), so data cannot
// choose the labels the routing policy and the silences match on. No series at all is an empty list, which Observe reads as no data; the
// condition `absent` fires on exactly that.
func observations(r Rule, ss []series, now time.Time) []Obs {
	if r.Condition.Op == "absent" {
		lb := withRuleLabels(nil, r)
		if len(ss) == 0 {
			return []Obs{{Kind: ObsBreach, Value: 0, Labels: lb}}
		}
		return []Obs{{Kind: ObsOK, Value: float64(len(ss)), Labels: lb}}
	}
	var out []Obs
	for _, sr := range ss {
		v, ok := reduce(sr, r.Condition, now)
		if !ok {
			continue
		}
		k := ObsOK
		if breaches(r.Condition.Op, v, r.Condition.Value) {
			k = ObsBreach
		}
		out = append(out, Obs{Kind: k, Value: v, Labels: withRuleLabels(sr.labels, r)})
	}
	return out
}

// reservedLabel are keys the platform owns: routes and silences read `severity` from the rule. A result that has such a label or column keeps
// its value under "series_<key>" (R93-01), so data can never speak with the rule's voice.
var reservedLabels = []string{"severity"}

func withRuleLabels(series map[string]string, r Rule) map[string]string {
	m := map[string]string{}
	for k, v := range series {
		for _, res := range reservedLabels {
			if k == res {
				k = "series_" + res
			}
		}
		m[k] = v
	}
	for k, v := range r.Labels {
		m[k] = v
	}
	return m
}

// ---- one group ----

type queryOutcome struct {
	frames []connector.Frame
	err    error
}

type prepared struct {
	row     *RuleRow
	rule    Rule
	eff, ap tenant.Principal
	req     QueryRequest
	key     string
	denied  string // why the rule cannot run now
	failed  string // a stable code for a rule that cannot be turned into a query (no text, no data)
}

func queryKey(author string, q QueryRequest) string {
	b, _ := json.Marshal([]any{author, q.Datasource, q.Language, q.Text, q.Params, q.From.UnixMilli(), q.To.UnixMilli()})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// prepare resolves what a rule runs: the approved text (a saved query at the approved content hash) as the author's live principal.
func (s *Service) prepare(ctx context.Context, tn string, rp tenant.Principal, row *RuleRow, rule Rule, now time.Time) prepared {
	pr := prepared{row: row, rule: rule}
	eff, ap, why := s.effective(ctx, tn, rp, row.CreatedBy)
	if why != "" {
		pr.denied = why
		return pr
	}
	pr.eff, pr.ap = eff, ap
	switch why := s.dsWhy(ctx, eff, rule.Expr); why { // the rule's data source must be within what the author and the identity may still use
	case "":
	case "datasource_lookup_failed":
		pr.failed = why // the lookup failed: the rule errors this round and nothing is said about the person's rights
		return pr
	default:
		pr.denied = why
		return pr
	}
	e := rule.Expr
	switch e.Kind {
	case ExprQuery:
		dsID, _ := s.resolveDS(ctx, tn, e.Datasource) // already resolved and authorised above, from the same cache
		pr.req = QueryRequest{Datasource: dsID, Language: e.Language, Text: e.Query, Params: e.Params}
	case ExprSavedQuery:
		if s.o.Saved == nil {
			pr.failed = "saved_unavailable"
			return pr
		}
		sq, err := s.o.Saved.Resolve(ctx, ap, e.SavedQuery) // read as the author, now
		if err != nil || sq.ContentHash == "" {
			pr.denied = "saved_query_unreadable"
			return pr
		}
		if sq.ContentHash != e.SavedHash || sq.Datasource != e.Datasource {
			pr.failed = "saved_query_changed" // approved at another content: nothing runs until a person approves the new one
			return pr
		}
		switch why := s.dsWhy(ctx, eff, Expr{Datasource: sq.Datasource}); why {
		case "":
		case "datasource_lookup_failed":
			pr.failed = why
			return pr
		default:
			pr.denied = why
			return pr
		}
		dsID, _ := s.resolveDS(ctx, tn, sq.Datasource)
		pr.req = QueryRequest{Datasource: dsID, Language: sq.Language, Text: sq.Text, Params: sq.Params}
	default: // anomaly rules need the detector (X34.3)
		pr.failed = "kind_unavailable"
		return pr
	}
	if pr.req.Text == "" || pr.req.Datasource == "" {
		pr.failed = "query_empty"
		return pr
	}
	pr.req.MaxRows = evalMaxRows
	if w := time.Duration(rule.Condition.Window); w > 0 {
		pr.req.From, pr.req.To = now.Add(-w), now
	}
	pr.key = queryKey(row.CreatedBy, pr.req)
	return pr
}

// EvaluateGroup runs one evaluation round of a group. The principal in ctx is the run principal of the group's service identity;
// jobID is the job that runs it (it must be the group's current job in al_group_job, else ErrSuperseded; a group with no recorded job, made by hand,
// accepts any), jobIdentity is the identity the job is bound to and evalID names the round (the scheduler run id). A failure of one rule is that rule's
// error state: the other rules go on. It returns an error only when the round could not start.
func (s *Service) EvaluateGroup(ctx context.Context, tn, groupID, jobID, jobIdentity, evalID string) (GroupResult, error) {
	var res GroupResult
	if s.o.Query == nil {
		return res, ErrEvalUnavailable
	}
	ctx = withDSCache(ctx) // a data source is looked up once per round (R116-03)
	rp, ok := tenant.PrincipalFrom(ctx)
	if !ok || rp.AuthMethod != tenant.AuthService || rp.TenantID != tn {
		return res, ErrNoRunPrincipal
	}
	g, err := s.db.group(ctx, tn, groupID)
	if err != nil {
		s.pruneFolds(s.o.Now().UTC(), tn, groupID)
		return res, ErrGroupGone
	}
	now := s.o.Now().UTC()
	if cur, _ := s.db.groupJob(ctx, tn, groupID); cur != "" && cur != jobID { // an older job of the group must never evaluate, whether or not it could be paused (R96-01)
		s.noteSuperseded(tn, groupID, jobID, cur, now)
		return res, ErrSuperseded
	}
	if g.Approved == nil {
		res.Skipped = "not_approved"
		return res, nil
	}
	if jobIdentity != g.Approved.Identity { // the job and the approval must name the same identity
		return res, ErrIdentityMismatch
	}
	if g.State == "paused" && now.Before(g.PausedUntil) {
		res.Skipped = "paused"
		return res, nil
	}
	rows, err := s.db.rules(ctx, tn, groupID)
	if err != nil {
		return res, err
	}
	lim := s.limits(ctx, tn)
	budget := lim.GroupTimeout
	if half := time.Duration(g.Approved.Interval) / 2; half > 0 && (budget <= 0 || half < budget) {
		budget = half
	}
	if budget <= 0 {
		budget = 20 * time.Second
	}
	deadline := time.Now().Add(budget)

	var todo []prepared
	for _, row := range rows {
		rule, running, err := s.Approved(ctx, tn, row.Body.ID)
		if err != nil || !running {
			continue
		}
		res.Rules++
		todo = append(todo, s.prepare(ctx, tn, rp, row, rule, now))
	}
	cache := map[string]queryOutcome{}
	reviewNeeded, reviewWhy := false, ""
	for i, pr := range todo {
		var obs []Obs
		failed := true
		switch {
		case pr.denied != "":
			res.Denied++
			reviewNeeded = true
			if reviewWhy == "" {
				reviewWhy = pr.denied
			}
			s.o.Log.Warn("alerting: rule denied", "rule", pr.rule.ID, "why", pr.denied)
		case pr.failed != "":
			s.o.Log.Warn("alerting: rule cannot run", "rule", pr.rule.ID, "why", pr.failed)
		default:
			out, cached := cache[pr.key]
			if cached {
				res.Merged++
			} else {
				if !s.takeBudget(tn, lim.EvalBudgetPerMin, now) {
					res.Budget++
					res.Lagging = true
					continue // skipped: the rule keeps its state, an unknown is not no data
				}
				left := time.Until(deadline)
				if left <= 0 {
					out = queryOutcome{err: context.DeadlineExceeded}
				} else {
					share := left / time.Duration(len(todo)-i) // a rule that exceeds its share is an error, the others go on
					qctx, cancel := context.WithTimeout(tenant.WithPrincipal(ctx, pr.eff), share)
					fr, qerr := s.o.Query(qctx, pr.req)
					cancel()
					out = queryOutcome{frames: fr, err: qerr}
				}
				cache[pr.key] = out
			}
			if out.err != nil {
				s.o.Log.Warn("alerting: query failed", "rule", pr.rule.ID)
			} else if ss, err := framesToSeries(out.frames); err != nil {
				s.o.Log.Warn("alerting: result refused", "rule", pr.rule.ID, "why", err.Error())
			} else {
				obs, failed = observations(pr.rule, ss, now), false
			}
		}
		if failed {
			obs = []Obs{{Kind: ObsError}}
			res.Errors++
		}
		res.Evaluated++
		changes, err := s.Observe(ctx, tn, pr.rule.ID, evalID, obs, now)
		if err != nil {
			if !errors.Is(err, ErrNotRunning) {
				s.o.Log.Warn("alerting: observe failed", "rule", pr.rule.ID)
			}
			continue
		}
		res.Changes += len(changes)
		for _, c := range changes {
			if c.Transition.Notify && len(c.Silenced) > 0 {
				res.Silenced++
			}
		}
		if s.noteStreak(ctx, tn, pr.rule, failed, lim) {
			res.Paused++
		}
	}
	res.Notified = s.drainOutbox(ctx, tn) // everything pending of the workspace, this round's and what a crash left
	s.noteLag(ctx, tn, g.ID, res)
	if reviewNeeded {
		s.groupNeedsReview(ctx, tn, g, reviewWhy)
	}
	s.auditRound(tn, g.ID, res, now)
	return res, nil
}

// noteSuperseded writes the audit row of a refused superseded job, at most once per job per hour.
func (s *Service) noteSuperseded(tn, group, job, current string, now time.Time) {
	k := tn + "|" + group + "|" + job
	s.ev.mu.Lock()
	if s.ev.stale == nil {
		s.ev.stale = map[string]time.Time{}
	}
	last, seen := s.ev.stale[k]
	write := !seen || now.Sub(last) >= auditSummaryEvery
	if write {
		s.ev.stale[k] = now
	}
	s.ev.mu.Unlock()
	if write {
		s.auditSystem(tn, "alerting.evaluate.superseded", "group/"+group, "denied", map[string]any{"job": job, "current": current})
	}
}

// pruneFolds drops the bookkeeping of rounds that no longer needs to be kept: the fold entries of a group that is gone and every entry older than two
// fold windows (R96-03). A group that evaluates again simply starts a new entry, which writes a summary row at once.
func (s *Service) pruneFolds(now time.Time, tn, gone string) {
	s.ev.mu.Lock()
	defer s.ev.mu.Unlock()
	if gone != "" {
		delete(s.ev.quiet, tn+"|"+gone)
		for k := range s.ev.stale {
			if strings.HasPrefix(k, tn+"|"+gone+"|") {
				delete(s.ev.stale, k)
			}
		}
	}
	for k, q := range s.ev.quiet {
		if now.Sub(q.last) > 2*auditSummaryEvery {
			delete(s.ev.quiet, k)
		}
	}
	for k, t := range s.ev.stale {
		if now.Sub(t) > 2*auditSummaryEvery {
			delete(s.ev.stale, k)
		}
	}
}

// auditRound writes the audit row of one round, or counts it when it is routine. Every failure, denial, skipped query and state change is written at
// once; routine rounds are folded into one summary row per group per hour (with how many rounds it covers), so the Audit log shows what happened.
func (s *Service) auditRound(tn, group string, res GroupResult, now time.Time) {
	notable := res.Errors > 0 || res.Denied > 0 || res.Budget > 0 || res.Changes > 0 || res.Paused > 0
	s.ev.mu.Lock()
	s.ev.init()
	if s.ev.quiet == nil {
		s.ev.quiet = map[string]*quietRounds{}
	}
	q := s.ev.quiet[tn+"|"+group]
	if q == nil {
		q = &quietRounds{}
		s.ev.quiet[tn+"|"+group] = q
	}
	q.n++
	write := notable || q.last.IsZero() || now.Sub(q.last) >= auditSummaryEvery
	rounds := q.n
	if write {
		q.n, q.last = 0, now
	}
	s.ev.mu.Unlock()
	if !write {
		return
	}
	s.pruneFolds(now, tn, "")
	s.auditSystem(tn, "alerting.evaluate", "group/"+group, "ok", map[string]any{"rules": res.Rules, "errors": res.Errors, "denied": res.Denied, "skipped": res.Budget, "changes": res.Changes, "rounds": rounds})
}

// noteStreak counts consecutive failed rounds of a rule and pauses it after the limit (a system notice says so).
func (s *Service) noteStreak(ctx context.Context, tn string, r Rule, failed bool, lim Limits) bool {
	s.ev.mu.Lock()
	s.ev.init()
	if !failed {
		delete(s.ev.streak, r.ID)
		s.ev.mu.Unlock()
		return false
	}
	s.ev.streak[r.ID]++
	n := s.ev.streak[r.ID]
	s.ev.mu.Unlock()
	if lim.ErrorPauseAfter <= 0 || n < lim.ErrorPauseAfter {
		return false
	}
	row, err := s.db.rule(ctx, tn, r.ID)
	if err != nil || row.State == "paused" || row.State == "draft" {
		return false
	}
	prev := row.Body.Version
	row.State, row.Body.State = "paused", "paused"
	row.UpdatedAt = s.o.Now().UTC()
	if err := s.db.putRule(ctx, row, prev, false); err != nil {
		return false
	}
	s.ev.mu.Lock()
	delete(s.ev.streak, r.ID)
	s.ev.mu.Unlock()
	s.auditSystem(tn, "alerting.rule.autopause", "rule/"+r.ID, "ok", map[string]any{"errors": n})
	if s.o.Notify != nil {
		s.o.Notify.Signal(ctx, tn, "alert_rule_paused:"+r.ID, "system.alert_rule_paused", map[string]any{"rule": r.Name, "link": "/alerting?rule=" + r.ID}, "")
	}
	return true
}

// noteLag keeps the lagging flag of a group and counts skipped evaluations; one aggregated notice per tenant and 15 minutes.
func (s *Service) noteLag(ctx context.Context, tn, group string, res GroupResult) {
	s.ev.mu.Lock()
	s.ev.init()
	s.ev.lagging[group] = res.Lagging
	if res.Budget == 0 {
		s.ev.mu.Unlock()
		return
	}
	s.ev.total += int64(res.Budget)
	s.ev.skipped[tn] += res.Budget
	count := s.ev.skipped[tn]
	now := s.o.Now()
	due := now.Sub(s.ev.noticed[tn]) >= 15*time.Minute
	if due {
		s.ev.noticed[tn], s.ev.skipped[tn] = now, 0
	}
	s.ev.mu.Unlock()
	if due {
		s.auditSystem(tn, "alerting.lagging", "group/"+group, "ok", map[string]any{"skipped": count})
		if s.o.Notify != nil {
			s.o.Notify.Signal(ctx, tn, "alert_lagging", "system.alert_lagging", map[string]any{"count": count, "link": "/alerting"}, "")
		}
	}
}

// groupNeedsReview moves a group with a denied rule to pending_review once, so a person sees it (ALERTING 3.2). Its approved version keeps
// running for the other rules; nothing is silently stopped.
func (s *Service) groupNeedsReview(ctx context.Context, tn string, g *GroupRow, why string) {
	cur, err := s.db.group(ctx, tn, g.ID)
	if err != nil || cur.State == "pending_review" || cur.State == "paused" {
		return
	}
	prev := cur.Version
	cur.State, cur.UpdatedAt = "pending_review", s.o.Now().UTC()
	cur.Version++
	if err := s.db.putGroup(ctx, cur, prev, false); err != nil {
		return
	}
	s.auditSystem(tn, "alerting.group.review", "group/"+g.ID, "denied", map[string]any{"reason": "a rule's author lost the right to run it", "why": why})
	if s.o.Notify != nil {
		s.o.Notify.Signal(ctx, tn, "alert_review:"+g.ID, "system.alert_review", map[string]any{"group": g.Body.Name, "link": "/alerting?group=" + g.ID}, "")
	}
}
