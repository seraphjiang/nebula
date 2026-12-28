package main

import (
	"fmt"
	"log/slog"

	"nebula.dev/nebula/core/server/config"
)

// checkDevSurfaces refuses to start (R49-03b, R54-07) when a development or test surface (server.dev with its well-known
// tokens, testmode.enabled with its login shortcut) is on and the server may be reachable by someone else. The bind address
// alone proves nothing: a local reverse proxy on loopback makes every remote client look local. So besides a non-loopback
// bind, a configured base path or trusted-proxy auth also refuses, unless the operator states server.dev_local_only
// (environment or flag, never the config file). When that statement is used the server logs a SECURITY alarm.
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
	var fronted []string
	if cfg.String("server.base_path") != "" {
		fronted = append(fronted, "server.base_path")
	}
	if cfg.String("auth.proxy_secret_file") != "" {
		fronted = append(fronted, "auth.proxy_secret_file")
	}
	if cfg.String("auth.alb_signer") != "" {
		fronted = append(fronted, "auth.alb_signer")
	}
	if len(fronted) == 0 {
		return nil
	}
	if !cfg.Bool("server.dev_local_only") {
		return fmt.Errorf("%s refused: %v is set, so a reverse proxy may front this server and make remote clients look like loopback; set NEBULA_DEV_LOCAL_ONLY=1 (or --dev-local-only) only if the server is reachable from this machine alone", what, fronted)
	}
	if log != nil {
		log.Error("SECURITY: development or test surface enabled behind a base path or proxy on the operator's word that the server is local only; anyone who can reach it can sign in with well-known credentials", "surfaces", what, "fronted_by", fronted, "flag", "server.dev_local_only")
	}
	return nil
}
