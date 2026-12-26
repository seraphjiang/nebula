package flags

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/tenant"
)

func newSvc(t *testing.T, env map[string]string) (*Service, *config.Config) {
	t.Helper()
	reg := config.NewRegistry()
	Register(reg)
	cfg, err := config.Load(config.Options{Registry: reg, Env: func(k string) string { return env[k] }})
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(t.TempDir(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, cfg
}

func who(tn, user string, roles ...string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: user, Roles: roles, Scopes: []string{"admin"}})
}

func pct(f float64) *float64 { return &f }

func TestBooleanDefaultsAndUnknown(t *testing.T) {
	s, _ := newSvc(t, nil)
	s.Declare(Def{Key: "core.search", Kind: Boolean}, Def{Key: "core.new-nav", Kind: Boolean, Default: On})
	ctx := who("t1", "u1")
	if s.Enabled(ctx, "core.search") || !s.Enabled(ctx, "core.new-nav") {
		t.Error("boolean defaults")
	}
	if r := s.Evaluate(ctx, "nope"); r.Enabled || r.Reason != "unknown" || r.Known {
		t.Errorf("unknown flag: %+v", r)
	}
	if !s.Enabled(context.Background(), "core.new-nav") {
		t.Error("evaluation without a principal must work with code defaults")
	}
}

func TestConfigChangesCodeDefaultAndKillSwitch(t *testing.T) {
	s, _ := newSvc(t, map[string]string{"NEBULA_FLAGS_DEFAULTS": "core.search=on,core.beta=off", "NEBULA_FLAGS_KILL": "core.new-nav"})
	s.Declare(Def{Key: "core.search", Kind: Boolean}, Def{Key: "core.beta", Kind: Boolean, Default: On}, Def{Key: "core.new-nav", Kind: Boolean, Default: On})
	ctx := who("t", "u")
	if !s.Enabled(ctx, "core.search") || s.Enabled(ctx, "core.beta") {
		t.Error("flags.defaults must change the default of code declared flags")
	}
	if r := s.Evaluate(ctx, "core.new-nav"); r.Enabled || r.Reason != "kill-switch" {
		t.Errorf("flags.kill: %+v", r)
	}
}

func TestMasterSwitchServesDefaultsIgnoringRules(t *testing.T) {
	s, cfg := newSvc(t, map[string]string{
		"NEBULA_FLAGS_GLOBAL": `[{"key":"g.x","kind":"boolean","default":"off","rules":[{"users":["u"],"serve":"on"}]}]`})
	if !s.Enabled(who("t", "u"), "g.x") {
		t.Fatal("rule should serve on")
	}
	_ = cfg
	s2, _ := newSvc(t, map[string]string{"NEBULA_FLAGS_ENABLED": "false",
		"NEBULA_FLAGS_GLOBAL": `[{"key":"g.x","kind":"boolean","default":"off","rules":[{"users":["u"],"serve":"on"}]}]`})
	if r := s2.Evaluate(who("t", "u"), "g.x"); r.Enabled || r.Reason != "flags-disabled" {
		t.Errorf("master switch: %+v", r)
	}
}

func TestRuleTargetingFirstMatchWins(t *testing.T) {
	d := Def{Key: "k", Kind: Variant, Variants: []string{"a", "b", "c"}, Default: "a", Rules: []Rule{
		{Users: []string{"vip"}, Serve: "c"},
		{Tenants: []string{"acme"}, Roles: []string{"admin"}, Serve: "b"},
		{Tenants: []string{"acme"}, Serve: "a"},
	}}.Normalize()
	if p := d.Validate(); len(p) > 0 {
		t.Fatal(p)
	}
	cases := []struct {
		sub    Subject
		want   string
		reason string
	}{
		{Subject{"acme", "vip", nil}, "c", "rule[0]"},
		{Subject{"acme", "x", []string{"admin"}}, "b", "rule[1]"},
		{Subject{"acme", "x", []string{"viewer"}}, "a", "rule[2]"},
		{Subject{"other", "x", []string{"admin"}}, "a", "default"}, // admin role alone does not match: tenant selector too
		{Subject{"other", "vip", nil}, "c", "rule[0]"},
	}
	for i, c := range cases {
		r := evaluate(d, c.sub, "")
		if r.Variant != c.want || r.Reason != c.reason {
			t.Errorf("case %d: %+v, want %s %s", i, r, c.want, c.reason)
		}
	}
}

