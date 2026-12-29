package main

import (
	"fmt"
	"os"
	"strings"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/sign"
)

// Server profiles (X45.2f, EXTENSION-CENTER EC15). "full" is the normal server. "center" is a run-only mode for an instance that does nothing but
// host an Extension Center: it builds the center module and what the center needs to sign people in (the identity module), and nothing else, so
// the dashboards, queries, agents, extension store and the rest of the API do not exist on that instance. It refuses to start without the center
// switched on, a data directory (the center and its audit log must persist) and a readable index key.
const (
	profileFull   = "full"
	profileCenter = "center"
)

// profileModules lists the serve modules a profile builds. nil means all of them.
var profileCenterModules = map[string]bool{"center": true, "auth": true}

func profileAllows(profile, module string) bool {
	if profile != profileCenter {
		return true
	}
	return profileCenterModules[module]
}

// checkProfile refuses a profile that cannot run safely. Called before any module is built.
func checkProfile(cfg *config.Config) error {
	switch p := cfg.String("server.profile"); p {
	case "", profileFull:
		return nil
	case profileCenter:
		if !cfg.Bool("center.enabled") {
			return fmt.Errorf("--profile center needs center.enabled")
		}
		if cfg.String("store.db") == "" {
			return fmt.Errorf("--profile center needs --db: the center keeps its publishers, approvals and audit log on disk")
		}
		f := strings.TrimSpace(cfg.String("center.index_key_file"))
		if f == "" {
			return fmt.Errorf("--profile center refuses to start without center.index_key_file: a center that cannot sign publishes nothing")
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			return fmt.Errorf("center index key: %w", err)
		}
		if _, err := sign.ParseSecretKey(strings.TrimSpace(string(raw))); err != nil {
			return fmt.Errorf("center index key: %w", err)
		}
		if cfg.Bool("server.dev") || cfg.Bool("testmode.enabled") {
			return fmt.Errorf("--profile center does not run in dev or test mode")
		}
		return nil
	default:
		return fmt.Errorf("unknown profile %q (full or center)", p)
	}
}
