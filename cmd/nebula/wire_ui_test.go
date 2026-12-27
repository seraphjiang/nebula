package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/config"
)

func loadEnv(t *testing.T, file string, env map[string]string, ts config.TenantStore) *config.Config {
	t.Helper()
	cfg, err := config.Load(config.Options{Env: func(k string) string { return env[k] }, ReadFile: func(string) ([]byte, error) { return []byte(file), nil },
		Flags: map[string]string{"config": "c.yaml"}})
	if err != nil {
		t.Fatal(err)
	}
	if ts != nil {
		cfg.AttachTenantStore(ts)
	}
	return cfg
}

// Every combination of platform setting, dev, test mode and tenant override. "unset" means the key keeps its default.
func TestAutomationEnabledTable(t *testing.T) {
	ts, err := config.OpenTenantStore("")
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	n := 0
	for _, plat := range []string{"unset", "false", "true"} {
		for _, mode := range []string{"prod", "dev", "testmode"} {
			for _, tn := range []string{"none", "false", "true"} {
				n++
				file, env := "", map[string]string{}
				switch plat {
				case "false":
					file = "ui:\n  automation:\n    enabled: false\n"
				case "true":
					file = "ui:\n  automation:\n    enabled: true\n"
				}
				if mode == "testmode" {
					env["NEBULA_TEST_MODE"] = "1"
				}
				cfg := loadEnv(t, file, env, ts)
				tenantID := fmt.Sprintf("T%d", n)
				if tn != "none" {
					if _, err := cfg.PatchTenant(principalCtx(tenantID), config.Patch{Set: map[string]any{"ui.automation.enabled": tn == "true"}}, false); err != nil && !errors.Is(err, config.ErrLoosensSecurity) { // loosening is refused (S-049); the effective value is the stricter one either way
						t.Fatal(err)
					}
				}
				platform := plat == "true" || (plat == "unset" && mode != "prod") // an explicit value always beats the dev/test default
				want := platform && tn != "false"                                 // a tenant may only switch it off
				if got := automationEnabled(cfg, principalCtx(tenantID), mode == "dev"); got != want {
					t.Errorf("platform=%s mode=%s tenant=%s: got %v, want %v", plat, mode, tn, got, want)
				}
			}
		}
	}
}

func TestAutoConfirmNeedsTestMode(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want bool
	}{
		{nil, false},
		{map[string]string{"NEBULA_UI_AUTOCONFIRM": "1"}, false}, // production: ignored
		{map[string]string{"NEBULA_TEST_MODE": "1"}, false},
		{map[string]string{"NEBULA_TEST_MODE": "1", "NEBULA_UI_AUTOCONFIRM": "1"}, true},
	} {
		if got := autoConfirm(loadEnv(t, "", c.env, nil)); got != c.want {
			t.Errorf("%v: got %v", c.env, got)
		}
	}
}

func TestAutomationTenantCanOnlySwitchOffAndThemeIsPerTenant(t *testing.T) {
	ts, err := config.OpenTenantStore("")
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	cfg := loadEnv(t, "ui:\n  automation:\n    enabled: true\n", nil, ts)
	p := func(tn string, set map[string]any) error {
		_, err := cfg.PatchTenant(principalCtx(tn), config.Patch{Set: set}, false)
		return err
	}
	if err := p("A", map[string]any{"ui.automation.enabled": false, "ui.theme": "paper"}); err != nil {
		t.Fatal(err)
	}
	if automationEnabled(cfg, principalCtx("A"), false) {
		t.Error("tenant A switched it off")
	}
	if !automationEnabled(cfg, principalCtx("B"), false) {
		t.Error("tenant B must be unaffected")
	}
	if cfg.For(principalCtx("A")).String("ui.theme") != "paper" || cfg.For(principalCtx("B")).String("ui.theme") != "nebula" {
		t.Error("theme must be per tenant with nebula as the default")
	}
	if err := p("B", map[string]any{"ui.theme": "Bad Name!"}); err == nil || !strings.Contains(err.Error(), "theme") {
		t.Errorf("invalid theme name accepted: %v", err)
	}
	// a tenant cannot switch it on when the platform has it off
	off := loadEnv(t, "", nil, ts)
	if _, err := off.PatchTenant(principalCtx("C"), config.Patch{Set: map[string]any{"ui.automation.enabled": true}}, false); err != nil && !errors.Is(err, config.ErrLoosensSecurity) { // loosening is refused (S-049); the effective value is the stricter one either way
		t.Fatal(err)
	}
	if automationEnabled(off, principalCtx("C"), false) {
		t.Error("a tenant override must never enable automation the platform keeps off")
	}
}

// ui.devtools.enabled follows the rule of ui.automation.enabled: on by default in dev and test mode only, an explicit platform value wins,
// and a tenant may only switch it off for itself.
func TestDevtoolsEnabledTable(t *testing.T) {
	ts, err := config.OpenTenantStore("")
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	n := 0
	for _, plat := range []string{"unset", "false", "true"} {
		for _, mode := range []string{"prod", "dev", "testmode"} {
			for _, tn := range []string{"none", "false", "true"} {
				n++
				file, env := "", map[string]string{}
				if plat != "unset" {
					file = "ui:\n  devtools:\n    enabled: " + plat + "\n"
				}
				if mode == "testmode" {
					env["NEBULA_TEST_MODE"] = "1"
				}
				cfg := loadEnv(t, file, env, ts)
				tenantID := fmt.Sprintf("D%d", n)
				if tn != "none" {
					if _, err := cfg.PatchTenant(principalCtx(tenantID), config.Patch{Set: map[string]any{"ui.devtools.enabled": tn == "true"}}, false); err != nil && !errors.Is(err, config.ErrLoosensSecurity) { // loosening is refused (S-049); the effective value is the stricter one either way
						t.Fatal(err)
					}
				}
				platform := plat == "true" || (plat == "unset" && mode != "prod")
				want := platform && tn != "false"
				if got := devtoolsEnabled(cfg, principalCtx(tenantID), mode == "dev"); got != want {
					t.Errorf("platform=%s mode=%s tenant=%s: got %v, want %v", plat, mode, tn, got, want)
				}
			}
		}
	}
}