func TestPercentageRolloutIsStableMonotonicAndRoughlyUniform(t *testing.T) {
	const n = 20000
	in := func(pc float64, key string, i int) bool {
		d := Def{Key: key, Kind: Boolean, Rules: []Rule{{Percent: pct(pc), Serve: On}}}.Normalize()
		return evaluate(d, Subject{"t", fmt.Sprintf("user-%d", i), nil}, "").Enabled
	}
	for _, p := range []float64{10, 50, 90} {
		c := 0
		for i := 0; i < n; i++ {
			if in(p, "roll", i) {
				c++
			}
		}
		if got := float64(c) / n * 100; got < p-2 || got > p+2 {
			t.Errorf("%.0f%% rollout served %.2f%%", p, got)
		}
	}
	diff := 0
	for i := 0; i < 2000; i++ {
		a, b := in(10, "roll", i), in(30, "roll", i)
		if a && !b {
			t.Fatal("raising the percentage removed a subject: rollout is not monotonic")
		}
		if in(10, "roll", i) != a {
			t.Fatal("not stable")
		}
		if in(30, "other", i) != b {
			diff++
		}
	}
	if diff == 0 {
		t.Error("buckets must be independent between flags")
	}
	if in(0, "roll", 1) {
		t.Error("0% must serve nobody")
	}
	all := true
	for i := 0; i < 500; i++ {
		all = all && in(100, "roll", i)
	}
	if !all {
		t.Error("100% must serve everybody")
	}
	// Tenant bucketing: every user of a tenant lands on the same side.
	d := Def{Key: "bt", Kind: Boolean, Rules: []Rule{{Percent: pct(50), By: "tenant", Serve: On}}}.Normalize()
	for tn := 0; tn < 30; tn++ {
		first := evaluate(d, Subject{fmt.Sprint("t", tn), "u0", nil}, "").Enabled
		for u := 1; u < 5; u++ {
			if evaluate(d, Subject{fmt.Sprint("t", tn), fmt.Sprint("u", u), nil}, "").Enabled != first {
				t.Fatalf("tenant %d split across users", tn)
			}
		}
	}
}

func TestKillSwitchOnDefinition(t *testing.T) {
	d := Def{Key: "k", Kind: Variant, Variants: []string{"old", "new"}, Default: "old", Kill: true, KillVariant: "old",
		Rules: []Rule{{Serve: "new"}}}.Normalize()
	if r := evaluate(d, Subject{}, ""); r.Variant != "old" || r.Reason != "kill-switch" {
		t.Errorf("%+v", r)
	}
	d.Kill = false
	if r := evaluate(d, Subject{}, ""); r.Variant != "new" {
		t.Errorf("%+v", r)
	}
}

