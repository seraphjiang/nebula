//go:build schedulerfault

package scheduler

import (
	"context"
	"sync"
	"testing"
	"time"
)

// The harness of the chaos suite CH-S1 to CH-S12 (SCHEDULER 13, X35.2e). Run with:
//   go test -race -tags schedulerfault ./core/server/scheduler
// It adds to the ordinary env: a restart on the same data directory (what a kill and start leaves), the fault points of fault_on.go, an effect
// ledger keyed by run key (what a kind's own idempotency does), and a fake provider that can crash and come back empty.

// restart stops the service the way a kill leaves it as far as the database goes (nothing more is written by the stopped one) and opens a new one on the
// same directory and options: recoverRuns runs as it does at start.
func (e *env) restart() {
	e.t.Helper()
	ClearFaults()
	_ = e.s.Close()
	s, err := Open(e.dir, e.opts)
	if err != nil {
		e.t.Fatalf("restart: %v", err)
	}
	s.holdFor = time.Millisecond
	e.s = s
	e.t.Cleanup(func() { _ = s.Close() })
}

// dieAt makes the point answer "the process died here" once; the code that sees it stops at once.
func dieAt(point string) {
	var once sync.Once
	SetFault(point, func() error {
		var err error
		once.Do(func() { err = ErrFaultDie })
		return err
	})
}

// chaosProvider is a clock that remembers what it was synced with and can lose it (a crash).
type chaosProvider struct {
	mu    sync.Mutex
	id    string
	set   map[string]map[string]Entry // tenant -> job -> entry
	syncs int
	host  Host
}

func newChaosProvider(id string) *chaosProvider {
	return &chaosProvider{id: id, set: map[string]map[string]Entry{}}
}
func (p *chaosProvider) ID() string { return p.id }
func (p *chaosProvider) Capabilities() Capabilities {
	return Capabilities{Types: []string{TypeCron, TypeInterval, TypeOnce}, MinIntervalSec: 60, TZ: true, MaxJobs: 1000}
}
func (p *chaosProvider) Attach(h Host) { p.mu.Lock(); p.host = h; p.mu.Unlock() }
func (p *chaosProvider) Sync(_ context.Context, tn string, desired []Entry) ([]EntryResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.syncs++
	m := map[string]Entry{}
	res := make([]EntryResult, 0, len(desired))
	for _, d := range desired {
		m[d.JobID] = d
		res = append(res, EntryResult{JobID: d.JobID, Accepted: true})
	}
	p.set[tn] = m
	return res, nil
}
func (p *chaosProvider) Health(context.Context, string) Health { return Health{State: HealthOK} }
func (p *chaosProvider) Close(context.Context) error           { return nil }
func (p *chaosProvider) jobs(tn string) int                    { p.mu.Lock(); defer p.mu.Unlock(); return len(p.set[tn]) }
func (p *chaosProvider) crash()                                { p.mu.Lock(); p.set = map[string]map[string]Entry{}; p.mu.Unlock() }

var _ = testing.Short
