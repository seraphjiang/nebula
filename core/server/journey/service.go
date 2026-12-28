package journey

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"hash/fnv"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

func (s *Service) principal(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || p.TenantID == "" {
		return p, apierr.Unauthorized("missing or invalid credentials")
	}
	return p, nil
}

func isAdmin(p tenant.Principal) bool { return p.HasScope("admin") }

// who resolves the user query parameter: ("", true) for the caller's own, (id, false) for another person, ("*", false) for everyone.
func (s *Service) who(p tenant.Principal, user string) (id string, own bool, err error) {
	if user == "" || user == "me" || user == p.UserID {
		return p.UserID, true, nil
	}
	if !isAdmin(p) {
		return "", false, apierr.Forbidden("insufficient_scope", "only admins can read or delete other people's journeys", "Use user=me, or ask an admin.")
	}
	if user == "all" {
		return "*", false, nil
	}
	return user, false, nil
}

func (s *Service) tenantKey(tx *sql.Tx, tn string) ([]byte, error) {
	var key []byte
	err := tx.QueryRow(`SELECT key FROM journey_keys WHERE tenant=?`, tn).Scan(&key)
	if err == nil {
		return key, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	key = make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	_, err = tx.Exec(`INSERT INTO journey_keys (tenant, key) VALUES (?, ?)`, tn, key)
	return key, err
}

// Ingest validates, redacts and stores one batch from the caller.
func (s *Service) Ingest(ctx context.Context, body json.RawMessage) (*Result, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return nil, err
	}
	// A person's session records their own journeys. An API token or an OAuth grant cannot write someone's activity log.
	if p.AuthMethod != tenant.AuthSession {
		return nil, apierr.Forbidden("session_required", "journeys can only be sent from a signed-in session, not with an API token", "Sign in to the web app.")
	}
	st := s.settings(ctx)
	if st.Mode != ModeServer {
		return nil, apierr.New(http.StatusNotFound, "journey_disabled", "journey telemetry is not recorded on the server", "An operator turns it on with "+KeyMode+"=server.")
	}
	// S-029: recording a person's activity needs the erasure on user removal to be wired (R48-03).
	if !s.erasureWired.Load() {
		return nil, apierr.New(http.StatusServiceUnavailable, "journey_unavailable", "journey recording is off until user removal is connected to it", "This is a server configuration problem; tell the operator.")
	}
	if len(body) > MaxBatchBytes {
		return nil, apierr.New(http.StatusRequestEntityTooLarge, "journey_too_large", "the batch is larger than 64 KB", "Send fewer steps per batch.")
	}
	now := s.o.Now().UTC()
	if !s.limiter.allow(p.TenantID+"\x00"+p.UserID, now) {
		return nil, apierr.RateLimited("too many journey batches", "Slow down; the shell batches for you.", time.Minute)
	}
	if paused, err := s.paused(p); err != nil {
		return nil, err
	} else if paused {
		return &Result{Accepted: false, Paused: true}, nil
	}
	var b Batch
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return nil, apierr.Validation("the journey batch does not match the schema", err.Error())
	}
	if b.Schema != "1" || len(b.Steps) > MaxStepsPerBatch || len(b.Logs) > MaxLogsPerJourney || len(b.Journey.ID) != 26 {
		return nil, apierr.Validation("the journey batch does not match the schema", "")
	}
	// Deterministic sampling by journey id: all batches of one journey get the same answer.
	h := fnv.New32a()
	h.Write([]byte(b.Journey.ID))
	if int(h.Sum32()%100) >= st.SamplePct {
		return &Result{Accepted: false, SampledOut: true}, nil
	}

	s.ing.Lock()
	defer s.ing.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	key, err := s.tenantKey(tx, p.TenantID)
	if err != nil {
		return nil, err
	}
	z := &sanitizer{fields: s.o.Fields, hash: idHasher(key), now: now}
	hd, ok := z.header(b.Journey)
	if !ok {
		return nil, apierr.Validation("journey.startedAt is not a valid time", "")
	}
	var steps []StoredStep
	for _, in := range b.Steps {
		if sp, ok := z.step(in); ok {
			steps = append(steps, sp)
		}
	}
	var logs []Log
	for _, in := range b.Logs {
		if l, ok := z.log(in); ok {
			logs = append(logs, l)
		}
	}

	var owner, stepsJSON, logsJSON string
	err = tx.QueryRow(`SELECT user_id, steps, logs FROM journeys WHERE tenant=? AND id=?`, p.TenantID, hd.ID).Scan(&owner, &stepsJSON, &logsJSON)
	var existing []StoredStep
	var existingLogs []Log
	switch {
	case err == nil:
		if owner != p.UserID {
			// Same answer as for a new id, nothing written: the id's existence is not confirmed (R48-05).
			return &Result{Accepted: true, Steps: len(steps), DroppedFields: z.dropped}, nil
		}
		json.Unmarshal([]byte(stepsJSON), &existing)
		json.Unmarshal([]byte(logsJSON), &existingLogs)
	case errors.Is(err, sql.ErrNoRows):
	default:
		return nil, err
	}
	merged := mergeSteps(existing, steps)
	if len(merged) > MaxStepsPerJourney {
		z.dropped += len(merged) - MaxStepsPerJourney
		merged = merged[:MaxStepsPerJourney]
	}
	allLogs := append(existingLogs, logs...)
	if len(allLogs) > MaxLogsPerJourney {
		allLogs = allLogs[:MaxLogsPerJourney]
	}
	worst := "ok"
	for _, m := range merged {
		if outcomeRank[m.Outcome] > outcomeRank[worst] {
			worst = m.Outcome
		}
	}
	sj, _ := json.Marshal(merged)
	lj, _ := json.Marshal(allLogs)
	ts := now.Format(time.RFC3339)
	_, err = tx.Exec(`INSERT INTO journeys (tenant, id, user_id, user_name, actor, name, started_at, ended_at, session, app, viewport, locale, theme, trace_id, mode, steps, logs, step_count, outcome, ingested_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT (tenant, id) DO UPDATE SET ended_at=excluded.ended_at, steps=excluded.steps, logs=excluded.logs, step_count=excluded.step_count,
			outcome=excluded.outcome, updated_at=excluded.updated_at`,
		p.TenantID, hd.ID, p.UserID, p.Name, hd.Actor, hd.Name, hd.StartedAt, hd.EndedAt, hd.Session, hd.App, hd.Viewport, hd.Locale, hd.Theme, hd.TraceID, string(st.Mode),
		string(sj), string(lj), len(merged), worst, ts, ts)
	if err != nil {
		return nil, err
	}
	if err := s.evict(tx, p, hd.ID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Result{Accepted: true, Steps: len(steps), DroppedFields: z.dropped}, nil
}