func TestValidation(t *testing.T) {
	bad := map[string]Def{
		"bad key":         {Key: "Bad Key", Kind: Boolean},
		"no kind":         {Key: "a", Kind: "x"},
		"one variant":     {Key: "a", Kind: Variant, Variants: []string{"x"}, Default: "x"},
		"default missing": {Key: "a", Kind: Variant, Variants: []string{"x", "y"}, Default: "z"},
		"dup variant":     {Key: "a", Kind: Variant, Variants: []string{"x", "x"}, Default: "x"},
		"bool variants":   {Key: "a", Kind: Boolean, Variants: []string{"p", "q"}},
		"serve missing":   {Key: "a", Kind: Boolean, Rules: []Rule{{Serve: "maybe"}}},
		"percent":         {Key: "a", Kind: Boolean, Rules: []Rule{{Serve: On, Percent: pct(101)}}},
		"by":              {Key: "a", Kind: Boolean, Rules: []Rule{{Serve: On, By: "ip"}}},
	}
	for name, d := range bad {
		if len(d.Validate()) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	if p := (Def{Key: "ok", Kind: Boolean, Default: On}).Validate(); len(p) != 0 {
		t.Errorf("valid def rejected: %v", p)
	}
	// Bad global definitions fail configuration validation with a clear error.
	reg := config.NewRegistry()
	Register(reg)
	_, err := config.Load(config.Options{Registry: reg, Env: func(k string) string {
		if k == "NEBULA_FLAGS_GLOBAL" {
			return `[{"key":"a","kind":"variant","variants":["x"],"default":"q"}]`
		}
		return ""
	}})
	if err == nil || !strings.Contains(err.Error(), "flags.global") || !strings.Contains(err.Error(), "at least two variants") {
		t.Errorf("config validation: %v", err)
	}
	_, err = config.Load(config.Options{Registry: reg, Env: func(k string) string {
		if k == "NEBULA_FLAGS_GLOBAL" {
			return `[{"key":"a","kind":"boolean","typo":1}]`
		}
		return ""
	}})
	if err == nil {
		t.Error("unknown field in a flag definition must be rejected")
	}
}

func TestTenantDefinitionsAreIsolatedAndOverrideGlobalAndCode(t *testing.T) {
	s, _ := newSvc(t, map[string]string{"NEBULA_FLAGS_GLOBAL": `[{"key":"g.on-for-acme","kind":"boolean","rules":[{"tenants":["acme"],"serve":"on"}]}]`})
	s.Declare(Def{Key: "c.feat", Kind: Boolean})
	acme, other := who("acme", "a", "admin"), who("other", "o", "admin")
	if !s.Enabled(acme, "g.on-for-acme") || s.Enabled(other, "g.on-for-acme") {
		t.Fatal("platform rule targeting a tenant")
	}
	if _, err := s.Upsert(acme, Def{Key: "c.feat", Kind: Boolean, Default: On}, false); err != nil {
		t.Fatal(err)
	}
	if !s.Enabled(acme, "c.feat") || s.Enabled(other, "c.feat") {
		t.Fatal("a tenant definition must apply to that tenant only")
	}
	// tenant def beats the platform def
	if _, err := s.Upsert(acme, Def{Key: "g.on-for-acme", Kind: Boolean}, false); err != nil {
		t.Fatal(err)
	}
	if s.Enabled(acme, "g.on-for-acme") {
		t.Error("tenant definition must take precedence over the platform one")
	}
	infos, _ := s.List(other)
	for _, i := range infos {
		if i.Source == SourceTenant {
			t.Errorf("tenant other sees a tenant definition: %+v", i)
		}
	}
	ok, err := s.Delete(other, "c.feat")
	if err != nil || ok {
		t.Errorf("other tenant must not delete acme's definition: %v %v", ok, err)
	}
	if ok, _ := s.Delete(acme, "c.feat"); !ok || s.Enabled(acme, "c.feat") {
		t.Error("delete restores the code default")
	}
	// dry run stores nothing
	if _, err := s.Upsert(acme, Def{Key: "c.feat", Kind: Boolean, Default: On}, true); err != nil || s.Enabled(acme, "c.feat") {
		t.Error("dry run stored the flag")
	}
	var inv *InvalidError
	if _, err := s.Upsert(acme, Def{Key: "x", Kind: "nope"}, false); !errors.As(err, &inv) {
		t.Errorf("want InvalidError: %v", err)
	}
	if _, err := s.Upsert(context.Background(), Def{Key: "x", Kind: Boolean}, false); !errors.Is(err, tenant.ErrNoTenant) {
		t.Errorf("no tenant: %v", err)
	}
}

func TestHotReloadOfGlobalDefinitions(t *testing.T) {
	reg := config.NewRegistry()
	Register(reg)
	val := `[{"key":"h","kind":"boolean"}]`
	cfg, err := config.Load(config.Options{Registry: reg, Env: func(k string) string {
		if k == "NEBULA_FLAGS_GLOBAL" {
			return val
		}
		return ""
	}})
	if err != nil {
		t.Fatal(err)
	}
	s, _ := Open("", cfg, nil)
	defer s.Close()
	if s.Enabled(who("t", "u"), "h") {
		t.Fatal("off at start")
	}
	val = `[{"key":"h","kind":"boolean","default":"on"}]`
	res, err := cfg.Reload()
	if err != nil || len(res.Applied) != 1 || res.Applied[0] != KeyGlobal {
		t.Fatalf("%+v %v", res, err)
	}
	if !s.Enabled(who("t", "u"), "h") {
		t.Error("flag change must apply without restart")
	}
}

type rec struct{ ev []config.AuditEvent }

func (r *rec) Record(_ context.Context, e config.AuditEvent) { r.ev = append(r.ev, e) }

func TestAuditAndNamespace(t *testing.T) {
	reg := config.NewRegistry()
	Register(reg)
	cfg, _ := config.Load(config.Options{Registry: reg, Env: func(string) string { return "" }})
	a := &rec{}
	s, _ := Open("", cfg, a)
	defer s.Close()
	ctx := who("t", "alice", "admin")
	s.Upsert(ctx, Def{Key: "x", Kind: Boolean}, false)
	s.Upsert(ctx, Def{Key: "x", Kind: Boolean, Default: On}, true) // dry run: no event
	s.Delete(ctx, "x")
	if len(a.ev) != 2 || a.ev[0].Action != "flag.upsert" || a.ev[0].User != "alice" || a.ev[1].Action != "flag.delete" {
		t.Errorf("audit events: %+v", a.ev)
	}
	ns := s.Namespace("acme.ext")
	ns.Declare(Def{Key: "acme.ext.panel", Kind: Boolean, Default: On})
	if !ns.Enabled(ctx, "panel") || !ns.Enabled(ctx, "acme.ext.panel") {
		t.Error("namespace read")
	}
	defer func() {
		if recover() == nil {
			t.Error("declaring outside the namespace must panic")
		}
	}()
	ns.Declare(Def{Key: "core.steal", Kind: Boolean})
}

// OpenAPI conformance (found by the vanilla suite): the list is a JSON array even when no flag is declared.
func TestListWithNoFlagsIsAnEmptyArrayNotNull(t *testing.T) {
	s, _ := newSvc(t, nil)
	items, err := s.List(who("t1", "u1", "admin"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"items": items})
	if string(b) != `{"items":[]}` {
		t.Errorf("got %s", b)
	}
}
