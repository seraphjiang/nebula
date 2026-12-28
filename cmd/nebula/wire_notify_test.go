package main

import (
	"context"
	"slices"
	"testing"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/notify"
)

// R89-01: the dispatcher, the storm sweep and the signals call the option functions on a context without a principal; the tenant argument
// must decide, or a tenant's system receivers, limits and retry maximum are ignored there.
func TestNotifyOptionsReadTheTenantsConfigOnABackgroundContext(t *testing.T) {
	ts, err := config.OpenTenantStore("")
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	cfg := loadEnv(t, "", nil, ts)
	if _, err := cfg.PatchTenant(principalCtx("A"), config.Patch{Set: map[string]any{
		notify.KeySystemReceivers: []any{"nc_aaaaaaaaaaaaaaaaaaaaaaaaaa"}, notify.KeyRetryMax: 2, notify.KeyStormThreshold: 4}}, false); err != nil {
		t.Fatal(err)
	}
	var o notify.Options
	wireNotifyConfig(cfg, &o)
	bg := context.Background()
	if got := o.SystemReceivers(bg, "A"); !slices.Equal(got, []string{"nc_aaaaaaaaaaaaaaaaaaaaaaaaaa"}) {
		t.Errorf("tenant A system receivers on a background context: %v", got)
	}
	if got := o.SystemReceivers(bg, "B"); len(got) != 0 {
		t.Errorf("tenant B must not see A's receivers: %v", got)
	}
	if l := o.Limits(bg, "A"); l.RetryMax != 2 || l.StormThreshold != 4 {
		t.Errorf("tenant A limits on a background context: %+v", l)
	}
	if l := o.Limits(bg, "B"); l.RetryMax != 5 || l.StormThreshold != 10 {
		t.Errorf("tenant B keeps the defaults: %+v", l)
	}
	// a request context that carries a principal is not replaced
	if got := o.SystemReceivers(principalCtx("A"), "B"); len(got) != 1 {
		t.Errorf("a context with a principal is used as it is: %v", got)
	}
}
