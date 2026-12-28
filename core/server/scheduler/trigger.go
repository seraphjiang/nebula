package scheduler

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/svcid"
	"nebula.dev/nebula/core/server/tenant"
)

var providerRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

func secretName(kid string) string { return "scheduler/trigger-key/" + kid }

// tenantCtx is the system context of one tenant, for the vault (which keys its rows by the tenant of the context). It carries no user.
func tenantCtx(ctx context.Context, tenantID string) context.Context {
	return tenant.WithPrincipal(ctx, tenant.Principal{TenantID: tenantID})
}

// IssuedKey is returned once, when a trigger key is created or rotated. The secret is never readable again.
type IssuedKey struct {
	Kid      string `json:"kid"`
	Provider string `json:"provider"`
	Secret   string `json:"secret"`
	// PreviousValidUntil is when the key this one replaced stops working (the overlap that lets a provider switch over).
	PreviousValidUntil time.Time `json:"previousValidUntil,omitempty"`
}

// RotateTriggerKey creates the trigger key of the caller's tenant for a provider. A key that was active becomes `previous` and stays
// valid for the overlap (24 hours by default) so a cloud adapter can be updated without a gap. The caller is a tenant admin; at
// standard and strict a recent step-up is needed (C7), at hardened four eyes, which are not available yet (fail closed). The secret
// goes to the vault under the tenant and is returned once.
func (s *Service) RotateTriggerKey(ctx context.Context, provider string) (*IssuedKey, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if !p.HasScope("admin") {
		return nil, apierr.Forbidden("insufficient_scope", "this operation needs the 'admin' scope", "Use an administrator session.")
	}
	if p.AuthMethod != tenant.AuthSession { // trigger keys are handled by a person at a browser, never by a token or an agent
		return nil, apierr.Forbidden("session_required", "a trigger key is handled by a signed-in administrator", "Sign in and try again.")
	}
	if !providerRe.MatchString(provider) {
		return nil, apierr.Validation("the provider id is not valid", "Use lower case letters, digits, dots, dashes and underscores.")
	}
	if s.o.Secrets == nil {
		return nil, apierr.New(503, "unavailable", "the credential vault is not available", "Ask an operator.")
	}
	switch s.level(ctx, p.TenantID) {
	case "hardened":
		return nil, apierr.New(501, "four_eyes_unavailable", "a second approver is needed at this security level and approvals by two people are not available yet", "Ask an operator.")
	case "standard", "strict":
		if s.o.StepUp == nil || !s.o.StepUp(ctx, p) {
			return nil, apierr.Forbidden("step_up_required", "confirm your identity again to change a trigger key", "Confirm your password or passkey and try again.")
		}
	}
	return s.issueKey(ctx, p.TenantID, provider)
}

