package report

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"time"
	"unicode/utf8"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/tenant"
)

// Auditor records audit rows. A change or a download is refused when the row cannot be written (fail closed).
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Limits of a workspace. The ceilings follow the security level (DefaultLimits).
type Limits struct {
	MaxReports       int
	RowCapCeiling    int
	ByteCapCeiling   int64
	ByteCapDefault   int64
	TimeCap          time.Duration
	RetentionCeiling int // days
	KeepPerReport    int
}

// DefaultLimits are the ceilings of a level: wider at open, narrower above (REPORTING 3 and 6).
func DefaultLimits(level string) Limits {
	l := Limits{MaxReports: 200, ByteCapDefault: 10 << 20, TimeCap: 2 * time.Minute, KeepPerReport: 30}
	switch level {
	case "open":
		l.RowCapCeiling, l.ByteCapCeiling, l.RetentionCeiling = 1_000_000, 50<<20, 30
	case "strict":
		l.RowCapCeiling, l.ByteCapCeiling, l.RetentionCeiling = 50_000, 5<<20, 14
		l.ByteCapDefault = 5 << 20
	case "hardened":
		l.RowCapCeiling, l.ByteCapCeiling, l.RetentionCeiling = 10_000, 2<<20, 3
		l.ByteCapDefault = 2 << 20
	default: // standard
		l.RowCapCeiling, l.ByteCapCeiling, l.RetentionCeiling = 100_000, 10<<20, 30
	}
	return l
}

// Config wires the service to the rest of the server.
type Config struct {
	Authz *authz.Engine
	Audit Auditor
	// Principals gives the current rights of the author (their live rights cap the content of every run).
	Principals PrincipalResolver
	// Sources reads saved queries and dashboards. Nil: only sources of type `query` exist.
	Sources SourceResolver
	// Query is the query engine path (datasource.Service.RunQuery). Nil: no run can read data (fail closed).
	Query QueryFunc
	// Cipher seals artifacts at rest. Nil: no artifact is stored (fail closed).
	Cipher Cipher
	Redact *redact.Engine
	// Notify sends the message of a delivery (notify.Service.SendCore). Nil: a report with a delivery records every recipient as failed.
	Notify Sender
	// Directory gives the address of a person (user recipients). Nil: user recipients are refused.
	Directory Directory
	// Policy is the allowlist of external recipients of the workspace (both lists empty by default). Nil: empty.
	Policy func(ctx context.Context, tenantID string) Policy
	// StepUp reports a recent confirmation of identity (nil: never, so approving an external recipient is refused at standard and strict).
	StepUp func(ctx context.Context, p tenant.Principal) bool
	// Level returns the security level of the workspace (nil: standard).
	Level  func(ctx context.Context, tenantID string) string
	Limits func(ctx context.Context, tenantID string) Limits
	Now    func() time.Time
	Log    *slog.Logger
}

// Service is the report store and the report.run handler.
type Service struct {
	o  Config
	db *db
}

// Open opens the module database in dir (empty: memory).
func Open(dir string, o Config) (*Service, error) {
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

// Close closes the store.
func (s *Service) Close() error { return s.db.Close() }

func (s *Service) level(ctx context.Context, tn string) string {
	if s.o.Level == nil {
		return "standard"
	}
	return s.o.Level(ctx, tn)
}

func (s *Service) limits(ctx context.Context, tn string) Limits {
	if s.o.Limits != nil {
		return s.o.Limits(ctx, tn)
	}
	return DefaultLimits(s.level(ctx, tn))
}

var b32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

func newID(prefix string) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return prefix + b32.EncodeToString(b)[:26]
}

var (
	idRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	langRe  = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	paramRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	ranges  = []string{"15m", "1h", "6h", "24h", "7d", "30d"}
)

const maxQueryText = 16 << 10

func principalOf(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || p.UserID == "" {
		return p, apierr.Unauthorized("missing or invalid credentials")
	}
	return p, nil
}

func (s *Service) ref(tn, id string) authz.Ref {
	return authz.Ref{Tenant: tn, Type: authz.ReportType, ID: id}
}

func (s *Service) need(ctx context.Context, p tenant.Principal, action, id string) error {
	if s.o.Authz == nil {
		return apierr.Internal() // fail closed: no engine, no access
	}
	ap := authz.FromTenant(p)
	if d := s.o.Authz.Can(ctx, ap, action, s.ref(p.TenantID, id)); !d.Allow {
		s.deny(ctx, p, "report."+action, id, d.Reason)
		return authz.APIError(authz.ErrDenied)
	}
	return nil
}

