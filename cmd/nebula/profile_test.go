package main

import (
	"nebula.dev/nebula/core/server/center"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/sign"
)

func profileCfg(t *testing.T, env map[string]string) *config.Config {
	t.Helper()
	cfg, err := config.Load(config.Options{Env: func(k string) string { return env[k] }})
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// X45.2f, EC15: the center profile runs only the center and its sign-in, and refuses to start without what makes it safe.
func TestCenterProfileRefusesToStartWithoutItsPrerequisites(t *testing.T) {
	dir := t.TempDir()
	sk, _, _ := sign.GenerateKey()
	keyFile := filepath.Join(dir, "idx.key")
	os.WriteFile(keyFile, []byte(sk.String()), 0o600)
	bad := filepath.Join(dir, "bad.key")
	os.WriteFile(bad, []byte("garbage"), 0o600)
	good := map[string]string{"NEBULA_PROFILE": "center", "NEBULA_CENTER_ENABLED": "true", "NEBULA_CENTER_INDEX_KEY": keyFile, "NEBULA_DB": filepath.Join(dir, "n.db")}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for a, b := range good {
			m[a] = b
		}
		if v == "" {
			delete(m, k)
		} else {
			m[k] = v
		}
		return m
	}
	if err := checkProfile(profileCfg(t, good)); err != nil {
		t.Fatalf("a complete center profile refused: %v", err)
	}
	for name, env := range map[string]map[string]string{
		"no index key":        with("NEBULA_CENTER_INDEX_KEY", ""),
		"unreadable key":      with("NEBULA_CENTER_INDEX_KEY", filepath.Join(dir, "missing")),
		"garbage key":         with("NEBULA_CENTER_INDEX_KEY", bad),
		"center switched off": with("NEBULA_CENTER_ENABLED", "false"),
		"no database":         with("NEBULA_DB", ""),
		"unknown profile":     with("NEBULA_PROFILE", "other"),
	} {
		cfg, err := config.Load(config.Options{Env: func(k string) string { return env[k] }})
		if err == nil {
			err = checkProfile(cfg)
		}
		if err == nil {
			t.Errorf("%s: started", name)
		}
	}
	if err := checkProfile(profileCfg(t, nil)); err != nil {
		t.Errorf("the full profile needs nothing: %v", err)
	}
}

func TestCenterProfileBuildsOnlyTheCenterAndItsSignIn(t *testing.T) {
	var built []string
	for _, m := range serveModules {
		if profileAllows("center", m.Name) {
			built = append(built, m.Name)
		}
	}
	if got := strings.Join(built, ","); got != "auth,center" {
		t.Fatalf("center profile builds %s", got)
	}
	for _, m := range serveModules {
		if !profileAllows("full", m.Name) || !profileAllows("", m.Name) {
			t.Errorf("the full profile dropped %s", m.Name)
		}
	}
}

// The routes the center module adds outside the spec are one read only prefix; nothing else answers on a bare mux built from it.
func TestCenterProfileRoutesAreOnlyTheReadOnlyTree(t *testing.T) {
	sk, _, _ := sign.GenerateKey()
	svc, err := center.Open(center.Options{Dir: t.TempDir(), IndexKey: &sk})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	mux := http.NewServeMux()
	svc.Routes(mux, "")
	for _, p := range []string{"/v1/store/sources", "/v1/dashboards", "/metrics", "/healthz", "/mcp", "/"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		if rec.Code != 404 {
			t.Errorf("%s answered %d on a center profile mux", p, rec.Code)
		}
	}
	for _, m := range []string{"POST", "PUT", "DELETE"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(m, center.ServePath+"index.json", nil))
		if rec.Code != 405 && rec.Code != 404 {
			t.Errorf("%s on the tree answered %d", m, rec.Code)
		}
	}
}

func TestCenterKeygenWritesAPairAndNeverOverwrites(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "idx")
	var out strings.Builder
	if err := runCenter([]string{"keygen", "--out", prefix}, &out); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(prefix + ".key")
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("secret key: %v %v", fi, err)
	}
	raw, _ := os.ReadFile(prefix + ".key")
	if _, err := sign.ParseSecretKey(strings.TrimSpace(string(raw))); err != nil {
		t.Fatal(err)
	}
	if err := runCenter([]string{"keygen", "--out", prefix}, &out); err == nil {
		t.Fatal("an existing secret key was overwritten")
	}
	if err := runCenter([]string{"inspect", "--url", "https://c.example/"}, &out); err == nil {
		t.Fatal("inspect without a pinned key ran")
	}
}
