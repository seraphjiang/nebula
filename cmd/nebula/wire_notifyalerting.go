package main

import (
	"context"
	"flag"
	"io"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/alerting"
	"nebula.dev/nebula/core/server/alerting/alertingapi"
	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

// Alerting store (X34.2d, ADR 0010, docs/ALERTING.md): rule groups, rules, alert instances and the insert only history. The evaluator
// (job kind alert.evaluate, X34.2e) and the router (X34.2d part 2) use this service. Level and limits come from configuration like the
// notification service; the file name sorts after wire_authz (the engine must exist) and before wire_svcid, so the identity service is looked up when used.
func init() {
	RegisterServeModule(ServeModule{Name: "alerting", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			eng, err := requireAuthz(env, "alerting")
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			o := alerting.Options{Log: env.Log, Authz: eng}
			if env.Services.Audit != nil {
				o.Audit = env.Services.Audit
			}
			if cf := env.Config; cf != nil {
				lvl := cf.String("serviceidentity.level") // the interim level until the security levels land (X37.2)
				o.Level = func(context.Context, string) string { return lvl }
				o.Labels = func(ctx context.Context, tn string) alerting.LabelRegistry {
					var reg alerting.LabelRegistry
					if v := notifyView(cf, ctx, tn).JSON(alerting.KeyLabels); v != "" {
						_ = jsonInto(v, &reg)
					}
					return reg
				}
				o.Limits = func(ctx context.Context, tn string) alerting.Limits {
					v := notifyView(cf, ctx, tn)
					return alerting.Limits{MaxRules: int(v.Int(alerting.KeyMaxRules)), MaxGroupRules: int(v.Int(alerting.KeyMaxGroupRules)), MaxSeries: int(v.Int(alerting.KeyMaxSeries)),
						GroupTimeout: time.Duration(v.Int(alerting.KeyGroupTimeoutSec)) * time.Second, EvalBudgetPerMin: int(v.Int(alerting.KeyEvalBudgetPerMin)),
						ErrorPauseAfter: int(v.Int(alerting.KeyErrorPauseAfter)), NoDataRounds: int(v.Int(alerting.KeyNoDataRounds))}
				}
				o.HistoryDays = func(ctx context.Context, tn string) int {
					return int(notifyView(cf, ctx, tn).Int(alerting.KeyHistoryDays))
				}
			}
			if env.Services.Identity != nil {
				o.Principals = schedulerPrincipals{env.Services.Identity} // a silence is checked against its author's rights each time it applies
			}
			o.ChannelCheck = func(ctx context.Context, tn, channel string, recipients []string) error {
				if currentNotify == nil {
					return apierr.New(503, "unavailable", "notifications are not available on this server", "Ask an operator.")
				}
				return currentNotify.CheckRecipients(ctx, tn, channel, recipients)
			}
			o.IdentityOK = func(ctx context.Context, p tenant.Principal, id string) error {
				if currentSvcid == nil {
					return apierr.New(503, "unavailable", "service identities are not available on this server", "Ask an operator.")
				}
				x, err := currentSvcid.Get(ctx, id)
				if err != nil {
					return err
				}
				if x.PurposeKind != "alert" || x.State != "active" {
					return apierr.Validation("a rule group is bound to an active service identity made for alerts", "Create one with the purpose 'alert' on the Access page.")
				}
				return currentSvcid.RequireUse(ctx, p, id)
			}
			svc, err := alerting.Open(env.DBDir, o)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			currentAlerting = svc
			c := &alertingCloser{svc: svc}
			c.ctx, c.cancel = context.WithCancel(context.Background())
			c.wg.Add(1)
			go func() {
				defer c.wg.Done()
				t := time.NewTicker(time.Hour)
				defer t.Stop()
				for {
					select {
					case <-c.ctx.Done():
						return
					case <-t.C:
						svc.SweepAll(c.ctx)
					}
				}
			}()
			return alertingapi.Module(svc), c, nil
		}
	}})
}

// currentAlerting is the alerting store (nil when it is not served); the evaluator and the router use it.
var currentAlerting *alerting.Service

type alertingCloser struct {
	svc    *alerting.Service
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once
}

func (c *alertingCloser) Close() error {
	c.once.Do(c.cancel)
	c.wg.Wait()
	return c.svc.Close()
}
