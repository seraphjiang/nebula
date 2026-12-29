package notify

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

// Target is where a message goes: a receiver of the routing policy (core senders only, SendCore) or one channel the sender may use.
type Target struct {
	Receiver   string   `json:"receiver,omitempty"`
	Channel    string   `json:"channel,omitempty"`
	Recipients []string `json:"recipients,omitempty"`
}

// SendRequest is the closed request of NOTIFICATIONS 5: a template id and typed variables, never free text, never a host.
type SendRequest struct {
	Template       string         `json:"template"`
	Vars           map[string]any `json:"vars"`
	Target         Target         `json:"target"`
	IdempotencyKey string         `json:"idempotencyKey"`
	Purpose        string         `json:"purpose"`
	digest         bool           // a storm digest: it replaces the merged messages, so the storm and rate checks do not apply
}

// SendResult is the answer of Send. A refusal is a result, not an error, so a sender can handle it without parsing text.
type SendResult struct {
	ID     string  `json:"id,omitempty"`
	Status string  `json:"status"` // queued | refused | banner (a banner only receiver: nothing is sent)
	Reason Refusal `json:"reason,omitempty"`
}

func refused(r Refusal) (*SendResult, error) { return &SendResult{Status: "refused", Reason: r}, nil }

// Send queues a message from a caller (a token, an extension or a person) that holds the scope notify:send and `use` on the channel. Delivery is
// asynchronous; the answer says only that the message is queued or why it is not.
func (s *Service) Send(ctx context.Context, req SendRequest) (*SendResult, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if !p.HasScope("notify:send") {
		return nil, apierr.Forbidden("insufficient_scope", "sending a notification needs the notify:send permission", "Ask an administrator.")
	}
	if len(req.IdempotencyKey) < 1 || len(req.IdempotencyKey) > 128 || len(req.Purpose) < 3 || len(req.Purpose) > 64 {
		return nil, apierr.Validation("idempotencyKey (1 to 128 characters) and purpose (3 to 64) are required", "")
	}
	tp, ok := Templates[req.Template]
	if !ok {
		return s.refuse(ctx, p, req, RefTemplateUnknown)
	}
	if tp.Class == ClassSystem {
		return s.refuse(ctx, p, req, RefNotAllowed) // the system class is sent by core code only (NOTIFICATIONS 12)
	}
	if req.Target.Receiver != "" {
		return s.refuse(ctx, p, req, RefPolicy) // a receiver is chosen by the routing policy, which only core senders use (SendCore)
	}
	if !ChannelIDPattern.MatchString(req.Target.Channel) {
		return s.refuse(ctx, p, req, RefChannelUnknown)
	}
	// `use` decides, and a channel the caller may not use looks like a channel that does not exist
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	if d := s.o.Authz.Can(ctx, authz.FromTenant(p), authz.Use, s.ref(p.TenantID, req.Target.Channel)); !d.Allow {
		return s.refuse(ctx, p, req, RefChannelUnknown)
	}
	return s.enqueue(ctx, p.TenantID, p.UserID, req, false)
}

func (s *Service) refuse(ctx context.Context, p tenant.Principal, req SendRequest, r Refusal) (*SendResult, error) {
	if s.o.Audit != nil {
		_ = s.o.Audit.Record(ctx, audit.Entry{Action: "notify.refused", Target: "channel/" + req.Target.Channel, Outcome: "denied", Tenant: p.TenantID, Actor: p.UserID,
			Detail: map[string]any{"reason": string(r), "template": req.Template, "purpose": req.Purpose}})
	}
	return refused(r)
}

