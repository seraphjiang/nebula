package report

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/query"
	"nebula.dev/nebula/core/server/scheduler"
	"nebula.dev/nebula/core/server/tenant"
)

// Handler runs the job kind report.run (REPORTING 3). Register it as scheduler.Options.Handlers[scheduler.KindReportRun].
func (s *Service) Handler() scheduler.Handler { return reportHandler{s} }

type reportHandler struct{ s *Service }

func (h reportHandler) Run(ctx context.Context, j *scheduler.Job, r *scheduler.Run) (any, error) {
	return h.s.run(ctx, j, r)
}

var fail = scheduler.Permanent

// intersect returns the list both allow: nil means unrestricted, "*" means all.
func intersectDS(a, b []string) []string {
	switch {
	case a == nil:
		return slices.Clone(b)
	case b == nil:
		return slices.Clone(a)
	case slices.Contains(a, "*"):
		return slices.Clone(b)
	case slices.Contains(b, "*"):
		return slices.Clone(a)
	}
	out := []string{}
	for _, x := range a {
		if slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

// intersectScopes keeps the scopes of a that the person b really holds, those "admin" implies included (X25.p15-1); never wider than a.
func intersectScopes(a []string, b tenant.Principal) []string {
	out := []string{}
	for _, x := range a {
		if b.HasScope(x) && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// effective is the principal a run queries as: the service identity's run principal, narrowed to what the author can see now (R47-08: content
// never exceeds what the author could read). The roles and groups of the author are not added; the datasources and scopes are intersected.
func (s *Service) effective(ctx context.Context, j *scheduler.Job, reportID string) (tenant.Principal, string) {
	rp, ok := tenant.PrincipalFrom(ctx)
	if !ok || rp.AuthMethod != tenant.AuthService {
		return rp, "no_run_principal"
	}
	if ok, why := s.MayRun(ctx, j.Tenant, j.CreatedBy, reportID); !ok {
		return rp, why
	}
	if s.o.Principals == nil {
		return rp, "principal_unavailable"
	}
	ap, ok, err := s.o.Principals.Resolve(ctx, j.Tenant, j.CreatedBy)
	if err != nil || !ok {
		return rp, "person_gone"
	}
	if j.Binding != nil && j.Binding.ApprovedBy != j.CreatedBy {
		if okA, why := s.MayRun(ctx, j.Tenant, j.Binding.ApprovedBy, reportID); !okA {
			return rp, why
		}
	}
	eff := rp
	eff.Scopes = intersectScopes(rp.Scopes, ap)
	eff.Datasources = intersectDS(rp.Datasources, ap.Datasources)
	if eff.Datasources == nil {
		eff.Datasources = []string{} // never unrestricted: a run principal has an allowlist
	}
	if !eff.HasScope("query") {
		return rp, "query_scope_lost"
	}
	return eff, ""
}

func project(f connector.Frame, cols []string) (connector.Frame, error) {
	if len(cols) == 0 {
		return f, nil
	}
	out := connector.Frame{Name: f.Name, Meta: f.Meta}
	for _, c := range cols {
		i := slices.IndexFunc(f.Fields, func(x connector.Field) bool { return x.Name == c })
		if i < 0 {
			return out, errors.New("column_missing")
		}
		out.Fields = append(out.Fields, f.Fields[i])
		if i < len(f.Values) {
			out.Values = append(out.Values, f.Values[i])
		} else {
			out.Values = append(out.Values, nil)
		}
	}
	return out, nil
}

func (s *Service) run(ctx context.Context, j *scheduler.Job, r *scheduler.Run) (any, error) {
	var rp struct {
		ReportID string `json:"reportId"`
	}
	if err := json.Unmarshal(j.Params, &rp); err != nil || rp.ReportID == "" {
		return nil, fail("params_invalid", "the job does not name a report")
	}
	rep, err := s.db.getReport(ctx, j.Tenant, rp.ReportID)
	if err != nil {
		return nil, fail("target_missing", "the report no longer exists")
	}
	if s.o.Query == nil || s.o.Cipher == nil {
		return nil, fail("unavailable", "reports are not available on this server")
	}
	// the live check of the author and the approver, and the narrowing of the principal (steps 1 of REPORTING 3)
	eff, why := s.effective(ctx, j, rep.ID)
	if why != "" {
		s.SetPending(ctx, j.Tenant, rep.ID, why)
		return nil, fail("denied", "the report cannot run: "+why)
	}
	// step 2: the source at the approved content (the job hash already has it; this is the second barrier)
	res, err := s.withHash(ctx, rep)
	if err != nil {
		s.SetPending(ctx, j.Tenant, rep.ID, "source_unreadable")
		return nil, fail("denied", "the source of the report cannot be read")
	}
	if rep.ContentHash != j.WorkflowHash {
		s.SetPending(ctx, j.Tenant, rep.ID, "source_changed")
		return nil, fail("denied", "the report changed after the job was approved")
	}
	if a, err := s.db.artifactByRunKey(ctx, j.Tenant, r.RunKey); err == nil { // a retry after a crash: the artifact of this run key exists
		return s.finish(ctx, j, r, rep, a)
	}
	lim := s.limits(ctx, j.Tenant)
	caps := Caps{RowCap: rep.Options.RowCap, ByteCap: lim.ByteCapDefault}
	if caps.RowCap <= 0 || caps.RowCap > lim.RowCapCeiling {
		caps.RowCap = lim.RowCapCeiling
	}
	if caps.ByteCap > lim.ByteCapCeiling {
		caps.ByteCap = lim.ByteCapCeiling
	}
	qctx, cancel := context.WithTimeout(tenant.WithPrincipal(ctx, eff), lim.TimeCap)
	defer cancel()
	q := res.Queries[0]
	req := query.Request{Datasource: q.Datasource, Language: q.Language, Text: q.Text, Params: q.Params, MaxRows: caps.RowCap + 1, Shape: "table"}
	if tr := rep.Options.TimeRange; tr != "" {
		req.TimeRange = &query.TimeRange{From: "now-" + tr, To: "now"}
	}
	out, err := s.o.Query(qctx, req) // the query engine, as the run principal: allowlists, restrictions, masking, cost guard and row cap apply
	if err != nil {
		if errors.Is(qctx.Err(), context.DeadlineExceeded) {
			return nil, fail("timeout", "the query took longer than the time cap of a report")
		}
		return nil, scheduler.Transient("query_failed", "the query could not be run")
	}
	if len(out.Frames) == 0 {
		return nil, fail("no_data", "the query returned no table")
	}
	f, err := project(out.Frames[0], rep.Options.Columns)
	if err != nil {
		return nil, fail("column_missing", "a column of the report is not in the result")
	}
	// the source returned one more row than the cap on purpose: that row tells the file it was cut
	if len(f.Values) > 0 && len(f.Values[0]) > caps.RowCap {
		f.Meta.Truncated = true
	}
	// step 5 first: nothing is written before the secret check
	if err := CheckSecrets(s.o.Redact, f); err != nil {
		return nil, fail("redacted_secret", "the result holds what looks like a credential; no file was stored")
	}
	var buf bytes.Buffer
	var wr Result
	now := s.o.Now()
	if rep.Format == FormatJSON {
		wr, err = WriteJSON(&buf, f, caps, Meta{Report: rep.ID, Version: rep.Version, Run: r.ID, GeneratedAt: now, SourceHash: rep.ContentHash})
	} else {
		wr, err = WriteCSV(&buf, f, caps, CSVOptions{BOM: rep.Options.BOM})
	}
	if err != nil {
		return nil, fail("too_large", "one row is larger than the size cap of a report")
	}
	sum := sha256.Sum256(buf.Bytes())
	days := rep.Options.RetentionDays
	if days <= 0 || days > lim.RetentionCeiling {
		days = lim.RetentionCeiling
	}
	a := &Artifact{ID: newID("ra_"), Tenant: j.Tenant, ReportID: rep.ID, RunID: r.ID, RunKey: r.RunKey, Format: rep.Format, Bytes: int64(buf.Len()), SHA256: hex.EncodeToString(sum[:]),
		Rows: wr.Rows, Truncated: wr.Truncated, Reason: wr.Reason, CreatedAt: now, ExpiresAt: now.Add(time.Duration(days) * 24 * time.Hour)}
	sealed, err := s.o.Cipher.Seal(ctx, j.Tenant, a.ID, buf.Bytes())
	if err != nil {
		return nil, fail("storage", "the file could not be sealed")
	}
	if err := s.db.insertArtifact(ctx, a, sealed); err != nil {
		if again, gerr := s.db.artifactByRunKey(ctx, j.Tenant, r.RunKey); gerr == nil {
			return s.finish(ctx, j, r, rep, again)
		}
		return nil, scheduler.Transient("storage", "the file could not be stored")
	}
	if s.o.Audit != nil {
		_ = s.o.Audit.Record(ctx, audit.Entry{Action: "report.artifact", Target: "report/" + rep.ID, Tenant: j.Tenant, Actor: "scheduler", Outcome: "ok",
			Detail: map[string]any{"run": r.ID, "artifact": a.ID, "sha256": a.SHA256, "rows": a.Rows, "bytes": a.Bytes, "truncated": a.Truncated}})
	}
	return s.finish(ctx, j, r, rep, a)
}

// finish delivers the message of the run (once per recipient, see deliver) and answers with the summary. A delivery that must be tried again
// makes the run retry; the file is already stored and is found again by its run key.
func (s *Service) finish(ctx context.Context, j *scheduler.Job, r *scheduler.Run, rep *Report, a *Artifact) (any, error) {
	a.RunKey = r.RunKey // the stored document does not carry it
	m := summary(a)
	counts, err := s.deliver(ctx, j, rep, a)
	if counts != nil {
		m["delivery"] = counts
	}
	if err != nil {
		return m, err
	}
	return m, nil
}

func summary(a *Artifact) map[string]any {
	m := map[string]any{"artifact": a.ID, "rows": a.Rows, "bytes": a.Bytes, "format": a.Format, "truncated": a.Truncated}
	return m
}
