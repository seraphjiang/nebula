// Package builtin is the scheduler provider `nebula.scheduler.builtin` (X35.4a): an in process timer loop. It owns only the clock. The core
// tells it which schedules to watch (Sync); it remembers them and the next fire time of each job on disk, so a restart resumes at once, and
// when an occurrence is due it asks the host to fire it. The host signs the envelope with the trigger key of this provider and calls the
// same Trigger code as a cloud provider would, so every check applies: the provider never starts a run itself, and it holds no
// parameters, no identity and no secret.
package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/scheduler"
)

// ID is the provider id and the default of `scheduler.provider`.
const ID = "nebula.scheduler.builtin"

const (
	// lateFire is how late an occurrence may be and still be fired by the provider after a short stop; anything older is left to the missed
	// run policy of the core (skip, run_latest, catch_up), so a provider never overrides a policy of `skip`.
	lateFire = time.Minute
	// retryFor is how long a refused fire (rate limit, core busy) is retried before the occurrence is dropped to the missed pass.
	retryFor     = 5 * time.Minute
	fireTimeout  = 15 * time.Second
	maxInflight  = 8 // fires at once in all
	perTenant    = 2 // and for one tenant, so a tenant that is refused cannot take every worker
	maxPending   = 1000
	maxEntries   = 2000
	fileName     = "scheduler-clock.json"
	maxFileBytes = 64 << 20
	maxTenants   = 10000
)

type job struct {
	Version   int64                `json:"version"`
	Schedules []scheduler.Schedule `json:"schedules"`
	NotBefore time.Time            `json:"notBefore,omitempty"`
	NotAfter  time.Time            `json:"notAfter,omitempty"`
	Next      time.Time            `json:"next"` // the next occurrence to fire; zero when there is none
	comp      []*scheduler.Compiled
}

// Provider is the in process clock.
type Provider struct {
	dir      string
	now      func() time.Time
	log      *slog.Logger
	mu       sync.Mutex
	jobs     map[string]map[string]*job // tenant -> job id -> entry
	host     scheduler.Host
	queues   map[string]*tenantQ
	inflight int
	fires    sync.WaitGroup
	retryGap time.Duration
	lastDrop time.Time
	wg       sync.WaitGroup
	stop     chan struct{}
	once     sync.Once
}

// New opens the provider and loads the persisted clock. now may be nil (time.Now).
func New(dir string, now func() time.Time, log *slog.Logger) (*Provider, error) {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	p := &Provider{dir: dir, now: now, log: log, jobs: map[string]map[string]*job{}, queues: map[string]*tenantQ{}, retryGap: 2 * time.Second, stop: make(chan struct{})}
	if err := p.load(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *Provider) ID() string { return ID }

func (p *Provider) Capabilities() scheduler.Capabilities {
	return scheduler.Capabilities{Types: []string{scheduler.TypeCron, scheduler.TypeInterval, scheduler.TypeOnce}, MinIntervalSec: 60, TZ: true, MaxJobs: maxEntries}
}

// Attach gives the provider its host and starts the timer loop (the loop does nothing before this).
func (p *Provider) Attach(h scheduler.Host) {
	p.mu.Lock()
	p.host = h
	p.mu.Unlock()
	p.once.Do(func() {
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			t := time.NewTicker(time.Second)
			defer t.Stop()
			for {
				select {
				case <-p.stop:
					return
				case <-t.C:
					p.Poll(context.Background())
				}
			}
		}()
	})
}

func (p *Provider) Health(context.Context, string) scheduler.Health {
	return scheduler.Health{State: scheduler.HealthOK}
}

func (p *Provider) Close(ctx context.Context) error {
	select {
	case <-p.stop:
	default:
		close(p.stop)
	}
	p.wg.Wait()
	p.fires.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.saveLocked()
}

