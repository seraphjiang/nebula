package main

import (
	"flag"
	"io"

	"nebula.dev/nebula/core/server/extdeps/depsapi"
	"nebula.dev/nebula/core/server/httpapi"
)

// Extension dependencies and extension points (ADR 0001). The resolver itself is created in main and shared with
// the extensions and extstore services, which enforce it; this module only serves the read and plan operations.
func init() {
	RegisterServeModule(ServeModule{Name: "extdeps", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if env.Deps == nil { // tests that build ServeEnv by hand
				return httpapi.Module{Name: "extdeps"}, nil, nil
			}
			return depsapi.Module(env.Deps), nil, nil
		}
	}})
}