// SendCore queues a message from trusted core code (the dispatcher of alerting, reports, the scheduler's dead man's switch): the authorization of
// the sender was decided when its policy or report was saved, so there is no scope and no `use` check here, and the system class is allowed. It
// still passes every other rule: template, variables, channel state, host policy, limits, redaction, escaping, audit.
func (s *Service) SendCore(ctx context.Context, tenantID, sender string, req SendRequest) (*SendResult, error) {
	if req.Target.Receiver != "" { // a receiver of the routing policy (X34.2d-2): core senders only, and never together with a channel
		if req.Target.Channel != "" || len(req.Target.Recipients) > 0 || s.o.Receivers == nil {
			return refused(RefPolicy)
		}
		ch, rcpt, ok := s.o.Receivers(ctx, tenantID, req.Target.Receiver)
		if !ok {
			return refused(RefPolicy)
		}
		if ch == "" {
			return &SendResult{Status: "banner"}, nil // banner only: the alert shows in the product, nothing leaves
		}
		req.Target = Target{Channel: ch, Recipients: rcpt}
	}
	if !ChannelIDPattern.MatchString(req.Target.Channel) {
		return refused(RefChannelUnknown)
	}
	if _, ok := Templates[req.Template]; !ok {
		return refused(RefTemplateUnknown)
	}
	return s.enqueue(ctx, tenantID, sender, req, true)
}

func (s *Service) limits(ctx context.Context, tn string) Limits {
	l := DefaultLimits()
	if s.o.Limits != nil {
		l = s.o.Limits(ctx, tn)
	}
	if c := LevelLimitsFor(s.level(ctx, tn)).TenantPerMin; l.TenantPerMin > c {
		l.TenantPerMin = c
	}
	return l
}