// issueKey creates the active trigger key of a tenant and provider (the caller has checked who may ask: an administrator through
// RotateTriggerKey, or the core itself for the provider it hosts, see localKey).
func (s *Service) issueKey(ctx context.Context, tenantID, provider string) (*IssuedKey, error) {
	now := s.o.Now()
	lim := s.limits(ctx, tenantID)
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, apierr.Internal()
	}
	idb := make([]byte, idRandomBytes)
	_, _ = rand.Read(idb)
	k := &TriggerKey{Kid: triggerKeyPrefix + b32.EncodeToString(idb)[:26], Tenant: tenantID, Provider: provider, Status: KeyActive, CreatedAt: now}
	old, err := s.db.listKeys(ctx, tenantID, provider)
	if err != nil {
		return nil, apierr.Internal()
	}
	out := &IssuedKey{Kid: k.Kid, Provider: provider, Secret: base64.RawURLEncoding.EncodeToString(raw)}
	err = s.auditThen(ctx, audit.Entry{Action: "scheduler.trigger_key.rotate", Target: "scheduler/trigger-key/" + k.Kid, Detail: map[string]any{"provider": provider, "previous": len(old)}}, func() error {
		if err := s.o.Secrets.Put(tenantCtx(ctx, tenantID), secretName(k.Kid), map[string]string{"secret": out.Secret}); err != nil {
			return err
		}
		if err := s.db.insertKey(ctx, k); err != nil {
			_ = s.o.Secrets.Delete(tenantCtx(ctx, tenantID), secretName(k.Kid))
			return err
		}
		for _, o := range old {
			until := now.Add(lim.KeyOverlap)
			if o.Status == KeyPrev && o.ValidUntil.Before(until) {
				until = o.ValidUntil // a key already on its way out is not extended
			}
			if err := s.db.setKeyStatus(ctx, o.Kid, KeyPrev, until, now); err != nil {
				return err
			}
			out.PreviousValidUntil = until
		}
		return nil
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// RevokeTriggerKey ends a key at once (the secret is deleted from the vault, so even a cached row cannot verify).
func (s *Service) RevokeTriggerKey(ctx context.Context, kid string) error {
	p, err := principalOf(ctx)
	if err != nil {
		return err
	}
	if !p.HasScope("admin") {
		return apierr.Forbidden("insufficient_scope", "this operation needs the 'admin' scope", "Use an administrator session.")
	}
	if p.AuthMethod != tenant.AuthSession { // like rotation: handled by a signed-in administrator, never by a token or an agent (R76-05)
		return apierr.Forbidden("session_required", "a trigger key is handled by a signed-in administrator", "Sign in and try again.")
	}
	k, err := s.db.getKey(ctx, kid)
	if err != nil || k.Tenant != p.TenantID {
		return apierr.NotFound("no such trigger key", "")
	}
	return mapErr(s.auditThen(ctx, audit.Entry{Action: "scheduler.trigger_key.revoke", Target: "scheduler/trigger-key/" + kid, Detail: map[string]any{"provider": k.Provider}}, func() error {
		if err := s.db.setKeyStatus(ctx, kid, KeyRevoked, time.Time{}, s.o.Now()); err != nil {
			return err
		}
		return s.o.Secrets.Delete(tenantCtx(ctx, p.TenantID), secretName(kid))
	}))
}

// ---- the trigger ----

// TriggerRequest is one request to the trigger endpoint: the raw body and where it came from.
type TriggerRequest struct {
	Body       []byte
	RemoteAddr string
	Header     http.Header
	// internal marks the request of the clock this process hosts (Service.Fire, never settable over HTTP: the field is unexported). It skips
	// the per address accounting, which exists for anonymous callers and is shared by every client behind a local proxy (R82-02); the global
	// bound, the signature and the key limit still apply.
	internal bool
}

// TriggerResult is the answer to an accepted trigger. State is the run's state now; Replayed is true when the run key was known.
type TriggerResult struct {
	RunID    string `json:"runId"`
	State    string `json:"state"`
	Replayed bool   `json:"replayed"`
}

// errRejected is the one answer to everything that is wrong with a trigger and that must not reveal what: 401 without detail.
func errRejected() error {
	return apierr.New(http.StatusUnauthorized, "unauthenticated", "the trigger was not accepted", "")
}

// Trigger is Service.Trigger of SCHEDULER 5. The order of the limits is part of the design (R72-03, R73-01) and each step is tested:
//
//  1. a global bound on triggers in flight, and the per source address check that counts only FAILED verifications (a valid request is
//     never refused for its volume while the address is inside its failure allowance); allowlisted ranges are exempt from the failure
//     penalty but not from the global bound or the signature;
//  2. parse and size cap;
//  3. the signature, constant time; an unknown kid and a bad signature are failures of the address;
//  4. only now the request is counted against the key: max(60, 2 x jobs x 60 / minIntervalSec) a minute, derived from the tenant's own
//     job count and interval floor;
//  5. time window, provider, job, occurrence of the stored schedule, run key;
//  6. the unique run key: a known key returns the existing run (replayed).
//
// The tenant is the tenant of the key. Nothing in the body names one.
func (s *Service) Trigger(ctx context.Context, req TriggerRequest) (*TriggerResult, error) {
	now := s.o.Now()
	base := s.limits(ctx, "")
	if !s.infl.enter(base.TriggerMaxInFlight) {
		return nil, apierr.RateLimited("too many triggers at once", "Retry shortly.", time.Second)
	}
	held := true
	release := func() {
		if held {
			held = false
			s.infl.leave()
		}
	}
	defer release()

	var trusted, sources []netip.Prefix
	if s.o.TrustedProxies != nil {
		trusted = s.o.TrustedProxies()
	}
	if s.o.TriggerSources != nil {
		sources = s.o.TriggerSources()
	}
	addr, addrKey := s.source(req, trusted)
	if req.internal {
		addr, addrKey = netip.Addr{}, ""
	}
	allowlisted := false
	if addr.IsValid() {
		for _, p := range sources {
			if p.Contains(addr) {
				allowlisted = true
			}
		}
	}
	if !allowlisted && addrKey != "" {
		if wait := s.addr.blockedFor(addrKey, now); wait > 0 {
			return nil, apierr.RateLimited("too many failed triggers from this address", "Wait before sending again.", wait)
		}
	}
	// failure of verification: counts against the address unless the address is allowlisted
	fail := func() error {
		if !allowlisted && addrKey != "" { // a request whose source cannot be told is limited only by the global bound and the signature
			if s.addr.fail(addrKey, now, base.AddrFailuresPerMin, base.AddrBlock) {
				s.note("", "trigger.address_blocked", "address/"+addrKey, "denied")
			}
		} else if !allowlisted && !req.internal {
			release()               // R78-02: the delay must not hold a slot of the global bound, or the flood it slows would starve valid triggers
			s.holdUnattributed(ctx) // R77-03: no per address bucket exists, so a failure costs the sender time instead
		}
		return errRejected()
	}
	if len(req.Body) == 0 || len(req.Body) > MaxEnvelopeBytes {
		return nil, fail()
	}
	var env Envelope
	if err := json.Unmarshal(req.Body, &env); err != nil || env.V != 1 || env.Kid == "" || len(env.Kid) > 64 {
		return nil, fail()
	}
	k, err := s.db.getKey(ctx, env.Kid)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			return nil, apierr.New(503, "unavailable", "the scheduler is not available", "Retry shortly.")
		}
		s.note("", "trigger.bad_signature", "address/"+addrKey, "denied") // unknown kid: aggregated per address
		return nil, fail()
	}
	tctx := tenantCtx(ctx, k.Tenant)
	live := k.Status == KeyActive || (k.Status == KeyPrev && now.Before(k.ValidUntil))
	var secret []byte
	if live {
		m, err := s.o.Secrets.Get(tctx, secretName(k.Kid))
		if err == nil {
			secret, _ = base64.RawURLEncoding.DecodeString(m["secret"])
		}
	}
	if len(secret) == 0 || !env.Verify(secret) {
		s.note(k.Tenant, "trigger.bad_signature", "scheduler/trigger-key/"+k.Kid, "denied") // aggregated per key per minute
		return nil, fail()
	}
	// the signature held: from here the request belongs to the key
	lim := s.limits(tctx, k.Tenant)
	// what a verified envelope can still be refused for (expired, wrong time, unknown job) is counted per envelope, never against the
	// key: a captured envelope must not be able to use up the key's budget (R76-02)
	reject := func(action string) error {
		s.note(k.Tenant, action, "scheduler/trigger-key/"+k.Kid, "denied")
		if ok, retry := s.replay.allow("rej:"+env.Sig, lim.ReplayPerMinute, now); !ok {
			return apierr.RateLimited("this trigger was refused too often", "Do not send it again.", retry)
		}
		return errRejected()
	}
	iat, exp := time.Unix(env.Iat, 0), time.Unix(env.Exp, 0)
	if !exp.After(now.Add(-ClockSkew)) || exp.Sub(iat) > MaxEnvelopeTTL || exp.Before(iat) || iat.After(now.Add(ClockSkew)) {
		return nil, reject("trigger.expired")
	}
	if s.o.Provider != nil {
		if id, switching := s.o.Provider(tctx, k.Tenant); switching || id != k.Provider {
			return nil, reject("trigger.wrong_provider")
		}
	}
	at, err := time.Parse(time.RFC3339Nano, env.At)
	if err != nil {
		return nil, errRejected()
	}
	at = at.UTC()
	job, err := s.db.getJob(ctx, k.Tenant, env.Job) // the tenant is the key's: another tenant's job is a missing one
	if err != nil || job.State == StateDisabled {
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, apierr.New(503, "unavailable", "the scheduler is not available", "Retry shortly.")
		}
		return nil, reject("trigger.unknown_job")
	}
	window := max(lim.CatchUpWindow, 10*time.Minute)
	if at.Before(now.Add(-window)) || at.After(now.Add(ClockSkew)) || !jobHasOccurrence(job, at) {
		return nil, reject("trigger.off_schedule") // a valid signature for a time that is not ours
	}
	key := SchedKey(k.Tenant, job.ID, at)
	if env.Key != key {
		return nil, reject("trigger.off_schedule")
	}
	// a known run key is a replay: it is limited per run key (small), and never counted against the key's budget (R76-02)
	if old, err := s.db.getRunByKey(ctx, k.Tenant, key); err == nil {
		if ok, retry := s.replay.allow("run:"+key, lim.ReplayPerMinute, now); !ok {
			s.note(k.Tenant, "trigger.replay_limited", "scheduler/trigger-key/"+k.Kid, "denied")
			return nil, apierr.RateLimited("this occurrence was sent too often", "It already has a run; do not send it again.", retry)
		}
		s.note(k.Tenant, "trigger.replay", "scheduler/trigger-key/"+k.Kid, "ok")
		s.countReplay(k, now)
		return &TriggerResult{RunID: old.ID, State: old.State, Replayed: true}, nil
	}
	jobs, _ := s.db.countJobs(ctx, k.Tenant)
	limit := max(60, 2*jobs*60/int(max(lim.MinIntervalSec, 1)))
	if ok, retry := s.keys.allow(k.Kid, limit, now); !ok {
		s.note(k.Tenant, "trigger.rate_limited", "scheduler/trigger-key/"+k.Kid, "denied")
		return nil, apierr.RateLimited("too many triggers for this key", "Retry after the given time; the envelope stays valid until it expires.", retry)
	}
	r := &Run{ID: newID(runIDPrefix), Tenant: k.Tenant, JobID: job.ID, JobVersion: job.Version, Class: ClassSched, RunKey: key, ScheduledFor: at, TriggerSource: SourceSchedule,
		StartedBy: "scheduler:" + k.Provider, IdentityType: job.Identity.Type, IdentityID: job.Identity.ID, State: RunQueued, CreatedAt: now}
	got, existing, err := s.startRun(tctx, job, r)
	if err != nil {
		return nil, apierr.New(503, "unavailable", "the scheduler is not available", "Retry shortly.")
	}
	if existing { // lost a race with another request for the same occurrence
		s.note(k.Tenant, "trigger.replay", "scheduler/trigger-key/"+k.Kid, "ok")
		s.countReplay(k, now)
	}
	return &TriggerResult{RunID: got.ID, State: got.State, Replayed: existing}, nil
}

