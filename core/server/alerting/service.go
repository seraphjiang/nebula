package alerting

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/notify"
	"nebula.dev/nebula/core/server/tenant"
)

// Auditor records audit rows. Definition changes are refused without one (fail closed).
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Options wire the service to the rest of the server.
type Options struct {
	Authz *authz.Engine
	Audit Auditor
	// Labels returns the label registry of a tenant (nil: empty, so no rule may carry labels).
	Labels func(ctx context.Context, tenantID string) LabelRegistry
	Limits func(ctx context.Context, tenantID string) Limits
	// Level returns the security level of the tenant (nil: standard). StepUp reports a recent confirmation of identity; approving a group needs it
	// above `open` until X32.3 (four eyes at hardened, X37.4).
	Level  func(ctx context.Context, tenantID string) string
	StepUp func(ctx context.Context, p tenant.Principal) bool
	// IdentityOK checks that the person may bind a group to a service identity: it exists, has purpose `alert` and the person holds `use` on it.
	// Nil: refused (fail closed), so a server that does not wire it cannot bind groups.
	IdentityOK func(ctx context.Context, p tenant.Principal, identity string) error
	// IdentityStanding answers, without recording a denial, whether the person may `use` the identity and its display name when (and only when) they may see it.
	// The group view uses it to say beforehand whether approving would be refused (X25.p18-1). Unset: no one is told they may approve.
	IdentityStanding func(ctx context.Context, p tenant.Principal, identity string) (canUse bool, name string)
	// IdentityCanQuery says whether the group's service identity may run a query on a data source ("" for a rule without one) at all: it holds the
	// query scope and the data source is in its set (X25.p16-3). Nil: not checked. Approving a group whose identity cannot is refused with the reason.
	// DatasourceID resolves a data source name or id to its id for the tenant: "" and nil when there is none, ErrAmbiguousDatasource when the reference is the id of one and the name of another, another error when the lookup failed. Nil: references are ids.
	DatasourceID     func(ctx context.Context, tenant, ref string) (string, error)
	IdentityCanQuery func(ctx context.Context, p tenant.Principal, identity, datasource string) (bool, error)
	// MinInterval is the floor of a group interval (scheduler.min_interval_sec, at least 30 s at open and standard, 60 s above).
	MinInterval func(ctx context.Context, tenantID string) time.Duration
	// HistoryDays is the retention of alert history (config alerting.history_days; the level caps it).
	HistoryDays func(ctx context.Context, tenantID string) int
	// Principals gives the current rights of a person (ok false: gone or disabled). A silence is checked against them each time it is applied.
	// Nil: no silence applies (fail closed).
	Principals PeopleResolver
	// ChannelCheck says whether a routing policy may send to a channel with these recipients: the channel exists and its allowlist holds
	// every recipient now. Nil: a policy cannot name a channel (fail closed); a receiver without a channel is banner only.
	ChannelCheck func(ctx context.Context, tenantID, channelID string, recipients []string) error
	Now          func() time.Time
	Log          *slog.Logger
	// Saved resolves a saved query as a person who may read it (R90-01). Nil: a rule on a saved query is refused (fail closed).
	Saved SavedQueries
	// Notify sends the notice of a state change (X34.2e). Nil: changes are recorded but nothing is sent.
	Notify Notifier
	// Query runs the query of a rule (X34.2e). Nil: the evaluator refuses to run.
	Query QueryFunc
	// Enabled says whether alerting evaluates for a tenant (config alerting.enabled). Nil: yes.
	Enabled func(ctx context.Context, tenantID string) bool
	// Jobs creates and reads the evaluation job of a group (X25.p13-1). Nil: approving a group schedules nothing and the group says so.
	Jobs GroupJobs
}

// GroupJobs is what approving a group needs from the scheduler: the `alert.evaluate` job of the group exists, is bound to the group's service
// identity and is approved, all as the person in ctx (their rights, their step-up; nothing is done as the system). Every refusal is an error
// the approver can read; the approval of the group itself stands either way and the group then says it is not scheduled.
type GroupJobs interface {
	// Ensure returns the state of the job after making it exist (creating a missing job, binding, approving, resuming a pause).
	Ensure(ctx context.Context, g GroupJobSpec) (JobInfo, error)
	// Info reads a job as the person in ctx. ErrJobGone: it does not exist. ErrJobHidden: it may exist but the person has no right to read it (R117-01),
	// which is not the same as "no job" and must never be told as such.
	Info(ctx context.Context, jobID string) (JobInfo, error)
}

// ErrJobGone is returned by GroupJobs.Info for a job that does not exist.
var ErrJobGone = errors.New("alerting: the evaluation job does not exist")

// ErrJobHidden is returned by GroupJobs.Info when the person may not read the job: whether it runs is not known to them.
var ErrJobHidden = errors.New("alerting: the person cannot read the evaluation job")

// GroupJobSpec is the group an evaluation job is made for. JobID is the job made earlier ("" none).
type GroupJobSpec struct {
	Tenant, GroupID, GroupName, Identity, JobID string
	Interval                                    time.Duration
}

// JobInfo is the state of an evaluation job.
type JobInfo struct {
	ID     string
	State  string // the scheduler's job state: active, paused, pending_review, expired, disabled
	Reason string
	// ReasonByPerson says Reason is text the person who paused the job typed; a code the scheduler wrote itself (kind_missing, a review move) is not shown as a reason given.
	ReasonByPerson bool
	Identity       string
	Every          time.Duration
	Next           time.Time
	// Note is a thing Ensure could not finish that the approver should read, not an error: an older job it could not read or pause (R96-01).
	// The older job is refused at run time either way, so this is information, not a hole.
	Note string
}

// Schedule says whether a group's rules are actually checked, in the words of the page. State: scheduled (an active job runs it), paused (the
// job is paused), waiting (the job awaits approval or review), not_scheduled (no job: nothing is checked), unknown (this person cannot read the job).
type Schedule struct {
	State  string `json:"state"`
	JobID  string `json:"jobId,omitempty"`
	Reason string `json:"reason,omitempty"` // fixed wording, never typed by a person
	// ReasonGiven is the free text the person who paused the job typed (cleaned and cut to 200 characters). It is a separate field so a client labels it
	// ("Reason given") and never reads it as Nebula's own sentence (R119-03).
	ReasonGiven string `json:"reasonGiven,omitempty"`
	// ReasonDropped is true when the person who paused the job typed a reason that has no letter or digit left after cleaning, so reasonGiven is absent on purpose.
	ReasonDropped bool       `json:"reasonDropped,omitempty"`
	Next          *time.Time `json:"nextRun,omitempty"`
	// CanReadJob and CanWriteJob say what the caller may do with the evaluation job (JobID) itself: the Jobs page lists it for a person who can read it, and only a
	// person who can write it may pause, resume or approve it there. Both are false when there is no job or the caller has no standing on it (X25.p17-2).
	CanReadJob  bool `json:"canReadJob"`
	CanWriteJob bool `json:"canWriteJob"`
}

