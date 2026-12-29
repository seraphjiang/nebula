package main

import (
	"os"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/notify"
)

// R92-06: one switch turns every outbound background effect off: the notify dispatcher and the scheduler clock (which also runs report,
// workflow and alert jobs). The predeploy smoke run sets it.
func TestNoEffectsSwitch(t *testing.T) {
	cfg := loadEnv(t, "", map[string]string{"NEBULA_NO_EFFECTS": "true"}, nil)
	if !noEffects(cfg) {
		t.Fatal("NEBULA_NO_EFFECTS=true must switch effects off")
	}
	var o notify.Options
	wireNotifyConfig(cfg, &o)
	if !o.NoEffects {
		t.Error("notify must honour the switch")
	}
	if on := schedulerOn(cfg); on(principalCtx("A"), "A") {
		t.Error("the scheduler must report itself off while effects are off")
	}
	off := loadEnv(t, "", nil, nil)
	if noEffects(off) {
		t.Error("effects are on by default")
	}
	if !schedulerOn(off)(principalCtx("A"), "A") {
		t.Error("the scheduler stays on by default")
	}
}

func TestPredeploySmokeDisablesEffects(t *testing.T) {
	b, err := os.ReadFile("../../scripts/predeploy-smoke.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "NEBULA_NO_EFFECTS=true") {
		t.Fatal("scripts/predeploy-smoke.sh must start the binary with NEBULA_NO_EFFECTS=true (R92-06)")
	}
}