// UnattributedFailureDelay is how long a failed request is held when no client address can be told. MaxHeldUnattributed bounds how many
// requests are held at once, so the delay cannot pin more than that many goroutines: beyond it the failure is answered at once.
var UnattributedFailureDelay = 250 * time.Millisecond

const MaxHeldUnattributed = 64

func (s *Service) holdUnattributed(ctx context.Context) {
	if !s.slow.enter(MaxHeldUnattributed) {
		return
	}
	defer s.slow.leave()
	t := time.NewTimer(s.holdFor)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// source resolves where a request came from with the shared resolver (trusted proxies, forwarded chain read from the right, IPv6 by /64).
// A peer that is not an IP address (a unix socket) is the proxy by definition when trusted proxies are configured, so its forwarded chain
// is read. When no client address can be told (no forwarded entry, or the peer is itself a proxy with nothing behind it) the key is "":
// no per address limit applies to such a request, because one shared bucket could be filled by an anonymous caller and lock every
// provider out (R76-01). The global bound and the signature still apply.
func (s *Service) source(req TriggerRequest, trusted []netip.Prefix) (netip.Addr, string) {
	h := req.Header
	if h == nil {
		h = http.Header{}
	}
	r := &http.Request{RemoteAddr: req.RemoteAddr, Header: h}
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		host = req.RemoteAddr
	}
	if _, perr := netip.ParseAddr(strings.TrimSpace(host)); perr != nil {
		if len(trusted) == 0 {
			s.warnOnce("the trigger endpoint sees peers that are not IP addresses and no auth.trusted_proxies is set, so no per address limit applies")
			return netip.Addr{}, ""
		}
		r.RemoteAddr = trusted[0].Addr().String() + ":0"
	}
	a := svcid.SourceResolver{Trusted: trusted}.Addr(r)
	if !a.IsValid() {
		return netip.Addr{}, ""
	}
	for _, p := range trusted {
		if p.Contains(a) {
			return a, "" // only a proxy is known: not attributable
		}
	}
	return a, svcid.Bucket(a)
}

