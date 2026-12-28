// Package journey is the server side of journey telemetry (X33.2, docs/REPLAY.md, ADR 0003): the shell and extensions send batches
// of "steps" (what page, what action, what was expected, what happened) and this package validates, redacts and stores them per
// tenant and person. Every producer is untrusted (S-022): the schema is strict, values are denied unless a field is registered
// for the route, secret patterns are removed again on the server, and source, tenant and person come from the credential, never
// from the payload. Off in production unless the operator switches `telemetry.journey.mode` to server (S-030). Reads of other
// people's journeys need the admin scope and are audited. No outbound calls, no HTML, no query text, no bodies.
package journey

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// Configuration keys.
const (
	KeyMode      = "telemetry.journey.mode"
	KeyRetention = "telemetry.journey.retention"
	KeySample    = "telemetry.journey.sample"
)

// Hard limits that are not configurable.
const (
	MaxBatchBytes      = 64 << 10
	MaxStepsPerBatch   = 200
	MaxStepsPerJourney = 200
	MaxLogsPerJourney  = 100
	MaxRetentionDays   = 30
	RatePerMinute      = 60
	maxStringBytes     = 256
	maxIndex           = 100000
)

// Mode is how much journey telemetry happens.
type Mode string

const (
	ModeOff    Mode = "off"
	ModeLocal  Mode = "local"
	ModeServer Mode = "server"
)

func (m Mode) rank() int {
	switch m {
	case ModeServer:
		return 2
	case ModeLocal:
		return 1
	}
	return 0
}

// Tighten returns the stricter of the platform mode and a tenant's mode. A tenant may only lower the mode, never raise it.
func Tighten(platform, tenantMode Mode) Mode {
	if tenantMode == "" || tenantMode.rank() >= platform.rank() {
		return platform
	}
	return tenantMode
}

// Settings are read per call (the configuration is hot).
type Settings struct {
	Mode          Mode
	RetentionDays int
	SamplePct     int
}

// Options configure the service.
type Options struct {
	Audit    Auditor
	Log      *slog.Logger
	Settings func(ctx context.Context) Settings
	Now      func() time.Time
	Fields   *Registry
	// MaxJourneysPerTenant and MaxJourneysPerUser bound storage (oldest are evicted first); zero means the default.
	MaxJourneysPerTenant int
	MaxJourneysPerUser   int
}

// Auditor records audit entries (the audit log, or nil).
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

var migrations = []string{
	`CREATE TABLE journeys (
		tenant TEXT NOT NULL, id TEXT NOT NULL, user_id TEXT NOT NULL, user_name TEXT NOT NULL DEFAULT '',
		actor TEXT NOT NULL DEFAULT 'user', name TEXT NOT NULL DEFAULT '', started_at TEXT NOT NULL, ended_at TEXT NOT NULL DEFAULT '',
		session TEXT NOT NULL, app TEXT NOT NULL DEFAULT '', viewport TEXT NOT NULL DEFAULT '', locale TEXT NOT NULL DEFAULT '',
		theme TEXT NOT NULL DEFAULT '', trace_id TEXT NOT NULL DEFAULT '', mode TEXT NOT NULL DEFAULT 'server',
		steps TEXT NOT NULL DEFAULT '[]', logs TEXT NOT NULL DEFAULT '[]', step_count INTEGER NOT NULL DEFAULT 0,
		outcome TEXT NOT NULL DEFAULT 'ok', ingested_at TEXT NOT NULL, updated_at TEXT NOT NULL,
		PRIMARY KEY (tenant, id))`,
	`CREATE INDEX journeys_by_user ON journeys (tenant, user_id, started_at DESC)`,
	`CREATE INDEX journeys_by_updated ON journeys (updated_at)`,
	`CREATE TABLE journey_pause (tenant TEXT NOT NULL, user_id TEXT NOT NULL, PRIMARY KEY (tenant, user_id))`,
	`CREATE TABLE journey_keys (tenant TEXT PRIMARY KEY, key BLOB NOT NULL)`,
}

// Service stores journeys.
type Service struct {
	db      *sql.DB
	o       Options
	log     *slog.Logger
	limiter *limiter
	ing     sync.Mutex // serialises the read-merge-write of one journey
	stop    chan struct{}
	done    sync.WaitGroup
	once    sync.Once
	// erasureWired is set once the user removal flow calls DeleteUser (S-029). Server mode records nothing until then.
	erasureWired atomic.Bool
}

// SourceClientClaimed labels every stored step: the server cannot prove which code produced it (S-022, R48-01). It is shown with the
// journey and such steps are never evidence for root cause analysis or replay decisions.
const SourceClientClaimed = "client-claimed"

