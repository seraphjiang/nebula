package integrations

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/tenant"
)

// Webhook is the stored, secret free shape of an outbound webhook target.
type Webhook struct {
	Name         string    `json:"name"`
	URL          string    `json:"url"`
	Events       []string  `json:"events"`
	Enabled      bool      `json:"enabled"`
	SecretStored bool      `json:"secretStored"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// Delivery is one row of the delivery log: outcome and sizes, never the secret and never the body (only a keyed digest of the redacted body).
type Delivery struct {
	ID         string    `json:"id"`
	Event      string    `json:"event"`
	Status     string    `json:"status"` // pending, ok, failed (not retried), dead (retries used up)
	Attempts   int       `json:"attempts"`
	HTTPStatus int       `json:"httpStatus"`
	Result     string    `json:"result"`
	BodyBytes  int       `json:"bodyBytes"`
	Digest     string    `json:"digest"`
	CreatedAt  time.Time `json:"createdAt"`
	FinishedAt string    `json:"finishedAt,omitempty"`
}

var eventPatternRe = regexp.MustCompile(`^(\*|[a-z0-9_-]+(\.[a-z0-9_-]+)*(\.\*)?)$`)

func matches(patterns []string, event string) bool {
	for _, p := range patterns {
		switch {
		case p == "*", p == event:
			return true
		case strings.HasSuffix(p, ".*") && strings.HasPrefix(event, strings.TrimSuffix(p, "*")):
			return true
		}
	}
	return false
}

func (s *Service) getWebhook(ctx context.Context, tenantID, name string) (*Webhook, error) {
	var w Webhook
	var ev, up string
	var en, hs int
	err := s.db.sql.QueryRowContext(ctx, `SELECT name,url,events,enabled,has_secret,updated_at FROM webhooks WHERE tenant=? AND name=?`, tenantID, name).Scan(&w.Name, &w.URL, &ev, &en, &hs, &up)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errGone
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(ev), &w.Events)
	w.Enabled, w.SecretStored, w.UpdatedAt = en == 1, hs == 1, parseTS(up)
	return &w, nil
}

func webhookNotFound() error {
	return apierr.NotFound("no such webhook", "List webhooks with listWebhooks.")
}

// maskURL keeps scheme and host of a webhook URL and hides path and query: Slack, Discord and Teams put the credential there.
func maskURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "***"
	}
	out := u.Scheme + "://" + u.Host
	if p := strings.Trim(u.Path, "/"); p != "" {
		out += "/***"
	}
	if u.RawQuery != "" {
		out += "?***"
	}
	return out
}

// listWebhooks returns the hooks as stored (full URL): server side use only. API answers go through masked().
func (s *Service) listWebhooks(ctx context.Context, tenantID string) ([]Webhook, error) {
	rows, err := s.db.sql.QueryContext(ctx, `SELECT name FROM webhooks WHERE tenant=? ORDER BY name`, tenantID)
	if err != nil {
		return nil, err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, n)
	}
	rows.Close()
	out := []Webhook{}
	for _, n := range names {
		if w, err := s.getWebhook(ctx, tenantID, n); err == nil {
			out = append(out, *w)
		}
	}
	return out, nil
}

func (s *Service) putWebhook(ctx context.Context, name string, body json.RawMessage, dryRun bool) (*Webhook, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if !nameRe.MatchString(name) {
		return nil, apierr.Validation("invalid webhook name", "Use lower case letters, digits and dashes, at most 31 characters.")
	}
	var in struct {
		URL     string   `json:"url"`
		Secret  string   `json:"secret"`
		Events  []string `json:"events"`
		Enabled *bool    `json:"enabled"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, apierr.Validation("the request body does not match the schema", err.Error())
	}
	refuse := func(field, why string) error {
		s.audit(ctx, p.TenantID, p.UserID, "webhook.put", name, "denied", map[string]any{"field": field})
		return apierr.Validation(field+" "+why, "")
	}
	if err := s.checkURL(in.URL); err != nil {
		return nil, refuse("url", err.Error())
	}
	if u, _ := url.Parse(in.URL); u != nil && (strings.Contains(u.Path, "***") || strings.Contains(u.RawQuery, "***")) { // a masked URL read from a list and sent back (R114-01)
		return nil, refuse("url", "is the masked form shown in lists; send the full URL")
	}
	if len(in.Events) == 0 || len(in.Events) > 20 {
		return nil, refuse("events", "needs 1 to 20 event types")
	}
	for _, e := range in.Events {
		if len(e) > 100 || !eventPatternRe.MatchString(e) {
			return nil, refuse("events", "holds an invalid event type (lower case words with dots, a trailing .* or *)")
		}
	}
	if len(in.Secret) > 4096 || (in.Secret != "" && len(in.Secret) < 16) {
		return nil, refuse("secret", "must be 16 to 4096 characters")
	}
	old, oerr := s.getWebhook(ctx, p.TenantID, name)
	if oerr != nil && !errors.Is(oerr, errGone) {
		return nil, oerr
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	w := &Webhook{Name: name, URL: in.URL, Events: in.Events, Enabled: enabled, SecretStored: in.Secret != "" || (old != nil && old.SecretStored), UpdatedAt: s.o.Now()}
	if dryRun {
		return masked(w), nil
	}
	if in.Secret != "" {
		v, err := s.vault()
		if err != nil {
			return nil, err
		}
		if err := v.Put(tenant.WithPrincipal(ctx, p), secretName2(name), map[string]string{"secret": in.Secret}); err != nil {
			return nil, err
		}
	}
	_, err = s.db.sql.ExecContext(ctx, `INSERT INTO webhooks(tenant,name,url,events,enabled,has_secret,updated_by,updated_at) VALUES(?,?,?,?,?,?,?,?)
ON CONFLICT(tenant,name) DO UPDATE SET url=excluded.url,events=excluded.events,enabled=excluded.enabled,has_secret=excluded.has_secret,updated_by=excluded.updated_by,updated_at=excluded.updated_at`,
		p.TenantID, name, w.URL, jsonList(w.Events), b2i(w.Enabled), b2i(w.SecretStored), p.UserID, ts(w.UpdatedAt))
	if err != nil {
		return nil, err
	}
	s.audit(ctx, p.TenantID, p.UserID, "webhook.put", name, "ok", map[string]any{"url": maskURL(w.URL), "events": w.Events, "enabled": w.Enabled, "secretChanged": in.Secret != ""})
	return masked(w), nil
}

