package main

import (
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/journey"
	"nebula.dev/nebula/core/server/viz"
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
	r.RegisterSecurity("agent.send_page_context", config.FalseIsStricter())
	r.RegisterSecurity("agent.base_url_allow_hosts", config.SubsetIsStricter())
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
