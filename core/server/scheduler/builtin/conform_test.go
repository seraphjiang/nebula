package builtin

import (
	"context"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/scheduler/schedtest"
)

func TestConformance(t *testing.T) {
	schedtest.Conform(t, func(t *testing.T, start time.Time) schedtest.Driver {
		c := &clock{t: start}
		p, err := New(t.TempDir(), c.now, nil)
		if err != nil {
			t.Fatal(err)
		}
		return schedtest.Driver{Provider: p, Advance: func(ctx context.Context, to time.Time) {
			c.mu.Lock()
			c.t = to
			c.mu.Unlock()
			p.Poll(ctx)
			p.Flush()
		}}
	})
}