func (s *Service) deny(ctx context.Context, p tenant.Principal, action, id, reason string) {
	if s.o.Audit != nil {
		_ = s.o.Audit.Record(ctx, audit.Entry{Action: action, Target: "report/" + id, Outcome: "denied", Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"reason": reason}})
	}
}

func (s *Service) auditThen(ctx context.Context, e audit.Entry, commit func() error) error {
	if s.o.Audit == nil {
		return apierr.New(503, "audit_unavailable", "the audit log is not available", "Try again later; nothing was changed.")
	}
	e.Outcome = "ok"
	if err := s.o.Audit.Record(ctx, e); err != nil {
		return apierr.New(503, "audit_unavailable", "the audit log is not available", "Try again later; nothing was changed.")
	}
	return commit()
}

func mapErr(err error) error {
	var ae *apierr.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ae):
		return err
	case errors.Is(err, ErrNotFound):
		return apierr.NotFound("no such report", "It may not exist, or you may not have access to it.")
	case errors.Is(err, ErrVersionConflict):
		return apierr.Conflict("version_conflict", "the report was changed by someone else", "Load the current version and apply your change again.")
	case errors.Is(err, authz.ErrDenied), errors.Is(err, authz.ErrExists):
		return authz.APIError(err)
	}
	return apierr.Internal()
}

func invalid(path, issue string) error {
	return apierr.Validation("the report is not valid", "Fix the field and send it again.", apierr.Detail{Path: path, Issue: issue})
}

// validate checks a spec; it returns the cleaned options (ceilings applied).
func (s *Service) validate(ctx context.Context, tn string, sp *Spec) error {
	if err := ValidName(sp.Name); err != nil {
		return invalid("name", err.Error())
	}
	if err := ValidDescription(sp.Description); err != nil {
		return invalid("description", err.Error())
	}
	if sp.Format != FormatCSV && sp.Format != FormatJSON {
		return invalid("format", "csv or json")
	}
	src := sp.Source
	switch src.Type {
	case SourceQuery:
		if !langRe.MatchString(src.Language) {
			return invalid("source.language", "a query language such as sql, ppl or promql")
		}
		if n := len(src.Text); n == 0 || n > maxQueryText || !utf8.ValidString(src.Text) {
			return invalid("source.text", "1 byte to 16 KiB of text")
		}
		if src.Datasource != "" && !idRe.MatchString(src.Datasource) {
			return invalid("source.datasource", "a datasource id")
		}
		if src.ID != "" {
			return invalid("source.id", "a query kept in the report has no id")
		}
	case SourceSavedQuery, SourceDashboard:
		if !idRe.MatchString(src.ID) {
			return invalid("source.id", "the id of the saved query or dashboard")
		}
		if src.Text != "" || src.Language != "" || src.Datasource != "" {
			return invalid("source", "a saved query or dashboard is named by its id only")
		}
		if s.o.Sources == nil {
			return apierr.New(501, "source_unavailable", "saved queries and dashboards cannot be read by the server yet", "Use a query kept in the report.")
		}
	default:
		return invalid("source.type", "query, savedQuery or dashboard")
	}
	if len(src.Parameters) > 20 {
		return invalid("source.parameters", "at most 20")
	}
	for k, v := range src.Parameters {
		if !paramRe.MatchString(k) {
			return invalid("source.parameters", "names are plain identifiers")
		}
		switch x := v.(type) {
		case bool, float64, int, int64:
		case string:
			if utf8.RuneCountInString(x) > 128 || plain(x) != nil {
				return invalid("source.parameters."+k, "plain text up to 128 characters")
			}
		default:
			return invalid("source.parameters."+k, "a string, number or boolean")
		}
	}
	lim := s.limits(ctx, tn)
	o := sp.Options
	if o.RowCap < 0 || o.RowCap > lim.RowCapCeiling {
		return invalid("options.rowCap", fmt.Sprintf("0 to %d at this security level", lim.RowCapCeiling))
	}
	if o.RetentionDays < 0 || o.RetentionDays > lim.RetentionCeiling {
		return invalid("options.retentionDays", fmt.Sprintf("0 to %d days at this security level", lim.RetentionCeiling))
	}
	if o.TimeRange != "" && !slices.Contains(ranges, o.TimeRange) {
		return invalid("options.timeRange", "one of "+fmt.Sprint(ranges))
	}
	if len(o.Columns) > 200 {
		return invalid("options.columns", "at most 200")
	}
	for _, c := range o.Columns {
		if n := utf8.RuneCountInString(c); n < 1 || n > 128 || plain(c) != nil {
			return invalid("options.columns", "column names are plain text up to 128 characters")
		}
	}
	return nil
}