// SavedQuery is a saved query as the evaluator and the approval read it: where it runs and what, and the hash of exactly that content.
type SavedQuery struct {
	Datasource  string
	Language    string
	Text        string
	Params      map[string]any
	Revision    int
	ContentHash string
}

// SavedQueries resolves a saved query for a person. It returns an error when the query does not exist or the person may not read it (the
// two are not told apart, so nothing leaks about queries a person cannot see).
type SavedQueries interface {
	Resolve(ctx context.Context, p tenant.Principal, id string) (SavedQuery, error)
}

// PeopleResolver reads the current rights of a person.
type PeopleResolver interface {
	Resolve(ctx context.Context, tenantID, userID string) (p tenant.Principal, ok bool, err error)
}

// Service is the alerting store: groups, rules, instances and history.
type Service struct {
	o  Options
	db *db
	// testBeforeApprove runs between the checks and the write of an approval (tests edit a rule there).
	testBeforeApprove func()
	ev                evalState
	outboxMu          sync.Mutex
	ruleLocks         sync.Map // tenant|rule -> *sync.Mutex
}

// Open opens the module database in dir (empty: memory).
func Open(dir string, o Options) (*Service, error) {
	if o.Authz == nil {
		return nil, errors.New("alerting needs the authorization engine; it is built by wire_authz.go, before the modules that use it (R90-04)")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	d, err := openDB(dir)
	if err != nil {
		return nil, err
	}
	return &Service{o: o, db: d}, nil
}

// Close closes the database.
func (s *Service) Close() error { return s.db.Close() }

var idAlphabet = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

func newID(prefix string) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return prefix + idAlphabet.EncodeToString(b)[:26]
}

func (s *Service) level(ctx context.Context, tn string) string {
	if s.o.Level != nil {
		switch l := s.o.Level(ctx, tn); l {
		case "open", "standard", "strict", "hardened":
			return l
		}
	}
	return "standard"
}

func (s *Service) limits(ctx context.Context, tn string) Limits {
	if s.o.Limits != nil {
		return s.o.Limits(ctx, tn)
	}
	return DefaultLimits()
}

func (s *Service) labels(ctx context.Context, tn string) LabelRegistry {
	if s.o.Labels != nil {
		return s.o.Labels(ctx, tn)
	}
	return nil
}

func (s *Service) minInterval(ctx context.Context, tn string) time.Duration {
	if s.o.MinInterval != nil {
		return s.o.MinInterval(ctx, tn)
	}
	if l := s.level(ctx, tn); l == "open" || l == "standard" {
		return 30 * time.Second
	}
	return time.Minute
}

// strong is the approval strength: none at open, step-up at standard and strict (refused until X32.3 provides it), four eyes at hardened.
func (s *Service) strong(ctx context.Context, p tenant.Principal, what string) error {
	switch s.level(ctx, p.TenantID) {
	case "hardened":
		return apierr.New(501, "four_eyes_unavailable", "a second approver is needed at this security level and approvals by two people are not available yet", "Ask an operator.")
	case "standard", "strict":
		if s.o.StepUp == nil || !s.o.StepUp(ctx, p) {
			return apierr.Forbidden("step_up_required", "confirm your identity again to "+what, "Sign in again and retry.")
		}
	}
	return nil
}

func (s *Service) auditThen(ctx context.Context, e audit.Entry, commit func() error) error {
	if s.o.Audit == nil {
		return apierr.New(503, "audit_unavailable", "the audit log is not available", "Try again later; nothing was changed.")
	}
	e.Outcome = "ok"
	if err := s.o.Audit.Record(ctx, e); err != nil {
		return apierr.New(503, "audit_unavailable", "the audit log is not available", "Try again later; nothing was changed.")
	}
	if err := commit(); err != nil {
		e.Outcome = "failed"
		_ = s.o.Audit.Record(ctx, e)
		return err
	}
	return nil
}

func (s *Service) auditSystem(tn, action, target, outcome string, detail map[string]any) {
	if s.o.Audit == nil {
		return
	}
	if err := s.o.Audit.Record(context.Background(), audit.Entry{Action: action, Target: target, Outcome: outcome, Tenant: tn, Actor: "_alerting", Detail: detail}); err != nil {
		s.o.Log.Warn("alerting: audit row not written", "action", action)
	}
}

func person(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || p.UserID == "" {
		return p, apierr.Unauthorized("missing or invalid credentials")
	}
	return p, nil
}

func what(typ string) string {
	if typ == authz.AlertRuleType {
		return "rule"
	}
	return "group"
}

func denial(d authz.Decision, typ string) error {
	switch {
	case d.Err != nil:
		return apierr.Internal()
	case d.Hidden:
		return apierr.NotFound("no such "+what(typ), "It may not exist, or you may not have access to it.")
	case d.Reason == "ceiling":
		return apierr.Forbidden("insufficient_scope", "this credential is not allowed to do that", "Use a token with the alerts scopes.")
	}
	return apierr.Forbidden("forbidden_resource", "you do not have access to do that", "Ask a workspace administrator.")
}

// denialFor is denial for the action asked: a refusal of a person who may see the object says which action they lack (details[0].path = "action", issue = the
// action), so a page can say "you can read this but not change it" instead of a sentence about administrators (X25.p17-5). The code stays forbidden_resource.
func denialFor(d authz.Decision, typ, action string) error {
	err := denial(d, typ)
	var ae *apierr.Error
	if errors.As(err, &ae) && ae.Code == "forbidden_resource" {
		e := *ae
		e.Details = []apierr.Detail{{Path: "action", Issue: action}}
		return &e
	}
	return err
}

func (s *Service) need(ctx context.Context, p tenant.Principal, action, typ, id string) error {
	if s.o.Authz == nil {
		return apierr.Internal()
	}
	d := s.o.Authz.Can(ctx, authz.FromTenant(p), action, authz.Ref{Tenant: p.TenantID, Type: typ, ID: id})
	if !d.Allow {
		if s.o.Audit != nil {
			_ = s.o.Audit.Record(ctx, audit.Entry{Action: "alerting.denied", Target: what(typ) + "/" + id, Outcome: "denied", Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"action": action, "reason": d.Reason}})
		}
		return denialFor(d, typ, action)
	}
	return nil
}

