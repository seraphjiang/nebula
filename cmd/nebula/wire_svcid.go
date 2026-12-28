package main

import (
	"context"
	"flag"
	"io"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/svcid"
)

// Service identities (X35.3a, X35.3b, ADR 0009): accounts for unattended work, the narrow run principal and the optional `nbsi_`
// credential. The file name sorts after wire_authz.go and wire_extstore.go on purpose: the module needs the authorization engine and the
// audit log. Binding to jobs and workflows (X35.3c) is not wired here: nothing runs as an identity yet.
func init() {
	i64 := func(v int64) *int64 { return &v }
	config.Default.Register(
		config.Key{Name: "serviceidentity.level", Type: config.String, Default: "standard", Enum: []string{"open", "standard", "strict", "hardened"}, Env: "NEBULA_SERVICEIDENTITY_LEVEL",
			Description: "Interim security level for service identities until the security levels land (X37.2): sets the lifetime ceiling (1 year, 90, 30 or 7 days), the approval strength (none at open, step-up at standard and strict, four eyes at hardened) and whether the wildcard data source is allowed. Step-up and four eyes do not exist yet, so above open creating and widening an identity is refused (fail closed). Read at startup."},
		config.Key{Name: "serviceidentity.credentials", Type: config.Bool, Default: false, Hot: true, Env: "NEBULA_SERVICEIDENTITY_CREDENTIALS",
			Description: "Allow issued `nbsi_` credentials for service identities (an outside CI caller). Off by default: jobs use internal run principals only. An issued credential is valid only for API operations marked x-nebula-service and is checked against the identity record on every use. Turning it off refuses every issued credential at once."},
		config.Key{Name: "serviceidentity.max_per_tenant", Type: config.Int, Default: 50, Min: i64(1), Max: i64(10000), Hot: true,
			Description: "Most service identities (not counting revoked ones) one workspace may hold."},
		config.Key{Name: "serviceidentity.trusted_proxies", Type: config.List, Env: "NEBULA_SERVICEIDENTITY_TRUSTED_PROXIES",
			Description: "Addresses or CIDR ranges of the reverse proxies in front of Nebula whose X-Forwarded-For header is believed when counting failed credential attempts by source address (the first address from the right that is not a trusted proxy). Empty: the connection peer is the source. IPv6 sources are grouped by /64."},
	)
	config.Default.RegisterSecurity("serviceidentity.level", config.OrderedStrictest("hardened", "strict", "standard", "open"))
	config.Default.RegisterSecurity("serviceidentity.credentials", config.FalseIsStricter().EnableGated())
	RegisterServeModule(ServeModule{Name: "svcid", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			o := svcid.Options{Log: env.Log}
			if env.Services != nil {
				o.Authz = env.Services.Authz
				if env.Services.Audit != nil {
					o.Audit = env.Services.Audit
				}
				if id := env.Services.Identity; id != nil {
					o.UserExists = func(ctx context.Context, tenantID, name string) bool {
						_, _, ok, err := id.LookupUser(ctx, tenantID, name)
						return ok || err != nil
					}
				}
			}
			if cf := env.Config; cf != nil {
				lvl := cf.String("serviceidentity.level")
				o.Level = func(context.Context, string) string { return lvl }
				o.CredentialsEnabled = func(ctx context.Context) bool { return cf.For(ctx).Bool("serviceidentity.credentials") }
				o.MaxIdentities = func(ctx context.Context) int { return int(cf.For(ctx).Int("serviceidentity.max_per_tenant")) }
				tp, err := svcid.ParseTrusted(cf.List("serviceidentity.trusted_proxies"))
				if err != nil {
					return httpapi.Module{}, nil, err
				}
				o.TrustedProxies = tp
			}
			svc, err := svcid.Open(env.DBDir, o)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			if env.Services != nil && env.Services.Identity != nil {
				env.Services.Identity.SetReservedUsername(svc.NameTaken) // R75-02: both directions of the reserved name rule
			}
			c := &svcidCloser{svc: svc, stop: make(chan struct{})}
			c.wg.Add(1)
			go c.sweep()
			return svc.Module(), c, nil
		}
	}})
}

// svcidCloser stops the expiry sweeper and closes the service.
type svcidCloser struct {
	svc  *svcid.Service
	stop chan struct{}
	wg   sync.WaitGroup
	once sync.Once
}

func (c *svcidCloser) sweep() {
	defer c.wg.Done()
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-t.C:
			_, _ = c.svc.Sweep(context.Background())
		}
	}
}

func (c *svcidCloser) Close() error {
	c.once.Do(func() { close(c.stop) })
	c.wg.Wait()
	return c.svc.Close()
}
