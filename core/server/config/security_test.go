package config

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Regression tests for S-049 (interim X37.3a): written to fail before the ratchet existed.

type recAud struct {
	mu   sync.Mutex
	rows []AuditEvent
}

func (r *recAud) Record(_ context.Context, e AuditEvent) {
	r.mu.Lock()
	r.rows = append(r.rows, e)
	r.mu.Unlock()
}
func (r *recAud) find(action, target string) []AuditEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []AuditEvent
	for _, e := range r.rows {
		if e.Action == action && e.Target == target {
			out = append(out, e)
		}
	}
	return out
}

func secRegistry() *Registry {
	r := testRegistry()
	r.Register(
		Key{Name: "sec.unsigned", Type: Bool, Description: "risky switch, false is stricter", Env: "T_UNSIGNED", Hot: true},
		Key{Name: "sec.scan", Type: String, Default: "enforce", Enum: []string{"enforce", "warn", "off"}, Description: "scan mode", Env: "T_SCAN", Hot: true},
		Key{Name: "sec.tenant_mode", Type: String, Default: "off", Enum: []string{"off", "local", "server"}, Description: "tenant mode", Tenant: true, Hot: true},
		Key{Name: "sec.tenant_flag", Type: Bool, Description: "tenant switch", Tenant: true, Hot: true},
		Key{Name: "sec.hosts", Type: List, Description: "allowed hosts", Env: "T_HOSTS", Hot: true},
		Key{Name: "sec.gated", Type: Bool, Description: "enable gated switch", Env: "T_GATED", Hot: true},
		Key{Name: "sec.gated_hosts", Type: List, Description: "enable gated hosts", Env: "T_GATED_HOSTS", Hot: true},
	)
	r.RegisterSecurity("sec.gated", FalseIsStricter().EnableGated())
	r.RegisterSecurity("sec.gated_hosts", SubsetIsStricter().EnableGated())
	r.RegisterSecurity("sec.unsigned", FalseIsStricter())
	r.RegisterSecurity("sec.scan", OrderedStrictest("enforce", "warn", "off"))
	r.RegisterSecurity("sec.tenant_mode", OrderedStrictest("off", "local", "server").TenantOnly())
	r.RegisterSecurity("sec.tenant_flag", FalseIsStricter().TenantOnly())
	r.RegisterSecurity("sec.hosts", SubsetIsStricter())
	return r
}

func secConfig(t *testing.T, env map[string]string, floor string) (*Config, *recAud) {
	t.Helper()
	return secConfigAuth(t, env, floor, nil, nil)
}

func secConfigAuth(t *testing.T, env map[string]string, floor string, key []byte, history func() bool) (*Config, *recAud) {
	t.Helper()
	cfg, err := Load(Options{Registry: secRegistry(), Env: func(k string) string { return env[k] }})
	if err != nil {
		t.Fatal(err)
	}
	ts, _ := OpenTenantStore("")
	t.Cleanup(func() { ts.Close() })
	cfg.AttachTenantStore(ts)
	a := &recAud{}
	cfg.SetAuditor(a)
	cfg.SetFloorAuth(func() []byte { return key }, history)
	if err := cfg.ApplySecurityFloor(floor); err != nil {
		t.Fatal(err)
	}
	return cfg, a
}

func TestPatchRefusesToLoosenASecurityKeyAndAuditsIt(t *testing.T) {
	cfg, aud := secConfig(t, nil, filepath.Join(t.TempDir(), "floor.json"))
	a := principal("A", "adm")
	if _, err := cfg.PatchTenant(a, Patch{Set: map[string]any{"sec.tenant_mode": "local"}}, false); !errors.Is(err, ErrLoosensSecurity) {
		t.Fatalf("raising off to local must be refused, got %v", err)
	}
	if rows := aud.find("config.security.denied", "sec.tenant_mode"); len(rows) != 1 || rows[0].Outcome != "denied" || rows[0].Tenant != "A" || rows[0].After != "local" {
		t.Fatalf("denied row: %+v", rows)
	}
	if cfg.For(a).String("sec.tenant_mode") != "off" {
		t.Error("the refused value was stored")
	}
	// all or nothing: a good key in the same patch is not applied either
	if _, err := cfg.PatchTenant(a, Patch{Set: map[string]any{"sec.tenant_flag": true, "ui.banner": "x"}}, false); !errors.Is(err, ErrLoosensSecurity) {
		t.Fatalf("got %v", err)
	}
	if cfg.For(a).String("ui.banner") != "" {
		t.Error("partial apply")
	}
	// a dry run is refused too, so the caller learns before trying
	if _, err := cfg.PatchTenant(a, Patch{Set: map[string]any{"sec.tenant_flag": true}}, true); !errors.Is(err, ErrLoosensSecurity) {
		t.Fatalf("dry run: %v", err)
	}
}

