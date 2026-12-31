package builtin_test

import (
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/query"
	"nebula.dev/nebula/core/server/query/builtin"
)

func TestRegisterAddsPPLPromQLAndSQLToAnyRegistry(t *testing.T) {
	r := query.NewRegistry()
	if len(r.IDs()) != 0 {
		t.Fatal("a new registry holds no grammar")
	}
	if err := builtin.Register(r); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.IDs(), ","); got != "ppl,promql,sql" {
		t.Fatalf("languages: %s", got)
	}
}

func TestRegisterTwiceFailsAndAddsNothingMore(t *testing.T) {
	r := query.NewRegistry()
	if err := builtin.Register(r); err != nil {
		t.Fatal(err)
	}
	if err := builtin.Register(r); err == nil {
		t.Fatal("a second Register must fail, not panic")
	}
	// A registry that already holds one of the ids gets none of the others.
	r2 := query.NewRegistry()
	r2.Register(builtin.Languages()[2])
	if err := builtin.Register(r2); err == nil || len(r2.IDs()) != 1 {
		t.Fatalf("partial registration: err=%v ids=%v", err, r2.IDs())
	}
}

func TestRegisterDefaultIsIdempotent(t *testing.T) {
	builtin.RegisterDefault()
	builtin.RegisterDefault()
	if got := strings.Join(query.Default.IDs(), ","); got != "ppl,promql,sql" {
		t.Fatalf("languages: %s", got)
	}
}

func TestOnlyPPLAppliesATimeField(t *testing.T) {
	for _, l := range builtin.Languages() {
		_, ok := l.(query.TimeFilterer)
		if ok != (l.ID() == "ppl") {
			t.Errorf("%s: TimeFilterer=%v", l.ID(), ok)
		}
	}
}
