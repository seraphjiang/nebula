package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"slices"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/alerting"
	"nebula.dev/nebula/core/server/alerting/alertingapi"
	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/notify"
	"nebula.dev/nebula/core/server/query"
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
				o.Enabled = func(ctx context.Context, tn string) bool { return notifyView(cf, ctx, tn).Bool(alerting.KeyEnabled) }
				o.HistoryDays = func(ctx context.Context, tn string) int {
					return int(notifyView(cf, ctx, tn).Int(alerting.KeyHistoryDays))
				}
			}
			if env.Services.Identity != nil {
				o.Principals = schedulerPrincipals{env.Services.Identity} // a silence is checked against its author's rights each time it applies
			}
			o.Jobs = groupJobs{}           // approving a group makes its evaluation job (X25.p13-1); the scheduler is looked up when used
			o.Notify = lateAlertNotifier{} // the notification service is built later than this one; it is looked up when a change is sent
			svs := env.Services
			o.Query = func(ctx context.Context, q alerting.QueryRequest) ([]connector.Frame, error) {
				if svs == nil || svs.Datasources == nil { // the data sources are wired by a later module: looked up when a rule runs
					return nil, apierr.New(503, "unavailable", "data sources are not available on this server", "Ask an operator.")
				}
				return alertQuery(svs.Datasources)(ctx, q)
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
				// `use` first: whoever lacks it learns only that (an identity they cannot see and one that does not exist answer alike), and never its purpose or state
				if err := currentSvcid.RequireUse(ctx, p, id); err != nil {
					var ae *apierr.Error
					if errors.As(err, &ae) && (ae.Code == "forbidden_resource" || ae.Code == "not_found") {
						_, name := currentSvcid.Standing(ctx, p, id)
						return &alerting.IdentityUseError{Name: name, Cause: err}
					}
					return err
				}
				x, err := currentSvcid.Lookup(ctx, p, id)
				if err != nil {
					return err
				}
				if x.PurposeKind != "alert" || x.State != "active" {
					return apierr.Validation("a rule group is bound to an active service identity made for alerts", "Create one with the purpose 'alert' on the Access page.")
				}
				return nil
			}
			o.IdentityStanding = func(ctx context.Context, p tenant.Principal, id string) (bool, string) {
				if currentSvcid == nil {
					return false, ""
				}
				return currentSvcid.Standing(ctx, p, id)
			}
			o.DatasourceID = func(ctx context.Context, tn, ref string) (string, error) {
				if svs == nil || svs.Datasources == nil {
					return "", apierr.New(503, "unavailable", "data sources are not available on this server", "Ask an operator.")
				}
				id, err := svs.Datasources.ResolveRef(ctx, ref)
				if errors.Is(err, datasource.ErrAmbiguousRef) {
					return "", alerting.ErrAmbiguousDatasource
				}
				return id, err
			}
			o.IdentityCanQuery = func(ctx context.Context, _ tenant.Principal, id, ds string) (bool, error) {
				if currentSvcid == nil {
					return false, apierr.New(503, "unavailable", "service identities are not available on this server", "Ask an operator.")
				}
				x, err := currentSvcid.Get(ctx, id)
				if err != nil {
					return false, err
				}
				return slices.Contains(x.Scopes, "query") && (ds == "" || x.Datasources.Has(ds)), nil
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

// lateAlertNotifier hands the evaluator's notices to the notification service once it exists (nothing is sent before; the evaluator audits a refusal).
type lateAlertNotifier struct{}

func (lateAlertNotifier) SendCore(ctx context.Context, tn, sender string, req notify.SendRequest) (*notify.SendResult, error) {
	if currentNotify == nil {
		return nil, apierr.New(503, "unavailable", "notifications are not available on this server", "Ask an operator.")
	}
	return currentNotify.SendCore(ctx, tn, sender, req)
}

func (lateAlertNotifier) Signal(ctx context.Context, tn, name, template string, vars map[string]any, about string) int {
	if currentNotify == nil {
		return 0
	}
	return currentNotify.Signal(ctx, tn, name, template, vars, about)
}

// alertQuery runs the query of a rule through the query router as the principal in ctx (the evaluator narrows it to the rule's author). A rule
// written inline has no language: it takes the first language of its data source's type, which is the only one for the common types.
func alertQuery(ds *datasource.Service) alerting.QueryFunc {
	return func(ctx context.Context, q alerting.QueryRequest) ([]connector.Frame, error) {
		lang := q.Language
		if lang == "" {
			info, err := ds.Router().Exec.Datasource(ctx, q.Datasource)
			if err != nil {
				return nil, err
			}
			if len(info.Languages) == 0 {
				return nil, apierr.Validation("the data source accepts no query language", "")
			}
			lang = info.Languages[0]
		}
		req := query.Request{Datasource: q.Datasource, Language: lang, Text: q.Text, Params: q.Params, MaxRows: q.MaxRows}
		if !q.From.IsZero() {
			req.TimeRange = &query.TimeRange{From: q.From.UTC().Format(time.RFC3339), To: q.To.UTC().Format(time.RFC3339)}
		}
		res, err := ds.RunQuery(ctx, req)
		if err != nil {
			return nil, err
		}
		return res.Frames, nil
	}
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