// masked is the copy of a webhook that leaves through the API, an audit row or the SDK.
func masked(w *Webhook) *Webhook {
	c := *w
	c.URL = maskURL(w.URL)
	return &c
}

func secretName2(name string) string { return "webhooks/" + name }

func (s *Service) deleteWebhook(ctx context.Context, name string) error {
	p, err := principal(ctx)
	if err != nil {
		return err
	}
	r, err := s.db.sql.ExecContext(ctx, `DELETE FROM webhooks WHERE tenant=? AND name=?`, p.TenantID, name)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return webhookNotFound()
	}
	if v, verr := s.vault(); verr == nil {
		_ = v.Delete(tenant.WithPrincipal(ctx, p), secretName2(name))
	}
	_, _ = s.db.sql.ExecContext(ctx, `UPDATE deliveries SET status='failed', result='webhook_deleted', body=NULL, finished_at=? WHERE tenant=? AND webhook=? AND status='pending'`, ts(s.o.Now()), p.TenantID, name)
	s.audit(ctx, p.TenantID, p.UserID, "webhook.delete", name, "ok", nil)
	return nil
}

func (s *Service) noEffects() bool { return s.o.NoEffects != nil && s.o.NoEffects() }

// redactBody puts the payload (the `data` of an envelope) through the credential floor of the redaction library; the result is always valid JSON.
func redactBody(b []byte) []byte {
	out, _ := redact.Default().Text(redact.SinkWorkflowRun, string(b))
	if json.Valid([]byte(out)) {
		return []byte(out)
	}
	w, _ := json.Marshal(map[string]any{"redacted": true})
	return w
}

// Emit queues an event for every enabled webhook of the tenant in ctx that subscribes to it, and returns how many were queued. The payload is
// redacted and capped before it is stored or sent. It never blocks on the network and never fails the caller.
func (s *Service) Emit(ctx context.Context, event string, data any) int {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return 0
	}
	return s.EmitFor(ctx, p.TenantID, event, data)
}

// EmitFor is Emit for system code that knows the tenant (an audit or event hook), never for request input.
func (s *Service) EmitFor(ctx context.Context, tenantID, event string, data any) int {
	if s.noEffects() || len(event) > 100 || !eventPatternRe.MatchString(event) || strings.HasSuffix(event, "*") { // the same 100 character cap as a subscribed pattern (R120-05)
		return 0
	}
	hooks, err := s.listWebhooks(ctx, tenantID)
	if err != nil {
		return 0
	}
	n := 0
	for _, h := range hooks {
		if h.Enabled && matches(h.Events, event) {
			if s.enqueue(ctx, tenantID, h.Name, event, data) == nil {
				n++
			}
		}
	}
	return n
}

