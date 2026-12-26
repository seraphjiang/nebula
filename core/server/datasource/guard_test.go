package datasource

import (
	"context"
	"errors"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
)

func guardAt(l GuardLimits, now *time.Time) *Guard {
	g := NewGuard(func(context.Context) GuardLimits { return l })
	g.now = func() time.Time { return *now }
	return g
}

func code(err error) (string, time.Duration) {
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return ae.Code, ae.RetryAfter
	}
	return "", 0
}

func TestGuardTenantRateRefillsAndIsPerTenant(t *testing.T) {
	now := time.Unix(1000, 0)
	g := guardAt(GuardLimits{TenantPerMinute: 60}, &now)
	for i := 0; i < 60; i++ {
		rel, err := g.Admit(context.Background(), "A", "", 1)
		if err != nil {
			t.Fatalf("query %d refused: %v", i, err)
		}
		rel()
	}
	_, err := g.Admit(context.Background(), "A", "", 1)
	if c, ra := code(err); c != "rate_limited" || ra < time.Second {
		t.Fatalf("want rate_limited with Retry-After, got %v %v", c, ra)
	}
	if _, err := g.Admit(context.Background(), "B", "", 1); err != nil {
		t.Fatalf("tenant B must have its own budget: %v", err)
	}
	now = now.Add(2 * time.Second) // 60/min = 1 per second
	if _, err := g.Admit(context.Background(), "A", "", 1); err != nil {
		t.Fatalf("budget did not refill: %v", err)
	}
}

func TestGuardPerTokenRateDoesNotStarveOtherTokens(t *testing.T) {
	now := time.Unix(1000, 0)
	g := guardAt(GuardLimits{TokenPerMinute: 2, TenantPerMinute: 100}, &now)
	for i := 0; i < 2; i++ {
		rel, err := g.Admit(context.Background(), "A", "tok1", 1)
		if err != nil {
			t.Fatal(err)
		}
		rel()
	}
	if _, err := g.Admit(context.Background(), "A", "tok1", 1); err == nil {
		t.Fatal("third query of a 2/min token admitted")
	}
	if _, err := g.Admit(context.Background(), "A", "tok2", 1); err != nil {
		t.Fatalf("another token in the same tenant must be unaffected: %v", err)
	}
}

func TestGuardConcurrentCapReleasesOnce(t *testing.T) {
	now := time.Unix(1000, 0)
	g := guardAt(GuardLimits{MaxConcurrent: 2}, &now)
	r1, _ := g.Admit(context.Background(), "A", "", 1)
	r2, err := g.Admit(context.Background(), "A", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Admit(context.Background(), "A", "", 1); err == nil {
		t.Fatal("third concurrent query admitted")
	}
	if _, err := g.Admit(context.Background(), "B", "", 1); err != nil {
		t.Fatal("other tenant blocked by A's concurrency")
	}
	r1()
	r1() // double release must not free a second slot
	if _, err := g.Admit(context.Background(), "A", "", 1); err != nil {
		t.Fatalf("slot not freed: %v", err)
	}
	if _, err := g.Admit(context.Background(), "A", "", 1); err == nil {
		t.Fatal("double release freed an extra slot")
	}
	r2()
}

func TestGuardCostBudgetAndOversizedQuery(t *testing.T) {
	now := time.Unix(1000, 0)
	g := guardAt(GuardLimits{TenantCostPerMinute: 10, MaxQueryCost: 8, TenantPerMinute: 1000}, &now)
	if _, err := g.Admit(context.Background(), "A", "", 9); err == nil {
		t.Fatal("over-sized query admitted")
	} else if c, _ := code(err); c != "query_too_expensive" {
		t.Fatalf("code = %s", c)
	}
	if _, err := g.Admit(context.Background(), "A", "", 6); err != nil {
		t.Fatal(err)
	}
	_, err := g.Admit(context.Background(), "A", "", 6)
	if c, ra := code(err); c != "rate_limited" || ra < time.Second {
		t.Fatalf("cost budget: %v %v", c, ra)
	}
	// the refused query must not have consumed the query-rate budget
	if g.tenants["A"].queries.level < 998 {
		t.Fatalf("refused query consumed rate budget: %v", g.tenants["A"].queries.level)
	}
}

func TestGuardLimitsAreLive(t *testing.T) {
	now := time.Unix(1000, 0)
	l := GuardLimits{}
	g := NewGuard(func(context.Context) GuardLimits { return l })
	g.now = func() time.Time { return now }
	for i := 0; i < 10; i++ {
		if _, err := g.Admit(context.Background(), "A", "", 1); err != nil {
			t.Fatal("zero limits must not limit")
		}
	}
	l = GuardLimits{MaxConcurrent: 1}
	if _, err := g.Admit(context.Background(), "A", "", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Admit(context.Background(), "A", "", 1); err == nil {
		t.Fatal("reloaded limit not applied")
	}
}

func TestEstimateCostGrowsWithRowsAndRange(t *testing.T) {
	t0 := time.Unix(0, 0)
	small := EstimateCost(100, time.Time{}, time.Time{})
	if small != 1 {
		t.Fatalf("small = %d", small)
	}
	if EstimateCost(5000, time.Time{}, time.Time{}) <= small || EstimateCost(100, t0, t0.Add(30*24*time.Hour)) != 31 {
		t.Fatal("cost does not grow with rows and time range")
	}
}