// Sync replaces the whole set of a tenant. An entry that does not compile or is outside the capabilities is refused with a reason; the
// core shows that as an incident and never as a quiet pause. A job whose version and schedules did not change keeps its next fire time.
func (p *Provider) Sync(_ context.Context, tenantID string, desired []scheduler.Entry) ([]scheduler.EntryResult, error) {
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	old := p.jobs[tenantID]
	next := map[string]*job{}
	res := make([]scheduler.EntryResult, 0, len(desired))
	for _, e := range desired {
		if len(next) >= maxEntries {
			res = append(res, scheduler.EntryResult{JobID: e.JobID, Reason: "too_many_jobs"})
			continue
		}
		cs, reason := compile(e.Schedules)
		if reason != "" {
			res = append(res, scheduler.EntryResult{JobID: e.JobID, Reason: reason})
			continue
		}
		j := &job{Version: e.Version, Schedules: e.Schedules, NotBefore: e.NotBefore, NotAfter: e.NotAfter, comp: cs}
		if o := old[e.JobID]; o != nil && o.Version == e.Version && !o.Next.IsZero() {
			j.Next = o.Next
		} else {
			j.Next = after(cs, now, j.NotAfter)
		}
		next[e.JobID] = j
		res = append(res, scheduler.EntryResult{JobID: e.JobID, Accepted: true})
	}
	if len(next) == 0 {
		delete(p.jobs, tenantID)
	} else {
		p.jobs[tenantID] = next
	}
	if err := p.saveLocked(); err != nil {
		return nil, err
	}
	return res, nil
}

func compile(ss []scheduler.Schedule) ([]*scheduler.Compiled, string) {
	if len(ss) == 0 {
		return nil, "no_schedule"
	}
	var out []*scheduler.Compiled
	for _, s := range ss {
		switch s.Type {
		case scheduler.TypeCron, scheduler.TypeInterval, scheduler.TypeOnce:
		default:
			return nil, "unsupported_type"
		}
		c, err := scheduler.Compile(s)
		if err != nil {
			return nil, "invalid_schedule"
		}
		out = append(out, c)
	}
	return out, ""
}

// after is the first occurrence strictly after t, or zero when there is none or it is past notAfter.
func after(cs []*scheduler.Compiled, t, notAfter time.Time) time.Time {
	var best time.Time
	for _, c := range cs {
		if o, ok := c.Next(t); ok && (best.IsZero() || o.Before(best)) {
			best = o
		}
	}
	if !notAfter.IsZero() && !best.IsZero() && best.After(notAfter) {
		return time.Time{}
	}
	return best
}

type due struct {
	tenant, job string
	at          time.Time
}

// Poll moves the clock forward and hands what is due to the workers; it never waits for a fire and never retries (R82-01): a tenant whose
// triggers are refused or slow occupies at most perTenant workers, and the others keep their time. The timer loop calls it every second;
// tests call it with their own clock and use Flush to wait for the workers.
func (p *Provider) Poll(ctx context.Context) {
	now := p.now()
	p.mu.Lock()
	if p.host == nil {
		p.mu.Unlock()
		return
	}
	changed := false
	for tn, m := range p.jobs {
		for id, j := range m {
			for !j.Next.IsZero() && !j.Next.After(now) {
				at := j.Next
				if now.Sub(at) <= lateFire { // an older occurrence is the core's missed run pass, not ours
					q := p.queues[tn]
					if q == nil {
						q = &tenantQ{}
						p.queues[tn] = q
					}
					if len(q.pending) >= maxPending {
						q.pending = q.pending[1:] // the oldest is the one least likely to still be wanted
						if now.Sub(p.lastDrop) >= time.Minute {
							p.lastDrop = now
							p.log.Warn("scheduler: the clock holds too many occurrences waiting for this tenant; the oldest is dropped to the missed run pass", "tenant", tn)
						}
					}
					q.pending = append(q.pending, due{tn, id, at})
				}
				base := at
				if now.Sub(at) > lateFire {
					base = now.Add(-lateFire) // a long stop is not replayed occurrence by occurrence
				}
				j.Next = after(j.comp, base, j.NotAfter)
				changed = true
			}
		}
	}
	if changed {
		if err := p.saveLocked(); err != nil {
			p.log.Error("scheduler clock not saved", "err", err)
		}
	}
	p.dispatchLocked(ctx)
	p.mu.Unlock()
}

