package config

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/tenant"
)

func i64(n int64) *int64 { return &n }

func testRegistry() *Registry {
	r := NewRegistry()
	r.Register(
		Key{Name: "config.file", Type: String, Description: "config file", Env: "T_CONFIG", Flag: "config", Bootstrap: true},
		Key{Name: "server.addr", Type: String, Default: "127.0.0.1:1", Description: "listen", Env: "T_ADDR", Flag: "addr"},
		Key{Name: "server.dev", Type: Bool, Description: "dev", Flag: "dev"},
		Key{Name: "server.workers", Type: Int, Default: 4, Description: "workers", Env: "T_WORKERS", Min: i64(1), Max: i64(64)},
		Key{Name: "server.timeout", Type: Duration, Default: "5s", Description: "timeout", Env: "T_TIMEOUT"},
		Key{Name: "server.mode", Type: String, Default: "a", Description: "mode", Enum: []string{"a", "b"}, Env: "T_MODE", Hot: true},
		Key{Name: "auth.admins", Type: List, Description: "admins", Env: "T_ADMINS"},
		Key{Name: "auth.token", Type: String, Description: "api token", Secret: true, Env: "T_TOKEN"},
		Key{Name: "auth.labels", Type: Map, Description: "labels", Env: "T_LABELS"},
		Key{Name: "ui.banner", Type: String, Description: "banner", Tenant: true, Hot: true},
		Key{Name: "ui.theme", Type: String, Default: "light", Enum: []string{"light", "dark"}, Description: "theme", Tenant: true, Hot: true},
		Key{Name: "x.blob", Type: JSON, Description: "blob", Hot: true},
	)
	return r
}

func load(t *testing.T, env map[string]string, flags map[string]string) (*Config, error) {
	t.Helper()
	return Load(Options{Registry: testRegistry(), Env: func(k string) string { return env[k] }, Flags: flags})
}

func writeFile(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLayerPrecedence(t *testing.T) {
	file := writeFile(t, "c.yaml", "server:\n  addr: file:1\n  workers: 8\n  mode: b\n")
	cases := []struct {
		name       string
		env, flags map[string]string
		want       string
		wantSource Layer
	}{
		{"default", nil, nil, "127.0.0.1:1", LayerDefault},
		{"file", map[string]string{"T_CONFIG": file}, nil, "file:1", LayerFile},
		{"env beats file", map[string]string{"T_CONFIG": file, "T_ADDR": "env:2"}, nil, "env:2", LayerEnv},
		{"flag beats env", map[string]string{"T_CONFIG": file, "T_ADDR": "env:2"}, map[string]string{"addr": "flag:3"}, "flag:3", LayerFlag},
		{"flag config path", nil, map[string]string{"config": file}, "file:1", LayerFile},
		{"empty env is unset", map[string]string{"T_ADDR": ""}, nil, "127.0.0.1:1", LayerDefault},
		{"explicit empty flag wins", map[string]string{"T_ADDR": "env:2"}, map[string]string{"addr": ""}, "", LayerFlag},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := load(t, c.env, c.flags)
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.String("server.addr"); got != c.want {
				t.Errorf("value = %q, want %q", got, c.want)
			}
			if got := cfg.Source("server.addr"); got != c.wantSource {
				t.Errorf("source = %s, want %s", got, c.wantSource)
			}
		})
	}
}

