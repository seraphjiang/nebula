package main

import (
	"errors"
	"fmt"
	"testing"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/journey"
)

// Platform value x dev or test mode x tenant override: production defaults to off, dev and test to local, only an operator
// reaches server, and a tenant may only lower the mode.
func TestJourneyModeTable(t *testing.T) {
	ts, err := config.OpenTenantStore("")
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	n := 0
	for _, plat := range []string{"unset", "off", "local", "server"} {
		for _, mode := range []string{"prod", "dev", "testmode"} {
			for _, tn := range []string{"none", "off", "local", "server"} {
				n++
				file, env := "", map[string]string{}
				if plat != "unset" {
					file = "telemetry:\n  journey:\n    mode: " + plat + "\n"
				}
				if mode == "testmode" {
					env["NEBULA_TEST_MODE"] = "1"
				}
				cfg := loadEnv(t, file, env, ts)
				id := fmt.Sprintf("J%d", n)
				if tn != "none" {
					if _, err := cfg.PatchTenant(principalCtx(id), config.Patch{Set: map[string]any{journey.KeyMode: tn}}, false); err != nil && !errors.Is(err, config.ErrLoosensSecurity) { // loosening is refused (S-049); the effective value is the stricter one either way
						t.Fatal(err)
					}
				}
				want := journey.Mode(plat)
				if plat == "unset" {
					want = journey.ModeOff
					if mode != "prod" {
						want = journey.ModeLocal
					}
				}
				if tn != "none" {
					want = journey.Tighten(want, journey.Mode(tn))
				}
				if got := journeyMode(cfg, principalCtx(id), mode == "dev"); got != want {
					t.Errorf("platform=%s mode=%s tenant=%s: got %s, want %s", plat, mode, tn, got, want)
				}
			}
		}
	}
	if m := journeyMode(loadEnv(t, "", nil, nil), principalCtx("x"), false); m != journey.ModeOff {
		t.Errorf("production default must be off, got %s", m)
	}
}

func TestJourneyRetentionAndSampleTenantBounds(t *testing.T) {
	ts, _ := config.OpenTenantStore("")
	defer ts.Close()
	cfg := loadEnv(t, "telemetry:\n  journey:\n    mode: server\n    retention: 10\n", nil, ts)
	if _, err := cfg.PatchTenant(principalCtx("Q"), config.Patch{Set: map[string]any{journey.KeyRetention: 30}}, false); err == nil {
		t.Errorf("tenant raised retention above the platform value")
	}
	if _, err := cfg.PatchTenant(principalCtx("Q"), config.Patch{Set: map[string]any{journey.KeyRetention: 2}}, false); err != nil {
		t.Errorf("tenant could not lower retention: %v", err)
	}
	if got := journeySettings(cfg, principalCtx("Q"), false).RetentionDays; got != 2 {
		t.Errorf("retention=%d", got)
	}
}
