package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/tenant"
	"nebula.dev/nebula/core/server/vault"
)

func keys(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var o, e bytes.Buffer
	code := runKeys(args, &o, &e)
	return code, o.String(), e.String()
}

func TestKeysInitCreatesPrivateFileOnceAndDefaultsToUserConfigDir(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("HOME", t.TempDir())
	code, out, errs := keys(t, "init")
	want := filepath.Join(cfgHome, "nebula", "vault.key")
	if code != 0 || !strings.Contains(out, want) {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	st, err := os.Stat(want)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", st, err)
	}
	before, _ := os.ReadFile(want)
	if code, out, _ := keys(t, "init"); code != 0 || !strings.Contains(out, "already exists") {
		t.Fatalf("second init: %d %q", code, out)
	}
	if after, _ := os.ReadFile(want); !bytes.Equal(before, after) {
		t.Fatal("init overwrote an existing key")
	}
	if strings.Contains(out, string(before)) {
		t.Fatal("key material printed")
	}
}

func TestKeysInitPrintGivesAUsableMasterKey(t *testing.T) {
	code, out, _ := keys(t, "init", "--print")
	if code != 0 {
		t.Fatal(code)
	}
	if b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(out)); err != nil || len(b) != 32 {
		t.Fatalf("%q %v", out, err)
	}
}

func TestKeysRotateStatusKeyFile(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "k", "vault.key")
	db := filepath.Join(dir, "nebula.db")
	if code, _, e := keys(t, "init", "--vault-key-file", keyFile); code != 0 {
		t.Fatal(e)
	}
	prov, err := vault.OpenLocalProvider(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.Open(dir, prov)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "t", UserID: "u"})
	const canary = "CANARY-keys-cli-secret"
	if err := v.Put(ctx, "datasource/x", map[string]string{"password": canary}); err != nil {
		t.Fatal(err)
	}
	oldID := prov.CurrentKeyID()
	v.Close()

	flags := []string{"--vault-key-file", keyFile, "--db", db}
	code, out, e := keys(t, append([]string{"status"}, flags...)...)
	if code != 0 || !strings.Contains(out, oldID+" wraps 1") {
		t.Fatalf("status: %d %q %q", code, out, e)
	}
	code, out, e = keys(t, append([]string{"rotate", "--reencrypt", "--prune"}, flags...)...)
	if code != 0 || !strings.Contains(out, "removed 1 unused master key") || strings.Contains(out, oldID+" wraps") {
		t.Fatalf("rotate: %d %q %q", code, out, e)
	}
	if strings.Contains(out+e, canary) {
		t.Fatal("secret in CLI output")
	}
	prov2, _ := vault.OpenLocalProvider(keyFile)
	if prov2.CurrentKeyID() == oldID || len(prov2.KeyIDs()) != 1 {
		t.Fatalf("ring: %v", prov2.KeyIDs())
	}
	v2, _ := vault.Open(dir, prov2)
	defer v2.Close()
	if got, err := v2.Get(ctx, "datasource/x"); err != nil || got["password"] != canary {
		t.Fatalf("after rotate: %v %v", got, err)
	}
}

func TestKeysRotateWithConfiguredMasterKey(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "nebula.db")
	k1, _ := vault.GenerateMasterKey()
	k2, _ := vault.GenerateMasterKey()
	p1, _ := vault.NewStaticProvider(k1, nil)
	v, _ := vault.Open(dir, p1)
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "t", UserID: "u"})
	v.Put(ctx, "n", map[string]string{"k": "v"})
	v.Close()

	t.Setenv("NEBULA_VAULT_MASTER_KEY", k2)
	t.Setenv("NEBULA_VAULT_PREVIOUS_MASTER_KEYS", k1)
	code, out, e := keys(t, "rotate", "--db", db)
	if code != 0 || !strings.Contains(out, "re-wrapped 1") {
		t.Fatalf("%d %q %q", code, out, e)
	}
	if strings.Contains(out+e, k1) || strings.Contains(out+e, k2) {
		t.Fatal("master key printed")
	}
	// Now the previous key is no longer needed.
	t.Setenv("NEBULA_VAULT_PREVIOUS_MASTER_KEYS", "")
	if code, out, e := keys(t, "status", "--db", db); code != 0 || !strings.Contains(out, "wraps 1") {
		t.Fatalf("%d %q %q", code, out, e)
	}
	// A missing key file is an error, never a silently created key.
	t.Setenv("NEBULA_VAULT_MASTER_KEY", "")
	if code, _, e := keys(t, "status", "--db", db, "--vault-key-file", filepath.Join(dir, "nope.key")); code == 0 || !strings.Contains(e, "nebula keys init") {
		t.Fatalf("%d %q", code, e)
	}
}

func TestVaultMasterKeyIsSecretInConfigOutput(t *testing.T) {
	for _, n := range []string{"vault.master_key", "vault.previous_master_keys"} {
		k, ok := config.Default.Lookup(n)
		if !ok || !k.Secret {
			t.Fatalf("%s must be a secret config key", n)
		}
	}
}
