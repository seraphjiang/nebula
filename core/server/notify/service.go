package notify

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/tenant"
)

// Auditor records audit rows. Channel changes are refused without one (fail closed, like the other control planes).
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Secrets is the vault (the same shape the datasource module uses).
type Secrets interface {
	Put(ctx context.Context, name string, values map[string]string) error
	Get(ctx context.Context, name string) (map[string]string, error)
	Delete(ctx context.Context, name string) error
}

// Options configure the service. Every hook that is nil takes the safe answer.
type Options struct {
	Authz   *authz.Engine
	Audit   Auditor
	Secrets Secrets
	Redact  *redact.Engine
	Dialer  *Dialer
	// Types looks up a channel type (from the installed, enabled extensions). Nil: no type exists.
	Types func(ctx context.Context, id string) (ChannelType, bool)
	// Level returns the security level of the tenant (nil: standard). StepUp reports a recent confirmation of identity (nil: never, so above
	// `open` creating and changing channels is refused, fail closed until X32.3).
	Level  func(ctx context.Context, tenantID string) string
	StepUp func(ctx context.Context, p tenant.Principal) bool
	// Origin is the tenant's own origin ("https://nebula.example"), the base of every link in a message. Nil: relative links only.
	Origin func(ctx context.Context, tenantID string) string
	// Limits, ThirdParty, AllowedHosts, InternalHosts read the config keys live (nil: the defaults, no third party, no restriction).
	Limits        func(ctx context.Context, tenantID string) Limits
	ThirdParty    func(ctx context.Context, tenantID string) bool
	AllowedHosts  func(ctx context.Context) []string
	InternalHosts func(ctx context.Context) []string
	// InUse lists what refers to a channel (the routing policy of X34.2d); a channel in use cannot be deleted.
	InUse func(ctx context.Context, tenantID, channelID string) []string
	// SystemReceivers lists the channel ids that get system class notices (config `notify.system.receivers`). Nil or empty: nothing leaves.
	SystemReceivers func(ctx context.Context, tenantID string) []string
	// Receivers resolves a receiver of the routing policy (alerting, X34.2d-2) to a channel id (empty: banner only, nothing leaves) and the
	// recipients it names. Nil: no receiver resolves (refused with `policy`).
	Receivers func(ctx context.Context, tenantID, receiver string) (channel string, recipients []string, ok bool)
	// SystemSilenced says that system class notices are muted by an administrator for the tenant now (alerting.system.silence, at most 4 hours).
	SystemSilenced func(ctx context.Context, tenantID string) bool
	Now            func() time.Time
	Log            *slog.Logger
	// DialPort replaces the port of every request. For unit tests with a local TLS server only; never set from configuration.
	DialPort int
	// NoEffects (R92-06) stops every outbound delivery: Tick claims nothing, so queued messages stay queued. For the predeploy smoke run on a copy of live data.
	NoEffects bool
}

// Service is the notification core.
type Service struct {
	o  Options
	db *db

	probeMu sync.Mutex
	probing map[string]time.Time // channel key to the start of the probe the circuit breaker lets through
}

// Open opens the module database in dir (empty: memory).
func Open(dir string, o Options) (*Service, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.Dialer == nil {
		o.Dialer = NewDialer(DialerOptions{})
	}
	d, err := openDB(dir)
	if err != nil {
		return nil, err
	}
	return &Service{o: o, db: d}, nil
}

// Close closes the database.
func (s *Service) Close() error { return s.db.Close() }

var idAlphabet = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

func newID(prefix string) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return prefix + idAlphabet.EncodeToString(b)[:26]
}

// ChannelIDPattern is the shape of a channel id (also in the OpenAPI spec).
var ChannelIDPattern = regexp.MustCompile(`^nc_[a-z2-7]{26}$`)

// ---- levels, step-up, audit ----

func (s *Service) level(ctx context.Context, tn string) string {
	if s.o.Level != nil {
		switch l := s.o.Level(ctx, tn); l {
		case "open", "standard", "strict", "hardened":
			return l
		}
	}
	return "standard"
}

// strong is the approval strength of NOTIFICATIONS 4: none at open, step-up at standard and strict (refused until X32.3 provides it), four
// eyes at hardened (501 until X37.4).
func (s *Service) strong(ctx context.Context, p tenant.Principal, what string) error {
	switch s.level(ctx, p.TenantID) {
	case "hardened":
		return apierr.New(501, "four_eyes_unavailable", "a second approver is needed at this security level and approvals by two people are not available yet", "Ask an operator.")
	case "standard", "strict":
		if s.o.StepUp == nil || !s.o.StepUp(ctx, p) {
			return apierr.Forbidden("step_up_required", "confirm your identity again to "+what, "Sign in again and retry.")
		}
	}
	return nil
}

func (s *Service) auditThen(ctx context.Context, e audit.Entry, commit func() error) error {
	if s.o.Audit == nil {
		return apierr.New(503, "audit_unavailable", "the audit log is not available", "Try again later; nothing was changed.")
	}
	e.Outcome = "ok"
	if err := s.o.Audit.Record(ctx, e); err != nil {
		return apierr.New(503, "audit_unavailable", "the audit log is not available", "Try again later; nothing was changed.")
	}
	if err := commit(); err != nil {
		e.Outcome = "failed"
		_ = s.o.Audit.Record(ctx, e)
		return err
	}
	return nil
}

