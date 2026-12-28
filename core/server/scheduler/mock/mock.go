// Package mock is a scheduler provider for tests (X35.5a). It owns a clock that only moves when the test says so and delivers triggers the way
// a real provider fails: late, early, twice, out of order, or not at all. It is the target of the conformance kit (package schedtest) and of
// tests of the core that need a misbehaving clock.
package mock

import (
	"context"
	"sort"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/scheduler"
)

// ID is the provider id.
const ID = "mock"

// Script says how the next deliveries go wrong. The zero value is a well behaved provider.
type Script struct {
	// Duplicate delivers each occurrence twice.
	Duplicate bool
	// Reverse delivers the occurrences of one Advance newest first.
	Reverse bool
	// DropEvery drops every n-th occurrence (0: none).
	DropEvery int
	// Early delivers an occurrence this long before its time (the clock of the provider runs ahead).
	Early time.Duration
}

// Firing is one delivery and what the core answered.
type Firing struct {
	Tenant, Job string
	At          time.Time
	Result      *scheduler.TriggerResult
	Err         error
}

type watched struct {
	entry scheduler.Entry
	cs    []*scheduler.Compiled
	last  time.Time // everything up to here was delivered or dropped
}

// Provider is the mock clock.
type Provider struct {
	mu     sync.Mutex
	host   scheduler.Host
	now    time.Time
	script Script
	set    map[string]map[string]*watched
	fired  []Firing
	syncs  int
	n      int
	closed bool
}

// New returns a provider whose clock starts at now.
func New(now time.Time) *Provider {
	return &Provider{now: now, set: map[string]map[string]*watched{}}
}

func (p *Provider) ID() string { return ID }

func (p *Provider) Capabilities() scheduler.Capabilities {
	return scheduler.Capabilities{Types: []string{scheduler.TypeCron, scheduler.TypeInterval, scheduler.TypeOnce}, MinIntervalSec: 60, TZ: true, MaxJobs: 1000}
}

func (p *Provider) Attach(h scheduler.Host) { p.mu.Lock(); p.host = h; p.mu.Unlock() }

func (p *Provider) Health(context.Context, string) scheduler.Health {
	return scheduler.Health{State: scheduler.HealthOK, At: p.Now()}
}

func (p *Provider) Close(context.Context) error {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	return nil
}

// Now is the clock of the provider.
func (p *Provider) Now() time.Time { p.mu.Lock(); defer p.mu.Unlock(); return p.now }

// SetScript changes how deliveries go from now on.
func (p *Provider) SetScript(s Script) { p.mu.Lock(); p.script = s; p.mu.Unlock() }

// Syncs is the number of Sync calls.
func (p *Provider) Syncs() int { p.mu.Lock(); defer p.mu.Unlock(); return p.syncs }

// Jobs is the number of jobs the provider watches for a tenant.
func (p *Provider) Jobs(tenant string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.set[tenant])
}

// Fired is a copy of every delivery so far.
func (p *Provider) Fired() []Firing {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Firing(nil), p.fired...)
}

// Crash forgets everything it was told (a provider that restarted empty). The next Sync restores it.
func (p *Provider) Crash() { p.mu.Lock(); p.set = map[string]map[string]*watched{}; p.mu.Unlock() }

// Sync replaces the watched set of a tenant. Unchanged entries keep their position in time; unsupported ones are refused with a reason.
func (p *Provider) Sync(_ context.Context, tenant string, desired []scheduler.Entry) ([]scheduler.EntryResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.syncs++
	old := p.set[tenant]
	next := map[string]*watched{}
	res := make([]scheduler.EntryResult, 0, len(desired))
	for _, d := range desired {
		var cs []*scheduler.Compiled
		bad := ""
		for _, s := range d.Schedules {
			c, err := scheduler.Compile(s)
			if err != nil {
				bad = "unsupported_schedule"
				break
			}
			cs = append(cs, c)
		}
		if bad != "" {
			res = append(res, scheduler.EntryResult{JobID: d.JobID, Reason: bad})
			continue
		}
		w := &watched{entry: d, cs: cs, last: p.now}
		if o, ok := old[d.JobID]; ok && o.entry.Version == d.Version {
			w.last = o.last
		}
		next[d.JobID] = w
		res = append(res, scheduler.EntryResult{JobID: d.JobID, Accepted: true})
	}
	p.set[tenant] = next
	return res, nil
}

type due struct {
	tenant, job string
	at          time.Time
}

// Advance moves the clock to to and delivers what became due, as the script says. It returns the deliveries it made.
func (p *Provider) Advance(ctx context.Context, to time.Time) []Firing {
	p.mu.Lock()
	if to.After(p.now) {
		p.now = to
	}
	host, sc := p.host, p.script
	horizon := p.now.Add(sc.Early)
	var ds []due
	for tn, m := range p.set {
		for id, w := range m {
			var all []time.Time
			for _, c := range w.cs {
				t := w.last
				for len(all) < 1000 {
					n, ok := c.Next(t)
					if !ok || n.After(horizon) {
						break
					}
					all = append(all, n)
					t = n
				}
			}
			sort.Slice(all, func(i, j int) bool { return all[i].Before(all[j]) })
			for _, at := range all {
				if !w.entry.NotBefore.IsZero() && at.Before(w.entry.NotBefore) || !w.entry.NotAfter.IsZero() && at.After(w.entry.NotAfter) {
					continue
				}
				p.n++
				if sc.DropEvery > 0 && p.n%sc.DropEvery == 0 {
					continue
				}
				ds = append(ds, due{tn, id, at})
				if sc.Duplicate {
					ds = append(ds, due{tn, id, at})
				}
			}
			if len(all) > 0 {
				w.last = all[len(all)-1]
			}
		}
	}
	p.mu.Unlock()
	sort.SliceStable(ds, func(i, j int) bool {
		if sc.Reverse {
			return ds[i].at.After(ds[j].at)
		}
		return ds[i].at.Before(ds[j].at)
	})
	var out []Firing
	if host == nil {
		return nil
	}
	for _, d := range ds {
		res, err := host.Fire(ctx, d.tenant, d.job, d.at)
		out = append(out, Firing{Tenant: d.tenant, Job: d.job, At: d.at, Result: res, Err: err})
	}
	p.mu.Lock()
	p.fired = append(p.fired, out...)
	p.mu.Unlock()
	return out
}