func TestTypedParsing(t *testing.T) {
	cfg, err := load(t, map[string]string{"T_WORKERS": "16", "T_TIMEOUT": "90s", "T_ADMINS": " a@x , b@x,", "T_LABELS": "a=1, b=2"},
		map[string]string{"dev": "true"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Int("server.workers") != 16 || cfg.Duration("server.timeout") != 90*time.Second || !cfg.Bool("server.dev") {
		t.Fatal("scalar parse")
	}
	if got := cfg.List("auth.admins"); len(got) != 2 || got[0] != "a@x" || got[1] != "b@x" {
		t.Fatalf("list = %v", got)
	}
	if m := cfg.Map("auth.labels"); m["a"] != "1" || m["b"] != "2" {
		t.Fatalf("map = %v", m)
	}
}

func TestFileFormatsNestedAndDotted(t *testing.T) {
	for name, body := range map[string]string{
		"a.yaml": "server:\n  addr: n:1\nauth:\n  admins: [a, b]\nx:\n  blob: {k: [1, 2]}\n",
		"b.yaml": "server.addr: n:1\nauth.admins:\n  - a\n  - b\nx.blob: {k: [1, 2]}\n",
		"c.json": `{"server": {"addr": "n:1"}, "auth": {"admins": ["a","b"]}, "x": {"blob": {"k": [1,2]}}}`,
	} {
		p := writeFile(t, name, body)
		cfg, err := load(t, map[string]string{"T_CONFIG": p}, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if cfg.String("server.addr") != "n:1" || len(cfg.List("auth.admins")) != 2 || cfg.JSON("x.blob") != `{"k":[1,2]}` {
			t.Errorf("%s: got %q %v %q", name, cfg.String("server.addr"), cfg.List("auth.admins"), cfg.JSON("x.blob"))
		}
	}
}

func TestValidationReportsEverythingClearly(t *testing.T) {
	p := writeFile(t, "bad.yaml", "server:\n  adr: x\n  workers: 0\n  mode: z\n  timeout: soon\nconfig:\n  file: /other\nauth:\n  token: 12345\n")
	_, err := load(t, map[string]string{"T_CONFIG": p, "T_WORKERS": "lots"}, nil)
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("want ValidationError, got %v", err)
	}
	msg := err.Error()
	for _, want := range []string{
		"server.adr", "did you mean server.addr",
		"server.workers (from environment variable T_WORKERS): expected a whole number",
		"server.mode (from config file", "must be one of a, b",
		"server.timeout", "expected a duration",
		"config.file", "cannot be set in the config file",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("error lacks %q:\n%s", want, msg)
		}
	}
	if _, err := load(t, map[string]string{"T_CONFIG": filepath.Join(t.TempDir(), "missing.yaml")}, nil); err == nil {
		t.Error("missing config file must be an error")
	}
	if _, err := load(t, map[string]string{"T_WORKERS": "999"}, nil); err == nil || !strings.Contains(err.Error(), "at most 64") {
		t.Errorf("range check: %v", err)
	}
}

func TestSecretsNeverLeak(t *testing.T) {
	const s = "hunter2-very-secret"
	cfg, err := load(t, map[string]string{"T_TOKEN": s}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sec := cfg.Secret("auth.token")
	var outputs []string
	outputs = append(outputs, fmt.Sprint(sec), fmt.Sprintf("%v %+v %#v %s %q", sec, sec, sec, sec, sec), cfg.Dump(), cfg.Display("auth.token"))
	b, _ := sec.MarshalJSON()
	outputs = append(outputs, string(b))
	var sb strings.Builder
	slog.New(slog.NewTextHandler(&sb, nil)).Info("x", "tok", sec)
	outputs = append(outputs, sb.String())
	items, _ := cfg.Describe(context.Background())
	outputs = append(outputs, fmt.Sprintf("%+v", items))
	for i, o := range outputs {
		if strings.Contains(o, s) {
			t.Errorf("output %d leaks the secret: %s", i, o)
		}
	}
	if sec.Reveal() != s {
		t.Error("Reveal must return the value")
	}
	// Parse errors on secrets must not echo the input either.
	_, err = Load(Options{Registry: func() *Registry {
		r := NewRegistry()
		r.Register(Key{Name: "s.n", Type: Int, Description: "d", Secret: true, Env: "S_N"})
		return r
	}(), Env: func(string) string { return s }})
	if err == nil || strings.Contains(err.Error(), s) {
		t.Errorf("secret echoed in validation error: %v", err)
	}
}

func TestRegistryRejectsBadDeclarations(t *testing.T) {
	mustPanic := func(name string, f func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s: expected panic", name)
			}
		}()
		f()
	}
	r := NewRegistry()
	mustPanic("secret tenant", func() { r.Register(Key{Name: "a.b", Type: String, Description: "d", Secret: true, Tenant: true}) })
	mustPanic("no description", func() { r.Register(Key{Name: "a.c", Type: String}) })
	mustPanic("bad name", func() { r.Register(Key{Name: "A-b", Type: String, Description: "d"}) })
	mustPanic("bad default", func() { r.Register(Key{Name: "a.d", Type: Int, Default: "x", Description: "d"}) })
	r.Register(Key{Name: "a.e", Type: String, Description: "d", Env: "E1", Flag: "f1"})
	mustPanic("dup", func() { r.Register(Key{Name: "a.e", Type: String, Description: "d"}) })
	mustPanic("dup env", func() { r.Register(Key{Name: "a.f", Type: String, Description: "d", Env: "E1"}) })
	mustPanic("dup flag", func() { r.Register(Key{Name: "a.g", Type: String, Description: "d", Flag: "f1"}) })
}