func mergeSteps(old, add []StoredStep) []StoredStep {
	byIdx := map[int]StoredStep{}
	for _, x := range old {
		byIdx[x.Index] = x
	}
	for _, x := range add {
		byIdx[x.Index] = x
	}
	out := make([]StoredStep, 0, len(byIdx))
	for _, x := range byIdx {
		out = append(out, x)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out
}

// evict keeps one person and one tenant inside their caps by deleting the least recently updated journeys (never the one just written).
func (s *Service) evict(tx *sql.Tx, p tenant.Principal, keep string) error {
	for _, q := range []struct {
		where string
		args  []any
		max   int
	}{
		{"tenant=? AND user_id=?", []any{p.TenantID, p.UserID}, s.o.MaxJourneysPerUser},
		{"tenant=?", []any{p.TenantID}, s.o.MaxJourneysPerTenant},
	} {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM journeys WHERE `+q.where, q.args...).Scan(&n); err != nil {
			return err
		}
		if n <= q.max {
			continue
		}
		args := append(append([]any{}, q.args...), keep, n-q.max)
		if _, err := tx.Exec(`DELETE FROM journeys WHERE rowid IN (SELECT rowid FROM journeys WHERE `+q.where+` AND id != ? ORDER BY updated_at ASC, rowid ASC LIMIT ?)`, args...); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) paused(p tenant.Principal) (bool, error) {
	var x int
	err := s.db.QueryRow(`SELECT 1 FROM journey_pause WHERE tenant=? AND user_id=?`, p.TenantID, p.UserID).Scan(&x)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Pause is the per person recording switch.
type Pause struct {
	Paused bool `json:"paused"`
}

// GetPause reports whether the caller paused recording.
func (s *Service) GetPause(ctx context.Context) (*Pause, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return nil, err
	}
	v, err := s.paused(p)
	return &Pause{Paused: v}, err
}

// SetPause pauses or resumes recording of the caller's journeys. Only a session may do it (it changes what is recorded about a person).
func (s *Service) SetPause(ctx context.Context, v bool) (*Pause, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return nil, err
	}
	if p.AuthMethod != tenant.AuthSession {
		return nil, apierr.Forbidden("session_required", "only a signed-in session can pause recording", "")
	}
	if v {
		_, err = s.db.Exec(`INSERT OR IGNORE INTO journey_pause (tenant, user_id) VALUES (?, ?)`, p.TenantID, p.UserID)
	} else {
		_, err = s.db.Exec(`DELETE FROM journey_pause WHERE tenant=? AND user_id=?`, p.TenantID, p.UserID)
	}
	return &Pause{Paused: v}, err
}

const cols = `id, user_id, user_name, actor, name, started_at, ended_at, ingested_at, session, app, viewport, locale, theme, trace_id, mode, step_count, outcome`

type rowScanner interface{ Scan(...any) error }

func scanJourney(r rowScanner, tn string) (Journey, error) {
	var j Journey
	err := r.Scan(&j.ID, &j.User, &j.UserName, &j.Actor, &j.Name, &j.StartedAt, &j.EndedAt, &j.IngestedAt, &j.Session, &j.App, &j.Viewport, &j.Locale, &j.Theme, &j.TraceID, &j.Mode, &j.StepCount, &j.Outcome)
	j.Tenant, j.Trust = tn, SourceClientClaimed
	return j, err
}

// ListQuery selects journeys.
type ListQuery struct {
	User   string
	Cursor string
	Limit  int
}

// List returns journeys newest first: the caller's own, or (admin) another person's or everyone's in the tenant. Reading anyone
// else's is audited.
func (s *Service) List(ctx context.Context, q ListQuery) (*Page, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return nil, err
	}
	uid, own, err := s.who(p, q.User)
	if err != nil {
		s.audit(ctx, "journey.read", q.User, "denied", map[string]any{"reason": "not_admin"})
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	sqlq := `SELECT ` + cols + ` FROM journeys WHERE tenant=?`
	args := []any{p.TenantID}
	if uid != "*" {
		sqlq += ` AND user_id=?`
		args = append(args, uid)
	}
	if q.Cursor != "" {
		at, id, ok := strings.Cut(q.Cursor, "|")
		if !ok {
			return nil, apierr.Validation("cursor is not valid", "")
		}
		sqlq += ` AND (started_at < ? OR (started_at = ? AND id > ?))`
		args = append(args, at, at, id)
	}
	sqlq += ` ORDER BY started_at DESC, id ASC LIMIT ?`
	args = append(args, limit+1)
	rows, err := s.db.QueryContext(ctx, sqlq, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pg := &Page{Items: []Journey{}}
	for rows.Next() {
		j, err := scanJourney(rows, p.TenantID)
		if err != nil {
			return nil, err
		}
		pg.Items = append(pg.Items, j)
	}
	if len(pg.Items) > limit {
		pg.Items = pg.Items[:limit]
		last := pg.Items[limit-1]
		pg.NextCursor = last.StartedAt + "|" + last.ID
	}
	if !own {
		if err := s.auditMust(ctx, "journey.read", uid, map[string]any{"op": "list", "count": len(pg.Items)}); err != nil {
			return nil, err
		}
	}
	return pg, nil
}

// Get returns one journey. Another person's journey is a 404 for a non admin (existence is not revealed).
func (s *Service) Get(ctx context.Context, id string) (*Journey, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return nil, err
	}
	var steps, logs string
	j, err := func() (Journey, error) {
		row := s.db.QueryRowContext(ctx, `SELECT `+cols+`, steps, logs FROM journeys WHERE tenant=? AND id=?`, p.TenantID, id)
		var j Journey
		err := row.Scan(&j.ID, &j.User, &j.UserName, &j.Actor, &j.Name, &j.StartedAt, &j.EndedAt, &j.IngestedAt, &j.Session, &j.App, &j.Viewport, &j.Locale, &j.Theme, &j.TraceID, &j.Mode, &j.StepCount, &j.Outcome, &steps, &logs)
		return j, err
	}()
	if errors.Is(err, sql.ErrNoRows) || (err == nil && j.User != p.UserID && !isAdmin(p)) {
		return nil, apierr.NotFound("no such journey", "")
	}
	if err != nil {
		return nil, err
	}
	j.Trust = SourceClientClaimed
	j.Tenant, j.Steps, j.Logs = p.TenantID, relabel(steps), json.RawMessage(logs)
	if j.User != p.UserID {
		if err := s.auditMust(ctx, "journey.read", id, map[string]any{"op": "get", "owner": j.User}); err != nil {
			return nil, err
		}
	}
	return &j, nil
}

// Delete removes journeys of a person (user=me for your own; an admin may name anyone, or "all").
func (s *Service) Delete(ctx context.Context, user string, dry bool) (int, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return 0, err
	}
	uid, own, err := s.who(p, user)
	if err != nil {
		s.audit(ctx, "journey.delete", user, "denied", map[string]any{"reason": "not_admin"})
		return 0, err
	}
	where, args := `tenant=? AND user_id=?`, []any{p.TenantID, uid}
	if uid == "*" {
		where, args = `tenant=?`, []any{p.TenantID}
	}
	if dry {
		var n int
		err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM journeys WHERE `+where, args...).Scan(&n)
		return n, err
	}
	if !own {
		if err := s.auditMust(ctx, "journey.delete", uid, map[string]any{"intent": "delete"}); err != nil {
			return 0, err
		}
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM journeys WHERE `+where, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	s.audit(ctx, "journey.delete", uid, "ok", map[string]any{"deleted": n})
	return int(n), nil
}

// DeleteUser removes everything stored about one person of one tenant (used when a user is removed).
func (s *Service) DeleteUser(tn, user string) error {
	if _, err := s.db.Exec(`DELETE FROM journeys WHERE tenant=? AND user_id=?`, tn, user); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM journey_pause WHERE tenant=? AND user_id=?`, tn, user)
	return err
}