func (s *Service) warnOnce(msg string) {
	s.warned.Do(func() { s.log.Warn("scheduler: " + msg) })
}

func jobHasOccurrence(j *Job, at time.Time) bool {
	for _, sc := range j.Schedules {
		if c, err := Compile(sc); err == nil && c.IsOccurrence(at) {
			return true
		}
	}
	return false
}

// countReplay raises a health warning when one key replays more than 20 times in an hour (a provider that retries without
// bound or an attacker with a captured envelope). The warning is an audit row, once per hour per key.
func (s *Service) countReplay(k *TriggerKey, now time.Time) {
	s.replayMu.Lock()
	defer s.replayMu.Unlock()
	h := now.Unix() / 3600
	c := s.replays[k.Kid]
	if c == nil || c.hour != h {
		if len(s.replays) > 10000 {
			clear(s.replays)
		}
		c = &replayCount{hour: h}
		s.replays[k.Kid] = c
	}
	c.n++
	if c.n == 21 {
		s.emit(context.Background(), []audit.Entry{{Action: "scheduler.replay_alarm", Target: "scheduler/trigger-key/" + k.Kid, Outcome: "denied", Tenant: k.Tenant, Actor: "scheduler",
			Detail: map[string]any{"replaysPerHour": 21}}})
	}
}