// auditSystem writes a row with no person behind it (the dispatcher). A failure is logged, never fatal.
func (s *Service) auditSystem(tn, action, target, outcome string, detail map[string]any) {
	if s.o.Audit == nil {
		return
	}
	if err := s.o.Audit.Record(context.Background(), audit.Entry{Action: action, Target: target, Outcome: outcome, Tenant: tn, Actor: "_notify", Detail: detail}); err != nil {
		s.o.Log.Warn("notify: audit row not written", "action", action)
	}
}

func person(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || p.UserID == "" {
		return p, apierr.Unauthorized("missing or invalid credentials")
	}
	return p, nil
}

func sessionPerson(ctx context.Context) (tenant.Principal, error) {
	p, err := person(ctx)
	if err != nil {
		return p, err
	}
	if p.AuthMethod != tenant.AuthSession {
		return p, apierr.Forbidden("session_required", "channels are managed by a signed-in person", "Sign in and use the Notifications page.")
	}
	return p, nil
}

func (s *Service) ref(tn, id string) authz.Ref {
	return authz.Ref{Tenant: tn, Type: authz.ChannelType, ID: id}
}

func denial(d authz.Decision) error {
	switch {
	case d.Err != nil:
		return apierr.Internal()
	case d.Hidden:
		return apierr.NotFound("no such channel", "It may not exist, or you may not have access to it.")
	case d.Reason == "ceiling":
		return apierr.Forbidden("insufficient_scope", "this credential is not allowed to do that", "Use a signed-in session.")
	}
	return apierr.Forbidden("forbidden_resource", "you do not have access to do that", "Ask a workspace administrator.")
}

func (s *Service) need(ctx context.Context, p tenant.Principal, action, id string) error {
	if s.o.Authz == nil {
		return apierr.Internal() // fail closed: no engine, no access
	}
	d := s.o.Authz.Can(ctx, authz.FromTenant(p), action, s.ref(p.TenantID, id))
	if !d.Allow {
		if s.o.Audit != nil {
			_ = s.o.Audit.Record(ctx, audit.Entry{Action: "notify.channel." + action, Target: "channel/" + id, Outcome: "denied", Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"reason": d.Reason}})
		}
		return denial(d)
	}
	return nil
}

func mapErr(err error) error {
	var ae *apierr.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ae):
		return err
	case errors.Is(err, errNotFound):
		return apierr.NotFound("no such channel", "It may not exist, or you may not have access to it.")
	case errors.Is(err, errTaken):
		return apierr.Conflict("name_taken", "a channel with this name exists", "Pick another name.")
	case errors.Is(err, errConflict):
		return apierr.Conflict("version_conflict", "the channel was changed by someone else", "Reload it and apply your change again.")
	case errors.Is(err, authz.ErrDenied), errors.Is(err, authz.ErrExists):
		return authz.APIError(err)
	}
	return apierr.Internal()
}

// ---- channel lifecycle ----

// CreateRequest creates a channel. Host is the exact host the tenant names for a type that declares none; the secret is written separately
// (SetSecret), so the create call never carries one.
type CreateRequest struct {
	Name   string         `json:"name"`
	Type   string         `json:"type"`
	Config map[string]any `json:"config"`
	Host   string         `json:"host"`
	DryRun bool           `json:"-"`
}

// UpdateRequest changes a channel. A change of host, recipients or type data changes the hash and sends the channel to review.
type UpdateRequest struct {
	Name       *string        `json:"name"`
	Config     map[string]any `json:"config"`
	Host       *string        `json:"host"`
	Recipients *Recipients    `json:"recipients"`
	Version    int            `json:"version"`
	DryRun     bool           `json:"-"`
}

func hashOf(ct ChannelType, c *Channel) string { return hashFormat(ct, c, false) }

// legacyHashOf is the hash as it was computed before R201-04, when an outside address counted by its address alone. A channel approved under that
// format and not edited since is migrated by guard (R202-04): its approved hash is replaced by the current format after this one matched.
func legacyHashOf(ct ChannelType, c *Channel) string { return hashFormat(ct, c, true) }

func hashFormat(ct ChannelType, c *Channel, legacy bool) string {
	rec := c.Recipients
	us, ds := slices.Clone(rec.Users), slices.Clone(rec.Domains)
	slices.Sort(us)
	slices.Sort(ds)
	ex := make([]string, 0, len(rec.External))
	for _, e := range rec.External {
		if legacy {
			ex = append(ex, e.Address)
			continue
		}
		ex = append(ex, e.Address+"|"+e.Until+"|"+e.ApprovedBy) // R201-04: a change of the expiry or of the approver is a change to review
	}
	slices.Sort(ex)
	cfg, _ := json.Marshal(c.Config) // map keys are sorted by the encoder
	sum := sha256.Sum256([]byte(strings.Join([]string{c.Type, c.EgressHost, ct.Format, strings.Join(us, ","), strings.Join(ds, ","), strings.Join(ex, ","), string(cfg), adapterDigest(ct)}, "\x00")))
	return hex.EncodeToString(sum[:])
}

