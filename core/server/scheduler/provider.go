package scheduler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/audit"
)

// The provider side (X35.4a, X35.2d, SCHEDULER 4): an implementation owns only the clock. The core tells it which schedules it must watch
// (Sync, full state, ids and schedules only: no parameters, no identity, no secret) and it answers by calling the same trigger code path
// as a cloud provider would, with an envelope signed by a trigger key of its own.

// Capabilities are what a provider can express; a job outside them is caught when it is created.
type Capabilities struct {
	Types          []string `json:"types"`
	MinIntervalSec int64    `json:"minIntervalSec"`
	TZ             bool     `json:"tz"`
	MaxJobs        int      `json:"maxJobs"`
}

// Entry is one job as the provider sees it.
type Entry struct {
	JobID     string
	Version   int64
	Schedules []Schedule
	NotBefore time.Time
	NotAfter  time.Time
}

// EntryResult is the provider's answer for one entry.
type EntryResult struct {
	JobID    string
	Accepted bool
	Reason   string
}

// Health states of a provider for one tenant.
const (
	HealthOK       = "ok"
	HealthDegraded = "provider_degraded"
	HealthIncident = "provider_incident"
)

// Health is the state of a provider for one tenant.
type Health struct {
	State   string    `json:"state"`
	Detail  string    `json:"detail,omitempty"`
	Refused []string  `json:"refused,omitempty"` // job ids the provider did not take (capped)
	At      time.Time `json:"at,omitempty"`
}

// Host is what the core gives a provider: the one way to start a run. Fire signs the envelope with the key of the provider and calls
// Trigger, so every check of the HTTP path applies.
type Host interface {
	Fire(ctx context.Context, tenantID, jobID string, at time.Time) (*TriggerResult, error)
}

// Provider is a clock implementation.
type Provider interface {
	ID() string
	Capabilities() Capabilities
	Attach(h Host)
	// Sync makes the clock equal to the desired set. Idempotent, full state.
	Sync(ctx context.Context, tenantID string, desired []Entry) ([]EntryResult, error)
	Health(ctx context.Context, tenantID string) Health
	Close(ctx context.Context) error
}

const (
	maxRefusedListed   = 20 // job ids named in one audit row
	incidentThreshold  = 5  // more refusals than this in one Sync and the answer is no longer trusted
	driftEvery         = 5 * time.Minute
	driftJitter        = 60 * time.Second
	defaultSyncMinimum = 10 * time.Second
)

type syncState struct {
	mu     sync.Mutex
	dirty  map[string]bool
	last   map[string]time.Time
	repair map[string]time.Time
	health map[string]Health
}

func (st *syncState) init() {
	st.dirty, st.last, st.repair, st.health = map[string]bool{}, map[string]time.Time{}, map[string]time.Time{}, map[string]Health{}
}

// UseProvider attaches the clock and schedules the full reconcile of every tenant (startup reconcile).
func (s *Service) UseProvider(p Provider) {
	p.Attach(s)
	s.provMu.Lock()
	s.prov = p
	s.provMu.Unlock()
	if ts, err := s.db.tenants(context.Background()); err == nil {
		s.sync.mu.Lock()
		for _, t := range ts {
			s.sync.dirty[t] = true
		}
		s.sync.mu.Unlock()
	}
	s.poke()
}

func (s *Service) provider() Provider {
	s.provMu.Lock()
	defer s.provMu.Unlock()
	return s.prov
}

// markDirty says the desired set of a tenant changed; the next coalesced Sync carries it.
func (s *Service) markDirty(tenantID string) {
	s.sync.mu.Lock()
	s.sync.dirty[tenantID] = true
	s.sync.mu.Unlock()
}

// ProviderHealth returns the state of the clock for a tenant.
func (s *Service) ProviderHealth(tenantID string) Health {
	s.sync.mu.Lock()
	defer s.sync.mu.Unlock()
	if h, ok := s.sync.health[tenantID]; ok {
		return h
	}
	return Health{State: HealthOK}
}

func (s *Service) enabled(ctx context.Context, tenantID string) bool {
	return s.o.Enabled == nil || s.o.Enabled(ctx, tenantID)
}