// resolve expands the source of a report as the person sees it now.
func (s *Service) resolve(ctx context.Context, tn, userID string, src Source) (Resolved, error) {
	if src.Type == SourceQuery {
		return Resolved{Queries: []Query{{Datasource: src.Datasource, Language: src.Language, Text: src.Text, Params: src.Parameters}}}, nil
	}
	if s.o.Sources == nil {
		return Resolved{}, ErrNotFound
	}
	return s.o.Sources.Resolve(ctx, tn, userID, src.Type, src.ID)
}

// contentHash is the hash of what a run reads and writes: the resolved source (every query with its datasource, text and parameters), the format
// and the options that change the bytes. A change of any of them is a change of the job that runs the report (R72-06).
func contentHash(r *Report, res Resolved) string {
	doc := map[string]any{"v": 1, "srcType": r.Source.Type, "srcId": r.Source.ID, "srcVersion": res.Version, "queries": res.Queries, "params": r.Source.Parameters,
		"format": r.Format, "columns": r.Options.Columns, "rowCap": r.Options.RowCap, "timeRange": r.Options.TimeRange, "bom": r.Options.BOM, "delivery": deliveryDoc(r.Delivery)}
	b, _ := json.Marshal(doc) // maps are marshalled with sorted keys
	sum := sha256.Sum256(b)
	return "sha256:" + b32.EncodeToString(sum[:])
}

// deliveryDoc is the delivery as the hash sees it: the channel and the sorted recipients, so a new recipient is a change that needs a new approval.
func deliveryDoc(d *Delivery) any {
	if d == nil {
		return nil
	}
	rs := make([]string, 0, len(d.Recipients))
	for _, r := range d.Recipients {
		rs = append(rs, r.Kind+":"+lower(r.Value))
	}
	sort.Strings(rs)
	return map[string]any{"channel": d.Channel, "recipients": rs}
}

func (s *Service) withHash(ctx context.Context, r *Report) (Resolved, error) {
	res, err := s.resolve(ctx, r.Tenant, r.Owner, r.Source)
	if err != nil {
		return res, err
	}
	if r.Format == FormatCSV && len(res.Queries) != 1 {
		return res, invalid("format", "csv holds one table; this source has several queries, use json")
	}
	if len(res.Queries) == 0 || len(res.Queries) > 1 {
		return res, apierr.New(422, "source_unsupported", "a report reads one query for now", "Choose a saved query or a dashboard with one panel.")
	}
	r.ContentHash = contentHash(r, res)
	return res, nil
}

