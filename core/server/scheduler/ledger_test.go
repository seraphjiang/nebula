package scheduler

import (
	"context"
	"sync"
)

// ledger counts the effects of a kind by run key: calling twice with the same key is one effect (a kind that is idempotent by its run key),
// and calls counts how often the handler body ran at all.
type ledger struct {
	mu      sync.Mutex
	effects map[string]int
	calls   map[string]int
}

func newLedger() *ledger { return &ledger{effects: map[string]int{}, calls: map[string]int{}} }

func (l *ledger) handler(block <-chan struct{}) Handler {
	return HandlerFunc(func(ctx context.Context, _ *Job, r *Run) (any, error) {
		l.mu.Lock()
		l.calls[r.RunKey]++
		l.effects[r.RunKey] = 1
		l.mu.Unlock()
		if block != nil {
			select {
			case <-block:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return map[string]any{"ok": true}, nil
	})
}
func (l *ledger) totalCalls() (n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.calls {
		n += c
	}
	return
}
func (l *ledger) totalEffects() (n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.effects {
		n += c
	}
	return
}

// runsOf lists the runs of a job as the person who owns it sees them.
func (e *env) runsOf(ctx context.Context, jobID string) []*Run {
	e.t.Helper()
	rs, _, err := e.s.ListRuns(ctx, jobID, "", 500)
	if err != nil {
		e.t.Fatal(err)
	}
	return rs
}

func count(rs []*Run, state string) (n int) {
	for _, r := range rs {
		if r.State == state {
			n++
		}
	}
	return
}
