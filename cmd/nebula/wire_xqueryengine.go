package main

import (
	"context"
	"flag"
	"io"
	"log/slog"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/query"
	"nebula.dev/nebula/core/server/queryengine"
)

// Query engine (X42.2a, ADR 0007, docs/QUERY-ENGINE.md): the facade over the language router and the datasource service. The file name
// sorts after wire_vault.go on purpose: it needs the datasource service. It adds no route; POST /v1/query flips by mode.
func init() {
	i64 := func(v int64) *int64 { return &v }
	config.Default.Register(
		config.Key{Name: "queryengine.mode", Type: config.String, Default: "legacy", Enum: []string{"legacy", "shadow", "engine"}, Hot: true, Env: "NEBULA_QUERYENGINE_MODE",
			Description: "Server path of POST /v1/query. legacy: the language router straight to the datasource service (today's behaviour). shadow: legacy answers, and a bounded share of requests also run through the query engine as the same principal; only hashes and shapes are compared and logged, never rows. engine: the enforcement shell answers (authorization, limits, row and byte caps, error redaction, audit, trace span) over the same datasource service."},
		config.Key{Name: "queryengine.shadow_percent", Type: config.Int, Default: int64(10), Min: i64(0), Max: i64(100), Hot: true,
			Description: "Shadow mode only: the share of queries (percent) that also run through the engine. Shadow mode adds that much query load on the data sources."},
		config.Key{Name: "queryengine.shadow_max_inflight", Type: config.Int, Default: int64(2), Min: i64(1), Max: i64(64),
			Description: "Shadow mode only: engine runs at once; a query that finds all slots busy is not compared."},
		config.Key{Name: "queryengine.max_rows", Type: config.Int, Default: int64(0), Min: i64(0), Hot: true,
			Description: "Engine mode: most rows per frame the engine returns (0: only the datasource limits apply)."},
		config.Key{Name: "queryengine.max_bytes", Type: config.Int, Default: int64(64 << 20), Min: i64(0), Hot: true,
			Description: "Engine mode: largest result in estimated bytes; a larger one fails with limit_exceeded (0: no byte cap)."},
		config.Key{Name: "queryengine.timeout", Type: config.Duration, Default: time.Duration(0), Hot: true,
			Description: "Engine mode: wall clock limit of one query including analysis (0: only the datasource timeout applies)."},
		config.Key{Name: "queryengine.max_concurrent", Type: config.Int, Default: int64(0), Min: i64(0), Hot: true,
			Description: "Engine mode: queries in flight per tenant (0: only the datasource cost guard applies)."},
	)
	RegisterServeModule(ServeModule{Name: "queryengine", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			m := httpapi.Module{Name: "queryengine"}
			if env.Services == nil || env.Services.Datasources == nil || env.Config == nil {
				return m, nil, nil
			}
			svc, cf := env.Services.Datasources, env.Config
			mode := func(ctx context.Context) queryengine.Mode {
				return queryengine.ParseMode(cf.String("queryengine.mode"))
			}
			shell := queryengine.New(queryengine.Config{
				Router:    svc.Router,
				Authorize: svc.AuthorizeQuery,
				Ceilings: func(ctx context.Context) queryengine.Ceilings {
					return queryengine.Ceilings{MaxRows: int(cf.Int("queryengine.max_rows")), MaxBytes: cf.Int("queryengine.max_bytes"),
						Timeout: cf.Duration("queryengine.timeout"), MaxConcurrent: int(cf.Int("queryengine.max_concurrent"))}
				},
				Auditor: engineAuditLogAuditor{log: env.Log, next: logEngineAuditor{env.Log}, get: func() *audit.Log { return env.Services.Audit }},
				Mode:    mode,
				Log:     env.Log,
			})
			fac := &queryengine.Facade{Shell: shell, Mode: mode, Log: env.Log, ShadowContext: datasource.WithShadow,
				Legacy: func(ctx context.Context, req query.Request, now time.Time) (*query.Result, error) {
					rt := svc.Router()
					if !now.IsZero() {
						c := *rt
						c.Now = func() time.Time { return now }
						rt = &c
					}
					return rt.Run(ctx, req)
				},
				Shadow: func(context.Context) queryengine.ShadowSettings {
					return queryengine.ShadowSettings{Percent: int(cf.Int("queryengine.shadow_percent")), MaxInFlight: int(cf.Int("queryengine.shadow_max_inflight"))}
				}}
			svc.SetQueryRunner(fac.Run)
			return m, nil, nil
		}
	}})
}

// logEngineAuditor writes engine audit rows to the structured log (which passes the redaction handler) until the audit module takes over.
type logEngineAuditor struct{ log *slog.Logger }

func (a logEngineAuditor) Record(ctx context.Context, e queryengine.AuditEvent) {
	if a.log == nil {
		return
	}
	a.log.Info("audit", "action", "queryengine.query", "tenant", e.Tenant, "user", e.User, "correlation", e.Correlation, "caller", e.Caller.Kind, "mode", e.Mode, "shadow", e.Shadow,
		"datasource", e.Datasource, "type", e.DatasourceType, "language", e.Language, "queryHash", e.QueryHash, "queryLen", e.QueryLen, "restriction", e.RestrictionFP,
		"rows", e.Rows, "bytes", e.Bytes, "ms", e.Duration.Milliseconds(), "outcome", e.Outcome, "code", e.Code)
}
