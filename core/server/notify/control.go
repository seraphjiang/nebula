package notify

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// X34.2c: the controls around the queue (NOTIFICATIONS 11, 12): the circuit breaker of a channel, storm digests, the per recipient hourly
// limit with its hourly "rate limited" notice, and the rate limit of system signals. All of it is tenant scoped and keeps its state in the
// module database, so a restart or a second node sees the same picture.

const (
	breakerFailures = 5                // consecutive failures that open the breaker
	breakerOpenFor  = 5 * time.Minute  // how long it stays open before one probe
	stormWindow     = 5 * time.Minute  // the window of the storm threshold and of the calm period
	stormFirstFlush = time.Minute      // the first digest of a storm waits this long so it can say more than "1"
	signalEvery     = 15 * time.Minute // one system signal per name in this time
	rateNoticeEvery = time.Hour        // one "rate limited" notice per address in this time
)

// ---- circuit breaker ----

// breakerGate decides whether a delivery may go to the channel now. The breaker is read from the channel's health row (consecutive failures
// and the time of the last one), so it needs no memory of its own: open for five minutes after the fifth failure in a row, then exactly one
// probe at a time; a success closes it (health resets), a failed probe opens it again.
func (s *Service) breakerGate(c *Channel, now time.Time) (ok bool, until time.Time, probe bool) {
	if c.Health.ConsecutiveFailures < breakerFailures || c.Health.LastErrorAt == nil {
		return true, time.Time{}, false
	}
	if reopen := c.Health.LastErrorAt.Add(breakerOpenFor); now.Before(reopen) {
		return false, reopen, false
	}
	key := c.Tenant + "/" + c.ID
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	if t, busy := s.probing[key]; busy && now.Sub(t) < time.Minute {
		return false, now.Add(30 * time.Second), false
	}
	if s.probing == nil {
		s.probing = map[string]time.Time{}
	}
	s.probing[key] = now
	return true, time.Time{}, true
}

func (s *Service) endProbe(c *Channel) {
	s.probeMu.Lock()
	delete(s.probing, c.Tenant+"/"+c.ID)
	s.probeMu.Unlock()
}

// ---- system signals ----

// Signal sends a system class notice (NOTIFICATIONS 12) to the system receivers of the tenant: at most one per name in 15 minutes, a template
// from the closed set, no data values. Without receivers nothing leaves (the caller keeps the banner and the audit row it has). A channel that
// is itself the failing one is skipped, so a broken system channel never loops: it marks the tenant degraded instead.
func (s *Service) Signal(ctx context.Context, tn, name, template string, vars map[string]any, about string) (sent int) {
	tp, ok := Templates[template]
	if !ok || tp.Class != ClassSystem {
		return 0
	}
	now := s.o.Now().UTC()
	if fresh, _ := s.db.flagWithin(ctx, tn, "signal", name, now, signalEvery); fresh {
		return 0
	}
	if s.o.SystemSilenced != nil && s.o.SystemSilenced(ctx, tn) { // muted by an administrator for a short time: audited, never silent
		s.auditSystem(tn, "notify.signal", "signal/"+name, "silenced", map[string]any{"template": template})
		return 0
	}
	var receivers []string
	if s.o.SystemReceivers != nil {
		receivers = s.o.SystemReceivers(ctx, tn)
	}
	if len(receivers) == 0 {
		_ = s.db.setFlag(ctx, tn, "signal", name, now) // still rate limited: the audit row is not repeated every second
		s.auditSystem(tn, "notify.signal", "signal/"+name, "no_receiver", map[string]any{"template": template})
		return 0
	}
	_ = s.db.setFlag(ctx, tn, "signal", name, now)
	bucket := now.Unix() / int64(signalEvery/time.Second)
	for _, id := range receivers {
		if id == about {
			s.setDegraded(ctx, tn, true)
			continue
		}
		r, err := s.SendCore(ctx, tn, "_system", SendRequest{Template: template, Vars: vars, Target: Target{Channel: id}, IdempotencyKey: fmt.Sprintf("signal:%s:%d", name, bucket), Purpose: "system." + name})
		if err == nil && r.Status == "queued" {
			sent++
		}
	}
	s.auditSystem(tn, "notify.signal", "signal/"+name, "ok", map[string]any{"template": template, "receivers": len(receivers), "sent": sent})
	return sent
}

// Degraded reports that a system notice could not be delivered (the channel that carries them is failing): Home shows a banner, read from the authenticated
// channel list (`degraded`). It is per workspace and never on the unauthenticated /healthz (R89-03).
func (s *Service) Degraded(ctx context.Context, tn string) bool {
	ok, _ := s.db.flagWithin(ctx, tn, "degraded", "system", s.o.Now().UTC(), 1<<62)
	return ok
}