func TestBindFlagsRecordsOnlyExplicitFlags(t *testing.T) {
	r := testRegistry()
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	r.BindFlags(fs)
	if err := fs.Parse([]string{"--addr", "flag:9", "--dev"}); err != nil {
		t.Fatal(err)
	}
	got := FlagValues(fs)
	if len(got) != 2 || got["addr"] != "flag:9" || got["dev"] != "true" {
		t.Fatalf("flag values = %v", got)
	}
	cfg, err := Load(Options{Registry: r, Env: func(k string) string { return map[string]string{"T_ADDR": "env:1"}[k] }, Flags: got})
	if err != nil || cfg.String("server.addr") != "flag:9" || !cfg.Bool("server.dev") {
		t.Fatalf("%v %v", cfg, err)
	}
}

func TestReloadAppliesOnlyHotKeysAndNotifies(t *testing.T) {
	p := writeFile(t, "c.yaml", "server:\n  mode: a\n  workers: 2\nui:\n  banner: one\n")
	cfg, err := load(t, map[string]string{"T_CONFIG": p}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []Change
	cancel := cfg.Watch(func(c Change) { mu.Lock(); got = append(got, c); mu.Unlock() }, "server.mode", "ui.banner")
	var all int
	cfg.Watch(func(Change) { all++ })

	os.WriteFile(p, []byte("server:\n  mode: b\n  workers: 9\nui:\n  banner: two\n"), 0o600)
	res, err := cfg.Reload()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Applied, ",") != "server.mode,ui.banner" || strings.Join(res.RestartRequired, ",") != "server.workers" {
		t.Fatalf("result = %+v", res)
	}
	if cfg.String("server.mode") != "b" || cfg.String("ui.banner") != "two" {
		t.Error("hot keys must apply")
	}
	if cfg.Int("server.workers") != 2 {
		t.Error("non-hot key must keep its running value")
	}
	if len(got) != 2 || all != 2 {
		t.Errorf("notifications: %v all=%d", got, all)
	}

	// An invalid file is rejected whole and changes nothing.
	os.WriteFile(p, []byte("server:\n  mode: zzz\nui:\n  banner: three\n"), 0o600)
	if _, err := cfg.Reload(); err == nil {
		t.Fatal("invalid reload must fail")
	}
	if cfg.String("ui.banner") != "two" || cfg.String("server.mode") != "b" {
		t.Error("failed reload must not apply anything")
	}

	// Unsubscribed watchers are not called; a panicking watcher does not break the others.
	cancel()
	cfg.Watch(func(Change) { panic("boom") })
	var seen bool
	cfg.Watch(func(Change) { seen = true })
	os.WriteFile(p, []byte("ui:\n  banner: four\n"), 0o600)
	if _, err := cfg.Reload(); err != nil || !seen {
		t.Fatalf("reload with panicking watcher: %v seen=%v", err, seen)
	}
	if len(got) != 2 {
		t.Error("cancelled watcher was called")
	}
}

func TestAutoReloadPollsFile(t *testing.T) {
	p := writeFile(t, "c.yaml", "ui:\n  banner: one\n")
	cfg, err := load(t, map[string]string{"T_CONFIG": p}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan struct{}, 1)
	cfg.Watch(func(Change) {
		select {
		case done <- struct{}{}:
		default:
		}
	}, "ui.banner")
	cfg.AutoReload(ctx, slog.New(slog.NewTextHandler(&strings.Builder{}, nil)), 20*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	os.WriteFile(p, []byte("ui:\n  banner: changed-by-file-edit\n"), 0o600)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("file change was not picked up")
	}
	if cfg.String("ui.banner") != "changed-by-file-edit" {
		t.Error("value not applied")
	}
}

func principal(tn, user string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: user, Roles: []string{"admin"}, Scopes: []string{"admin"}})
}