func TestPatchAllowsTighteningAndWritesAuditRowWithBeforeAndAfter(t *testing.T) {
	cfg, aud := secConfig(t, map[string]string{"T_UNSIGNED": "true"}, "")
	a := principal("A", "adm")
	// platform has sec.tenant_flag false (stricter already); an equal value is fine, and tenant mode off is the strictest
	if _, err := cfg.PatchTenant(a, Patch{Set: map[string]any{"sec.tenant_mode": "off", "sec.tenant_flag": false}}, false); err != nil {
		t.Fatal(err)
	}
	rows := aud.find("config.security.set", "sec.tenant_flag")
	if len(rows) != 1 || rows[0].Before != "false" || rows[0].After != "false" || rows[0].User != "adm" || rows[0].Tenant != "A" {
		t.Fatalf("audit rows: %+v", rows)
	}
	if _, err := cfg.PatchTenant(a, Patch{Unset: []string{"sec.tenant_flag"}}, false); err != nil {
		t.Fatalf("unset back to the same platform value is not a loosening: %v", err)
	}
}

func TestUnsetOfAStricterOverrideIsRefused(t *testing.T) {
	// the platform allows local; the tenant tightens to off; going back (unset) is a loosening
	cfg2, err := Load(Options{Registry: secRegistry(), Env: func(string) string { return "" },
		ReadFile: func(string) ([]byte, error) { return []byte("sec:\n  tenant_mode: server\n"), nil }, Flags: map[string]string{"config": "c.yaml"}})
	if err != nil {
		t.Fatal(err)
	}
	ts, _ := OpenTenantStore("")
	defer ts.Close()
	cfg2.AttachTenantStore(ts)
	a := principal("A", "adm")
	if _, err := cfg2.PatchTenant(a, Patch{Set: map[string]any{"sec.tenant_mode": "off"}}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg2.PatchTenant(a, Patch{Unset: []string{"sec.tenant_mode"}}, false); !errors.Is(err, ErrLoosensSecurity) {
		t.Fatalf("unset must be refused, got %v", err)
	}
	if _, err := cfg2.PatchTenant(a, Patch{Set: map[string]any{"sec.tenant_mode": "server"}}, false); !errors.Is(err, ErrLoosensSecurity) {
		t.Fatalf("raising must be refused, got %v", err)
	}
}

func TestStartupLooserThanTheFloorIsIgnoredWithAnAlarm(t *testing.T) {
	floor := filepath.Join(t.TempDir(), "floor.json")
	cfg, _ := secConfig(t, nil, floor) // first start: unsigned false, scan enforce become the floor
	if cfg.Degraded() {
		t.Fatal("clean start is degraded")
	}
	// restart with the environment asking for looser values
	cfg2, aud := secConfig(t, map[string]string{"T_UNSIGNED": "true", "T_SCAN": "off", "T_HOSTS": "evil.example"}, floor)
	if cfg2.Bool("sec.unsigned") || cfg2.String("sec.scan") != "enforce" || len(cfg2.List("sec.hosts")) != 0 {
		t.Fatalf("looser startup values took effect: %v %v %v", cfg2.Bool("sec.unsigned"), cfg2.String("sec.scan"), cfg2.List("sec.hosts"))
	}
	if !cfg2.Degraded() {
		t.Error("not degraded")
	}
	st := cfg2.SecurityStatus(principal("A", "adm"))
	if !st.Degraded || len(st.Alarms) != 3 || st.Alarms[0].Source != LayerEnv {
		t.Fatalf("status: %+v", st)
	}
	if rows := aud.find("config.security.ignored", "sec.scan"); len(rows) != 1 || rows[0].Before != "enforce" || rows[0].After != "off" {
		t.Fatalf("audit: %+v", rows)
	}
	// a stricter value raises the floor, and a later looser value is ignored
	cfg3, aud3 := secConfig(t, map[string]string{"T_SCAN": "enforce"}, floor)
	if cfg3.Degraded() {
		t.Error("clean restart stays degraded")
	}
	_ = aud3
	cfg4, _ := secConfig(t, map[string]string{"T_HOSTS": "a.example"}, floor) // looser than the empty floor: ignored
	if len(cfg4.List("sec.hosts")) != 0 {
		t.Error("a host was added past an empty allowlist")
	}
}

func TestTighteningAtStartupRaisesTheFloor(t *testing.T) {
	floor := filepath.Join(t.TempDir(), "floor.json")
	secConfig(t, map[string]string{"T_SCAN": "warn"}, floor)
	_, aud := secConfig(t, map[string]string{"T_SCAN": "enforce"}, floor)
	if len(aud.find("config.security.raise", "sec.scan")) != 1 {
		t.Fatalf("no raise row: %+v", aud.rows)
	}
	cfg, _ := secConfig(t, map[string]string{"T_SCAN": "warn"}, floor)
	if cfg.String("sec.scan") != "enforce" || !cfg.Degraded() {
		t.Fatal("warn after enforce must be ignored")
	}
}

func TestReloadCannotLoosenAndRaisesTheFloor(t *testing.T) {
	floor := filepath.Join(t.TempDir(), "floor.json")
	p := writeFile(t, "c.yaml", "sec:\n  scan: warn\n")
	cfg, err := Load(Options{Registry: secRegistry(), Env: func(string) string { return "" }, Flags: map[string]string{"config": p}})
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.ApplySecurityFloor(floor); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(p, []byte("sec:\n  scan: enforce\n"), 0o600)
	if _, err := cfg.Reload(); err != nil || cfg.String("sec.scan") != "enforce" {
		t.Fatalf("tightening by reload: %v %s", err, cfg.String("sec.scan"))
	}
	os.WriteFile(p, []byte("sec:\n  scan: off\n  unsigned: true\n"), 0o600)
	if _, err := cfg.Reload(); err != nil {
		t.Fatal(err)
	}
	if cfg.String("sec.scan") != "enforce" || cfg.Bool("sec.unsigned") || !cfg.Degraded() {
		t.Fatalf("SIGHUP loosened: %s %v degraded=%v", cfg.String("sec.scan"), cfg.Bool("sec.unsigned"), cfg.Degraded())
	}
}

func TestRestoredLooserTenantOverrideIsIgnoredAndOnlyThatTenantSeesTheAlarm(t *testing.T) {
	cfg, _ := secConfig(t, nil, "")
	// a backup restore writes straight to the store, past patchConfig
	raw, _ := cfg.tstore.Load(context.Background(), "A")
	_ = raw
	if err := cfg.tstore.Put(context.Background(), "A", "sec.tenant_mode", []byte(`"server"`), "restore"); err != nil {
		t.Fatal(err)
	}
	if got := cfg.For(principal("A", "adm")).String("sec.tenant_mode"); got != "off" {
		t.Fatalf("restored override is in force: %s", got)
	}
	if st := cfg.SecurityStatus(principal("A", "adm")); len(st.Alarms) != 1 || st.Alarms[0].Tenant != "A" || st.Degraded {
		t.Fatalf("tenant A status: %+v", st)
	}
	if st := cfg.SecurityStatus(principal("B", "adm")); len(st.Alarms) != 0 {
		t.Fatalf("tenant B sees A's alarm: %+v", st)
	}
}

func TestCrossTenantRefusalAndTighteningStayInTheirTenant(t *testing.T) {
	cfg, aud := secConfig(t, map[string]string{}, "")
	a, b := principal("A", "adm"), principal("B", "adm")
	if _, err := cfg.PatchTenant(a, Patch{Set: map[string]any{"sec.tenant_flag": true}}, false); !errors.Is(err, ErrLoosensSecurity) {
		t.Fatal(err)
	}
	for _, e := range aud.find("config.security.denied", "sec.tenant_flag") {
		if e.Tenant != "A" {
			t.Errorf("denied row in tenant %s", e.Tenant)
		}
	}
	if cfg.For(b).Bool("sec.tenant_flag") {
		t.Error("B affected")
	}
}

func TestDevAndTestModeDoNotRatchet(t *testing.T) {
	floor := filepath.Join(t.TempDir(), "floor.json")
	cfg, _ := secConfig(t, map[string]string{"T_SCAN": "off"}, floor)
	_ = cfg
	// server.dev on: nothing is stored and a looser value stands
	dev, err := Load(Options{Registry: secRegistry(), Env: func(k string) string { return map[string]string{"T_SCAN": "off"}[k] }, Flags: map[string]string{"dev": "true"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := dev.ApplySecurityFloor(floor); err != nil {
		t.Fatal(err)
	}
	if dev.String("sec.scan") != "off" || dev.Degraded() {
		t.Error("dev mode was ratcheted")
	}
	ts, _ := OpenTenantStore("")
	defer ts.Close()
	dev.AttachTenantStore(ts)
	if _, err := dev.PatchTenant(principal("A", "adm"), Patch{Set: map[string]any{"sec.tenant_flag": true}}, false); err != nil {
		t.Fatalf("dev fixtures must keep working: %v", err)
	}
}

func TestDamagedFloorFileRefusesToStart(t *testing.T) {
	floor := filepath.Join(t.TempDir(), "floor.json")
	os.WriteFile(floor, []byte("{not json"), 0o600)
	cfg, _ := Load(Options{Registry: secRegistry(), Env: func(string) string { return "" }})
	if err := cfg.ApplySecurityFloor(floor); err == nil {
		t.Fatal("a damaged floor must not silently reset")
	}
}

// R49-02: enable gated keys can be turned on after the first start by a recorded operator change; tighten only keys stay locked.
func TestEnableGatedKeysCanBeEnabledWithAnAuditRowAndTightenOnlyKeysStayLocked(t *testing.T) {
	floor := filepath.Join(t.TempDir(), "floor.json")
	secConfig(t, nil, floor)
	cfg, aud := secConfig(t, map[string]string{"T_GATED": "true", "T_GATED_HOSTS": "llm.example", "T_UNSIGNED": "true"}, floor)
	if !cfg.Bool("sec.gated") || len(cfg.List("sec.gated_hosts")) != 1 {
		t.Fatalf("enabling after first start was refused: %v %v", cfg.Bool("sec.gated"), cfg.List("sec.gated_hosts"))
	}
	if len(aud.find("config.security.enable", "sec.gated")) != 1 || len(aud.find("config.security.enable", "sec.gated_hosts")) != 1 {
		t.Fatalf("no enable audit rows: %+v", aud.rows)
	}
	if cfg.Bool("sec.unsigned") || !cfg.Degraded() {
		t.Fatal("tighten only key must stay locked and degrade")
	}
	// the new value is remembered; switching back off is a recorded change too, not an alarm
	cfg2, aud2 := secConfig(t, nil, floor)
	if cfg2.Bool("sec.gated") || len(aud2.find("config.security.raise", "sec.gated")) != 1 {
		t.Fatalf("%v %+v", cfg2.Bool("sec.gated"), aud2.rows)
	}
}

// R49-03: deleting the floor file on a site with history starts degraded and audited; a changed file fails its MAC.
func TestMissingFloorFileOnASiteWithHistoryStartsDegradedAndAudited(t *testing.T) {
	floor := filepath.Join(t.TempDir(), "floor.json")
	key := []byte("0123456789abcdef0123456789abcdef")
	secConfigAuth(t, map[string]string{"T_SCAN": "enforce"}, floor, key, func() bool { return false })
	cfg, _ := secConfigAuth(t, nil, floor, key, func() bool { return true })
	if cfg.Degraded() {
		t.Fatal("an intact file must not degrade")
	}
	os.Remove(floor)
	cfg, aud := secConfigAuth(t, map[string]string{"T_SCAN": "off"}, floor, key, func() bool { return true })
	if !cfg.Degraded() || len(aud.find("config.security.floor_reset", floor)) != 1 {
		t.Fatalf("degraded=%v rows=%+v", cfg.Degraded(), aud.rows)
	}
	// first start of an empty site stays clean
	fresh := filepath.Join(t.TempDir(), "floor.json")
	if c, _ := secConfigAuth(t, nil, fresh, key, func() bool { return false }); c.Degraded() {
		t.Fatal("first start is degraded")
	}
}

func TestTamperedFloorFileFailsItsMAC(t *testing.T) {
	floor := filepath.Join(t.TempDir(), "floor.json")
	key := []byte("0123456789abcdef0123456789abcdef")
	secConfigAuth(t, nil, floor, key, nil)
	b, _ := os.ReadFile(floor)
	if !strings.Contains(string(b), floorMACName) {
		t.Fatalf("file is not authenticated: %s", b)
	}
	// loosen the stored floor by hand: the scan floor from enforce to off
	b = []byte(strings.Replace(string(b), `"sec.scan": "enforce"`, `"sec.scan": "off"`, 1))
	os.WriteFile(floor, b, 0o600)
	cfg, aud := secConfigAuth(t, nil, floor, key, nil)
	if !cfg.Degraded() || len(aud.find("config.security.floor_reset", floor)) != 1 {
		t.Fatalf("tampered file accepted: %+v", aud.rows)
	}
	// with another key the same file fails too
	cfg, _ = secConfigAuth(t, nil, floor, []byte("another key another key another k"), nil)
	if !cfg.Degraded() {
		t.Fatal("wrong key accepted")
	}
}
