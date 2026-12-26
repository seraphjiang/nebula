package main

import (
	"net/netip"
	"testing"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/connector/netguard"
)

func loadNet(t *testing.T, env map[string]string, flags map[string]string) netguard.Policy {
	t.Helper()
	cfg, err := config.Load(config.Options{Env: func(k string) string { return env[k] }, Flags: flags})
	if err != nil {
		t.Fatal(err)
	}
	p, err := netguardPolicy(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConnectorNetworkPolicyFromConfig(t *testing.T) {
	p := loadNet(t, nil, nil)
	if !p.BlockPrivate || p.AllowInsecureTLS || len(p.Allowed) != 0 {
		t.Fatalf("defaults must be secure: %+v", p)
	}
	if p := loadNet(t, nil, map[string]string{"dev": "true"}); p.BlockPrivate {
		t.Fatal("dev mode relaxes private ranges by default")
	}
	if p := loadNet(t, map[string]string{"NEBULA_CONNECTORS_ALLOWED_RANGES": "127.0.0.1/32,10.0.0.0/8"}, nil); len(p.Allowed) != 2 || p.Allowed[0] != netip.MustParsePrefix("127.0.0.1/32") {
		t.Fatalf("%+v", p)
	}
	if p := loadNet(t, nil, nil); netguard.Check(netip.MustParseAddr("127.0.0.1"), p, nil, false) == nil {
		t.Fatal("loopback must be blocked with no operator allowance")
	}
	cfg, _ := config.Load(config.Options{Env: func(k string) string {
		return map[string]string{"NEBULA_CONNECTORS_ALLOWED_RANGES": "nonsense"}[k]
	}})
	if _, err := netguardPolicy(cfg); err == nil {
		t.Fatal("a bad range must fail startup, not be ignored")
	}
}

// The three keys are platform only: no tenant may override them.
func TestConnectorNetworkKeysAreNotTenantOverridable(t *testing.T) {
	for _, n := range []string{"connectors.allowed_address_ranges", "connectors.block_private_ranges", "connectors.allow_insecure_tls"} {
		k, ok := config.Default.Lookup(n)
		if !ok || k.Tenant || k.Secret {
			t.Errorf("%s: %+v", n, k)
		}
	}
}