// EvidenceEligible reports whether a step with this source may be used as evidence (root cause analysis, replay). Nothing is until
// extension bound tokens (X32.2) let the server stamp a verified source.
func EvidenceEligible(source string) bool { return false }

// MarkErasureWired records that user removal calls DeleteUser.
func (s *Service) MarkErasureWired() { s.erasureWired.Store(true) }

// Open opens <dir>/journeys.db (memory for an empty dir) and starts the retention janitor.
func Open(dir string, o Options) (*Service, error) {
	db, err := store.OpenModuleDB(dir, "journeys", migrations)
	if err != nil {
		return nil, err
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Fields == nil {
		o.Fields = DefaultFields()
	}
	if o.MaxJourneysPerTenant <= 0 {
		o.MaxJourneysPerTenant = 5000
	}
	if o.MaxJourneysPerUser <= 0 {
		o.MaxJourneysPerUser = 200
	}
	s := &Service{db: db, o: o, log: o.Log, limiter: newLimiter(), stop: make(chan struct{})}
	s.done.Add(1)
	go s.janitor()
	return s, nil
}

// Close stops the janitor and closes the database.
func (s *Service) Close() error {
	s.once.Do(func() { close(s.stop) })
	s.done.Wait()
	return s.db.Close()
}

func (s *Service) janitor() {
	defer s.done.Done()
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.Sweep()
		}
	}
}

func (s *Service) settings(ctx context.Context) Settings {
	st := Settings{Mode: ModeOff, RetentionDays: 7, SamplePct: 100}
	if s.o.Settings != nil {
		st = s.o.Settings(ctx)
	}
	if st.RetentionDays < 1 {
		st.RetentionDays = 1
	}
	if st.RetentionDays > MaxRetentionDays {
		st.RetentionDays = MaxRetentionDays
	}
	if st.SamplePct < 0 {
		st.SamplePct = 0
	}
	if st.SamplePct > 100 {
		st.SamplePct = 100
	}
	return st
}

// Sweep deletes journeys older than each tenant's retention. It runs hourly and may be called directly.
func (s *Service) Sweep() int {
	rows, err := s.db.Query(`SELECT DISTINCT tenant FROM journeys`)
	if err != nil {
		return 0
	}
	var tenants []string
	for rows.Next() {
		var t string
		rows.Scan(&t)
		tenants = append(tenants, t)
	}
	rows.Close()
	total := 0
	for _, t := range tenants {
		ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: t})
		days := s.settings(ctx).RetentionDays
		cut := s.o.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour).Format(time.RFC3339)
		res, err := s.db.Exec(`DELETE FROM journeys WHERE tenant=? AND updated_at < ?`, t, cut)
		if err == nil {
			n, _ := res.RowsAffected()
			total += int(n)
		}
	}
	return total
}

func (s *Service) audit(ctx context.Context, action, target, outcome string, detail map[string]any) {
	if s.o.Audit == nil {
		return
	}
	if err := s.o.Audit.Record(ctx, audit.Entry{Action: action, Target: target, Outcome: outcome, Detail: detail}); err != nil {
		s.log.Warn("journey audit failed", "err", err)
	}
}

// auditMust records a read or delete of another person's data and fails closed: no audit service or a failed record refuses the
// operation (S-030, R48-04).
func (s *Service) auditMust(ctx context.Context, action, target string, detail map[string]any) error {
	if s.o.Audit == nil {
		return apierr.New(http.StatusServiceUnavailable, "audit_unavailable", "reading other people's journeys needs the audit log, which is not available", "Tell the operator.")
	}
	if err := s.o.Audit.Record(ctx, audit.Entry{Action: action, Target: target, Outcome: "ok", Detail: detail}); err != nil {
		s.log.Warn("journey audit failed", "err", err)
		return apierr.New(http.StatusServiceUnavailable, "audit_unavailable", "the audit record could not be written, so the request was refused", "Try again later.")
	}
	return nil
}

// limiter is a per tenant and person sliding window, in memory (a restart resets it, which is fine for a courtesy limit).
type limiter struct {
	mu  sync.Mutex
	hit map[string][]time.Time
}

func newLimiter() *limiter { return &limiter{hit: map[string][]time.Time{}} }

const maxLimiterKeys = 10000

func (l *limiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cut := now.Add(-time.Minute)
	h := l.hit[key][:0:0]
	for _, t := range l.hit[key] {
		if t.After(cut) {
			h = append(h, t)
		}
	}
	if len(h) >= RatePerMinute {
		l.hit[key] = h
		return false
	}
	if len(l.hit) >= maxLimiterKeys {
		for k := range l.hit {
			delete(l.hit, k)
			break
		}
	}
	l.hit[key] = append(h, now)
	return true
}

func lowerTrim(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