func (s *Service) enqueue(ctx context.Context, tn, sender string, req SendRequest, core bool) (*SendResult, error) {
	tp := Templates[req.Template]
	c, err := s.db.channel(ctx, tn, req.Target.Channel)
	if err != nil {
		return refused(RefChannelUnknown)
	}
	ct, ok := s.channelType(ctx, c.Type)
	if !ok || !s.guard(ctx, c, ct) || len(c.SecretsSet) == 0 { // failing is a health note, not a stop (the circuit breaker is X34.2c)
		return refused(RefDisabled)
	}
	if err := s.hostPolicy(ctx, tn, ct, c.EgressHost, s.isExternal(ctx, c.EgressHost)); err != nil {
		if apierr.From(err).Code == "third_party_level" || apierr.From(err).Code == "third_party_off" {
			return refused(RefLevel)
		}
		return refused(RefPolicy)
	}
	if err := CheckVars(req.Template, req.Vars); err != nil {
		return refused(RefVarsInvalid)
	}
	if ct.Protocol == "smtp" && len(req.Target.Recipients) == 0 && tp.Class == ClassTest {
		req.Target.Recipients = c.testRecipient(s.o.Now()) // a test mail goes to one address the channel already allows
	}
	switch ct.Recipients {
	case "none", "":
		if len(req.Target.Recipients) > 0 {
			return refused(RefRecipientNotOK)
		}
	default:
		lim := s.limits(ctx, tn)
		if len(req.Target.Recipients) == 0 || len(req.Target.Recipients) > lim.MaxRecipients {
			return refused(RefRecipientNotOK)
		}
		for _, r := range req.Target.Recipients {
			if !c.RecipientAllowed(r, s.o.Now()) {
				return refused(RefRecipientNotOK)
			}
		}
	}
	now := s.o.Now().UTC()
	effect := tn + "|" + c.ID + "|" + sender + "|" + req.IdempotencyKey  // per sender: a second sender with the same key is never told "queued" with another sender's message (R88-02)
	if prev, err := s.db.deliveryByEffect(ctx, tn, effect); err == nil { // the same effect key is the same message (at least once, never twice by key)
		return &SendResult{ID: prev.ID, Status: "queued"}, nil
	}
	lim := s.limits(ctx, tn)
	grp := ""
	if tp.Class == ClassAlert && !req.digest {
		grp = stormGroup(req)
		if s.stormMerge(ctx, tn, c, req, lim, now) { // merged into the digest: nothing is queued and no limit is used up
			return &SendResult{Status: "queued"}, nil
		}
	}
	var rkeys []string
	if tp.Class != ClassSystem && !req.digest { // system messages are bounded by signal, not by the tenant rate (NOTIFICATIONS 12)
		for _, r := range req.Target.Recipients {
			rkeys = append(rkeys, addrKey(tn, r))
		}
		if len(rkeys) > 0 && s.recipientLimited(ctx, tn, c, req.Target.Recipients, lim.RecipientPerHour, now) {
			return refused(RefRate)
		}
		per := lim.ChannelPerMin
		if ct.PerMinute > 0 && ct.PerMinute < per {
			per = ct.PerMinute
		}
		if n, err := s.db.countSince(ctx, tn, "", now.Add(-time.Minute), ""); err != nil || n >= lim.TenantPerMin {
			return refused(RefRate)
		}
		if n, err := s.db.countSince(ctx, tn, c.ID, now.Add(-time.Minute), ""); err != nil || n >= per {
			return refused(RefRate)
		}
		if n, err := s.db.countQueued(ctx, tn); err != nil || n >= lim.QueueMax {
			return refused(RefRate)
		}
	}
	origin := ""
	if s.o.Origin != nil {
		origin = s.o.Origin(ctx, tn)
	}
	id := newID("nd_")
	r, err := (Pipeline{Redact: s.o.Redact, Origin: origin}).Render(ct, req.Template, req.Vars, id, tn, req.IdempotencyKey, now.Format(time.RFC3339))
	if err != nil {
		return refused(RefVarsInvalid)
	}
	if ct.Protocol == "smtp" {
		var env map[string]any
		if json.Unmarshal(r.Body, &env) != nil {
			return refused(RefVarsInvalid)
		}
		env["to"] = req.Target.Recipients
		r.Body, _ = json.Marshal(env)
		sum := sha256.Sum256(r.Body)
		r.BodyHash = hex.EncodeToString(sum[:])
	}
	x := &Delivery{ID: id, Tenant: tn, Channel: c.ID, Template: req.Template, Class: string(tp.Class), Purpose: req.Purpose, Sender: sender, Status: "queued", EffectKey: effect,
		BodyHash: r.BodyHash, BodyLen: len(r.Body), Redactions: r.Redacted, CreatedAt: now, NextAt: now, Payload: r.Body, Group: grp}
	auditEntry := audit.Entry{Action: "notify.send", Target: "channel/" + c.ID, Tenant: tn, Actor: sender, Outcome: "ok",
		Detail: map[string]any{"template": req.Template, "purpose": req.Purpose, "bodyHash": r.BodyHash, "dedupeKey": req.IdempotencyKey, "recipients": len(req.Target.Recipients)}}
	if tp.Class == ClassSystem {
		auditEntry.Action = "notify.system"
	}
	if s.o.Audit != nil {
		if err := s.o.Audit.Record(ctx, auditEntry); err != nil && s.level(ctx, tn) != "open" && s.level(ctx, tn) != "standard" {
			return nil, apierr.New(503, "audit_unavailable", "the audit log is not available", "The message was not queued; try again later.")
		}
	}
	if err := s.db.insertDelivery(ctx, x); err != nil {
		if prev, e2 := s.db.deliveryByEffect(ctx, tn, effect); e2 == nil {
			return &SendResult{ID: prev.ID, Status: "queued"}, nil
		}
		return nil, apierr.Internal()
	}
	s.db.recordRecipients(ctx, tn, rkeys, now)
	return &SendResult{ID: id, Status: "queued"}, nil
}

