package main

import (
	"flag"
	"io"

	"nebula.dev/nebula/core/server/extkv"
	"nebula.dev/nebula/core/server/httpapi"
)

// Extension storage (M7): the key-value API behind ctx.storage. Always on; limits come from the config registry.
func init() {
	RegisterServeModule(ServeModule{Name: "extkv", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			limits := func() (int, int) { return 262144, 2000 }
			if env.Config != nil {
				limits = func() (int, int) {
					return int(env.Config.Int(extkv.KeyMaxValueBytes)), int(env.Config.Int(extkv.KeyMaxKeys))
				}
			}
			svc, err := extkv.Open(env.DBDir, limits)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			return svc.Module(), svc, nil
		}
	}})
}