func mapErr(err error, kind string) error {
	var ae *apierr.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ae):
		return err
	case errors.Is(err, errNotFound):
		return apierr.NotFound("no such "+kind, "It may not exist, or you may not have access to it.")
	case errors.Is(err, errTaken):
		return apierr.Conflict("name_taken", "a "+kind+" with this name exists", "Pick another name.")
	case errors.Is(err, errConflict):
		return apierr.Conflict("version_conflict", "the "+kind+" was changed by someone else", "Reload it and apply your change again.")
	case errors.Is(err, authz.ErrDenied), errors.Is(err, authz.ErrExists):
		return authz.APIError(err)
	}
	return apierr.Internal()
}

// exprDatasource is the datasource an expression reads (the first one for an anomaly rule's source), "" for a saved query.
func exprDatasource(e Expr) string {
	for x := &e; x != nil; x = x.Source {
		if x.Datasource != "" {
			return x.Datasource
		}
	}
	return ""
}

// canQuery reports whether the principal may query the datasource of an expression now (R72-05: a rule is written, and its values are read,
// only with live query rights).
// ErrAmbiguousDatasource is what Options.DatasourceID returns when a reference is the id of one data source and the name of another.
var ErrAmbiguousDatasource = errors.New("alerting: the data source reference is the id of one data source and the name of another")

// A resolution is cached for one evaluation round (and one request), so a rule's data source costs one lookup however often it is asked (R116-03).
type dsCacheKey struct{}
type dsCache struct {
	mu sync.Mutex
	m  map[string]dsAnswer
}
type dsAnswer struct {
	id  string
	err error
}

func withDSCache(ctx context.Context) context.Context {
	if ctx.Value(dsCacheKey{}) != nil {
		return ctx
	}
	return context.WithValue(ctx, dsCacheKey{}, &dsCache{m: map[string]dsAnswer{}})
}

// resolveDS turns what a rule or an identity says about a data source (its id, or its name the way the Alerting page saves it) into the id. "" with a nil
// error means no such data source, ErrAmbiguousDatasource means the reference is one data source's id and another's name, any other error is a lookup that failed
// (R116-02, R116-03). Without a resolver the reference is the id.
func (s *Service) resolveDS(ctx context.Context, tn, ref string) (string, error) {
	if ref == "" || s.o.DatasourceID == nil {
		return ref, nil
	}
	c, _ := ctx.Value(dsCacheKey{}).(*dsCache)
	key := tn + "\x00" + ref
	if c != nil {
		c.mu.Lock()
		a, ok := c.m[key]
		c.mu.Unlock()
		if ok {
			return a.id, a.err
		}
	}
	id, err := s.o.DatasourceID(ctx, tn, ref)
	if c != nil {
		c.mu.Lock()
		c.m[key] = dsAnswer{id, err}
		c.mu.Unlock()
	}
	return id, err
}

// dsWhy says why the principal may not query the data source of an expression: "" when it may, else datasource_not_held (no query right, no such data
// source, or the resolved id is not in its allowlist), datasource_ambiguous, or datasource_lookup_failed (the lookup itself failed: retry, never a verdict
// about the person). Only the resolved id is authorised, and the query runs on that same id (R116-02).
func (s *Service) dsWhy(ctx context.Context, p tenant.Principal, e Expr) string {
	if !p.HasScope("query") {
		return "datasource_not_held"
	}
	ds := exprDatasource(e)
	if ds == "" {
		return ""
	}
	id, err := s.resolveDS(ctx, p.TenantID, ds)
	switch {
	case errors.Is(err, ErrAmbiguousDatasource):
		return "datasource_ambiguous"
	case err != nil:
		return "datasource_lookup_failed"
	case id == "" || !p.MayUseDatasource(id):
		return "datasource_not_held"
	}
	return ""
}

func (s *Service) canQueryRef(ctx context.Context, p tenant.Principal, e Expr) bool {
	return s.dsWhy(ctx, p, e) == ""
}

// dsRefusal is the plain refusal for a reason of dsWhy.
func dsRefusal(why, rule string) error {
	switch why {
	case "datasource_ambiguous":
		return apierr.New(422, why, "the data source of rule "+rule+" is named the same as the id of another data source, so it is not clear which is meant", "Rename the data source, or use its id in the rule.")
	case "datasource_lookup_failed":
		return apierr.New(503, why, "the data source of rule "+rule+" could not be looked up just now", "Try again.")
	}
	return nil
}

func canQuery(p tenant.Principal, e Expr) bool {
	if !p.HasScope("query") {
		return false
	}
	ds := exprDatasource(e)
	return ds == "" || p.MayUseDatasource(ds)
}

// ---- groups ----

// GroupView is a group as the API shows it.
type GroupView struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Interval     Duration   `json:"interval"`
	Identity     string     `json:"identity"`
	State        string     `json:"state"`
	Approved     *GroupBody `json:"approved,omitempty"`
	Hash         string     `json:"hash"`
	ApprovedHash string     `json:"approvedHash,omitempty"`
	Rules        []string   `json:"rules"`
	PausedUntil  *time.Time `json:"pausedUntil,omitempty"`
	PauseReason  string     `json:"pauseReason,omitempty"`
	Lagging      bool       `json:"lagging,omitempty"` // the last round skipped evaluations because of the evaluation budget
	// Schedule is set for an approved group: whether its evaluation job really exists and runs (X25.p13-1).
	Schedule  *Schedule `json:"schedule,omitempty"`
	Version   int       `json:"version"`
	CreatedBy string    `json:"createdBy"`
	CreatedAt time.Time `json:"createdAt"`
	// Access is what the caller may do with this group (the object actions they hold, whether they own it, whether it is a workspace object nobody owns), so a
	// page offers only what the server would allow, and says who can change it (X25.p17-1, p17-5). It grants nothing: every action is checked again when done.
	Access *Access `json:"access,omitempty"`
	// HiddenRules counts the rules of this group the caller may not read. Approving needs reading every rule (refused with rules_not_readable otherwise), so the
	// page can say "2 rules, 1 you cannot read" instead of listing fewer queries than the card counts (X25.p17-5). The rules themselves stay hidden.
	HiddenRules int `json:"hiddenRules,omitempty"`
	// Approve says whether this caller would pass the access checks of approving the group, computed by the same checks ApproveGroup runs (write on the group,
	// `use` on its service identity, reading every rule), so a page can disable the button and say why before the click. It grants nothing and is not a promise:
	// the signed-in step-up, the data sources and the hash are still checked when approving.
	Approve *ApproveInfo `json:"approve,omitempty"`
}