// adapterDigest covers what the extension that provides the channel type decides about the message on the wire (R88-03): protocol, method,
// content type, body map, how the credential is injected and into which slot, and the host list. An update of the extension that changes any of
// them changes the hash, so an approved channel does not send something new without a review.
func adapterDigest(ct ChannelType) string {
	keys := make([]string, 0, len(ct.BodyMap))
	for k := range ct.BodyMap {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	bm := make([]string, 0, len(keys))
	for _, k := range keys {
		bm = append(bm, k+"="+ct.BodyMap[k])
	}
	hosts := slices.Clone(ct.Hosts)
	slices.Sort(hosts)
	sum := sha256.Sum256([]byte(strings.Join([]string{ct.Extension, ct.Protocol, ct.Method, ct.ContentType, strings.Join(bm, "\x01"), ct.Inject, ct.CredSlot, strings.Join(hosts, ",")}, "\x00")))
	return hex.EncodeToString(sum[:8])
}

// guard brings a channel read from the store up to date with what it would send now: the hash is recomputed from the current type, a channel
// from before the approved hash existed adopts it once, and a sending channel whose hash differs from the approved one goes to pending_review
// (R88-01, R88-03). It returns false when the channel may not send.
func (s *Service) guard(ctx context.Context, c *Channel, ct ChannelType) bool {
	c.Hash = hashOf(ct, c)
	sending := c.State == ChannelActive || c.State == ChannelFailing
	if c.ApprovedHash == "" && sending {
		if ok, _ := s.db.adoptApproved(ctx, c.Tenant, c.ID, c.Hash); ok {
			s.auditSystem(c.Tenant, "notify.channel.approve_legacy", "channel/"+c.ID, "ok", map[string]any{"hash": c.Hash})
		}
		c.ApprovedHash = c.Hash
	}
	if sending && c.Hash != c.ApprovedHash && len(c.Recipients.External) > 0 && c.ApprovedHash == legacyHashOf(ct, c) {
		// R202-04: approved under the hash format before R201-04 and not edited since (the old hash still describes it exactly): only the format changed,
		// so the approval carries over. One audit row says so, without an address. Anything edited since fails the comparison and goes to review below.
		if ok, _ := s.db.rehashApproved(ctx, c.Tenant, c.ID, c.ApprovedHash, c.Hash); ok {
			s.auditSystem(c.Tenant, "notify.channel.rehash", "channel/"+c.ID, "ok", map[string]any{"from": c.ApprovedHash, "to": c.Hash, "external": len(c.Recipients.External)})
		}
		c.ApprovedHash = c.Hash
	}
	if sending && c.Hash != c.ApprovedHash {
		for _, from := range []ChannelState{ChannelActive, ChannelFailing} {
			if ok, err := s.db.setState(ctx, c.Tenant, c.ID, from, ChannelPendingReview); err == nil && ok {
				s.auditSystem(c.Tenant, "notify.channel.review_needed", "channel/"+c.ID, "denied", map[string]any{"hash": c.Hash, "approved": c.ApprovedHash})
			}
		}
		c.State = ChannelPendingReview
		return false
	}
	return sending
}

func checkConfig(ct ChannelType, cfg map[string]any) error {
	b, _ := json.Marshal(cfg)
	if len(b) > 4096 {
		return errors.New("the configuration is larger than 4 KiB")
	}
	known := map[string]ConfigField{}
	for _, f := range ct.Config {
		known[f.Key] = f
	}
	for k, v := range cfg {
		f, ok := known[k]
		if !ok {
			return fmt.Errorf("the channel type has no setting %q", k)
		}
		str, ok := v.(string)
		if !ok {
			return fmt.Errorf("the setting %q must be text", k)
		}
		max := f.Max
		if max <= 0 || max > 200 {
			max = 200
		}
		if len([]rune(str)) > max {
			return fmt.Errorf("the setting %q is longer than %d characters", k, max)
		}
		if err := plainValue(str); err != nil {
			return fmt.Errorf("the setting %q %w", k, err)
		}
	}
	for _, f := range ct.Config {
		if f.Required {
			if _, ok := cfg[f.Key]; !ok {
				return fmt.Errorf("the setting %q is required", f.Key)
			}
		}
	}
	return nil
}

var pathRe = regexp.MustCompile(`^/[A-Za-z0-9/_.\-]{0,200}$`)

func (s *Service) hostPolicy(ctx context.Context, tn string, ct ChannelType, host string, external bool) error {
	// R93-05: an SMTP relay holds a login and sends mail as the workspace. Above the open level it must be on the operator's list, whatever
	// the third party switch says; an empty list is "no restriction" for http-post only.
	if ct.Protocol == "smtp" && s.level(ctx, tn) != "open" {
		if s.o.AllowedHosts == nil || !slices.Contains(s.o.AllowedHosts(ctx), host) {
			return apierr.New(403, "host_not_allowed", "an email relay must be on the operator's list at this security level", "Ask an operator to add the host to notify.allowed_hosts.")
		}
	}
	if s.o.AllowedHosts != nil {
		if al := s.o.AllowedHosts(ctx); len(al) > 0 && !slices.Contains(al, host) {
			return apierr.New(403, "host_not_allowed", "the operator allows channels to other hosts only", "Ask an operator to add the host to notify.allowed_hosts.")
		}
	}
	if !external {
		return nil
	}
	if s.o.ThirdParty == nil || !s.o.ThirdParty(ctx, tn) {
		return apierr.New(403, "third_party_off", "this host is not on the operator's internal list and third party channels are off", "Ask an operator to turn on notify.third_party or to list the host as internal.")
	}
	if LevelLimitsFor(s.level(ctx, tn)).ThirdPartyOperatorHostsOnly {
		if s.o.AllowedHosts == nil || !slices.Contains(s.o.AllowedHosts(ctx), host) {
			return apierr.New(403, "third_party_level", "at this security level a third party host must be on the operator's allowlist", "Ask an operator to add the host to notify.allowed_hosts.")
		}
	}
	return nil
}

func (s *Service) isExternal(ctx context.Context, host string) bool {
	if s.o.InternalHosts != nil {
		return !slices.Contains(s.o.InternalHosts(ctx), host)
	}
	return true
}

func (s *Service) chooseHost(ctx context.Context, ct ChannelType, host string) (string, error) {
	if len(ct.Hosts) > 0 {
		if host == "" && len(ct.Hosts) == 1 {
			host = ct.Hosts[0]
		}
		if !slices.Contains(ct.Hosts, host) {
			return "", apierr.Validation("the channel type reaches only "+strings.Join(ct.Hosts, ", "), "")
		}
	}
	if err := ValidHost(host); err != nil {
		return "", apierr.Validation("host: "+err.Error(), "Name the exact public host, for example hooks.example.com.")
	}
	// R85-03: a name proves nothing about where it points. The check at create time is the early answer; the dialer decides again at every send.
	if res := s.o.Dialer.Check(ctx, host); res == ResultBlocked {
		return "", apierr.Validation("host: this name resolves to an address that is not allowed (an internal or reserved address)", "Use a public host name.")
	} else if res == ResultDNS || res == ResultTimeout {
		return "", apierr.Validation("host: the name could not be resolved", "Check the spelling, or try again.")
	}
	return host, nil
}

// Create makes a channel (needs the create permission on core.channel, a signed-in session and step-up). It starts without a secret, so it cannot send
// until SetSecret has been called.
func (s *Service) Create(ctx context.Context, req CreateRequest) (*Channel, error) {
	p, err := sessionPerson(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	if err := PlainName(req.Name); err != nil {
		return nil, apierr.Validation("name: "+err.Error(), "")
	}
	ct, ok := s.channelType(ctx, req.Type)
	if !ok {
		return nil, apierr.Validation("unknown channel type "+req.Type, "Install the extension that provides it.")
	}
	if req.Config == nil {
		req.Config = map[string]any{}
	}
	if h, ok := req.Config["host"].(string); ok && req.Host == "" { // a type whose schema has a host property: it is the egress host, not a setting
		req.Host = h
		delete(req.Config, "host")
	}
	if err := checkConfig(ct, req.Config); err != nil {
		return nil, apierr.Validation(err.Error(), "")
	}
	if err := s.checkMailConfig(ct, req.Config); err != nil {
		return nil, apierr.Validation(err.Error(), "")
	}
	if d := s.o.Authz.Can(ctx, authz.FromTenant(p), authz.Create, authz.Ref{Tenant: p.TenantID, Type: authz.ChannelType}); !d.Allow {
		return nil, denial(d)
	}
	if err := s.strong(ctx, p, "create a notification channel"); err != nil {
		return nil, err
	}
	host, err := s.chooseHost(ctx, ct, req.Host)
	if err != nil {
		return nil, err
	}
	ext := s.isExternal(ctx, host)
	if err := s.hostPolicy(ctx, p.TenantID, ct, host, ext); err != nil {
		return nil, err
	}
	if n, err := s.db.countChannels(ctx, p.TenantID); err != nil {
		return nil, apierr.Internal()
	} else if n >= 200 {
		return nil, apierr.New(429, "limit_exceeded", "this workspace reached its limit of channels", "Delete one that is no longer used.")
	}
	now := s.o.Now().UTC()
	c := &Channel{ID: newID("nc_"), Tenant: p.TenantID, Name: req.Name, Type: ct.ID, Config: req.Config, EgressHost: host, External: ext, State: ChannelActive, SecretsSet: []string{},
		Recipients: Recipients{Users: []string{}, Domains: []string{}, External: []External{}}, ApprovedAt: now, LastReviewedAt: now, CreatedBy: p.UserID, CreatedAt: now, Version: 1}
	c.Hash = hashOf(ct, c)
	c.ApprovedHash = c.Hash
	if req.DryRun {
		return c, nil
	}
	ref := s.ref(p.TenantID, c.ID)
	err = s.auditThen(ctx, audit.Entry{Action: "notify.channel.create", Target: "channel/" + c.ID, Detail: map[string]any{"name": c.Name, "type": c.Type, "host": host, "external": ext, "hash": c.Hash}}, func() error {
		if err := s.o.Authz.Create(ctx, authz.FromTenant(p), ref, authz.CreateOpts{}); err != nil {
			return err
		}
		if err := s.db.insertChannel(ctx, c, now); err != nil {
			_ = s.o.Authz.Remove(ctx, ref)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return c, nil
}

func (s *Service) channelType(ctx context.Context, id string) (ChannelType, bool) {
	if s.o.Types == nil {
		return ChannelType{}, false
	}
	return s.o.Types(ctx, id)
}

// Get returns one channel (needs read on it; hidden otherwise).
func (s *Service) Get(ctx context.Context, id string) (*Channel, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Read, id); err != nil {
		return nil, err
	}
	c, err := s.db.channel(ctx, p.TenantID, id)
	if err == nil {
		if ct, ok := s.channelType(ctx, c.Type); ok {
			s.guard(ctx, c, ct)
		}
	}
	return c, mapErr(err)
}

// List returns the channels the caller may read.
func (s *Service) List(ctx context.Context) ([]*Channel, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	items, err := s.o.Authz.Filter(ctx, authz.FromTenant(p), authz.Read, authz.ChannelType)
	if err != nil {
		return nil, apierr.Internal()
	}
	all, err := s.db.channels(ctx, p.TenantID)
	if err != nil {
		return nil, apierr.Internal()
	}
	ok := map[string]bool{}
	for _, it := range items {
		ok[it.ID] = true
	}
	out := []*Channel{}
	for _, c := range all {
		if ok[c.ID] {
			if ct, found := s.channelType(ctx, c.Type); found {
				s.guard(ctx, c, ct)
			}
			out = append(out, c)
		}
	}
	return out, nil
}

// Update changes a channel. Every change that alters the hash (host, recipients, configuration) sends it to `pending_review`: it stops sending
// until an administrator reviews it (NTF-S8). A rename alone does not.
func (s *Service) Update(ctx context.Context, id string, req UpdateRequest) (*Channel, error) {
	p, err := sessionPerson(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Write, id); err != nil {
		return nil, err
	}
	c, err := s.db.channel(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if req.Version != 0 && req.Version != c.Version {
		return nil, mapErr(errConflict)
	}
	ct, ok := s.channelType(ctx, c.Type)
	if !ok {
		return nil, apierr.Conflict("type_missing", "the extension that provides this channel type is not installed", "Install it again, or delete the channel.")
	}
	if err := s.strong(ctx, p, "change a notification channel"); err != nil {
		return nil, err
	}
	s.guard(ctx, c, ct)
	old := c.Hash
	var delta map[string]any
	if req.Name != nil {
		if err := PlainName(*req.Name); err != nil {
			return nil, apierr.Validation("name: "+err.Error(), "")
		}
		c.Name = *req.Name
	}
	if req.Config != nil {
		if err := checkConfig(ct, req.Config); err != nil {
			return nil, apierr.Validation(err.Error(), "")
		}
		c.Config = req.Config
	}
	if req.Host != nil && *req.Host != c.EgressHost {
		host, err := s.chooseHost(ctx, ct, *req.Host)
		if err != nil {
			return nil, err
		}
		ext := s.isExternal(ctx, host)
		if err := s.hostPolicy(ctx, p.TenantID, ct, host, ext); err != nil {
			return nil, err
		}
		c.EgressHost, c.External = host, ext
		c.SecretsSet = []string{} // a secret written for another host must not follow the channel to a new one (a stored URL secret names its host)
	}
	if req.Recipients != nil {
		nr := *req.Recipients
		nr.Domains = slices.Clone(nr.Domains)
		for i, d := range nr.Domains {
			nr.Domains[i] = strings.ToLower(d)
		}
		if err := checkRecipients(nr, s.o.Now(), c.Recipients); err != nil {
			return nil, apierr.Validation(err.Error(), "")
		}
		// R201-03: the approver is the signed-in person, whatever the client sent; an entry whose address and expiry are unchanged keeps its approver
		prior := map[string]External{}
		for _, e := range c.Recipients.External {
			prior[e.Address] = e
		}
		nr.External = slices.Clone(nr.External)
		for i, e := range nr.External {
			if o, ok := prior[e.Address]; ok && o.Until == e.Until {
				nr.External[i].ApprovedBy = o.ApprovedBy // even an empty one (a row from before R201-03): the editor did not approve an address they did not add (R202-04)
			} else {
				nr.External[i].ApprovedBy = p.UserID
			}
		}
		delta = recipientDelta(c.Recipients, nr)
		c.Recipients = nr
	}
	c.Hash = hashOf(ct, c)
	if c.Hash != c.ApprovedHash && (c.State == ChannelActive || c.State == ChannelFailing) { // R88-01: health state is no way around the review
		c.State = ChannelPendingReview
	}
	prev := c.Version
	c.Version++
	if req.DryRun {
		return c, nil
	}
	detail := map[string]any{"name": c.Name, "host": c.EgressHost, "hashBefore": old, "hashAfter": c.Hash, "state": string(c.State)}
	if delta != nil {
		detail["recipients"] = delta
	}
	err = s.auditThen(ctx, audit.Entry{Action: "notify.channel.update", Target: "channel/" + id, Detail: detail}, func() error {
		if len(c.SecretsSet) == 0 && s.o.Secrets != nil {
			_ = s.deleteSecrets(ctx, c.ID)
		}
		return s.db.saveChannel(ctx, c, prev, s.o.Now())
	})
	if err != nil {
		return nil, mapErr(err)
	}
	if len(c.Recipients.Users)+len(c.Recipients.Domains)+len(c.Recipients.External) > 0 { // the channel has a recipient again: its notice is over (R158-01)
		s.resolveNoticePrefix(ctx, p.TenantID, "no-recipients:"+p.TenantID+":"+c.ID+":")
	}
	return c, nil
}

// maxExternalDays is how far ahead an outside address may be approved: a year, with one day for a leap year (the UI offers 30, 90 and 365 days).
const maxExternalDays = 366

// checkRecipients refuses a whole request with a text that names the place (the list and the entry number) and never echoes the value (R201-03).
// An entry that is exactly as stored in `stored` is not checked again (R202-04): a row written before these rules stays valid at send, and it must not
// stop an unrelated edit of the list. A new or changed entry is always checked.
func checkRecipients(r Recipients, now time.Time, stored ...Recipients) error {
	if len(r.Users)+len(r.Domains)+len(r.External) > 200 {
		return errors.New("at most 200 allowed recipients")
	}
	var old Recipients
	if len(stored) > 0 {
		old = stored[0]
	}
	for i, u := range r.Users {
		if !authz.ValidID(u) && !slices.Contains(old.Users, u) {
			return fmt.Errorf("users: entry %d is not a user id (letters, digits, . _ : -, at most 128 characters; an address goes under outside addresses)", i+1)
		}
	}
	for i, d := range r.Domains {
		if (len(d) > 253 || ValidHost(strings.ToLower(d)) != nil) && !slices.Contains(old.Domains, d) {
			return fmt.Errorf("domains: entry %d must be a public domain name", i+1)
		}
	}
	for i, e := range r.External {
		if slices.ContainsFunc(old.External, func(o External) bool { return o.Address == e.Address && o.Until == e.Until }) {
			continue
		}
		if len(e.Address) > 254 || !ValidAddress(e.Address) {
			return fmt.Errorf("external: entry %d must be an address", i+1)
		}
		t, err := time.Parse(time.RFC3339, e.Until)
		if err != nil || !t.After(now) {
			return fmt.Errorf("external: entry %d, an outside address needs an expiry in the future", i+1)
		}
		if t.After(now.Add(maxExternalDays * 24 * time.Hour)) {
			return fmt.Errorf("external: entry %d, an expiry is at most one year away", i+1)
		}
	}
	return nil
}

// recipientDelta counts what a recipient edit added and removed, by kind. Never an address: the audit row says how much changed, the hashes
// say that it did (R201-04).
func recipientDelta(old, cur Recipients) map[string]any {
	diff := func(a, b []string) (added, removed int) {
		in := map[string]bool{}
		for _, x := range a {
			in[x] = true
		}
		for _, x := range b {
			if !in[x] {
				added++
			}
		}
		in = map[string]bool{}
		for _, x := range b {
			in[x] = true
		}
		for _, x := range a {
			if !in[x] {
				removed++
			}
		}
		return
	}
	ua, ur := diff(old.Users, cur.Users)
	da, dr := diff(old.Domains, cur.Domains)
	oe, ce := map[string]string{}, map[string]string{}
	var oa, ca []string
	for _, e := range old.External {
		oe[e.Address] = e.Until
		oa = append(oa, e.Address)
	}
	for _, e := range cur.External {
		ce[e.Address] = e.Until
		ca = append(ca, e.Address)
	}
	ea, er := diff(oa, ca)
	changed := 0
	for a, u := range ce {
		if o, ok := oe[a]; ok && o != u {
			changed++
		}
	}
	return map[string]any{"usersAdded": ua, "usersRemoved": ur, "domainsAdded": da, "domainsRemoved": dr, "externalAdded": ea, "externalRemoved": er, "externalChanged": changed}
}

// RecipientAllowed says whether an address or user id may receive a message of the channel now: on the user list, in an allowed domain, or an
// approved external address that has not expired. Empty allowlists allow nobody (NTF-S5).
func (c *Channel) RecipientAllowed(addr string, now time.Time) bool {
	if slices.Contains(c.Recipients.Users, addr) {
		return true
	}
	if i := strings.LastIndex(addr, "@"); i > 0 {
		if slices.Contains(c.Recipients.Domains, strings.ToLower(addr[i+1:])) {
			return true
		}
	}
	for _, e := range c.Recipients.External {
		if e.Address == addr {
			if t, err := time.Parse(time.RFC3339, e.Until); err == nil && t.After(now) {
				return true
			}
		}
	}
	return false
}

// Review approves a channel that is pending review, for the hash the reviewer saw. It needs write, step-up, and the hash must still be the
// current one (a change after the reviewer looked is a conflict).
func (s *Service) Review(ctx context.Context, id, expectHash string, dry bool) (*Channel, error) {
	p, err := sessionPerson(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Write, id); err != nil {
		return nil, err
	}
	c, err := s.db.channel(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if ct, ok := s.channelType(ctx, c.Type); ok {
		s.guard(ctx, c, ct)
	}
	if err := s.strong(ctx, p, "approve a notification channel"); err != nil {
		return nil, err
	}
	if expectHash == "" || expectHash != c.Hash {
		return nil, apierr.Conflict("hash_mismatch", "the channel changed after you looked at it", "Reload it and review what it does now.")
	}
	if c.State != ChannelPendingReview && c.State != ChannelBlocked {
		return c, nil
	}
	ct, _ := s.channelType(ctx, c.Type)
	if ext := s.isExternal(ctx, c.EgressHost); true {
		if err := s.hostPolicy(ctx, p.TenantID, ct, c.EgressHost, ext); err != nil {
			return nil, err
		}
		c.External = ext
	}
	now := s.o.Now().UTC()
	if _, ok := s.channelType(ctx, c.Type); ok && len(c.Recipients.External) > 0 {
		// R202-04c: the person who approves the channel is the approver of its outside addresses (the editor's name stays in the audit row of the edit).
		// The stamp is part of the hash, so the approved hash is the one after it.
		c.Recipients.External = slices.Clone(c.Recipients.External)
		for i := range c.Recipients.External {
			c.Recipients.External[i].ApprovedBy = p.UserID
		}
		c.Hash = hashOf(ct, c)
	}
	c.State, c.ApprovedAt, c.LastReviewedAt, c.ApprovedHash = ChannelActive, now, now, c.Hash
	prev := c.Version
	c.Version++
	if dry {
		return c, nil
	}
	err = s.auditThen(ctx, audit.Entry{Action: "notify.channel.review", Target: "channel/" + id, Detail: map[string]any{"hash": c.Hash}}, func() error {
		return s.db.saveChannel(ctx, c, prev, now)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return c, nil
}

// SetState disables or enables a channel. Disabling is the safe direction and needs only write; enabling also needs step-up.
func (s *Service) SetState(ctx context.Context, id, action string, dry bool) (*Channel, error) {
	p, err := sessionPerson(ctx)
	if err != nil {
		return nil, err
	}
	if action != "disable" && action != "enable" {
		return nil, apierr.Validation("action must be disable or enable", "")
	}
	if err := s.need(ctx, p, authz.Write, id); err != nil {
		return nil, err
	}
	c, err := s.db.channel(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	to := ChannelDisabled
	if action == "enable" {
		if c.State != ChannelDisabled && c.State != ChannelFailing {
			return c, nil
		}
		if err := s.strong(ctx, p, "enable a notification channel"); err != nil {
			return nil, err
		}
		to = ChannelActive
		if ct, ok := s.channelType(ctx, c.Type); ok {
			s.guard(ctx, c, ct)
		}
		if c.Hash != c.ApprovedHash { // edited while disabled: enabling does not skip the review (R88-01)
			to = ChannelPendingReview
		}
	} else if c.State == ChannelDisabled {
		return c, nil
	}
	c.State = to
	prev := c.Version
	c.Version++
	if dry {
		return c, nil
	}
	err = s.auditThen(ctx, audit.Entry{Action: "notify.channel." + action, Target: "channel/" + id}, func() error { return s.db.saveChannel(ctx, c, prev, s.o.Now()) })
	if err != nil {
		return nil, mapErr(err)
	}
	return c, nil
}

// Delete removes a channel, its secrets and its queued messages. A channel that the routing policy refers to is refused with the list.
func (s *Service) Delete(ctx context.Context, id string, dry bool) error {
	p, err := sessionPerson(ctx)
	if err != nil {
		return err
	}
	if err := s.need(ctx, p, authz.Delete, id); err != nil {
		return err
	}
	if _, err := s.db.channel(ctx, p.TenantID, id); err != nil {
		return mapErr(err)
	}
	if err := s.strong(ctx, p, "delete a notification channel"); err != nil {
		return err
	}
	if s.o.InUse != nil {
		if refs := s.o.InUse(ctx, p.TenantID, id); len(refs) > 0 {
			return apierr.Conflict("in_use", "the channel is used by "+strings.Join(refs, ", "), "Change those first.")
		}
	}
	if dry {
		return nil
	}
	err = s.auditThen(ctx, audit.Entry{Action: "notify.channel.delete", Target: "channel/" + id}, func() error {
		_ = s.deleteSecrets(ctx, id)
		if err := s.db.deleteChannel(ctx, p.TenantID, id); err != nil {
			return err
		}
		return s.o.Authz.Remove(ctx, s.ref(p.TenantID, id))
	})
	if err == nil {
		s.resolveNoticePrefix(ctx, p.TenantID, "no-recipients:"+p.TenantID+":"+id+":") // no channel, no incident
	}
	return mapErr(err)
}

// ---- secrets ----

func vaultName(id string) string { return "notify/channel/" + id }

func (s *Service) deleteSecrets(ctx context.Context, id string) error {
	if s.o.Secrets == nil {
		return nil
	}
	return s.o.Secrets.Delete(ctx, vaultName(id))
}

// SetSecret writes the secret of a slot (write only: it is never returned, never in an export, audit or log). A URL secret must be an https URL to
// the channel's own host (the whole URL is the secret for many chat webhooks, so a secret naming another host would redirect the traffic).
func (s *Service) SetSecret(ctx context.Context, id, slot, value string, dry bool) (*Channel, error) {
	p, err := sessionPerson(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Write, id); err != nil {
		return nil, err
	}
	c, err := s.db.channel(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	ct, ok := s.channelType(ctx, c.Type)
	if !ok || ct.CredSlot == "" || slot != ct.CredSlot {
		return nil, apierr.Validation("the channel type has no such secret slot", "")
	}
	if s.o.Secrets == nil {
		return nil, apierr.New(503, "vault_unavailable", "the secret store is not available", "Ask an operator.")
	}
	if err := s.strong(ctx, p, "set the secret of a notification channel"); err != nil {
		return nil, err
	}
	if err := checkSecret(ct, c.EgressHost, value); err != nil {
		return nil, apierr.Validation(err.Error(), "")
	}
	if dry {
		return c, nil
	}
	c.SecretsSet = []string{slot}
	prev := c.Version
	c.Version++
	err = s.auditThen(ctx, audit.Entry{Action: "notify.channel.rotate", Target: "channel/" + id, Detail: map[string]any{"slot": slot}}, func() error {
		if err := s.o.Secrets.Put(ctx, vaultName(id), map[string]string{slot: value}); err != nil {
			return apierr.Internal()
		}
		return s.db.saveChannel(ctx, c, prev, s.o.Now())
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return c, nil
}

func checkSecret(ct ChannelType, host, value string) error {
	if value == "" || len(value) > 2048 {
		return errors.New("the secret is 1 to 2048 characters")
	}
	for _, r := range value {
		if r < 0x21 || r == 0x7f {
			return errors.New("the secret must not contain spaces or control characters")
		}
	}
	if ct.Inject == "smtp-auth" {
		i := strings.Index(value, ":")
		if i < 1 || i == len(value)-1 {
			return errors.New("the secret is user:password")
		}
		return nil
	}
	if ct.Inject == "url" {
		u, err := url.Parse(value)
		if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() != host || (u.Port() != "" && u.Port() != "443") || u.Fragment != "" {
			return errors.New("the secret must be an https URL on the channel's own host (" + host + "), without user info or a fragment")
		}
		if !pathRe.MatchString(u.EscapedPath()) && u.EscapedPath() != "" {
			return errors.New("the path of the URL has characters that are not allowed")
		}
	}
	return nil
}

// request builds the outbound request of a channel: the secret is put in by core here, at send time, and nowhere else.
// checkMailConfig checks the settings of an smtp channel: the sender address and the relay port (465 implicit TLS or 587 STARTTLS; 25 and every
// other port are refused). The relay host is the egress host and went through chooseHost and hostPolicy like any host.
func (s *Service) checkMailConfig(ct ChannelType, cfg map[string]any) error {
	if ct.Protocol != "smtp" {
		return nil
	}
	if f, _ := cfg["from"].(string); !ValidAddress(f) {
		return errors.New("from must be one plain mailbox address")
	}
	if _, err := mailPort(s.o.Dialer, cfg); err != nil {
		return err
	}
	return nil
}

func mailPort(d *Dialer, cfg map[string]any) (int, error) {
	ps, _ := cfg["port"].(string)
	if ps == "" {
		ps = "587"
	}
	n, err := strconv.Atoi(ps)
	if err != nil || d == nil {
		return 0, errors.New("port must be 465 or 587")
	}
	if _, ok := d.smtpMode(n); !ok {
		return 0, errors.New("port must be 465 (TLS) or 587 (STARTTLS); port 25 and plain text are refused")
	}
	return n, nil
}

func (s *Service) request(ctx context.Context, c *Channel, ct ChannelType, body []byte) (Request, error) {
	tctx := tenant.WithPrincipal(ctx, tenant.Principal{TenantID: c.Tenant, UserID: "_notify", AuthMethod: tenant.AuthService})
	vals, err := s.o.Secrets.Get(tctx, vaultName(c.ID))
	if err != nil || vals[ct.CredSlot] == "" {
		return Request{}, errors.New("no secret")
	}
	secret := vals[ct.CredSlot]
	r := Request{Port: s.o.DialPort, Host: c.EgressHost, Method: "POST", Body: body, MaxBody: ct.maxBody(), Header: map[string]string{"Content-Type": ct.ContentType, "User-Agent": "nebula-notify"}}
	switch ct.Inject {
	case "url":
		u, err := url.Parse(secret)
		if err != nil || u.Hostname() != c.EgressHost { // the secret was checked at write; once more where it is used
			return Request{}, errors.New("secret host mismatch")
		}
		r.Path = u.EscapedPath()
		if r.Path == "" {
			r.Path = "/"
		}
		if u.RawQuery != "" {
			r.Path += "?" + u.RawQuery
		}
	default: // header
		r.Path = "/"
		if p, ok := c.Config["path"].(string); ok && pathRe.MatchString(p) {
			r.Path = p
		}
		r.Header["Authorization"] = "Bearer " + secret
	}
	return r, nil
}

func sha256Sum(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// CheckRecipients says whether a routing policy may send to a channel with these recipients: the channel exists, its type addresses people only
// if it says so, and every recipient is on the channel's allowlist now (the same rule enqueue applies at each send).
func (s *Service) CheckRecipients(ctx context.Context, tn, channelID string, recipients []string) error {
	c, err := s.db.channel(ctx, tn, channelID)
	if err != nil {
		return errors.New("no such channel")
	}
	ct, ok := s.channelType(ctx, c.Type)
	if !ok {
		return errors.New("the channel type is not installed")
	}
	if ct.Recipients == "none" || ct.Recipients == "" {
		if len(recipients) > 0 {
			return errors.New("this channel has no recipients; its destination is fixed")
		}
		return nil
	}
	if len(recipients) == 0 {
		return errors.New("this channel needs at least one recipient")
	}
	for _, r := range recipients {
		if !c.RecipientAllowed(r, s.o.Now()) {
			return errors.New("a recipient is not on the channel's allowlist")
		}
	}
	return nil
}
