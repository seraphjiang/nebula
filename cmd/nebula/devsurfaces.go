package main

import (
	"fmt"
	"log/slog"

	"nebula.dev/nebula/core/server/config"
)

// checkDevSurfaces refuses to start (R49-03b, R54-07) when a development or test surface (server.dev with its well-known
// tokens, testmode.enabled with its login shortcut) is on and the server may be reachable by someone else. The bind address
// alone proves nothing: a local reverse proxy on loopback makes every remote client look local. So besides a non-loopback
// bind refuses, and so does every start without the operator's statement server.dev_local_only (environment or flag,
// never the config file), because a reverse proxy on loopback leaves no trace in the config (R56-01). The statement is
// logged as a SECURITY alarm unless the server is the nebula dev child (server.dev_child, set by the supervisor). Dev tokens and the test login also check each
// request for forwarding headers and a non-loopback peer.
func checkDevSurfaces(cfg *config.Config, log *slog.Logger) error {
	dev, test := cfg.Bool("server.dev"), cfg.Bool("testmode.enabled")
	if !dev && !test {
		return nil
	}
	what := "server.dev"
	if test {
		what = "testmode.enabled (NEBULA_TEST_MODE)"
		if dev {
			what = "server.dev and testmode.enabled"
		}
	}
	addr := cfg.String("server.addr")
	if !isLoopback(addr) {
		return fmt.Errorf("%s refused: the server listens on %s, not loopback", what, addr)
	}
	// Positive proof (R56-01): a reverse proxy at the root of a loopback server names itself nowhere in the config, so
	// no config check can find it. Every dev or test start therefore needs the operator's statement.
	if !cfg.Bool("server.dev_local_only") {
		return fmt.Errorf("%s refused: starting a development or test surface needs the statement that this server is reachable from this machine alone; set NEBULA_DEV_LOCAL_ONLY=1 (or --dev-local-only). nebula dev and the test harness set it for you", what)
	}
	if log != nil && !cfg.Bool("server.dev_child") {
		log.Error("SECURITY: development or test surface enabled on the operator's word that the server is local only; anyone who can reach it can sign in with well-known credentials", "surfaces", what, "flag", "server.dev_local_only")
	}
	return nil
}
