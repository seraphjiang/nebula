package main

import (
	"flag"
	"io"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/testmode"
)

// Test mode (M2d.2): a login shortcut for browser tests. Only the environment can switch it on (no flag, and
// Bootstrap keys are refused in the config file), and the server refuses to start with it on a non-loopback address.
func init() {
	config.Default.Register(config.Key{Name: "testmode.enabled", Type: config.Bool, Env: "NEBULA_TEST_MODE", Bootstrap: true,
		Description: "Test mode: enables POST /_test/login (a session for a named role and tenant) so UI tests start logged in. Environment only; the server refuses to start with it unless it listens on a loopback IP. Never set in production."})
	RegisterServeModule(ServeModule{Name: "testmode", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			m, err := testmode.New(testmode.Options{Enabled: env.Config.Bool("testmode.enabled"), Addr: env.Config.String("server.addr"),
				BasePath: env.BasePath, Log: env.Log})
			return m, nil, err
		}
	}})
}
