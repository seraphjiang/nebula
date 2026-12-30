package main

import (
	"context"
	"flag"
	"io"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/feedback"
	"nebula.dev/nebula/core/server/httpapi"
)

// Feedback (X26): the API behind the nebula.feedback extension. The file name sorts after wire_extstore.go on purpose: the
// module needs the audit log.
func init() {
	i64 := func(v int64) *int64 { return &v }
	config.Default.Register(
		config.Key{Name: feedback.KeyEnabled, Type: config.Bool, Default: true, Hot: true, Env: "NEBULA_FEEDBACK_ENABLED",
			Description: "Allow signed-in users to send feedback (a note, an optional screenshot and optional page context) to the admins of their tenant."},
		config.Key{Name: feedback.KeyRatePerHour, Type: config.Int, Default: 20, Min: i64(0), Max: i64(1000), Hot: true, Env: "NEBULA_FEEDBACK_RATE_PER_HOUR",
			Description: "Most feedback items one user can send per hour (0 = no limit)."},
		config.Key{Name: feedback.KeyImageMaxKB, Type: config.Int, Default: 512, Min: i64(16), Max: i64(700), Hot: true, Env: "NEBULA_FEEDBACK_IMAGE_MAX_KB",
			Description: "Largest screenshot accepted, in KB after the browser re-encoded it (the request body ceiling of the server is 1 MiB, so the maximum is 700)."},
		config.Key{Name: feedback.KeyQuotaMB, Type: config.Int, Default: 200, Min: i64(1), Max: i64(100000), Hot: true, Env: "NEBULA_FEEDBACK_TENANT_QUOTA_MB",
			Description: "Total screenshot storage per tenant, in MB. When it is full new feedback is refused until an admin deletes handled items."},
		config.Key{Name: feedback.KeyMaxItems, Type: config.Int, Default: 5000, Min: i64(1), Max: i64(1000000), Hot: true, Env: "NEBULA_FEEDBACK_MAX_ITEMS",
			Description: "Most feedback items kept per tenant."},
		config.Key{Name: feedback.KeyUserMaxItems, Type: config.Int, Default: 50, Min: i64(0), Max: i64(100000), Hot: true, Env: "NEBULA_FEEDBACK_USER_MAX_ITEMS",
			Description: "Most feedback items one person keeps stored (0 = no per person cap). Counted inside the tenant limit, so one person cannot fill it."},
		config.Key{Name: feedback.KeyUserQuotaMB, Type: config.Int, Default: 20, Min: i64(0), Max: i64(100000), Hot: true, Env: "NEBULA_FEEDBACK_USER_QUOTA_MB",
			Description: "Screenshot storage one person may use, in MB (0 = no per person cap). Counted inside the tenant quota."},
	)
	RegisterServeModule(ServeModule{Name: "feedback", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			o := feedback.Options{Log: env.Log}
			if env.Services != nil && env.Services.Audit != nil {
				o.Audit = env.Services.Audit
			}
			if env.Config != nil {
				cf := env.Config
				o.Limits = func(ctx context.Context) feedback.Limits {
					v := cf.For(ctx)
					return feedback.Limits{Enabled: v.Bool(feedback.KeyEnabled), RatePerHour: int(v.Int(feedback.KeyRatePerHour)), ImageMaxKB: int(v.Int(feedback.KeyImageMaxKB)),
						QuotaMB: int(v.Int(feedback.KeyQuotaMB)), MaxItems: int(v.Int(feedback.KeyMaxItems)),
						UserMaxItems: int(v.Int(feedback.KeyUserMaxItems)), UserQuotaMB: int(v.Int(feedback.KeyUserQuotaMB))}
				}
			}
			svc, err := feedback.Open(env.DBDir, o)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			if env.Services != nil && env.Services.Identity != nil {
				claimUserData(env.Services.Identity, "feedback", svc.EraseUser)
				countUserData(env.Services.Identity, svc.CountUser)
			}
			return svc.Module(), svc, nil
		}
	}})
}