func (s *Service) setDegraded(ctx context.Context, tn string, on bool) {
	if on {
		_ = s.db.setFlag(ctx, tn, "degraded", "system", s.o.Now().UTC())
		return
	}
	_ = s.db.clearFlag(ctx, tn, "degraded", "system")
}

// ---- per recipient hourly limit ----

func addrKey(tn, addr string) string {
	return shortHash(tn + "|" + strings.ToLower(strings.TrimSpace(addr)))
}

// recipientLimited checks the hourly limit of every recipient of a message (counted per address over all channels) and, for the first refusal
// of an address in an hour, queues one "rate limited" notice to that address: never silence without a trace (NOTIFICATIONS 11).
func (s *Service) recipientLimited(ctx context.Context, tn string, c *Channel, recipients []string, per int, now time.Time) bool {
	limited := false
	for _, r := range recipients {
		k := addrKey(tn, r)
		n, err := s.db.countRecipient(ctx, tn, k, now.Add(-time.Hour))
		if err != nil || n >= per {
			limited = true
			if fresh, _ := s.db.flagWithin(ctx, tn, "ratenotice", k, now, rateNoticeEvery); !fresh {
				_ = s.db.setFlag(ctx, tn, "ratenotice", k, now)
				s.auditSystem(tn, "notify.rate_limited", "channel/"+c.ID, "denied", map[string]any{"recipient": k[:12], "perHour": per})
				_, _ = s.SendCore(ctx, tn, "_system", SendRequest{Template: "system.rate_limited", Vars: map[string]any{"limit": per, "link": "/access/notifications"},
					Target: Target{Channel: c.ID, Recipients: []string{r}}, IdempotencyKey: "ratelimited:" + k + ":" + fmt.Sprint(now.Unix()/3600), Purpose: "system.rate_limited"})
			}
		}
	}
	return limited
}

// ---- storm digests ----

// stormGroup is the group a storm is counted for: the rule of an alert message, so a rule that flaps cannot drown the others.
func stormGroup(req SendRequest) string {
	if r, ok := req.Vars["rule"].(string); ok && r != "" {
		return "rule:" + r
	}
	return "template:" + req.Template
}

// stormMerge is called for an alert class message before the rate limits. When a storm of the group is on, or this message starts one (more than
// the threshold in five minutes for the group on this channel, or the queue is full), the message is merged into the digest and true is
// returned: nothing is queued for it and it does not count against the rate limits.
func (s *Service) stormMerge(ctx context.Context, tn string, c *Channel, req SendRequest, lim Limits, now time.Time) bool {
	grp := stormGroup(req)
	on, err := s.db.stormOn(ctx, tn, c.ID, grp)
	if err != nil {
		return false
	}
	if !on {
		n, err := s.db.countGroup(ctx, tn, c.ID, grp, now.Add(-stormWindow))
		q, _ := s.db.countQueued(ctx, tn)
		if err != nil || (n < lim.StormThreshold && q < lim.QueueMax) {
			return false
		}
		if started, err := s.db.stormStart(ctx, tn, c.ID, grp, now); err != nil || !started {
			return err == nil // someone else started it: merge
		}
		s.auditSystem(tn, "notify.storm", "channel/"+c.ID, "ok", map[string]any{"phase": "start", "group": grp, "threshold": lim.StormThreshold})
		s.Signal(ctx, tn, "storm:"+c.ID, "system.storm", map[string]any{"channel": c.Name, "count": n, "link": "/access/notifications"}, "")
	}
	_ = s.db.stormMerge(ctx, tn, c.ID, grp, now)
	return true
}

// StormSweep flushes the digests that are due and ends the storms whose rate has been under half the threshold for five minutes. It runs from
// the dispatcher on every pass; it is a few indexed reads.
func (s *Service) StormSweep(ctx context.Context) {
	now := s.o.Now().UTC()
	storms, err := s.db.storms(ctx)
	if err != nil {
		return
	}
	for _, st := range storms {
		lim := s.limits(ctx, st.Tenant)
		if st.Pending > 0 && !now.Before(st.NextFlush) {
			s.flushDigest(ctx, st, now)
		}
		recent, _ := s.db.stormEventsSince(ctx, st, now.Add(-stormWindow))
		switch {
		case recent*2 >= lim.StormThreshold:
			_ = s.db.stormCalm(ctx, st, 0)
		case st.CalmSince.IsZero():
			_ = s.db.stormCalm(ctx, st, ms(now))
		case now.Sub(st.CalmSince) >= stormWindow:
			if cur, err := s.db.stormGet(ctx, st.Tenant, st.Channel, st.Group); err == nil && cur.Pending > 0 {
				s.flushDigest(ctx, cur, now)
			}
			_ = s.db.stormEnd(ctx, st.Tenant, st.Channel, st.Group)
			s.auditSystem(st.Tenant, "notify.storm", "channel/"+st.Channel, "ok", map[string]any{"phase": "end", "group": st.Group})
		}
	}
}