// ApproveInfo is GroupView.Approve. Reason is read_only, identity_use_missing, rules_not_readable or identity_unusable when Can is false. IdentityName is set only
// with identity_use_missing and only when the caller may see the identity; otherwise the page says "a service identity" and names nothing.
type ApproveInfo struct {
	Can          bool   `json:"can"`
	Reason       string `json:"reason,omitempty"`
	IdentityName string `json:"identityName,omitempty"`
}

// approveInfo runs the access checks of ApproveGroup in its order without recording denials.
func (s *Service) approveInfo(ctx context.Context, g *GroupRow, rs []*RuleRow, readable map[string]bool) *ApproveInfo {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || s.o.Authz == nil {
		return nil
	}
	if !s.o.Authz.Can(ctx, authz.FromTenant(p), authz.Write, authz.Ref{Tenant: p.TenantID, Type: authz.AlertGroupType, ID: g.ID}).Allow {
		return &ApproveInfo{Reason: "read_only"}
	}
	if s.o.IdentityStanding == nil {
		return &ApproveInfo{Reason: "identity_unusable"}
	}
	use, name := s.o.IdentityStanding(ctx, p, g.Body.Identity)
	if !use {
		return &ApproveInfo{Reason: "identity_use_missing", IdentityName: name}
	}
	for _, r := range rs {
		if r.State != "draft" && r.State != "denied" && (readable == nil || !readable[r.Body.ID]) {
			return &ApproveInfo{Reason: "rules_not_readable"}
		}
	}
	return &ApproveInfo{Can: true}
}

// Access is the caller's own standing on one object, from the access model (GET /v1/access/{type}/{id} gives the same plus, for someone who may share it, the grants).
type Access struct {
	Mine      []string `json:"mine"`
	Owned     bool     `json:"ownedByMe"`
	Workspace bool     `json:"workspace"`
}

// accessOf reads the caller's standing on an object; nil when there is no caller in ctx or the object is not visible to them.
func (s *Service) accessOf(ctx context.Context, typ, id string) *Access {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || s.o.Authz == nil {
		return nil
	}
	a, err := s.o.Authz.Describe(ctx, authz.FromTenant(p), authz.Ref{Tenant: p.TenantID, Type: typ, ID: id})
	if err != nil || a == nil {
		return nil
	}
	return &Access{Mine: a.Mine, Owned: a.Owned, Workspace: a.Workspace}
}

// readableRules is the set of rule ids the caller may read (nil when there is no caller in ctx).
func (s *Service) readableRules(ctx context.Context) map[string]bool {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || s.o.Authz == nil {
		return nil
	}
	items, err := s.o.Authz.Filter(ctx, authz.FromTenant(p), authz.Read, authz.AlertRuleType)
	if err != nil {
		return nil
	}
	out := map[string]bool{}
	for _, it := range items {
		out[it.ID] = true
	}
	return out
}

func (s *Service) viewGroup(ctx context.Context, g *GroupRow) (*GroupView, error) {
	return s.viewGroupWith(ctx, g, s.readableRules(ctx))
}

// viewGroupWith is viewGroup with the caller's readable rules already known (a list reads them once).
func (s *Service) viewGroupWith(ctx context.Context, g *GroupRow, readable map[string]bool) (*GroupView, error) {
	rs, err := s.db.rules(ctx, g.Tenant, g.ID)
	if err != nil {
		return nil, err
	}
	cur := Group{ID: g.ID, Interval: g.Body.Interval, Identity: g.Body.Identity}
	var apr Group
	if g.Approved != nil {
		apr = Group{ID: g.ID, Interval: g.Approved.Interval, Identity: g.Approved.Identity}
	}
	v := &GroupView{ID: g.ID, Name: g.Body.Name, Interval: g.Body.Interval, Identity: g.Body.Identity, State: g.State, Approved: g.Approved, Rules: []string{}, PauseReason: g.PauseReason,
		Version: g.Version, CreatedBy: g.CreatedBy, CreatedAt: g.CreatedAt, Lagging: s.isLagging(g.ID)}
	if !g.PausedUntil.IsZero() {
		t := g.PausedUntil
		v.PausedUntil = &t
	}
	v.Access = s.accessOf(ctx, authz.AlertGroupType, g.ID)
	v.Approve = s.approveInfo(ctx, g, rs, readable)
	for _, r := range rs {
		if readable != nil && !readable[r.Body.ID] {
			v.HiddenRules++
		}
		v.Rules = append(v.Rules, r.Body.ID)
		cur.Rules = append(cur.Rules, r.Body)
		if r.Approved != nil {
			apr.Rules = append(apr.Rules, *r.Approved)
		}
	}
	v.Hash = cur.BindingHash()
	if g.Approved != nil {
		v.ApprovedHash = apr.BindingHash()
		v.Schedule = s.scheduleOf(ctx, g)
	}
	return v, nil
}

// scheduleOf reads the evaluation job of an approved group as the caller. It never fails the view: what cannot be read says "unknown".
func (s *Service) scheduleOf(ctx context.Context, g *GroupRow) *Schedule {
	return s.withJobAccess(ctx, s.scheduleRead(ctx, g))
}

// withJobAccess says what the caller may do with the evaluation job itself (not the group): read it (the Jobs page lists it for them) and change it (pause, resume,
// approve it there). The sentence "Resume it on the Jobs page" is true only for a person who can; anyone else is told who can (X25.p17-2). It grants nothing.
func (s *Service) withJobAccess(ctx context.Context, sc *Schedule) *Schedule {
	p, ok := tenant.PrincipalFrom(ctx)
	if sc == nil || sc.JobID == "" || !ok || s.o.Authz == nil {
		return sc
	}
	ref := authz.Ref{Tenant: p.TenantID, Type: authz.JobType, ID: sc.JobID}
	sc.CanReadJob = s.o.Authz.Can(ctx, authz.FromTenant(p), authz.Read, ref).Allow
	sc.CanWriteJob = s.o.Authz.Can(ctx, authz.FromTenant(p), authz.Write, ref).Allow
	return sc
}

func (s *Service) scheduleRead(ctx context.Context, g *GroupRow) *Schedule {
	if s.o.Jobs == nil {
		return &Schedule{State: "not_scheduled", Reason: "This server has no scheduler, so nothing checks the rules."}
	}
	id, err := s.db.groupJob(ctx, g.Tenant, g.ID)
	if err != nil {
		return &Schedule{State: "unknown", Reason: "The job could not be looked up."}
	}
	if id == "" {
		return &Schedule{State: "not_scheduled", Reason: "No evaluation job exists for this group, so nothing checks its rules. Approve the group again to schedule it."}
	}
	ji, err := s.o.Jobs.Info(ctx, id)
	if errors.Is(err, ErrJobHidden) { // R117-01: a person who cannot read jobs is told so, never that nothing runs
		return &Schedule{State: "unknown", JobID: id, Reason: "You cannot read the job that checks this group, so it is not known here whether it runs."}
	}
	if errors.Is(err, ErrJobGone) {
		return &Schedule{State: "not_scheduled", JobID: id, Reason: "The evaluation job is gone. Approve the group again to schedule it."}
	}
	if err != nil {
		return &Schedule{State: "unknown", JobID: id, Reason: "The job could not be read."}
	}
	return scheduleFromJob(ji)
}

