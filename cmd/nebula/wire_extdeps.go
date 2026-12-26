package main

import (
	"flag"
	"io"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/extdeps"
	"nebula.dev/nebula/core/server/extdeps/depsapi"
	"nebula.dev/nebula/core/server/httpapi"
)

// Extension dependencies and extension points (ADR 0001). The resolver itself is created in main and shared with
// the extensions and extstore services, which enforce it; this module serves the read and plan operations and
// applies the limits that bound what a registry can make a plan walk.
func init() {
	config.Default.Register(
		config.Key{Name: "extensions.deps.max_steps", Type: config.Int, Default: extdeps.DefaultMaxSteps, Min: ptr(int64(1)), Max: ptr(int64(1000)),
			Description: "Most extensions one install or update plan may install; a registry offering a larger dependency graph is refused with graph_too_large."},
		config.Key{Name: "extensions.deps.max_depth", Type: config.Int, Default: extdeps.DefaultMaxDepth, Min: ptr(int64(1)), Max: ptr(int64(100)),
			Description: "Longest dependency chain one plan may follow."},
		config.Key{Name: "extensions.deps.lookup_timeout", Type: config.Duration, Default: extdeps.DefaultLookupTimeout, Min: ptr(int64(1)), Max: ptr(int64(300)),
			Description: "Deadline for all registry lookups made while planning one request."},
	)
	RegisterServeModule(ServeModule{Name: "extdeps", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if env.Deps == nil { // tests that build ServeEnv by hand
				return httpapi.Module{Name: "extdeps"}, nil, nil
			}
			if env.Config != nil {
				env.Deps.SetLimits(extdeps.Limits{MaxSteps: int(env.Config.Int("extensions.deps.max_steps")), MaxDepth: int(env.Config.Int("extensions.deps.max_depth"))},
					env.Config.Duration("extensions.deps.lookup_timeout"))
			}
			return depsapi.Module(env.Deps), nil, nil
		}
	}})
}
