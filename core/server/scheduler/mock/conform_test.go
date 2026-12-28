package mock_test

import (
	"context"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/scheduler/mock"
	"nebula.dev/nebula/core/server/scheduler/schedtest"
)

func TestConformance(t *testing.T) {
	schedtest.Conform(t, func(_ *testing.T, start time.Time) schedtest.Driver {
		p := mock.New(start)
		return schedtest.Driver{Provider: p, Advance: func(ctx context.Context, to time.Time) { p.Advance(ctx, to) }}
	})
}
