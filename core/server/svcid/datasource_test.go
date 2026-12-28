package svcid

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"slices"
	"testing"

	"nebula.dev/nebula/core/server/tenant"
)

// SID-1 (S-098, R72-08): the empty set is never nil and never means unrestricted.
func TestDatasourceSetNeverNil(t *testing.T) {
	var zero DatasourceSet
	if zero.Slice() == nil || len(zero.Slice()) != 0 || !zero.IsEmpty() {
		t.Fatalf("zero value: %#v", zero.Slice())
	}
	if NoDatasources().Slice() == nil {
		t.Fatal("NoDatasources is nil")
	}
	if got := AllDatasources().Slice(); !slices.Equal(got, []string{"*"}) {
		t.Fatalf("all: %v", got)
	}
	b, _ := json.Marshal(zero)
	if string(b) != "[]" {
		t.Fatalf("empty set marshals as %s, must be []", b)
	}
	// a nil or missing list is an error, [] is the empty set
	if _, err := ParseDatasources(nil); !errors.Is(err, ErrNilDatasources) {
		t.Fatalf("nil: %v", err)
	}
	e := []string{}
	if d, err := ParseDatasources(&e); err != nil || !d.IsEmpty() {
		t.Fatalf("empty: %v %v", d, err)
	}
	// stored form: null and broken JSON are refused (the record rejects null)
	for _, raw := range []string{"null", "", "{}", `"*"`, `[1]`} {
		if _, err := parseStored(raw); err == nil {
			t.Errorf("stored %q accepted", raw)
		}
	}
	if d, err := parseStored(`["a","b"]`); err != nil || !d.Has("a") || d.Has("c") {
		t.Fatalf("stored list: %v %v", d, err)
	}
	if _, err := NewDatasourceSet("bad id"); err == nil {
		t.Fatal("a bad id was accepted")
	}
}

func TestDatasourceIntersectionTable(t *testing.T) {
	set := func(ids ...string) DatasourceSet {
		d, err := NewDatasourceSet(ids...)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	for _, c := range []struct {
		name string
		a, b DatasourceSet
		want []string
	}{
		{"empty and all", set(), set("*"), []string{}},
		{"all and empty", set("*"), set(), []string{}},
		{"empty and empty", set(), set(), []string{}},
		{"all and all", set("*"), set("*"), []string{"*"}},
		{"all and list", set("*"), set("p", "q"), []string{"p", "q"}},
		{"list and list", set("p", "q"), set("q", "r"), []string{"q"}},
		{"disjoint is empty, not nil and not all", set("p"), set("q"), []string{}},
		{"zero value", DatasourceSet{}, set("p"), []string{}},
		{"star among ids is all", set("p", "*"), set("q"), []string{"q"}},
	} {
		for _, got := range []DatasourceSet{c.a.Intersect(c.b), c.b.Intersect(c.a)} {
			s := got.Slice()
			if s == nil {
				t.Errorf("%s: nil slice", c.name)
			}
			if !slices.Equal(s, c.want) {
				t.Errorf("%s: got %v want %v", c.name, s, c.want)
			}
		}
	}
	// the principal built from an empty intersection is an allowlist of nothing: it may use no data source
	x := &Identity{ID: "si_x", Tenant: "A", Name: "n"}
	p, err := buildPrincipal(x, []string{"read"}, set("p").Intersect(set("q")), "run1")
	if err != nil || p.Datasources == nil || len(p.Datasources) != 0 {
		t.Fatalf("principal: %#v %v", p.Datasources, err)
	}
	if p.MayUseDatasource("p") || p.MayUseDatasource("q") || p.MayUseDatasource("anything") {
		t.Fatal("an empty allowlist allowed a data source")
	}
	// ... while the nil slice the type exists to prevent would have allowed everything
	if !(tenant.Principal{Datasources: nil}).MayUseDatasource("p") {
		t.Fatal("assumption of the design changed: nil means unrestricted")
	}
}

// property: the intersection is a subset of both inputs, never nil, whatever the inputs are
func TestDatasourceIntersectionProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	pool := []string{"a", "b", "c", "d", "*"}
	gen := func() DatasourceSet {
		var ids []string
		for _, p := range pool {
			if rng.IntN(3) == 0 {
				ids = append(ids, p)
			}
		}
		d, _ := NewDatasourceSet(ids...)
		return d
	}
	for i := 0; i < 2000; i++ {
		a, b := gen(), gen()
		r := a.Intersect(b)
		if r.Slice() == nil {
			t.Fatal("nil result")
		}
		if !r.SubsetOf(a) || !r.SubsetOf(b) {
			t.Fatalf("%v ∩ %v = %v is not inside both", a.Slice(), b.Slice(), r.Slice())
		}
		if !a.Intersect(b).SubsetOf(b.Intersect(a)) || !b.Intersect(a).SubsetOf(a.Intersect(b)) {
			t.Fatalf("not commutative: %v %v", a.Slice(), b.Slice())
		}
		if a.IsEmpty() && !r.IsEmpty() {
			t.Fatal("an empty input produced a non empty result")
		}
		for _, id := range []string{"a", "b", "c", "d", "zz"} {
			if r.Has(id) && !(a.Has(id) && b.Has(id)) {
				t.Fatalf("result allows %s but an input does not", id)
			}
		}
	}
}

// the column check refuses a null list at the database too
func TestDatabaseRefusesNullDatasources(t *testing.T) {
	d, err := openDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	_, err = d.Exec(`INSERT INTO si_identity(tenant,id,name,purpose,purpose_kind,owner,scopes,datasources,state,expires_at,last_reviewed_at,review_due_at,created_by,level,created_at,updated_at)
		VALUES('A','si_1','n','p','report','o','[]','null','active',1,1,1,'o','open',1,1)`)
	if err == nil {
		t.Fatal("a null datasource list was stored")
	}
}
