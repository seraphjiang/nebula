package main

import (
	"errors"
	"flag"
	"io"
	"net/http"

	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/telemetry"
)

// `nebula serve --telemetry --otlp-endpoint http://collector:4318` exports request spans via OTLP/HTTP (JSON).
func init() {
	RegisterServeModule(ServeModule{Name: "telemetry", Flags: func(fs *flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		on := fs.Bool("telemetry", false, "export request traces (OpenTelemetry OTLP/HTTP); needs --otlp-endpoint")
		ep := fs.String("otlp-endpoint", envOr("OTEL_EXPORTER_OTLP_ENDPOINT", ""), "OTLP/HTTP collector base URL, e.g. http://localhost:4318")
		noTenant := fs.Bool("telemetry-no-tenant", false, "do not put the tenant id on spans")
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			m := httpapi.Module{Name: "telemetry"}
			if !*on {
				return m, nil, nil
			}
			if *ep == "" {
				return m, nil, errors.New("--telemetry needs --otlp-endpoint (or OTEL_EXPORTER_OTLP_ENDPOINT)")
			}
			exp, err := telemetry.New(telemetry.Config{Endpoint: *ep, ServiceName: envOr("OTEL_SERVICE_NAME", "nebula"), Version: version, OmitTenant: *noTenant})
			if err != nil {
				return m, nil, err
			}
			hooks.auth = append(hooks.auth, telemetry.WrapAuth)
			hooks.handler = append(hooks.handler, func(h http.Handler) http.Handler { return exp.Middleware(h) })
			env.Log.Info("telemetry enabled", "endpoint", *ep)
			return m, exp, nil
		}
	}})
}