func (s *Service) flushDigest(ctx context.Context, st *storm, now time.Time) {
	rule := strings.TrimPrefix(st.Group, "rule:")
	if strings.HasPrefix(st.Group, "template:") {
		rule = "Alerts"
	}
	if len(rule) > 80 {
		rule = rule[:80]
	}
	seq := st.Digests + 1
	vars := map[string]any{"rule": rule, "state": "firing", "count": st.Pending, "link": "/alerting", "value": fmt.Sprintf("digest of %d messages", st.Pending)}
	r, err := s.enqueue(ctx, st.Tenant, "_system", SendRequest{Template: "alert.group", Vars: vars, Target: Target{Channel: st.Channel}, IdempotencyKey: fmt.Sprintf("digest:%s:%d", st.Group, seq), Purpose: "storm.digest", digest: true}, true)
	if err != nil || r == nil || r.Status != "queued" {
		_ = s.db.stormDefer(ctx, st, now.Add(time.Minute)) // try again; the pending count is kept
		return
	}
	_ = s.db.stormFlushed(ctx, st, now.Add(stormWindow))
	s.auditSystem(st.Tenant, "notify.storm", "channel/"+st.Channel, "ok", map[string]any{"phase": "digest", "group": st.Group, "merged": st.Pending, "digest": seq})
}

// ---- notices of core features (center events, X34.4d) ----

// Notice tells the people a core feature names about an event: one workflow class message from a template of the closed set, link only, to
// the system receiver channels of the tenant (`notify.system.receivers`). A channel that needs recipients gets them from its own allowlist:
// for an administrator notice (`admins`) every address on the allowlist (up to the recipient limit); otherwise (a notice for one
// publisher) only `contact`, and only when it is on the allowlist, so a free text contact can never make the core mail somebody new.
// Channels with no recipients (a chat room, a webhook) get both kinds. It is best effort, never blocks the event, and returns how many
// messages were queued. `key` makes a repeat of the same event the same message.
func (s *Service) Notice(ctx context.Context, tn, key, template string, vars map[string]any, contact string, admins bool) (sent int) {
	tp, ok := Templates[template]
	if !ok || tp.Class != ClassWorkflow || key == "" {
		return 0
	}
	vars = fitText(tp, vars) // R179-01: a name longer than its variable allows is shortened, not the reason the notice is never written
	if admins {
		s.writeInbox(ctx, tn, key, template, vars) // always, whether the workspace has a channel or not (p22-5)
	}
	var channels []string
	if s.o.SystemReceivers != nil {
		channels = s.o.SystemReceivers(ctx, tn)
	}
	now := s.o.Now()
	for _, id := range channels {
		c, err := s.db.channel(ctx, tn, id)
		if err != nil {
			continue
		}
		ct, ok := s.channelType(ctx, c.Type)
		if !ok {
			continue
		}
		var to []string
		if ct.Recipients != "none" && ct.Recipients != "" {
			if admins {
				to = c.allowedAddresses(now, s.limits(ctx, tn).MaxRecipients)
			} else if ValidAddress(contact) && c.RecipientAllowed(contact, now) {
				to = []string{contact}
			}
			if len(to) == 0 {
				continue
			}
		}
		r, err := s.SendCore(ctx, tn, "_center", SendRequest{Template: template, Vars: vars, Target: Target{Channel: id, Recipients: to}, IdempotencyKey: key + ":" + id, Purpose: "center.notice"})
		if err == nil && r.Status == "queued" {
			sent++
		}
	}
	return sent
}

// allowedAddresses lists the addresses the channel's allowlist names now (approved external addresses and listed users that are addresses).
func (c *Channel) allowedAddresses(now time.Time, max int) []string {
	var out []string
	for _, e := range c.Recipients.External {
		if len(out) < max && ValidAddress(e.Address) && c.RecipientAllowed(e.Address, now) {
			out = append(out, e.Address)
		}
	}
	for _, u := range c.Recipients.Users {
		if len(out) < max && ValidAddress(u) {
			out = append(out, u)
		}
	}
	return out
}

// fitText returns vars with every text variable longer than its template limit cut to the limit, ending in "...". A system notice names things an
// outsider chose (an extension id, a source name); when one is too long the notice still has to be written, with the name shortened (R179-01).
// A copy is returned; the caller's map is not changed.
func fitText(tp Template, vars map[string]any) map[string]any {
	var out map[string]any
	for name, sp := range tp.Vars {
		s, ok := vars[name].(string)
		if !ok || sp.Type != VString || sp.Max < 8 || utf8.RuneCountInString(s) <= sp.Max {
			continue
		}
		if out == nil {
			out = make(map[string]any, len(vars))
			for k, v := range vars {
				out[k] = v
			}
		}
		out[name] = string([]rune(s)[:sp.Max-3]) + "..."
	}
	if out == nil {
		return vars
	}
	return out
}