func (s *Service) enqueue(ctx context.Context, tenantID, hook, event string, data any) error {
	now := s.o.Now()
	id := randID("whd_", 12)
	if s.o.NewID != nil {
		id = s.o.NewID()
	}
	// Only `data` goes through the redactor. The envelope fields are ours (the id is the idempotency key receivers rely on, the type was validated, the time
	// is a timestamp), and a random digit run in an id must never be read as a card number and mangled (the delivered body and its signed digest would
	// then disagree with the id in the delivery log).
	dj, _ := json.Marshal(data)
	env, _ := json.Marshal(map[string]any{"id": id, "type": event, "time": now.UTC().Format(time.RFC3339), "data": json.RawMessage(redactBody(dj))})
	body := env
	if len(body) > s.o.MaxBody {
		_, err := s.db.sql.ExecContext(ctx, `INSERT INTO deliveries(id,tenant,webhook,event,status,next_at,result,body_bytes,created_at,finished_at) VALUES(?,?,?,?, 'failed', ?, 'too_large', ?, ?, ?)`,
			id, tenantID, hook, event, ts(now), len(body), ts(now), ts(now))
		return err
	}
	var pending int
	_ = s.db.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM deliveries WHERE tenant=? AND webhook=? AND status='pending'`, tenantID, hook).Scan(&pending)
	if pending >= 1000 {
		return errors.New("queue full")
	}
	key, err := s.db.digestKey(ctx, tenantID)
	if err != nil {
		return err
	}
	m := hmac.New(sha256.New, key)
	m.Write(body)
	_, err = s.db.sql.ExecContext(ctx, `INSERT INTO deliveries(id,tenant,webhook,event,status,next_at,body_bytes,digest,body,created_at) VALUES(?,?,?,?, 'pending', ?, ?, ?, ?, ?)`,
		id, tenantID, hook, event, ts(now), len(body), hex.EncodeToString(m.Sum(nil)[:16]), body, ts(now))
	return err
}

// Backoff is the wait before attempt n+1 after n failed attempts (n >= 1): the configured schedule, the last entry repeating.
func (s *Service) Backoff(n int) time.Duration {
	i := n - 1
	if i < 0 {
		i = 0
	}
	if i >= len(s.o.Backoff) {
		i = len(s.o.Backoff) - 1
	}
	return s.o.Backoff[i]
}

// RunDue sends every delivery that is due, once each, and returns how many were attempted. The worker calls it on a timer; tests call it directly.
func (s *Service) RunDue(ctx context.Context) int {
	if s.noEffects() {
		return 0
	}
	now := s.o.Now()
	rows, err := s.db.sql.QueryContext(ctx, `SELECT id FROM deliveries WHERE status='pending' AND next_at<=? ORDER BY next_at LIMIT 50`, ts(now))
	if err != nil {
		return 0
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	n := 0
	for _, id := range ids {
		// claim with a lease so a second runner cannot send the same delivery at the same time
		r, err := s.db.sql.ExecContext(ctx, `UPDATE deliveries SET next_at=? WHERE id=? AND status='pending' AND next_at<=?`, ts(now.Add(2*time.Minute)), id, ts(now))
		if err != nil {
			continue
		}
		if c, _ := r.RowsAffected(); c == 1 {
			s.attempt(ctx, id)
			n++
		}
	}
	_, _ = s.db.sql.ExecContext(ctx, `DELETE FROM deliveries WHERE status<>'pending' AND finished_at<>'' AND finished_at<?`, ts(now.Add(-30*24*time.Hour)))
	return n
}

// Start runs the delivery worker until Close. With server.no_effects it does nothing.
func (s *Service) Start() {
	if s.stop != nil || s.noEffects() {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.stop = cancel
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.RunDue(ctx)
			}
		}
	}()
}

func classify(err error, status int) (result string, retry bool) {
	switch {
	case err != nil && errors.Is(err, netguard.ErrBlocked):
		return "refused", false // the network policy said no: retrying would only ask again
	case err != nil && (errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "timeout") || strings.Contains(err.Error(), "deadline")):
		return "timeout", true
	case err != nil:
		return "connect", true
	case status/100 == 2:
		return "ok", false
	case status/100 == 3:
		return "status_3xx", false // redirects are never followed
	case status == 408 || status == 429:
		return "status_4xx", true
	case status/100 == 4:
		return "status_4xx", false
	default:
		return "status_5xx", true
	}
}

func (s *Service) attempt(ctx context.Context, id string) {
	var tn, hook, event string
	var attempts int
	var body []byte
	if err := s.db.sql.QueryRowContext(ctx, `SELECT tenant,webhook,event,attempts,body FROM deliveries WHERE id=?`, id).Scan(&tn, &hook, &event, &attempts, &body); err != nil {
		return
	}
	finish := func(status string, http int, result string, next time.Time) {
		attempts++
		if status == "pending" {
			_, _ = s.db.sql.ExecContext(ctx, `UPDATE deliveries SET attempts=?, http_status=?, result=?, next_at=? WHERE id=?`, attempts, http, result, ts(next), id)
			return
		}
		_, _ = s.db.sql.ExecContext(ctx, `UPDATE deliveries SET status=?, attempts=?, http_status=?, result=?, body=NULL, finished_at=? WHERE id=?`, status, attempts, http, result, ts(s.o.Now()), id)
	}
	tctx := tenant.WithPrincipal(ctx, tenant.Principal{TenantID: tn})
	w, err := s.getWebhook(tctx, tn, hook)
	if err != nil || !w.Enabled {
		finish("failed", 0, "disabled", time.Time{})
		return
	}
	secret := ""
	if w.SecretStored {
		if v, verr := s.vault(); verr == nil {
			if m, gerr := v.Get(tctx, secretName2(hook)); gerr == nil {
				secret = m["secret"]
			}
		}
		if secret == "" { // never send an unsigned delivery for a webhook that has a secret: retry later
			if attempts+1 < s.o.MaxAttempts {
				finish("pending", 0, "secret_unavailable", s.o.Now().Add(s.Backoff(attempts+1)))
			} else {
				finish("dead", 0, "secret_unavailable", time.Time{})
			}
			return
		}
	}
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(rctx, http.MethodPost, w.URL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Nebula-Webhook/1")
	req.Header.Set("X-Nebula-Event", event)
	req.Header.Set("X-Nebula-Delivery", id)
	now := s.o.Now().Unix() // a fresh timestamp and signature on every attempt: an old capture cannot be replayed past the receiver's window
	req.Header.Set("X-Nebula-Timestamp", strconv.FormatInt(now, 10))
	if secret != "" {
		req.Header.Set("X-Nebula-Signature", Sign(secret, now, body))
	}
	resp, derr := s.client().Do(req)
	status := 0
	if derr == nil {
		status = resp.StatusCode
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096)) // the answer is never kept: it can hold secrets and is a blind SSRF oracle
		resp.Body.Close()
	}
	result, retry := classify(derr, status)
	switch {
	case result == "ok":
		finish("ok", status, result, time.Time{})
	case retry && attempts+1 < s.o.MaxAttempts:
		finish("pending", status, result, s.o.Now().Add(s.Backoff(attempts+1)))
	case retry:
		finish("dead", status, result, time.Time{})
	default:
		finish("failed", status, result, time.Time{})
	}
}

// testWebhook sends the fixed webhook.test event to one webhook once, synchronously, and returns its log row.
func (s *Service) testWebhook(ctx context.Context, name string) (any, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.getWebhook(ctx, p.TenantID, name)
	if err != nil {
		if errors.Is(err, errGone) {
			return nil, webhookNotFound()
		}
		return nil, err
	}
	if s.noEffects() {
		return map[string]any{"skipped": "no_effects"}, nil
	}
	if !w.Enabled {
		return nil, apierr.New(http.StatusConflict, "webhook_disabled", "the webhook is disabled", "Enable it first.")
	}
	if err := s.enqueue(ctx, p.TenantID, name, "webhook.test", map[string]any{"message": "test"}); err != nil {
		return nil, err
	}
	var id string
	_ = s.db.sql.QueryRowContext(ctx, `SELECT id FROM deliveries WHERE tenant=? AND webhook=? AND event='webhook.test' ORDER BY created_at DESC LIMIT 1`, p.TenantID, name).Scan(&id)
	s.db.sql.ExecContext(ctx, `UPDATE deliveries SET next_at=? WHERE id=?`, ts(s.o.Now().Add(2*time.Minute)), id) // lease: the worker leaves it
	s.attempt(ctx, id)
	s.audit(ctx, p.TenantID, p.UserID, "webhook.test", name, "ok", nil)
	d, err := s.deliveries(ctx, p.TenantID, name, id, 1)
	if err != nil || len(d) == 0 {
		return nil, err
	}
	return d[0], nil
}

func (s *Service) deliveries(ctx context.Context, tenantID, hook, id string, limit int) ([]Delivery, error) {
	q := `SELECT id,event,status,attempts,http_status,result,body_bytes,digest,created_at,finished_at FROM deliveries WHERE tenant=? AND webhook=?`
	args := []any{tenantID, hook}
	if id != "" {
		q += ` AND id=?`
		args = append(args, id)
	}
	q += ` ORDER BY created_at DESC, id LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.sql.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Delivery{}
	for rows.Next() {
		var d Delivery
		var c string
		if err := rows.Scan(&d.ID, &d.Event, &d.Status, &d.Attempts, &d.HTTPStatus, &d.Result, &d.BodyBytes, &d.Digest, &c, &d.FinishedAt); err != nil {
			return nil, err
		}
		d.CreatedAt = parseTS(c)
		out = append(out, d)
	}
	return out, rows.Err()
}
