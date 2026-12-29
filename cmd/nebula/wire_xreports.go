package main

import (
	"context"
	"flag"
	"io"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/report"
)

// Reports (X35.6a, docs/REPORTING.md): the resource core.report, the CSV and JSON pipeline and the artifacts. The job kind report.run is
// registered with the scheduler in wire_xscheduler.go (this file sorts before it, so currentReports is set when the scheduler is built). Query
// reads go through the datasource service's query path, the same one POST /v1/query uses (the query engine when it is on).
func init() {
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
			}
			if cf := env.Config; cf != nil {
				lvl := cf.String("serviceidentity.level") // the interim level until X37.2, like notifications and the scheduler
				o.Level = func(context.Context, string) string { return lvl }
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
