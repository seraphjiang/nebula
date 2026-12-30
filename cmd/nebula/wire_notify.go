package main

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"sort"
	"sync"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/notify"
	"nebula.dev/nebula/core/server/notify/notifyapi"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/tenant"
)

// Notifications (X34.2b, ADR 0010, docs/NOTIFICATIONS.md): channels, the delivery queue and the dispatcher with the guarded egress dialer. The file
// name sorts after wire_authz, wire_extstore (the audit log) and wire_auth; the vault (wire_vault) is built later, so secrets are looked up when
// used. Channel types come from the installed, enabled extensions (`contributes.notifications`).
func init() {
	RegisterServeModule(ServeModule{Name: "notify", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			eng, err := requireAuthz(env, "notify")
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			o := notify.Options{Log: env.Log, Redact: redact.Default(), Secrets: lazySecrets{env.Services}, Authz: eng}
			if env.Services.Audit != nil {
				o.Audit = env.Services.Audit
			}
			if cf := env.Config; cf != nil {
				wireNotifyConfig(cf, &o)
			}
			// the routing policy (X34.2d-2): the alerting module is built after this one (file name order), so it is looked up when used
			o.Receivers = func(ctx context.Context, tn, id string) (string, []string, bool) {
				if currentAlerting == nil {
					return "", nil, false
				}
				rt, ok := currentAlerting.ResolveReceiver(ctx, tn, id)
				return rt.Channel, rt.Recipients, ok
			}
			o.InUse = func(ctx context.Context, tn, channel string) []string {
				if currentAlerting == nil {
					return nil
				}
				return currentAlerting.ChannelsInUse(ctx, tn, channel)
			}
			o.SystemSilenced = func(ctx context.Context, tn string) bool {
				return currentAlerting != nil && currentAlerting.SystemSilenced(ctx, tn)
			}
			if env.Cat != nil {
				o.Types = func(ctx context.Context, id string) (notify.ChannelType, bool) { return channelTypeFor(ctx, env, id) }
			}
			svc, err := notify.Open(env.DBDir, o)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			currentNotify = svc
			if env.Services.Identity != nil { // R149-01: a removed person leaves every channel's allowlist
				countUserData(env.Services.Identity, func(ctx context.Context, tn, id string) (map[string]int, error) {
					return svc.CountUser(ctx, tn, id, tenant.AddressesFrom(ctx))
				})
				claimUserData(env.Services.Identity, "notify", func(ctx context.Context, tn, id string) error {
					return svc.EraseUser(ctx, tn, id, tenant.AddressesFrom(ctx))
				})
			}
			c := &notifyCloser{svc: svc}
			c.ctx, c.cancel = context.WithCancel(context.Background())
			c.wg.Add(1)
			go func() { defer c.wg.Done(); svc.Run(c.ctx) }()
			return notifyapi.Module(svc), c, nil
		}
	}})
}

// notifyView is the configuration of one tenant. The dispatcher, the storm sweep and the signals run on a background context with no principal,
// and config.For takes the tenant from the principal, so the tenant argument of every option function becomes one here (R89-01); a context that
// already carries a principal (a request) is left alone.
func notifyView(cf *config.Config, ctx context.Context, tn string) config.View {
	if _, ok := tenant.PrincipalFrom(ctx); !ok && tn != "" {
		ctx = tenant.WithPrincipal(ctx, tenant.Principal{TenantID: tn, UserID: "_notify", AuthMethod: tenant.AuthService})
	}
	return cf.For(ctx)
}

// wireNotifyConfig reads the notification limits and policy keys live, per tenant.
func wireNotifyConfig(cf *config.Config, o *notify.Options) {
	lvl := cf.String("serviceidentity.level") // the interim level until the security levels land (X37.2), like service identities
	o.Level = func(context.Context, string) string { return lvl }
	o.NoEffects = noEffects(cf)
	o.ThirdParty = func(ctx context.Context, tn string) bool { return notifyView(cf, ctx, tn).Bool(notify.KeyThirdParty) }
	o.AllowedHosts = func(context.Context) []string { return cf.List(notify.KeyAllowedHosts) }
	o.InternalHosts = func(context.Context) []string { return cf.List(notify.KeyInternalHosts) }
	o.Origin = func(ctx context.Context, tn string) string {
		return notifyView(cf, ctx, tn).String(notify.KeyLinkOrigin)
	}
	o.SystemReceivers = func(ctx context.Context, tn string) []string {
		return notifyView(cf, ctx, tn).List(notify.KeySystemReceivers)
	}
	o.Limits = func(ctx context.Context, tn string) notify.Limits {
		v := notifyView(cf, ctx, tn)
		return notify.Limits{TenantPerMin: int(v.Int(notify.KeyRateTenantPerMin)), ChannelPerMin: int(v.Int(notify.KeyRateChannelPerMin)), RecipientPerHour: int(v.Int(notify.KeyRateRecipientHour)),
			MaxRecipients: int(v.Int(notify.KeyMaxRecipients)), StormThreshold: int(v.Int(notify.KeyStormThreshold)), QueueMax: int(v.Int(notify.KeyQueueMax)), RetryMax: int(v.Int(notify.KeyRetryMax))}
	}
}

