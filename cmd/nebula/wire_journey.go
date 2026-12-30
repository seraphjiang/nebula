package main

import (
	"context"
	"errors"
	"flag"
	"io"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/journey"
)

// Journey telemetry (X33.2, docs/REPLAY.md, docs/TRACE.md). The file name sorts after wire_extstore.go on purpose: the module
// needs the audit log. Off in production: recording what people open and do is a decision of the operator (S-030).
func init() {
	i64 := func(v int64) *int64 { return &v }
	config.Default.Register(
		config.Key{Name: journey.KeyMode, Type: config.String, Default: "off", Hot: true, Tenant: true, Env: "NEBULA_JOURNEY_MODE",
			Enum:        []string{"off", "local", "server"},
			Description: "Journey telemetry (pages opened and actions taken, with the expected and observed result): off records nothing; local keeps a short list in the browser tab only (shown in the developer tools, never sent); server sends redacted steps to this server, stored per tenant and person. When unset it is local with server.dev or test mode and off otherwise. Only an operator can choose server. A tenant may lower it for itself, never raise it."},
		config.Key{Name: journey.KeyRetention, Type: config.Int, Default: 7, Min: i64(1), Max: i64(journey.MaxRetentionDays), Hot: true, Tenant: true, TenantBound: "max", Env: "NEBULA_JOURNEY_RETENTION_DAYS",
			Description: "Days a recorded journey is kept in server mode (at most 30)."},
		config.Key{Name: journey.KeySample, Type: config.Int, Default: 100, Min: i64(0), Max: i64(100), Hot: true, Tenant: true, TenantBound: "max", Env: "NEBULA_JOURNEY_SAMPLE_PERCENT",
			Description: "Percent of journeys recorded in server mode (chosen by journey id, so a journey is kept or dropped whole). A tenant may lower it, never raise it."},
	)
	RegisterServeModule(ServeModule{Name: "journey", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			o := journey.Options{Log: env.Log}
			if env.Services != nil {
				o.Audit = strictAudit{env.Services} // reads of other people's journeys fail closed when the audit log is missing (S-030)
			}
			if env.Config != nil {
				cf := env.Config
				o.Settings = func(ctx context.Context) journey.Settings { return journeySettings(cf, ctx, env.Dev) }
			}
			svc, err := journey.Open(env.DBDir, o)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			// User removal erases the person's journeys (S-029). Without the identity service there is no local user removal in this
			// process (people come from a proxy or test login and are removed elsewhere): the recording stays on and the operator is warned
			// that journeys then follow retention only.
			if env.Services != nil && env.Services.Identity != nil {
				claimUserData(env.Services.Identity, "journey", func(_ context.Context, tn, id string) error { return svc.DeleteUser(tn, id) })
			} else {
				env.Log.Warn("journey: identity is off, so user removal cannot erase journeys; they follow the retention period only")
			}
			svc.MarkErasureWired()
			return svc.Module(), svc, nil
		}
	}})
}

// journeyMode is the effective mode for the caller's tenant: the platform value (default local with dev or test mode, off elsewhere),
// which a tenant may only lower.
func journeyMode(cf *config.Config, ctx context.Context, dev bool) journey.Mode {
	m := journey.Mode(cf.String(journey.KeyMode))
	if cf.Source(journey.KeyMode) == config.LayerDefault && (dev || cf.Bool("server.dev") || cf.Bool("testmode.enabled")) {
		m = journey.ModeLocal
	}
	v := cf.For(ctx)
	if v.Overridden(journey.KeyMode) {
		return journey.Tighten(m, journey.Mode(v.String(journey.KeyMode)))
	}
	return m
}

func journeySettings(cf *config.Config, ctx context.Context, dev bool) journey.Settings {
	v := cf.For(ctx)
	return journey.Settings{Mode: journeyMode(cf, ctx, dev), RetentionDays: int(v.Int(journey.KeyRetention)), SamplePct: int(v.Int(journey.KeySample))}
}

// strictAudit forwards to the audit log and fails when it is not open (unlike lazyAudit): journey reads of other people need the record.
type strictAudit struct{ s *Services }

func (a strictAudit) Record(ctx context.Context, e audit.Entry) error {
	if a.s.Audit == nil {
		return errors.New("audit log is not open")
	}
	return a.s.Audit.Record(ctx, e)
}
