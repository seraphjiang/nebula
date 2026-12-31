package main

import (
	"flag"
	"io"

	"nebula.dev/nebula/core/server/extsettings"
	"nebula.dev/nebula/core/server/httpapi"
)

// Extension settings (G9.1): the values of contributes.settings, GET/PUT /v1/ext-settings/{extId} (docs/INTERFACES.md, "Extension settings").
// The file name sorts after wire_extstore.go, which opens the audit log the module writes to.
func init() {
	RegisterServeModule(ServeModule{Name: "extsettings", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			o := extsettings.Options{Log: env.Log}
			if env.Ext != nil {
				o.Guard = env.Ext
			}
			if env.Services != nil && env.Services.Audit != nil {
				o.Audit = env.Services.Audit
			}
			svc, err := extsettings.Open(env.DBDir, o)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			if env.Services != nil && env.Services.Identity != nil {
				claimUserData(env.Services.Identity, "extsettings", svc.EraseUser)
				countUserData(env.Services.Identity, svc.CountUser)
			}
			return svc.Module(), svc, nil
		}
	}})
}
