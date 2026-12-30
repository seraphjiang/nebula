package main

import (
	"flag"
	"io"

	"nebula.dev/nebula/core/server/httpapi"
)

// The file name sorts last on purpose: it registers the erasure hooks of modules that are built before the identity module (R143-02).
func init() {
	RegisterServeModule(ServeModule{Name: "zerasure", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if env.Services != nil && env.Services.Identity != nil && env.Services.Agent != nil {
				claimUserData(env.Services.Identity, "agent", env.Services.Agent.EraseUser)
				countUserData(env.Services.Identity, env.Services.Agent.CountUser)
			}
			return httpapi.Module{}, nil, nil
		}
	}})
}
