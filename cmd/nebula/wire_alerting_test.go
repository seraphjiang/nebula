package main

import (
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/alerting"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/notify"
)

// The config keys of alerting and notifications keep the defaults of the design (the packages hold them as constants), the label registry
// refuses a bad registry, and the keys that the level lowers cannot be loosened by a tenant (X34.2a).
func TestAlertingConfigKeysMatchTheDesign(t *testing.T) {
	cf, err := config.Load(config.Options{Registry: config.Default, Env: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	al, nt := alerting.DefaultLimits(), notify.DefaultLimits()
	for key, want := range map[string]int64{
		alerting.KeyMaxRules: int64(al.MaxRules), alerting.KeyMaxGroupRules: int64(al.MaxGroupRules), alerting.KeyMaxSeries: int64(al.MaxSeries),
		alerting.KeyGroupTimeoutSec: int64(al.GroupTimeout / time.Second), alerting.KeyEvalBudgetPerMin: int64(al.EvalBudgetPerMin),
		alerting.KeyErrorPauseAfter: int64(al.ErrorPauseAfter), alerting.KeyNoDataRounds: int64(al.NoDataRounds),
		alerting.KeySilenceMaxHours: int64(alerting.LevelLimitsFor("standard").SilenceMaxHours), alerting.KeyHistoryDays: int64(alerting.LevelLimitsFor("standard").HistoryDays),
		notify.KeyRateTenantPerMin: int64(nt.TenantPerMin), notify.KeyRateChannelPerMin: int64(nt.ChannelPerMin), notify.KeyRateRecipientHour: int64(nt.RecipientPerHour),
		notify.KeyMaxRecipients: int64(nt.MaxRecipients), notify.KeyStormThreshold: int64(nt.StormThreshold), notify.KeyQueueMax: int64(nt.QueueMax), notify.KeyRetryMax: int64(nt.RetryMax),
		alerting.KeyAnomalyMaxModels: 200, alerting.KeyAnomalyMaxSeries: 100,
	} {
		if got := cf.Int(key); got != want {
			t.Errorf("%s defaults to %d, the design says %d", key, got, want)
		}
	}
	// safe defaults: the AI explanation and third party channels are off, nothing leaves by default
	for _, k := range []string{alerting.KeyAnomalyAIExplain, notify.KeyThirdParty} {
		if cf.Bool(k) {
			t.Errorf("%s must default to off", k)
		}
	}
	if len(cf.List(notify.KeySystemReceivers)) != 0 || len(cf.List(notify.KeyAllowedHosts)) != 0 {
		t.Error("system receivers and allowed hosts default to empty")
	}
}

func TestAlertingKeysTenantsCanOnlyTighten(t *testing.T) {
	for _, n := range []string{alerting.KeyMaxRules, alerting.KeySilenceMaxHours, alerting.KeyHistoryDays, notify.KeyRateTenantPerMin, notify.KeyRateChannelPerMin,
		notify.KeyMaxRecipients, notify.KeyQueueMax, alerting.KeyEvalBudgetPerMin} {
		k, ok := config.Default.Lookup(n)
		if !ok || !k.Tenant || k.TenantBound != "max" {
			t.Errorf("%s: a tenant may lower it, never raise it (TenantBound max)", n)
		}
	}
	for _, n := range []string{notify.KeyAllowedHosts, notify.KeyInternalHosts} {
		if k, ok := config.Default.Lookup(n); !ok || k.Tenant {
			t.Errorf("%s is an operator key, not tenant settable", n)
		}
	}
}

func TestLabelRegistryKeyValidates(t *testing.T) {
	k, ok := config.Default.Lookup(alerting.KeyLabels)
	if !ok {
		t.Fatal("alerting.labels is not declared")
	}
	good := config.JSONValue(`[{"key":"team","enum":["web","data"]},{"key":"env","enum":["prod"],"external":true}]`)
	if err := k.Validate(good); err != nil {
		t.Fatalf("good registry refused: %v", err)
	}
	for _, bad := range []string{`[{"key":"Team"}]`, `[{"key":"a1"},{"key":"a1"}]`, `[{"key":"a1","pattern":"("}]`, `{"key":"x"}`, `"x"`} {
		if err := k.Validate(config.JSONValue(bad)); err == nil || strings.Contains(err.Error(), "panic") {
			t.Errorf("registry %s accepted (%v)", bad, err)
		}
	}
}