func scheduleFromJob(ji JobInfo) *Schedule {
	sc := &Schedule{JobID: ji.ID}
	if !ji.Next.IsZero() {
		t := ji.Next
		sc.Next = &t
	}
	switch ji.State {
	case "active":
		sc.State = "scheduled"
	case "paused":
		sc.State, sc.Reason = "paused", "The evaluation job is paused."
		if ji.ReasonByPerson {
			if sc.ReasonGiven = cleanGiven(ji.Reason); sc.ReasonGiven == "" && strings.TrimSpace(ji.Reason) != "" {
				sc.ReasonDropped = true // a reason was typed but nothing readable is left of it (symbols or blanks only): a page can say so instead of showing nothing (R122-06)
			}
		}
	case "pending_review":
		sc.State, sc.Reason = "waiting", "The evaluation job waits for an approval. Approve the group again, or approve the job in Jobs."
	default:
		sc.State, sc.Reason = "not_scheduled", "The evaluation job is "+strings.ReplaceAll(ji.State, "_", " ")+", so nothing checks the rules."
	}
	return sc
}

// cleanGiven makes text a person typed safe to show next to a label: control characters and line breaks become spaces, format characters (bidi controls, zero-width) are dropped, runs of spaces collapse, and it is cut to
// 200 characters (the length the scheduler allows when pausing).
func cleanGiven(s string) string {
	var b strings.Builder
	space := false
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == 0x2028 || r == 0x2029 || unicode.Is(unicode.Zs, r) || blankGlyph(r) {
			r = ' '
		} else if unicode.Is(unicode.Cf, r) { // bidi controls (U+202E can reorder what follows it) and zero-width format characters
			continue
		}
		if r == ' ' {
			if space {
				continue
			}
			space = true
		} else {
			space = false
		}
		if n++; n > 200 {
			break
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if !strings.ContainsFunc(out, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		return "" // nothing a person can read is left (only punctuation, symbols or blanks): no "Reason given:" with nothing after it (R121-03)
	}
	return out
}

// blankGlyph is a character that draws nothing but is not a space or a format character: the Hangul fillers (letters by category) and the Braille blank (R121-03).
func blankGlyph(r rune) bool {
	switch r {
	case 0x115f, 0x1160, 0x3164, 0xffa0, 0x2800:
		return true
	}
	return false
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// scheduleGroup makes the evaluation job of an approved group exist, as the approver. It never undoes the approval: a refusal is returned as the
// state of the group ("not scheduled", with the reason), so the page cannot say "Running" over a group nothing checks.
func (s *Service) scheduleGroup(ctx context.Context, p tenant.Principal, g *GroupRow) *Schedule {
	if s.o.Jobs == nil {
		return s.scheduleOf(ctx, g)
	}
	old, _ := s.db.groupJob(ctx, g.Tenant, g.ID)
	ji, err := s.o.Jobs.Ensure(ctx, GroupJobSpec{Tenant: g.Tenant, GroupID: g.ID, GroupName: g.Body.Name, Identity: g.Approved.Identity, Interval: time.Duration(g.Approved.Interval), JobID: old})
	if ji.ID != "" && ji.ID != old {
		if perr := s.db.putGroupJob(ctx, g.Tenant, g.ID, ji.ID, s.o.Now().UTC()); perr != nil && err == nil {
			err = perr
		}
	}
	out := "scheduled"
	detail := map[string]any{"job": ji.ID, "state": ji.State}
	if err != nil {
		out = "refused"
		detail["reason"] = apierr.From(err).Message
	}
	if ji.Note != "" {
		detail["note"] = ji.Note
	}
	if s.o.Audit != nil {
		_ = s.o.Audit.Record(ctx, audit.Entry{Action: "alerting.group.schedule", Target: "group/" + g.ID, Tenant: g.Tenant, Actor: p.UserID, Detail: detail, Outcome: out})
	}
	if err != nil {
		sc := &Schedule{State: "not_scheduled", JobID: ji.ID, Reason: "The group is approved, but its evaluation job could not be set up: " + apierr.From(err).Message}
		if ji.ID != "" {
			sc = scheduleFromJob(ji)
			sc.Reason = strings.TrimSpace(sc.Reason + " " + apierr.From(err).Message)
		}
		return s.withJobAccess(ctx, sc)
	}
	sc := scheduleFromJob(ji)
	if ji.Note != "" {
		sc.Reason = strings.TrimSpace(sc.Reason + " " + ji.Note)
	}
	return s.withJobAccess(ctx, sc)
}

// GroupRequest creates a group. The group is never evaluated until a person approves it (ApproveGroup).
type GroupRequest struct {
	Name     string   `json:"name"`
	Interval Duration `json:"interval"`
	Identity string   `json:"identity"`
	// Shared makes a workspace group nobody owns, governed by every administrator (needs the create_shared right, which the admin role holds). Without it the
	// group is private to its author until they share it (the access API), as before (X25.p17-1).
	Shared bool `json:"shared"`
	DryRun bool `json:"-"`
}

// ValidateGroupMeta checks the name, the interval floor and that an identity is named.
func ValidateGroupMeta(b GroupBody, floor time.Duration) error {
	if err := notify.PlainName(b.Name); err != nil {
		return err
	}
	if time.Duration(b.Interval) < floor || time.Duration(b.Interval) > 24*time.Hour {
		return fmt.Errorf("the interval is between %s and 24h", floor)
	}
	if b.Identity == "" {
		return errors.New("a group is bound to a service identity (purpose alert)")
	}
	return nil
}

func (s *Service) checkGroupBody(ctx context.Context, p tenant.Principal, b GroupBody) error {
	if err := ValidateGroupMeta(b, s.minInterval(ctx, p.TenantID)); err != nil {
		return apierr.Validation(err.Error(), "")
	}
	return nil
}

// IdentityUseError is what IdentityOK returns when the person lacks `use` on the identity. Name is the identity's name only if the person may see it.
// bindOK unwraps it, so every route but approval answers with the identity's own refusal (R122); approval says what is missing (X25.p18-1).
type IdentityUseError struct {
	Name  string
	Cause error
}

func (e *IdentityUseError) Error() string { return e.Cause.Error() }
func (e *IdentityUseError) Unwrap() error { return e.Cause }

// useMissing is the approval refusal for an identity the approver may not use: 403 forbidden_resource that names the missing right, and the identity's name
// only when the caller can see the identity. It never carries a rule, a query or who owns the identity.
func useMissing(name string) error {
	d := []apierr.Detail{{Path: "serviceIdentity", Issue: "use"}}
	if name != "" {
		d = append(d, apierr.Detail{Path: "serviceIdentityName", Issue: name})
	}
	e := apierr.Forbidden("forbidden_resource", "this group runs as a service identity you may not use", "Ask the owner of the identity to share it with you. Approving needs your own right to use it.")
	e.Details = d
	return e
}

// bindApprove is bindOK for an approval: a missing `use` right is answered with useMissing.
func (s *Service) bindApprove(ctx context.Context, p tenant.Principal, identity string) error {
	if s.o.IdentityOK == nil {
		return s.bindOK(ctx, p, identity)
	}
	err := s.o.IdentityOK(ctx, p, identity)
	var ue *IdentityUseError
	if errors.As(err, &ue) {
		return useMissing(ue.Name)
	}
	return err
}

func (s *Service) bindOK(ctx context.Context, p tenant.Principal, identity string) error {
	if s.o.IdentityOK == nil {
		return apierr.New(503, "unavailable", "binding to service identities is not available on this server", "Ask an operator.")
	}
	err := s.o.IdentityOK(ctx, p, identity)
	var ue *IdentityUseError
	if errors.As(err, &ue) {
		return ue.Cause
	}
	return err
}

// CreateGroup stores a group in state pending_review.
func (s *Service) CreateGroup(ctx context.Context, req GroupRequest) (*GroupView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	body := GroupBody{Name: req.Name, Interval: req.Interval, Identity: req.Identity}
	if err := s.checkGroupBody(ctx, p, body); err != nil {
		return nil, err
	}
	if err := s.bindOK(ctx, p, body.Identity); err != nil {
		return nil, err
	}
	// R122-04: a dry run answers what the real call would, including the right to create (create_shared for a workspace group)
	act := authz.Create
	if req.Shared {
		act = authz.CreateShared
	}
	if d := s.o.Authz.Can(ctx, authz.FromTenant(p), act, authz.Ref{Tenant: p.TenantID, Type: authz.AlertGroupType}); !d.Allow {
		return nil, denialFor(d, authz.AlertGroupType, act)
	}
	now := s.o.Now().UTC()
	g := &GroupRow{ID: newID("ag_"), Tenant: p.TenantID, Body: body, State: "pending_review", Version: 1, CreatedBy: p.UserID, CreatedAt: now, UpdatedAt: now}
	if req.DryRun {
		return s.viewGroup(ctx, g)
	}
	ref := authz.Ref{Tenant: p.TenantID, Type: authz.AlertGroupType, ID: g.ID}
	err = s.auditThen(ctx, audit.Entry{Action: "alerting.group.create", Target: "group/" + g.ID, Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"name": body.Name, "identity": body.Identity, "interval": body.Interval, "workspace": req.Shared}}, func() error {
		if err := s.o.Authz.Create(ctx, authz.FromTenant(p), ref, authz.CreateOpts{Workspace: req.Shared}); err != nil {
			return err
		}
		if err := s.db.putGroup(ctx, g, 0, true); err != nil {
			_ = s.o.Authz.Remove(ctx, ref)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, mapErr(err, "group")
	}
	return s.viewGroup(ctx, g)
}

// GroupUpdate changes a group. A change of identity or interval needs a new approval; the approved version keeps evaluating meanwhile.
type GroupUpdate struct {
	Name     *string   `json:"name"`
	Interval *Duration `json:"interval"`
	Identity *string   `json:"identity"`
	Version  int       `json:"version"`
	DryRun   bool      `json:"-"`
}

// UpdateGroup applies a change.
func (s *Service) UpdateGroup(ctx context.Context, id string, req GroupUpdate) (*GroupView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Write, authz.AlertGroupType, id); err != nil {
		return nil, err
	}
	g, err := s.db.group(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err, "group")
	}
	if req.Version != 0 && req.Version != g.Version {
		return nil, mapErr(errConflict, "group")
	}
	before := Group{ID: g.ID, Interval: g.Body.Interval, Identity: g.Body.Identity}
	b := g.Body
	if req.Name != nil {
		b.Name = *req.Name
	}
	if req.Interval != nil {
		b.Interval = *req.Interval
	}
	if req.Identity != nil && *req.Identity != b.Identity {
		if err := s.bindOK(ctx, p, *req.Identity); err != nil {
			return nil, err
		}
		b.Identity = *req.Identity
	}
	if err := s.checkGroupBody(ctx, p, b); err != nil {
		return nil, err
	}
	after := Group{ID: g.ID, Interval: b.Interval, Identity: b.Identity}
	g.Body = b
	if before.BindingHash() != after.BindingHash() && (g.State == "active" || g.State == "paused") { // identity or interval: a new approval; the approved version keeps running
		g.State = "pending_review"
	}
	prev := g.Version
	g.Version++
	g.UpdatedAt = s.o.Now().UTC()
	if req.DryRun {
		return s.viewGroup(ctx, g)
	}
	err = s.auditThen(ctx, audit.Entry{Action: "alerting.group.update", Target: "group/" + id, Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"name": b.Name, "identity": b.Identity, "interval": b.Interval, "state": g.State}}, func() error {
		return s.db.putGroup(ctx, g, prev, false)
	})
	if err != nil {
		return nil, mapErr(err, "group")
	}
	return s.viewGroup(ctx, g)
}

