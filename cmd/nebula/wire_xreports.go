package main

import (
	"context"
	"flag"
	"io"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/auth"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/report"
)

// Reports (X35.6a, docs/REPORTING.md): the resource core.report, the CSV and JSON pipeline and the artifacts. The job kind report.run is
// registered with the scheduler in wire_xscheduler.go (this file sorts before it, so currentReports is set when the scheduler is built). Query
// reads go through the datasource service's query path, the same one POST /v1/query uses (the query engine when it is on).
func init() {
	config.Default.Register(
		config.Key{Name: "reports.allowed_domains", Type: config.List, Hot: true, Env: "NEBULA_REPORTS_ALLOWED_DOMAINS",
			Description: "Domains whose addresses may receive a report without an approval of an administrator (exact domains, no wildcards, subdomains are not included). Empty by default: every external recipient needs an approval per report."},
		config.Key{Name: "reports.allowed_recipients", Type: config.List, Hot: true, Env: "NEBULA_REPORTS_ALLOWED_RECIPIENTS",
			Description: "Addresses that may receive any report without an approval of an administrator. Empty by default."},
	)
	config.Default.RegisterSecurity("reports.allowed_domains", config.SubsetIsStricter().EnableGated())
	config.Default.RegisterSecurity("reports.allowed_recipients", config.SubsetIsStricter().EnableGated())
	RegisterServeModule(ServeModule{Name: "reports", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if env.Services == nil || env.Services.Authz == nil || env.Services.Datasources == nil {
				env.Log.Warn("reports: the authorization engine or the datasources are off, so reports are not served")
				return httpapi.Module{}, nil, nil
			}
			o := report.Config{Authz: env.Services.Authz, Audit: strictAudit{env.Services}, Redact: redact.Default(), Log: env.Log,
				Query:  env.Services.Datasources.RunQuery,
				Cipher: &report.VaultCipher{S: lazySecrets{env.Services}}}
			if env.Services.Identity != nil {
				o.Principals = schedulerPrincipals{env.Services.Identity}
				o.Directory = reportDirectory{env.Services.Identity}
			}
			if currentNotify != nil {
				o.Notify = currentNotify // the message of a delivery goes through the notification core (SendCore): no channel secret is held here
			}
			if cf := env.Config; cf != nil {
				lvl := cf.String("serviceidentity.level") // the interim level until X37.2, like notifications and the scheduler
				o.Level = func(context.Context, string) string { return lvl }
				o.Policy = func(ctx context.Context, tn string) report.Policy {
					v := notifyView(cf, ctx, tn)
					return report.Policy{Domains: v.List("reports.allowed_domains"), Addresses: v.List("reports.allowed_recipients")}
				}
			}
			svc, err := report.Open(env.DBDir, o)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			currentReports = svc
			c := &reportsCloser{svc: svc, stop: make(chan struct{})}
			c.wg.Add(1)
			go c.sweep()
			return svc.Module(), c, nil
		}
	}})
}

// reportDirectory says whether a person of the workspace exists and can be named as a recipient. The channel knows people by their id (the user
// list of its recipients), so the id is what is sent; there is no address of a person in the product.
type reportDirectory struct{ s *auth.Service }

func (d reportDirectory) Address(ctx context.Context, tenantID, userID string) (string, bool) {
	id, _, ok, err := d.s.LookupUser(ctx, tenantID, userID)
	if err != nil || !ok || id != userID {
		return "", false
	}
	return id, true
}

// currentReports is the report service (nil when not served).
var currentReports *report.Service

type reportsCloser struct {
	svc  *report.Service
	stop chan struct{}
	wg   sync.WaitGroup
	once sync.Once
}

// sweep deletes the artifacts that passed their retention, once an hour.
func (c *reportsCloser) sweep() {
	defer c.wg.Done()
	t := time.NewTicker(time.Hour)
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

func (c *reportsCloser) Close() error {
	c.once.Do(func() { close(c.stop) })
	c.wg.Wait()
	return c.svc.Close()
}