// Create stores a report owned by the caller.
func (s *Service) Create(ctx context.Context, sp Spec) (*Report, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if p.AuthMethod != tenant.AuthSession && p.AuthMethod != tenant.AuthToken {
		return nil, apierr.Forbidden("session_required", "a report is created by a person or their API token", "Sign in or use your token.")
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	if err := s.validate(ctx, p.TenantID, &sp); err != nil {
		return nil, err
	}
	if err := s.validateDelivery(ctx, p, "", sp.Delivery); err != nil {
		return nil, err
	}
	now := s.o.Now()
	r := &Report{ID: newID("rp_"), Tenant: p.TenantID, Name: sp.Name, Description: sp.Description, Owner: p.UserID, Source: sp.Source, Format: sp.Format,
		Options: sp.Options, Delivery: normDelivery(sp.Delivery), State: StateActive, Version: 1, CreatedAt: now, UpdatedAt: now}
	if _, err := s.withHash(ctx, r); err != nil {
		return nil, mapSource(err)
	}
	if n, err := s.db.countReports(ctx, p.TenantID); err != nil {
		return nil, apierr.Internal()
	} else if n >= s.limits(ctx, p.TenantID).MaxReports {
		return nil, apierr.New(422, "limit_exceeded", "this workspace has reached its limit of reports", "Delete a report or ask an administrator.")
	}
	ap := authz.FromTenant(p)
	err = s.auditThen(ctx, audit.Entry{Action: "report.create", Target: "report/" + r.ID, Tenant: p.TenantID, Actor: p.UserID,
		Detail: map[string]any{"format": r.Format, "source": r.Source.Type, "hash": r.ContentHash}}, func() error {
		if err := s.o.Authz.Create(ctx, ap, s.ref(p.TenantID, r.ID), authz.CreateOpts{}); err != nil {
			return err
		}
		if err := s.db.insertReport(ctx, r); err != nil {
			_ = s.o.Authz.Remove(ctx, s.ref(p.TenantID, r.ID))
			return err
		}
		return nil
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return r, nil
}

func mapSource(err error) error {
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return err
	}
	if errors.Is(err, ErrNotFound) {
		return apierr.NotFound("no such source", "It may not exist, or you may not have access to it.")
	}
	return apierr.Internal()
}

// List returns the reports the caller may read.
func (s *Service) List(ctx context.Context) ([]*Report, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	items, err := s.o.Authz.Filter(ctx, authz.FromTenant(p), authz.Read, authz.ReportType)
	if err != nil {
		return nil, apierr.Internal()
	}
	ok := map[string]bool{}
	for _, it := range items {
		ok[it.ID] = true
	}
	all, err := s.db.listReports(ctx, p.TenantID)
	if err != nil {
		return nil, apierr.Internal()
	}
	out := []*Report{}
	for _, r := range all {
		if ok[r.ID] {
			out = append(out, r)
		}
	}
	return out, nil
}

// Get returns one report the caller may read.
func (s *Service) Get(ctx context.Context, id string) (*Report, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Read, id); err != nil {
		return nil, err
	}
	r, err := s.db.getReport(ctx, p.TenantID, id)
	return r, mapErr(err)
}

// Update replaces the definition. The version the caller saw must be the stored one. Any change that alters the content hash is a change of the job
// that runs the report, so that job goes back to review at its next trigger (the hash in its binding no longer matches).
func (s *Service) Update(ctx context.Context, id string, version int64, sp Spec) (*Report, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Write, id); err != nil {
		return nil, err
	}
	r, err := s.db.getReport(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if version != r.Version {
		return nil, mapErr(ErrVersionConflict)
	}
	if err := s.validate(ctx, p.TenantID, &sp); err != nil {
		return nil, err
	}
	if err := s.validateDelivery(ctx, p, id, sp.Delivery); err != nil {
		return nil, err
	}
	old := r.Version
	r.Name, r.Description, r.Source, r.Format, r.Options, r.Delivery = sp.Name, sp.Description, sp.Source, sp.Format, sp.Options, normDelivery(sp.Delivery)
	r.State, r.StateReason, r.Version, r.UpdatedAt = StateActive, "", old+1, s.o.Now()
	if _, err := s.withHash(ctx, r); err != nil {
		return nil, mapSource(err)
	}
	err = s.auditThen(ctx, audit.Entry{Action: "report.update", Target: "report/" + id, Tenant: p.TenantID, Actor: p.UserID,
		Detail: map[string]any{"format": r.Format, "source": r.Source.Type, "hash": r.ContentHash}}, func() error { return s.db.updateReport(ctx, r, old) })
	if err != nil {
		return nil, mapErr(err)
	}
	return r, nil
}

// Delete removes the report and every artifact of it.
func (s *Service) Delete(ctx context.Context, id string) error {
	p, err := principalOf(ctx)
	if err != nil {
		return err
	}
	if err := s.need(ctx, p, authz.Delete, id); err != nil {
		return err
	}
	err = s.auditThen(ctx, audit.Entry{Action: "report.delete", Target: "report/" + id, Tenant: p.TenantID, Actor: p.UserID}, func() error {
		if err := s.db.deleteReport(ctx, p.TenantID, id); err != nil {
			return err
		}
		return s.o.Authz.Remove(ctx, s.ref(p.TenantID, id))
	})
	return mapErr(err)
}

// Runs lists the artifacts of a report, newest first (the history of what was produced; the run states are in the job's history).
func (s *Service) Runs(ctx context.Context, id string) ([]*Artifact, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Read, id); err != nil {
		return nil, err
	}
	if _, err := s.db.getReport(ctx, p.TenantID, id); err != nil {
		return nil, mapErr(err)
	}
	as, err := s.db.listArtifacts(ctx, p.TenantID, id, 200)
	if err != nil {
		return nil, apierr.Internal()
	}
	if as == nil {
		as = []*Artifact{}
	}
	return as, nil
}