// currentNotify is the notification service (nil when it is not served); alerting, reports and the scheduler send through it.
var currentNotify *notify.Service

type notifyCloser struct {
	svc    *notify.Service
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once
}

func (c *notifyCloser) Close() error {
	c.once.Do(c.cancel)
	c.wg.Wait()
	return c.svc.Close()
}

// lazySecrets reaches the vault, which is built after this module.
type lazySecrets struct{ s *Services }

func (l lazySecrets) get() (interface {
	Put(ctx context.Context, name string, values map[string]string) error
	Get(ctx context.Context, name string) (map[string]string, error)
	Delete(ctx context.Context, name string) error
}, error) {
	if l.s == nil || l.s.Secrets == nil {
		return nil, io.ErrClosedPipe
	}
	return l.s.Secrets, nil
}
func (l lazySecrets) Put(ctx context.Context, n string, v map[string]string) error {
	s, err := l.get()
	if err != nil {
		return err
	}
	return s.Put(ctx, n, v)
}
func (l lazySecrets) Get(ctx context.Context, n string) (map[string]string, error) {
	s, err := l.get()
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, n)
}
func (l lazySecrets) Delete(ctx context.Context, n string) error {
	s, err := l.get()
	if err != nil {
		return err
	}
	return s.Delete(ctx, n)
}

// channelTypeFor finds a channel type among the extensions the calling tenant runs and has enabled.
func channelTypeFor(ctx context.Context, env ServeEnv, id string) (notify.ChannelType, bool) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return notify.ChannelType{}, false
	}
	all := env.Cat.All()
	sort.Slice(all, func(i, j int) bool { return all[i].Manifest.ID < all[j].Manifest.ID })
	for _, e := range all {
		if e.Manifest == nil || len(e.Manifest.Contributes.Notifications) == 0 {
			continue
		}
		for _, n := range e.Manifest.Contributes.Notifications {
			if n.ID != id {
				continue
			}
			if _, ok := env.Cat.ForTenant(p.TenantID, e.Manifest.ID, e.Manifest.Version); !ok {
				continue
			}
			if env.Ext != nil {
				if on, err := env.Ext.Enabled(ctx, e.Manifest.ID); err != nil || !on {
					continue
				}
			}
			return toChannelType(e.Manifest.ID, n), true
		}
	}
	return notify.ChannelType{}, false
}

func toChannelType(ext string, n manifest.Notification) notify.ChannelType {
	ct := notify.ChannelType{ID: n.ID, Title: n.Title, Extension: ext, Protocol: n.Adapter.Protocol, Hosts: n.Egress.Hosts, Format: n.Format, MaxBody: n.Limits.MaxBodyBytes,
		PerMinute: n.Limits.MaxPerMinute, TimeoutMs: n.Limits.TimeoutMs, Recipients: n.Recipients.Kind}
	if r := n.Adapter.Request; r != nil {
		ct.Method, ct.ContentType, ct.BodyMap = r.Method, r.ContentType, r.BodyMap
	}
	if c := n.Adapter.Credential; c != nil {
		ct.CredSlot, ct.Inject = c.Slot, c.Inject
	}
	if len(n.ConfigSchema) > 0 {
		var sc struct {
			Properties map[string]struct {
				MaxLength int `json:"maxLength"`
			} `json:"properties"`
			Required []string `json:"required"`
		}
		if json.Unmarshal(n.ConfigSchema, &sc) == nil {
			req := map[string]bool{}
			for _, r := range sc.Required {
				req[r] = true
			}
			for k, p := range sc.Properties {
				if k == "host" { // the host is its own field of a channel (it is checked, pinned and shown), not a free setting
					continue
				}
				ct.Config = append(ct.Config, notify.ConfigField{Key: k, Required: req[k], Max: p.MaxLength})
			}
			sort.Slice(ct.Config, func(i, j int) bool { return ct.Config[i].Key < ct.Config[j].Key })
		}
	}
	return ct
}

var _ = config.Default