// GetGroup reads a group.
func (s *Service) GetGroup(ctx context.Context, id string) (*GroupView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Read, authz.AlertGroupType, id); err != nil {
		return nil, err
	}
	g, err := s.db.group(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err, "group")
	}
	return s.viewGroup(ctx, g)
}

// ListGroups returns the groups the caller may read.
func (s *Service) ListGroups(ctx context.Context) ([]*GroupView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	items, err := s.o.Authz.Filter(ctx, authz.FromTenant(p), authz.Read, authz.AlertGroupType)
	if err != nil {
		return nil, apierr.Internal()
	}
	ok := map[string]bool{}
	for _, it := range items {
		ok[it.ID] = true
	}
	all, err := s.db.groups(ctx, p.TenantID)
	if err != nil {
		return nil, apierr.Internal()
	}
	out := []*GroupView{}
	readable := s.readableRules(ctx)
	for _, g := range all {
		if ok[g.ID] {
			v, err := s.viewGroupWith(ctx, g, readable)
			if err != nil {
				return nil, apierr.Internal()
			}
			out = append(out, v)
		}
	}
	return out, nil
}

// DeleteGroup removes a group with its rules, instances and authorization records. History stays until retention.
func (s *Service) DeleteGroup(ctx context.Context, id string) error {
	p, err := person(ctx)
	if err != nil {
		return err
	}
	if err := s.need(ctx, p, authz.Delete, authz.AlertGroupType, id); err != nil {
		return err
	}
	rs, err := s.db.rules(ctx, p.TenantID, id)
	if err != nil {
		return apierr.Internal()
	}
	err = s.auditThen(ctx, audit.Entry{Action: "alerting.group.delete", Target: "group/" + id, Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"rules": len(rs)}}, func() error {
		if err := s.db.deleteGroup(ctx, p.TenantID, id); err != nil {
			return err
		}
		for _, r := range rs {
			_ = s.o.Authz.Remove(ctx, authz.Ref{Tenant: p.TenantID, Type: authz.AlertRuleType, ID: r.Body.ID})
		}
		return s.o.Authz.Remove(ctx, authz.Ref{Tenant: p.TenantID, Type: authz.AlertGroupType, ID: id})
	})
	if err == nil {
		s.pruneFolds(s.o.Now().UTC(), p.TenantID, id)
	}
	return mapErr(err, "group")
}

