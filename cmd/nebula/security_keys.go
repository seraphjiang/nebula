package main

import (
	"crypto/sha256"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/journey"
	"nebula.dev/nebula/core/server/viz"
	"os"
	"path/filepath"
)

// The interim security ratchet list (X37.3a, S-049; docs/SECURITY-LEVELS.md replaces it with levels). Every key here only moves toward
// the stricter value: patchConfig refuses the other direction, and a looser value from the file, environment, flags, a reload or a
// restore is ignored with an alarm. Add a key here when a new setting can weaken the site (a test pins that each name is declared).
// api.public_docs joins the list when X36.2d declares it.
func init() {
	r := config.Default
	r.RegisterSecurity("extensions.allow_unsigned", config.FalseIsStricter())
	r.RegisterSecurity("registry.allow_unsigned_index", config.FalseIsStricter())
	r.RegisterSecurity("extensions.scan.mode", config.OrderedStrictest("enforce", "warn", "off"))
	r.RegisterSecurity(viz.KeyAllowInRealmPacks, config.FalseIsStricter())
	// Enable gated (R49-02): the operator must be able to turn these on after the first start, by a recorded change (audit config.security.enable).
	r.RegisterSecurity("agent.send_page_context", config.FalseIsStricter().EnableGated())
	r.RegisterSecurity("agent.base_url_allow_hosts", config.SubsetIsStricter().EnableGated())
	r.RegisterSecurity(journey.KeyMode, config.OrderedStrictest("off", "local", "server").TenantOnly())
	r.RegisterSecurity(KeyEveryoneWrite, config.FalseIsStricter().TenantOnly()) // X36.5a: an admin forbids everyone-can-edit, nothing loosens it
	r.RegisterSecurity("ui.automation.enabled", config.FalseIsStricter().TenantOnly())
	r.RegisterSecurity("ui.devtools.enabled", config.FalseIsStricter().TenantOnly())
}

// securityFloorDir is where security-floor.json lives: next to the database, else in the home directory, else nowhere (in memory).
func securityFloorDir(cfg *config.Config) string {
	if db := cfg.String("store.db"); db != "" {
		return filepath.Dir(db)
	}
	return cfg.String("server.home")
}

// floorKey is the key that authenticates security-floor.json (R49-03): derived from the vault master key (configured value, else the key
// file), which lives apart from the floor file. Empty when the site has no master key yet (the file is then not authenticated).
func floorKey(cfg *config.Config) []byte {
	var src []byte
	if k := cfg.String("vault.master_key"); k != "" {
		src = []byte(k)
	} else if f := cfg.String("vault.key_file"); f != "" {
		src, _ = os.ReadFile(f)
	}
	if len(src) == 0 {
		return nil
	}
	sum := sha256.Sum256(append([]byte("nebula security floor key\n"), src...))
	return sum[:]
}

// siteHasHistory says whether the database of an earlier run exists (a non empty store file): then a missing floor file is not a first start.
func siteHasHistory(cfg *config.Config) bool {
	db := cfg.String("store.db")
	if db == "" {
		return false
	}
	fi, err := os.Stat(db)
	return err == nil && fi.Size() > 0
}