// Download is one artifact: the caller needs `read` on the report now (access revoked after a run closes the file), and the download is audited
// before a byte leaves. A service credential never reaches this path: the engine decides nothing for it.
func (s *Service) Download(ctx context.Context, runID string) (*Artifact, []byte, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, nil, err
	}
	a, sealed, err := s.db.artifactByRun(ctx, p.TenantID, runID)
	if err != nil {
		return nil, nil, mapErr(err)
	}
	if err := s.need(ctx, p, authz.Read, a.ReportID); err != nil {
		return nil, nil, err
	}
	if s.o.Cipher == nil {
		return nil, nil, apierr.Internal()
	}
	var data []byte
	err = s.auditThen(ctx, audit.Entry{Action: "report.download", Target: "report/" + a.ReportID, Tenant: p.TenantID, Actor: p.UserID,
		Detail: map[string]any{"run": a.RunID, "artifact": a.ID, "sha256": a.SHA256, "bytes": a.Bytes}}, func() error {
		var oerr error
		data, oerr = s.o.Cipher.Open(ctx, p.TenantID, a.ID, sealed)
		return oerr
	})
	if err != nil {
		return nil, nil, mapErr(err)
	}
	return a, data, nil
}

// ContentType of an artifact: fixed by the format, never by the content.
func ContentType(format string) string {
	if format == FormatJSON {
		return "application/json"
	}
	return "text/csv; charset=utf-8"
}

// Sweep deletes expired artifacts and the ones beyond the per report count.
func (s *Service) Sweep(ctx context.Context) (int64, error) {
	return s.db.purge(ctx, s.o.Now(), DefaultLimits("standard").KeepPerReport)
}

// ScheduleTarget is the scheduler's read of a report: the content hash as it is now (the source resolved as the owner sees it). A source that
// is gone or unreadable is ErrNotFound-like for the scheduler.
func (s *Service) ScheduleTarget(ctx context.Context, tenantID, reportID string) (string, error) {
	r, err := s.db.getReport(ctx, tenantID, reportID)
	if err != nil {
		return "", err
	}
	if _, err := s.withHash(ctx, r); err != nil {
		return "", err
	}
	return r.ContentHash, nil
}

// MayRun says whether a person may read the report now: their rights as the directory says today, not those of any credential they hold.
func (s *Service) MayRun(ctx context.Context, tenantID, userID, reportID string) (bool, string) {
	if s.o.Authz == nil || s.o.Principals == nil {
		return false, "principal_unavailable"
	}
	p, ok, err := s.o.Principals.Resolve(ctx, tenantID, userID)
	if err != nil {
		return false, "principal_unavailable"
	}
	if !ok {
		return false, "person_gone"
	}
	ap := authz.FromTenant(p)
	ap.Session = true
	if d := s.o.Authz.Can(ctx, ap, authz.Read, s.ref(tenantID, reportID)); !d.Allow {
		return false, "read_lost"
	}
	return true, ""
}

// SetPending moves a report to review with the reason (the live check of a run failed). It never widens anything.
func (s *Service) SetPending(ctx context.Context, tenantID, id, reason string) {
	r, err := s.db.getReport(ctx, tenantID, id)
	if err != nil || r.State == StatePendingReview {
		return
	}
	old := r.Version
	r.State, r.StateReason, r.Version, r.UpdatedAt = StatePendingReview, reason, old+1, s.o.Now()
	_ = s.db.updateReport(ctx, r, old)
	if s.o.Audit != nil {
		_ = s.o.Audit.Record(ctx, audit.Entry{Action: "report.review", Target: "report/" + id, Tenant: tenantID, Actor: "scheduler", Outcome: "denied", Detail: map[string]any{"reason": reason}})
	}
}

// normDelivery lowercases addresses and drops an empty delivery.
func normDelivery(d *Delivery) *Delivery {
	if d == nil || d.Channel == "" {
		return nil
	}
	out := &Delivery{Channel: d.Channel}
	for _, r := range d.Recipients {
		if r.Kind == RecipientEmail {
			r.Value = lower(r.Value)
		}
		out.Recipients = append(out.Recipients, r)
	}
	return out
}