// ApproveGroup approves what the group is now: its identity and interval and the expressions of its rules (the binding hash). Until then the
// previously approved version, if any, keeps evaluating (decision 10). It needs a session, `write` on the group, `use` on the identity,
// `query` on the data sources of the rules and step-up.
func (s *Service) ApproveGroup(ctx context.Context, id, expectHash string, dry bool) (*GroupView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if p.AuthMethod != tenant.AuthSession {
		return nil, apierr.Forbidden("session_required", "approving a group is done by a signed-in person", "Sign in and use the Alerting page.")
	}
	if err := s.need(ctx, p, authz.Write, authz.AlertGroupType, id); err != nil {
		return nil, err
	}
	g, err := s.db.group(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err, "group")
	}
	cur, err := s.viewGroup(ctx, g)
	if err != nil {
		return nil, apierr.Internal()
	}
	if expectHash == "" || expectHash != cur.Hash {
		return nil, apierr.Conflict("hash_mismatch", "the group changed after you looked at it", "Reload it and review what it does now.")
	}
	if err := s.bindApprove(ctx, p, g.Body.Identity); err != nil {
		return nil, err
	}
	if err := s.strong(ctx, p, "approve an alert rule group"); err != nil {
		return nil, err
	}
	rs, err := s.db.rules(ctx, p.TenantID, id)
	if err != nil {
		return nil, apierr.Internal()
	}
	if err := s.readsAll(ctx, p, rs); err != nil {
		return nil, err
	}
	if err := s.identityReaches(ctx, p, g.Body.Identity, rs); err != nil {
		return nil, err
	}
	if err := s.approvable(ctx, p, rs); err != nil {
		return nil, err
	}
	b := g.Body
	g.Approved, g.State, g.PausedUntil, g.PauseReason = &b, "active", time.Time{}, ""
	g.UpdatedAt = s.o.Now().UTC()
	prev := g.Version
	g.Version++
	if dry {
		return s.viewGroup(ctx, g)
	}
	if s.testBeforeApprove != nil {
		s.testBeforeApprove()
	}
	err = s.auditThen(ctx, audit.Entry{Action: "alerting.group.approve", Target: "group/" + id, Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"hash": cur.Hash, "rules": len(rs)}}, func() error {
		// R90-03: the rules are read again inside the transaction that writes, the hash is recomputed from exactly the rules about to be
		// approved and must be the hash the approver confirmed, and the group and its rules are written together
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		rows, err := txRules(ctx, tx, p.TenantID, id)
		if err != nil {
			return err
		}
		if bindingHashOf(g, rows) != expectHash {
			return apierr.Conflict("hash_mismatch", "the group changed after you looked at it", "Reload it and review what it does now.")
		}
		if err := s.approvable(ctx, p, rows); err != nil {
			return err
		}
		if err := putGroupX(ctx, tx, g, prev, false); err != nil {
			return err
		}
		for _, r := range rows {
			if r.State == "draft" || r.State == "denied" {
				continue
			}
			body := r.Body
			r.Approved = &body
			if r.State == "pending_review" {
				r.State = "active"
			}
			if err := putRuleX(ctx, tx, r, r.Body.Version, false); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
	if err != nil {
		return nil, mapErr(err, "group")
	}
	v, err := s.viewGroup(ctx, g)
	if err != nil {
		return nil, err
	}
	v.Schedule = s.scheduleGroup(ctx, p, g)
	return v, nil
}

// identityReaches refuses the approval of a group whose service identity can never run what its rules query (X25.p16-3): the checks would all be
// denied at the first round, so the approver is told now, with the rule and the data source, and nothing is approved.
func (s *Service) identityReaches(ctx context.Context, p tenant.Principal, identity string, rs []*RuleRow) error {
	if s.o.IdentityCanQuery == nil {
		return nil
	}
	for _, r := range rs {
		if r.State == "draft" || r.State == "denied" {
			continue
		}
		ds := exprDatasource(r.Body.Expr)
		id, rerr := s.resolveDS(ctx, p.TenantID, ds)
		if rerr != nil {
			why := "datasource_lookup_failed"
			if errors.Is(rerr, ErrAmbiguousDatasource) {
				why = "datasource_ambiguous"
			}
			return dsRefusal(why, r.Body.Name)
		}
		if ds != "" && id == "" {
			return apierr.New(422, "datasource_unknown", "rule "+r.Body.Name+" names a data source that does not exist ("+ds+")", "Choose an existing data source.")
		}
		ok, err := s.o.IdentityCanQuery(ctx, p, identity, id)
		if err != nil {
			return err
		}
		if !ok {
			return apierr.New(422, "identity_cannot_query", "the service identity of this group cannot read the data of rule "+r.Body.Name+" ("+dsLabel(ds)+"), so it could never be checked",
				"Give the identity the 'Run queries' right and this data source on the Access page, or choose another identity.")
		}
	}
	return nil
}

func dsLabel(ds string) string {
	if ds == "" {
		return "no data source"
	}
	return "data source " + ds
}

// approvable checks that the approver can query what each rule to approve reads.
// readsAll refuses an approval by a person who cannot read every rule it covers: the approval is for exactly the queries in the group, so the approver must be
// able to see them all (X25.p17-5). It says how many are hidden, never what they are.
func (s *Service) readsAll(ctx context.Context, p tenant.Principal, rs []*RuleRow) error {
	readable := s.readableRules(ctx)
	if readable == nil {
		return apierr.Internal()
	}
	n := 0
	for _, r := range rs {
		if r.State == "draft" || r.State == "denied" { // an approval covers neither (approvable and the approving transaction skip them), so a private draft must not block it (R122-01)
			continue
		}
		if !readable[r.Body.ID] {
			n++
		}
	}
	if n > 0 {
		return apierr.Forbidden("rules_not_readable", fmt.Sprintf("%d of the rules in this group are not shared with you, and an approval is for exactly what the approver can read", n), "Ask the owner of the rules to share them with you, or ask someone who can read them all.")
	}
	return nil
}

func (s *Service) approvable(ctx context.Context, p tenant.Principal, rs []*RuleRow) error {
	for _, r := range rs { // the approver must be able to query what he approves
		if r.State == "draft" || r.State == "denied" {
			continue
		}
		if why := s.dsWhy(ctx, p, r.Body.Expr); why != "" {
			if e := dsRefusal(why, r.Body.Name); e != nil {
				return e
			}
			return apierr.Forbidden("datasource_not_held", "you cannot approve rule "+r.Body.Name+" because you cannot query its data source", "Ask someone who can.")
		}
		// R90-01: the approver reads every saved query of the rule as himself, and it must be the content that was shown to him
		x := r.Body.Expr
		for e := &x; e != nil; e = e.Source {
			if e.Kind != ExprSavedQuery {
				continue
			}
			sq, err := s.resolveSaved(ctx, p, e.SavedQuery)
			if err != nil {
				return err
			}
			if sq.ContentHash != e.SavedHash || sq.Datasource != e.Datasource {
				return apierr.Conflict("saved_query_changed", "the saved query of rule "+r.Body.Name+" changed after the rule was written", "Open the rule and save it again to review the new query.")
			}
		}
	}
	return nil
}

// resolveSaved reads a saved query as a person; no resolver or no read right is the same refusal.
func (s *Service) resolveSaved(ctx context.Context, p tenant.Principal, id string) (SavedQuery, error) {
	if s.o.Saved == nil {
		return SavedQuery{}, apierr.Validation("a rule on a saved query is not available on this server", "Write the query into the rule.")
	}
	sq, err := s.o.Saved.Resolve(ctx, p, id)
	if err != nil || sq.Datasource == "" || sq.ContentHash == "" {
		return SavedQuery{}, apierr.Forbidden("saved_query_not_readable", "you cannot read this saved query", "Ask its owner to share it, or write the query into the rule.")
	}
	return sq, nil
}

// bindingHashOf is the hash of a group as it is stored now (identity, interval and the expressions of its rules).
func bindingHashOf(g *GroupRow, rs []*RuleRow) string {
	cur := Group{ID: g.ID, Interval: g.Body.Interval, Identity: g.Body.Identity}
	for _, r := range rs {
		cur.Rules = append(cur.Rules, r.Body)
	}
	return cur.BindingHash()
}

// ---- pause ----

// PauseGroup stops the evaluation of an active group until `until`, with a reason (C22, ALERTING 6 rule 7). It needs the same right as editing the
// group and the same maximum as a silence (C23). A paused group shows as paused and resumes by itself when the time ends.
func (s *Service) PauseGroup(ctx context.Context, id, reason string, until time.Time) (*GroupView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Write, authz.AlertGroupType, id); err != nil {
		return nil, err
	}
	now := s.o.Now().UTC()
	if err := notify.PlainText(reason, 3, 200); err != nil {
		return nil, apierr.Validation("the reason: "+err.Error(), "")
	}
	max := time.Duration(LevelLimitsFor(s.level(ctx, p.TenantID)).SilenceMaxHours) * time.Hour
	if until.IsZero() || !until.After(now) || until.Sub(now) > max {
		return nil, apierr.Validation(fmt.Sprintf("a pause has an end in the future, at most %d hours from now at this level", int(max/time.Hour)), "")
	}
	g, err := s.db.group(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err, "group")
	}
	if g.State != "active" {
		return nil, apierr.Conflict("not_active", "only an active group can be paused", "")
	}
	prev := g.Version
	g.State, g.PausedUntil, g.PauseReason, g.UpdatedAt = "paused", until.UTC(), reason, now
	g.Version++
	err = s.auditThen(ctx, audit.Entry{Action: "alerting.group.pause", Target: "group/" + id, Tenant: p.TenantID, Actor: p.UserID,
		Detail: map[string]any{"until": until.UTC().Format(time.RFC3339), "reason": reason}}, func() error { return s.db.putGroup(ctx, g, prev, false) })
	if err != nil {
		return nil, mapErr(err, "group")
	}
	return s.viewGroup(ctx, g)
}