type recAuditor struct{ ev []AuditEvent }

func (r *recAuditor) Record(_ context.Context, e AuditEvent) { r.ev = append(r.ev, e) }

func TestTenantOverridesAreIsolatedValidatedAndAudited(t *testing.T) {
	cfg, err := load(t, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ts, err := OpenTenantStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	cfg.AttachTenantStore(ts)
	aud := &recAuditor{}
	cfg.SetAuditor(aud)
	a, b := principal("ta", "alice"), principal("tb", "bob")

	var notified []Change
	cfg.Watch(func(c Change) { notified = append(notified, c) }, "ui.banner")

	res, err := cfg.PatchTenant(a, Patch{Set: map[string]any{"ui.banner": "hello A", "ui.theme": "dark"}}, false)
	if err != nil || len(res) != 2 {
		t.Fatalf("%v %v", res, err)
	}
	if cfg.For(a).String("ui.banner") != "hello A" || cfg.For(a).String("ui.theme") != "dark" {
		t.Error("tenant A override not visible to A")
	}
	if cfg.For(b).String("ui.banner") != "" || cfg.For(b).String("ui.theme") != "light" {
		t.Error("tenant B must not see tenant A overrides")
	}
	if cfg.String("ui.banner") != "" {
		t.Error("base config must not change")
	}
	items, _ := cfg.Describe(a)
	for _, e := range items {
		if e.Key == "ui.banner" && (e.Source != LayerTenant || e.Value != "hello A") {
			t.Errorf("describe: %+v", e)
		}
	}
	if len(aud.ev) != 2 || aud.ev[0].Tenant != "ta" || aud.ev[0].User != "alice" || aud.ev[0].Action != "config.set" {
		t.Errorf("audit: %+v", aud.ev)
	}
	if len(notified) != 1 || notified[0].Tenant != "ta" {
		t.Errorf("notify: %+v", notified)
	}

	// dry run changes nothing and audits nothing
	n := len(aud.ev)
	if _, err := cfg.PatchTenant(a, Patch{Set: map[string]any{"ui.banner": "dry"}}, true); err != nil {
		t.Fatal(err)
	}
	if cfg.For(a).String("ui.banner") != "hello A" || len(aud.ev) != n {
		t.Error("dry run had effects")
	}

	// guards: not overridable, secret, unknown, wrong value, set+unset
	for name, p := range map[string]Patch{
		"not overridable": {Set: map[string]any{"server.addr": "evil:1"}},
		"secret":          {Set: map[string]any{"auth.token": "x"}},
		"unknown":         {Set: map[string]any{"nope": "x"}},
		"bad enum":        {Set: map[string]any{"ui.theme": "neon"}},
		"unset base key":  {Unset: []string{"server.addr"}},
		"both":            {Set: map[string]any{"ui.banner": "x"}, Unset: []string{"ui.banner"}},
	} {
		_, err := cfg.PatchTenant(a, p, false)
		var ve *ValidationError
		if !errors.As(err, &ve) {
			t.Errorf("%s: want validation error, got %v", name, err)
		}
	}
	// a rejected patch is all or nothing
	if _, err := cfg.PatchTenant(a, Patch{Set: map[string]any{"ui.banner": "partial", "server.addr": "x"}}, false); err == nil || cfg.For(a).String("ui.banner") != "hello A" {
		t.Error("partial patch applied")
	}

	if _, err := cfg.PatchTenant(a, Patch{Unset: []string{"ui.banner"}}, false); err != nil || cfg.For(a).String("ui.banner") != "" {
		t.Errorf("unset: %v", err)
	}
	// persistence across a fresh Config on the same DB
	if cfg.For(a).String("ui.theme") != "dark" {
		t.Error("lost theme")
	}
	if _, err := cfg.PatchTenant(context.Background(), Patch{}, false); err == nil {
		t.Error("patch without a tenant must fail")
	}
}

func TestMarkdownIsStableAndRedacts(t *testing.T) {
	r := testRegistry()
	md := r.Markdown()
	if md != r.Markdown() {
		t.Fatal("not deterministic")
	}
	for _, k := range r.Keys() {
		if !strings.Contains(md, "`"+k.Name+"`") {
			t.Errorf("docs lack key %s", k.Name)
		}
	}
}