// relabel rewrites every step's source to the claim label, so rows stored before R48-01 never serve "shell" or "ext-unverified".
func relabel(steps string) json.RawMessage {
	var xs []map[string]any
	if json.Unmarshal([]byte(steps), &xs) != nil {
		return json.RawMessage("[]")
	}
	for _, x := range xs {
		x["source"] = SourceClientClaimed
	}
	b, _ := json.Marshal(xs)
	return b
}

func decode[T any](b json.RawMessage) (T, error) {
	var v T
	if len(b) == 0 {
		return v, apierr.Validation("a JSON body is required", "")
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return v, apierr.Validation("the request body does not match the schema", err.Error())
	}
	return v, nil
}

// Module serves the journey operations.
func (s *Service) Module() httpapi.Module {
	return httpapi.Module{Name: "journey", Handlers: map[string]httpapi.Handler{
		"journeyIngest": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.Ingest(ctx, r.Body)
		},
		"journeyList": func(ctx context.Context, r *httpapi.Request) (any, error) {
			lim, _ := strconv.Atoi(r.Query.Get("limit"))
			return s.List(ctx, ListQuery{User: r.Query.Get("user"), Cursor: r.Query.Get("cursor"), Limit: lim})
		},
		"journeyGet": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Get(ctx, r.Path["id"]) },
		"journeyDelete": func(ctx context.Context, r *httpapi.Request) (any, error) {
			n, err := s.Delete(ctx, r.Query.Get("user"), r.DryRun)
			if err != nil {
				return nil, err
			}
			return map[string]any{"deleted": n}, nil
		},
		"journeyPauseGet": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.GetPause(ctx) },
		"journeyPauseSet": func(ctx context.Context, r *httpapi.Request) (any, error) {
			rq, err := decode[Pause](r.Body)
			if err != nil {
				return nil, err
			}
			return s.SetPause(ctx, rq.Paused)
		},
	}}
}