// desired is the full set the clock must watch for a tenant: active jobs only (a paused, expired or pending job has no clock entry), and
// nothing at all while the scheduler is off.
func (s *Service) desired(ctx context.Context, tenantID string) ([]Entry, error) {
	if !s.enabled(ctx, tenantID) {
		return nil, nil
	}
	jobs, err := s.db.listJobs(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, j := range jobs {
		if j.State != StateActive {
			continue
		}
		out = append(out, Entry{JobID: j.ID, Version: j.Version, Schedules: slices.Clone(j.Schedules), NotBefore: j.CreatedAt, NotAfter: j.ExpiresAt})
	}
	return out, nil
}

// SyncTenant sends the full desired set of one tenant to the provider now (tests and admin; the loop calls it through syncDirty).
func (s *Service) SyncTenant(ctx context.Context, tenantID string) error {
	p := s.provider()
	if p == nil {
		return nil
	}
	want, err := s.desired(ctx, tenantID)
	if err != nil {
		return err
	}
	// beyond what the provider can hold the jobs are reported as refused (an incident), never dropped quietly (R82-03); the order is fixed so the same jobs are cut every time
	var over []string
	if max := p.Capabilities().MaxJobs; max > 0 && len(want) > max {
		slices.SortFunc(want, func(a, b Entry) int { return strings.Compare(a.JobID, b.JobID) })
		for _, e := range want[max:] {
			over = append(over, e.JobID)
		}
		want = want[:max]
	}
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := p.Sync(sctx, tenantID, want)
	now := s.o.Now()
	s.sync.mu.Lock()
	s.sync.last[tenantID] = now
	s.sync.mu.Unlock()
	if err != nil {
		if prev := s.ProviderHealth(tenantID); prev.State != HealthDegraded || prev.Detail != "the provider could not be reached" {
			s.log.Warn("scheduler: provider sync failed", "provider", p.ID(), "err", err) // once per change of state, not at every interval of an outage
		}
		s.setHealth(tenantID, Health{State: HealthDegraded, Detail: "the provider could not be reached", At: now})
		s.markDirty(tenantID) // try again at the next interval
		return nil
	}
	refused := slices.Clone(over)
	for _, r := range res {
		if !r.Accepted {
			refused = append(refused, r.JobID)
		}
	}
	if len(refused) == 0 {
		s.setHealth(tenantID, Health{State: HealthOK, At: now})
		return nil
	}
	// a refusal is an incident, never a quiet pause: the job stays active and is shown as not scheduled (R72-12, S-102)
	h := Health{State: HealthDegraded, Detail: "the provider refused some jobs", Refused: refused[:min(len(refused), maxRefusedListed)], At: now}
	if len(refused) > incidentThreshold {
		h.State, h.Detail = HealthIncident, "the provider refused many jobs; an administrator must decide"
	}
	s.setHealth(tenantID, h)
	_ = s.recordAudit(tenantCtx(ctx, tenantID), audit.Entry{Action: "scheduler.provider.refused", Target: "scheduler/provider/" + p.ID(), Tenant: tenantID, Actor: "scheduler", Outcome: "denied",
		Detail: map[string]any{"jobs": h.Refused, "count": len(refused), "state": h.State}})
	return nil
}

func (s *Service) setHealth(tenantID string, h Health) {
	s.sync.mu.Lock()
	s.sync.health[tenantID] = h
	s.sync.mu.Unlock()
}

// syncDirty sends the tenants whose set changed, at most one call per tenant per scheduler.sync_min_interval (a burst of edits is one call
// with the latest full set), and starts the drift repair of tenants whose time has come (every 5 minutes plus up to 60 seconds of jitter, so
// tenants do not start together).
func (s *Service) syncDirty(ctx context.Context) {
	if s.provider() == nil {
		return
	}
	now := s.o.Now()
	minGap := s.limits(ctx, "").SyncMinInterval
	if ts, err := s.db.tenants(ctx); err == nil {
		s.sync.mu.Lock()
		for _, t := range ts {
			if due, ok := s.sync.repair[t]; !ok {
				s.sync.repair[t] = now.Add(time.Duration(s.o.Rand() * float64(driftJitter)))
			} else if !now.Before(due) {
				s.sync.dirty[t] = true
				s.sync.repair[t] = now.Add(driftEvery + time.Duration(s.o.Rand()*float64(driftJitter)))
			}
		}
		s.sync.mu.Unlock()
	}
	var todo []string
	s.sync.mu.Lock()
	for t, d := range s.sync.dirty {
		if d && now.Sub(s.sync.last[t]) >= minGap {
			todo = append(todo, t)
			delete(s.sync.dirty, t)
		}
	}
	s.sync.mu.Unlock()
	slices.Sort(todo)
	for _, t := range todo {
		_ = s.SyncTenant(ctx, t)
	}
}

// ---- the local trigger path ----

// localKey returns the active trigger key of the provider this process hosts, creating it when there is none. The secret stays in the vault
// and in this call; it is never logged or returned over HTTP.
func (s *Service) localKey(ctx context.Context, tenantID, provider string) (string, []byte, error) {
	if s.o.Secrets == nil {
		return "", nil, errors.New("no vault")
	}
	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	tc := tenantCtx(ctx, tenantID)
	keys, err := s.db.listKeys(ctx, tenantID, provider)
	if err != nil {
		return "", nil, err
	}
	for i := len(keys) - 1; i >= 0; i-- {
		if keys[i].Status != KeyActive {
			continue
		}
		m, err := s.o.Secrets.Get(tc, secretName(keys[i].Kid))
		if err != nil {
			continue
		}
		if raw, err := base64.RawURLEncoding.DecodeString(m["secret"]); err == nil && len(raw) > 0 {
			return keys[i].Kid, raw, nil
		}
	}
	k, err := s.issueKey(tc, tenantID, provider)
	if err != nil {
		return "", nil, err
	}
	raw, err := base64.RawURLEncoding.DecodeString(k.Secret)
	return k.Kid, raw, err
}

// Fire is Host.Fire: the occurrence goes through Trigger like any other.
func (s *Service) Fire(ctx context.Context, tenantID, jobID string, at time.Time) (*TriggerResult, error) {
	p := s.provider()
	if p == nil {
		return nil, errors.New("no provider")
	}
	kid, secret, err := s.localKey(ctx, tenantID, p.ID())
	if err != nil {
		return nil, err
	}
	en := NewEnvelope(tenantID, kid, secret, jobID, at, s.o.Now(), 5*time.Minute)
	b, err := json.Marshal(en)
	if err != nil {
		return nil, err
	}
	return s.Trigger(ctx, TriggerRequest{Body: b, Header: http.Header{}, internal: true})
}