// ResumeGroup ends a pause now.
func (s *Service) ResumeGroup(ctx context.Context, id string) (*GroupView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Write, authz.AlertGroupType, id); err != nil {
		return nil, err
	}
	g, err := s.db.group(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err, "group")
	}
	if g.State != "paused" {
		return nil, apierr.Conflict("not_paused", "the group is not paused", "")
	}
	prev := g.Version
	g.State, g.PausedUntil, g.PauseReason, g.UpdatedAt = "active", time.Time{}, "", s.o.Now().UTC()
	g.Version++
	err = s.auditThen(ctx, audit.Entry{Action: "alerting.group.resume", Target: "group/" + id, Tenant: p.TenantID, Actor: p.UserID}, func() error { return s.db.putGroup(ctx, g, prev, false) })
	if err != nil {
		return nil, mapErr(err, "group")
	}
	return s.viewGroup(ctx, g)
}

// resumeEndedPauses makes the groups whose pause ended active again (audited as the system).
func (s *Service) resumeEndedPauses(ctx context.Context, tn string, now time.Time) {
	gs, err := s.db.groups(ctx, tn)
	if err != nil {
		return
	}
	for _, g := range gs {
		if g.State != "paused" || now.Before(g.PausedUntil) {
			continue
		}
		prev := g.Version
		g.State, g.PausedUntil, g.PauseReason, g.UpdatedAt = "active", time.Time{}, "", now
		g.Version++
		if err := s.db.putGroup(ctx, g, prev, false); err == nil {
			s.auditSystem(tn, "alerting.group.resume", "group/"+g.ID, "ok", map[string]any{"reason": "the pause ended"})
		}
	}
}

// ruleLock is the mutex that orders the observations of one rule (one process serves a database).
func (s *Service) ruleLock(tn, rule string) *sync.Mutex {
	m, _ := s.ruleLocks.LoadOrStore(tn+"|"+rule, &sync.Mutex{})
	return m.(*sync.Mutex)
}