// Test sends the fixed `test` template to a channel the caller may use: no data, 5 per hour per person and 20 per tenant, audited (S-118). It
// returns the queued id; the status class arrives by Delivery.
func (s *Service) Test(ctx context.Context, id string) (*SendResult, error) {
	p, err := sessionPerson(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	if d := s.o.Authz.Can(ctx, authz.FromTenant(p), authz.Use, s.ref(p.TenantID, id)); !d.Allow {
		return nil, denial(d)
	}
	now := s.o.Now().UTC()
	var mine, all int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM nt_delivery WHERE tenant=? AND class='test' AND sender=? AND created_at>=?`, p.TenantID, p.UserID, ms(now.Add(-time.Hour))).Scan(&mine); err != nil {
		return nil, apierr.Internal()
	}
	if all, err = s.db.countSince(ctx, p.TenantID, "", now.Add(-time.Hour), "test"); err != nil {
		return nil, apierr.Internal()
	}
	if mine >= 5 || all >= 20 {
		return nil, apierr.New(429, "rate_limited", "too many test messages", "Wait an hour before sending another test.")
	}
	key := make([]byte, 8)
	_, _ = rand.Read(key)
	res, err := s.enqueue(ctx, p.TenantID, p.UserID, SendRequest{Template: "test", Vars: map[string]any{}, Target: Target{Channel: id}, IdempotencyKey: "test-" + hex.EncodeToString(key), Purpose: "channel.test"}, true)
	if err != nil {
		return nil, err
	}
	if res.Status == "refused" {
		return nil, apierr.Conflict("not_sendable", "the channel cannot send now ("+string(res.Reason)+")", "Check that it is active, reviewed and has its secret.")
	}
	return res, nil
}

// Delivery returns the status of one message to its sender or to someone who may read the channel; hidden otherwise.
func (s *Service) Delivery(ctx context.Context, id string) (*Delivery, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	x, err := s.db.delivery(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if x.Sender != p.UserID {
		if s.o.Authz == nil || !s.o.Authz.Can(ctx, authz.FromTenant(p), authz.Read, s.ref(p.TenantID, x.Channel)).Allow {
			return nil, apierr.NotFound("no such delivery", "It may not exist, or you may not have access to it.")
		}
	}
	return x, nil
}

// ---- dispatcher ----

// Backoff is the retry schedule of NOTIFICATIONS 11 (1, 2, 5, 10, 12 minutes) with up to 20 percent jitter.
func Backoff(attempt int) time.Duration {
	steps := []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 12 * time.Minute}
	if attempt < 1 {
		attempt = 1
	}
	d := steps[len(steps)-1]
	if attempt <= len(steps) {
		d = steps[attempt-1]
	}
	if n, err := rand.Int(rand.Reader, big.NewInt(int64(d/5)+1)); err == nil {
		d += time.Duration(n.Int64())
	}
	return d
}

// Run delivers queued messages until ctx ends: one pass a second. It is one worker; the claim is a lease, so several nodes can run it.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	purge := time.NewTicker(time.Hour)
	defer purge.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-purge.C:
			_ = s.db.purge(ctx, s.o.Now(), 7*24*time.Hour, 90*24*time.Hour)
		case <-t.C:
			for s.Tick(ctx) > 0 && ctx.Err() == nil {
			}
		}
	}
}

// Tick delivers one batch of due messages and returns how many it handled.
func (s *Service) Tick(ctx context.Context) int {
	if s.o.NoEffects {
		return 0
	}
	s.StormSweep(ctx)
	now := s.o.Now().UTC()
	batch, err := s.db.claim(ctx, now, time.Minute, 16)
	if err != nil {
		s.o.Log.Warn("notify: claim failed")
		return 0
	}
	for _, x := range batch {
		s.deliver(ctx, x)
	}
	return len(batch)
}

func (s *Service) deliver(ctx context.Context, x *Delivery) {
	now := s.o.Now().UTC()
	fin := func(status, reason string, code int) {
		keep := x.Class == string(ClassTest) || x.Class == string(ClassSystem)
		if err := s.db.finish(ctx, x, status, reason, code, x.Attempts, now, keep); err != nil {
			s.o.Log.Warn("notify: could not record the outcome")
		}
		s.auditSystem(x.Tenant, "notify.delivery", "channel/"+x.Channel, map[bool]string{true: "ok", false: "failed"}[status == "sent"],
			map[string]any{"status": status, "reason": reason, "attempts": x.Attempts, "delivery": x.ID, "bodyHash": x.BodyHash})
	}
	c, err := s.db.channel(ctx, x.Tenant, x.Channel)
	if err != nil {
		fin("failed", "channel_gone", 0)
		return
	}
	ct, ok := s.channelType(tenant.WithPrincipal(ctx, tenant.Principal{TenantID: x.Tenant, UserID: "_notify", AuthMethod: tenant.AuthService}), c.Type)
	if !ok {
		fin("failed", "type_missing", 0)
		return
	}
	// state and host policy are read again at every attempt: an edit that moved the channel to review, an operator who cut the host off, or a
	// level that was raised stops delivery of what is already queued (NTF-S8)
	if !s.guard(ctx, c, ct) {
		fin("suppressed", "channel_"+string(c.State), 0)
		return
	}
	pctx := tenant.WithPrincipal(ctx, tenant.Principal{TenantID: x.Tenant, UserID: "_notify", AuthMethod: tenant.AuthService})
	if err := s.hostPolicy(pctx, x.Tenant, ct, c.EgressHost, s.isExternal(pctx, c.EgressHost)); err != nil {
		fin("suppressed", "policy", 0)
		return
	}
	// circuit breaker: after five failures in a row the channel is left alone for five minutes, then one probe goes through (X34.2c)
	ok2, until, probe := s.breakerGate(c, now)
	if !ok2 {
		_ = s.db.retryAt(ctx, x, "circuit_open", 0, x.Attempts, until)
		return
	}
	if probe {
		defer s.endProbe(c)
	}
	if ct.Protocol == "smtp" {
		s.deliverMail(ctx, x, c, ct, fin, now)
		return
	}
	req, err := s.request(ctx, c, ct, x.Payload)
	if err != nil {
		fin("failed", "no_secret", 0)
		return
	}
	cctx := ctx
	if ct.TimeoutMs > 0 && ct.TimeoutMs <= 5000 {
		var cancel context.CancelFunc
		cctx, cancel = context.WithTimeout(ctx, time.Duration(ct.TimeoutMs)*time.Millisecond)
		defer cancel()
	}
	req.Header["Idempotency-Key"] = shortHash(x.EffectKey)
	resp := s.o.Dialer.Do(cctx, req)
	x.Attempts++
	s.finishAttempt(ctx, x, c, resp, fin, now)
}

// finishAttempt records the outcome of one attempt (any protocol): success, circuit health, permanent failure, retry or dead letter.
func (s *Service) finishAttempt(ctx context.Context, x *Delivery, c *Channel, resp Response, fin func(status, reason string, code int), now time.Time) {
	if resp.Result == ResultOK {
		_, _ = s.db.health(ctx, x.Tenant, c.ID, true, "", now)
		if c.State == ChannelFailing {
			_, _ = s.db.setState(ctx, x.Tenant, c.ID, ChannelFailing, ChannelActive)
		}
		if x.Class == string(ClassSystem) {
			s.setDegraded(ctx, x.Tenant, false)
		}
		fin("sent", "", resp.Status)
		return
	}
	fails, _ := s.db.health(ctx, x.Tenant, c.ID, false, resp.Result, now)
	if fails >= 5 {
		if ok, err := s.db.setState(ctx, x.Tenant, c.ID, ChannelActive, ChannelFailing); err == nil && ok {
			s.auditSystem(x.Tenant, "notify.channel.health", "channel/"+c.ID, "failed", map[string]any{"state": "failing", "failures": fails})
			s.Signal(ctx, x.Tenant, "channel_failing:"+c.ID, "system.channel_failing", map[string]any{"channel": c.Name, "failures": fails, "link": "/settings/notifications"}, c.ID)
		}
	}
	permanent := resp.Result == ResultBlocked || resp.Result == ResultLimit || resp.Result == ResultRedir || (resp.Result == Result4xx && resp.Status != 408 && resp.Status != 429)
	max := s.limits(ctx, x.Tenant).RetryMax
	switch {
	case permanent:
		fin("failed", resp.Result, resp.Status)
		s.lost(ctx, x, c, fails)
	case x.Attempts > max:
		fin("dead", resp.Result, resp.Status)
		s.lost(ctx, x, c, fails)
	default:
		_ = s.db.retryAt(ctx, x, resp.Result, resp.Status, x.Attempts, now.Add(Backoff(x.Attempts)))
	}
}

func shortHash(s string) string {
	h := sha256Sum(s)
	return h[:32]
}

// lost handles a message that will never arrive: a system notice that could not be delivered marks the tenant degraded (banner and /healthz,
// no loop of attempts), and an alert that dead-lettered raises the system notice "channel failing" (NOTIFICATIONS 13), rate limited by signal.
func (s *Service) lost(ctx context.Context, x *Delivery, c *Channel, fails int) {
	switch x.Class {
	case string(ClassSystem):
		s.setDegraded(ctx, x.Tenant, true)
	case string(ClassAlert):
		s.Signal(ctx, x.Tenant, "channel_failing:"+c.ID, "system.channel_failing", map[string]any{"channel": c.Name, "failures": max(fails, 1), "link": "/settings/notifications"}, c.ID)
	}
}

// testRecipient picks the address a test mail goes to: the first address on the channel's own allowlist that is valid now (an approved external
// address). A channel with none cannot be tested; the answer is "not sendable", never an address chosen from anywhere else.
func (c *Channel) testRecipient(now time.Time) []string {
	for _, e := range c.Recipients.External {
		if c.RecipientAllowed(e.Address, now) && ValidAddress(e.Address) {
			return []string{e.Address}
		}
	}
	for _, u := range c.Recipients.Users {
		if ValidAddress(u) {
			return []string{u}
		}
	}
	return nil
}

// deliverMail is the attempt of an smtp channel. The policy, state and breaker gates ran in deliver. The login is read from the vault here and
// goes to the sender only; nothing built from it (no error, log or record) leaves this function.
func (s *Service) deliverMail(ctx context.Context, x *Delivery, c *Channel, ct ChannelType, fin func(status, reason string, code int), now time.Time) {
	var env struct {
		Subject, Text, HTML string
		To                  []string `json:"to"`
	}
	if json.Unmarshal(x.Payload, &env) != nil {
		fin("failed", "payload", 0)
		return
	}
	var to []string
	for _, r := range env.To { // the allowlist is read again at the attempt: an address removed or expired since queueing gets nothing
		if c.RecipientAllowed(r, now) {
			to = append(to, r)
		}
	}
	if len(to) == 0 {
		fin("suppressed", "recipient", 0)
		return
	}
	port, err := mailPort(s.o.Dialer, c.Config)
	from, _ := c.Config["from"].(string)
	if err != nil || s.o.Dialer == nil {
		fin("failed", "config", 0)
		return
	}
	tctx := tenant.WithPrincipal(ctx, tenant.Principal{TenantID: c.Tenant, UserID: "_notify", AuthMethod: tenant.AuthService})
	vals, err := s.o.Secrets.Get(tctx, vaultName(c.ID))
	login := vals[ct.CredSlot]
	i := strings.Index(login, ":")
	if err != nil || i < 1 {
		fin("failed", "no_secret", 0)
		return
	}
	cctx := ctx
	if ct.TimeoutMs > 0 && ct.TimeoutMs <= 5000 {
		var cancel context.CancelFunc
		cctx, cancel = context.WithTimeout(ctx, time.Duration(ct.TimeoutMs)*time.Millisecond)
		defer cancel()
	}
	resp := s.o.Dialer.SendMail(cctx, MailRequest{Host: c.EgressHost, Port: port, From: from, To: to, Subject: env.Subject, Text: env.Text, HTML: env.HTML,
		Username: login[:i], Password: login[i+1:], MessageID: shortHash(x.EffectKey), Date: now, MaxBody: ct.maxBody()})
	x.Attempts++
	s.finishAttempt(ctx, x, c, resp, fin, now)
}