type tenantQ struct {
	pending []due
	running int
}

// dispatchLocked starts workers for pending occurrences: at most perTenant per tenant and maxInflight in all.
func (p *Provider) dispatchLocked(ctx context.Context) {
	for tn, q := range p.queues {
		for len(q.pending) > 0 && q.running < perTenant && p.inflight < maxInflight {
			d := q.pending[0]
			q.pending = q.pending[1:]
			q.running++
			p.inflight++
			p.fires.Add(1)
			host := p.host
			go func() {
				defer p.fires.Done()
				p.fire(ctx, host, d)
				p.mu.Lock()
				q.running--
				p.inflight--
				p.dispatchLocked(ctx)
				p.mu.Unlock()
			}()
		}
		if len(q.pending) == 0 && q.running == 0 {
			delete(p.queues, tn)
		}
	}
}

// Flush waits until no fire is going on (tests; Close).
func (p *Provider) Flush() { p.fires.Wait() }

// fire delivers one occurrence; a refusal that may pass (rate limit, busy) is retried until retryFor is over, inside the worker.
func (p *Provider) fire(ctx context.Context, host scheduler.Host, d due) {
	for {
		if p.now().Sub(d.at) > retryFor {
			p.log.Warn("scheduler trigger dropped to the missed run pass", "job", d.job, "at", d.at.UTC().Format(time.RFC3339))
			return
		}
		fctx, cancel := context.WithTimeout(ctx, fireTimeout)
		_, err := host.Fire(fctx, d.tenant, d.job, d.at)
		cancel()
		if err == nil {
			return
		}
		var ae *apierr.Error
		retry := errors.As(err, &ae) && (ae.Status == 429 || ae.Status >= 500)
		if !retry {
			p.log.Warn("scheduler trigger not accepted", "job", d.job, "at", d.at.UTC().Format(time.RFC3339))
			return
		}
		select {
		case <-p.stop:
			return
		case <-time.After(p.retryGap):
		}
	}
}

// ---- persistence ----

type fileDoc struct {
	V    int                        `json:"v"`
	Jobs map[string]map[string]*job `json:"jobs"`
}

func (p *Provider) path() string { return filepath.Join(p.dir, fileName) }

func (p *Provider) load() error {
	if p.dir == "" { // no data directory (in memory use, tests): nothing is persisted and nothing is written to the working directory
		return nil
	}
	st, err := os.Stat(p.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Size() > maxFileBytes {
		return errors.New("scheduler clock file too large")
	}
	b, err := os.ReadFile(p.path())
	if err != nil {
		return err
	}
	var d fileDoc
	if err := json.Unmarshal(b, &d); err != nil {
		p.log.Error("scheduler clock file unreadable; the core will sync it again", "err", err)
		return nil // the clock is rebuilt by the startup reconcile; it holds nothing that cannot be derived
	}
	if len(d.Jobs) > maxTenants {
		p.log.Error("scheduler clock file has too many tenants; the core will sync it again")
		return nil
	}
	for tn, m := range d.Jobs {
		n := 0
		for id, j := range m {
			if n++; n > maxEntries {
				delete(m, id)
				continue
			}
			cs, reason := compile(j.Schedules)
			if reason != "" {
				delete(m, id)
				continue
			}
			j.comp = cs
		}
		if len(m) > 0 {
			p.jobs[tn] = m
		}
	}
	return nil
}

func (p *Provider) saveLocked() error {
	if p.dir == "" {
		return nil
	}
	b, err := json.Marshal(fileDoc{V: 1, Jobs: p.jobs})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(p.dir, fileName+".*")
	if err != nil {
		return err
	}
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), p.path()); err != nil {
		return err
	}
	if d, err := os.Open(p.dir); err == nil { // the rename itself must survive a crash
		_ = d.Sync()
		d.Close()
	}
	return nil
}
