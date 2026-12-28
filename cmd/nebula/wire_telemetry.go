package main

import (
	"errors"
	"flag"
	"io"
	"net/http"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/corr"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/telemetry"
)

// `nebula serve --telemetry --otlp-endpoint http://collector:4318` exports request spans via OTLP/HTTP (JSON).
func init() {
	config.Default.Register(
		config.Key{Name: "telemetry.enabled", Type: config.Bool, Flag: "telemetry",
			Description: "Export request traces (OpenTelemetry OTLP/HTTP); needs telemetry.otlp_endpoint."},
		config.Key{Name: "telemetry.otlp_endpoint", Type: config.String, Flag: "otlp-endpoint", Env: "OTEL_EXPORTER_OTLP_ENDPOINT",
			Description: "OTLP/HTTP collector base URL, for example http://collector.example:4318."},
		config.Key{Name: "telemetry.no_tenant", Type: config.Bool, Flag: "telemetry-no-tenant",
			Description: "Do not put the tenant id on spans."},
		config.Key{Name: "telemetry.service_name", Type: config.String, Env: "OTEL_SERVICE_NAME", Default: "nebula",
			Description: "Service name reported on spans."},
	)
	RegisterServeModule(ServeModule{Name: "telemetry", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			cf := env.Config
			ep := cf.String("telemetry.otlp_endpoint")
			m := httpapi.Module{Name: "telemetry"}
			if !cf.Bool("telemetry.enabled") {
				return m, nil, nil
			}
			if ep == "" {
				return m, nil, errors.New("--telemetry needs --otlp-endpoint (or OTEL_EXPORTER_OTLP_ENDPOINT)")
			}
			exp, err := telemetry.New(telemetry.Config{Endpoint: ep, ServiceName: cf.String("telemetry.service_name"), Version: version, OmitTenant: cf.Bool("telemetry.no_tenant")})
			if err != nil {
				return m, nil, err
			}
			corr.SetSpanSink(exp.Record) // child spans: query path, extension host calls, background jobs (X43.2)
			hooks.auth = append(hooks.auth, telemetry.WrapAuth)
			hooks.handler = append(hooks.handler, func(h http.Handler) http.Handler { return exp.Middleware(h) })
			env.Log.Info("telemetry enabled", "endpoint", ep)
			return m, exp, nil
		}
	}})
}
