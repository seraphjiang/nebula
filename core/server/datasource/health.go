package datasource

import (
	"context"
	"nebula.dev/nebula/core/server/corr"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/tenant"
)

// Datasource health record (R27-01b). The server keeps one record per datasource (tenant and id) that says whether the last connection
// test worked. A background probe refreshes it, so a page that wants to show connection status reads GET /v1/datasources/health and never
// causes backend traffic itself: ten users opening Home cost no more probes than one.
//
// Rules: one probe per datasource per interval; a failing datasource backs off exponentially (never more often than the failure floor,
// capped by health_max_backoff) so a wrong credential is not hammered; a global and a per-tenant concurrency cap bound the work and one
// tenant's slow backends cannot starve another's; metered types (connector.Metered) are never probed unless the operator lists them in
// datasource.health_metered_types; the probe uses the connector's Test, so the netguard (SSRF) policy applies exactly as for a manual
// test; probes and reads write no audit events (the explicit refresh writes one).

// HealthSettings are read at every sweep, so they follow hot configuration.
type HealthSettings struct {
	Interval     time.Duration // between probes of a healthy datasource; 0 turns the background probe off
	MaxBackoff   time.Duration // longest wait after repeated failures
	RefreshMin   time.Duration // least time between two explicit refreshes of one tenant
	Concurrency  int           // probes in flight across all tenants
	PerTenant    int           // probes in flight for one tenant
	MeteredOptIn []string      // metered types the operator allows the probe to call
}

func (h HealthSettings) norm() HealthSettings {
	if h.Concurrency <= 0 {
		h.Concurrency = 4
	}
	if h.PerTenant <= 0 {
		h.PerTenant = 2
	}
	if h.MaxBackoff <= 0 {
		h.MaxBackoff = time.Hour
	}
	if h.RefreshMin <= 0 {
		h.RefreshMin = 30 * time.Second
	}
	return h
}

// DefaultHealthFailureFloor is the least time between two probes of a datasource that failed.
const DefaultHealthFailureFloor = 15 * time.Minute

// HealthItem is one datasource's health as the API shows it.
type HealthItem struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	Status      string `json:"status"`            // ok | error | unknown | skipped
	Reason      string `json:"reason,omitempty"`  // for skipped: metered | no_test; for error: unreachable | auth_failed | blocked | timeout | failed
	Message     string `json:"message,omitempty"` // for error: a generic sentence for readers, the connector's detail (secrets removed) for an admin
	CheckedAt   string `json:"checkedAt,omitempty"`
	NextCheckAt string `json:"nextCheckAt,omitempty"`
}

// HealthReport is the answer of GET /v1/datasources/health.
type HealthReport struct {
	Items           []HealthItem `json:"items"`
	IntervalSeconds int          `json:"intervalSeconds"`
	Refreshing      bool         `json:"refreshing,omitempty"`
}

type healthRec struct {
	status, reason, message string // message is the detail only an admin sees; reason is the stable code everyone sees
	checked, next           time.Time
	fails                   int
	sig                     string
	inflight                bool
}

type healthMonitor struct {
	mu          sync.Mutex
	recs        map[string]*healthRec
	running     int
	perTenant   map[string]int
	lastRefresh map[string]time.Time
	gen         map[string]int // bumped when an update may have changed credentials, which live outside the config row
	ctx         context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup
}

func newHealthMonitor() *healthMonitor {
	ctx, cancel := context.WithCancel(context.Background())
	return &healthMonitor{recs: map[string]*healthRec{}, perTenant: map[string]int{}, lastRefresh: map[string]time.Time{}, gen: map[string]int{}, ctx: ctx, cancel: cancel}
}

func hkey(tn, id string) string { return tn + "\x00" + id }

// sigLocked is what a record is valid for: the stored config plus the credential generation. Replacing only a credential changes the
// generation, so the old status is dropped and the datasource is probed again at once. The caller holds m.mu.
func (m *healthMonitor) sigLocked(k, cfg string) string { return cfg + "\x00" + strconv.Itoa(m.gen[k]) }

// errorReason turns a connector error into a stable code that is safe for every reader.
func errorReason(ae *apierr.Error) (code, generic string) {
	switch {
	case ae.Code == "datasource_address_blocked":
		return "blocked", "the datasource address is not allowed"
	case ae.Code == "datasource_auth_failed" || ae.Status == 401 || ae.Status == 403:
		return "auth_failed", "the datasource rejected the credentials"
	case ae.Code == "datasource_timeout" || ae.Code == "query_timeout" || ae.Status == 504:
		return "timeout", "the datasource did not answer in time"
	case ae.Code == "datasource_unreachable":
		return "unreachable", "the datasource could not be reached"
	}
	return "failed", "the connection test failed"
}

func (s *Service) now() time.Time {
	if s.cfg.Now != nil {
		return s.cfg.Now()
	}
	return time.Now()
}

func (s *Service) healthSettings() HealthSettings {
	if s.cfg.Health == nil {
		return HealthSettings{}.norm()
	}
	return s.cfg.Health().norm()
}

func (s *Service) failureFloor() time.Duration {
	if s.cfg.HealthFailureFloor > 0 {
		return s.cfg.HealthFailureFloor
	}
	return DefaultHealthFailureFloor
}

// startHealth runs the scheduler when the operator configured it.
func (s *Service) startHealth() {
	if s.cfg.Health == nil {
		return
	}
	tick := s.cfg.HealthTick
	if tick <= 0 {
		tick = 30 * time.Second
	}
	m := s.hm
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			s.sweep(m.ctx, s.now(), "", false)
			select {
			case <-m.ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

func (s *Service) stopHealth() {
	s.hm.cancel()
	s.hm.wg.Wait()
}

type dsRow struct{ tn, id, typ, cfg string }

func (s *Service) allRows(ctx context.Context, tenantOnly string) ([]dsRow, error) {
	q, args := `SELECT tenant, id, type, config FROM datasources`, []any{}
	if tenantOnly != "" {
		q += ` WHERE tenant = ?`
		args = append(args, tenantOnly)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY seq`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []dsRow
	for rows.Next() {
		var r dsRow
		if err := rows.Scan(&r.tn, &r.id, &r.typ, &r.cfg); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// skipReason says why a type is never probed ("" = probe it).
func (s *Service) skipReason(typ string, set HealthSettings) (reason string, known bool) {
	c, ok := s.cfg.Registry.Get(typ)
	if !ok {
		return "", false
	}
	if connector.IsMetered(c) && !slices.Contains(set.MeteredOptIn, typ) {
		return "metered", true
	}
	if !connector.Describe(c).TestConnection {
		return "no_test", true
	}
	return "", true
}

// sweep starts a probe for every datasource that is due (of one tenant, or of all when tenantOnly is empty). With block it waits for a
// free slot instead of leaving the datasource for the next sweep.
func (s *Service) sweep(ctx context.Context, now time.Time, tenantOnly string, block bool) {
	set := s.healthSettings()
	if tenantOnly == "" && set.Interval <= 0 {
		return
	}
	rows, err := s.allRows(ctx, tenantOnly)
	if err != nil {
		s.log.Warn("datasource health: list failed", "err", err.Error())
		return
	}
	m := s.hm
	seen := make(map[string]bool, len(rows))
	for _, r := range rows {
		k := hkey(r.tn, r.id)
		seen[k] = true
		reason, known := s.skipReason(r.typ, set)
		m.mu.Lock()
		rec := m.recs[k]
		if rec == nil {
			rec = &healthRec{status: "unknown"}
			m.recs[k] = rec
		}
		if sig := m.sigLocked(k, r.cfg); rec.sig != sig { // the connection settings or credentials changed: whatever we knew is stale
			rec.sig, rec.next, rec.fails = sig, time.Time{}, 0
			if !rec.inflight {
				rec.status, rec.reason, rec.message = "unknown", "", ""
			}
		}
		switch {
		case !known:
			m.mu.Unlock()
			continue
		case reason != "":
			rec.status, rec.reason, rec.message = "skipped", reason, ""
			m.mu.Unlock()
			continue
		}
		if rec.status == "skipped" { // it was skipped before (metered opt-in changed): not any more
			rec.status, rec.reason = "unknown", ""
		}
		m.mu.Unlock()
		for ctx.Err() == nil {
			started, full := s.tryStart(r.tn, k, now, set)
			if started {
				m.wg.Add(1)
				go func(r dsRow) {
					defer m.wg.Done()
					s.probe(r.tn, r.id, set)
				}(r)
			}
			if !full || !block {
				break
			}
			select { // no free slot: a refresh waits for one, a scheduled sweep leaves it for the next tick
			case <-ctx.Done():
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	m.mu.Lock()
	for k := range m.recs {
		if seen[k] {
			continue
		}
		if tenantOnly == "" || strings.HasPrefix(k, tenantOnly+"\x00") {
			delete(m.recs, k)
		}
	}
	m.mu.Unlock()
}

// tryStart atomically checks that the datasource is due and not already being probed, and takes a probe slot for it. full reports that the
// only thing in the way was the concurrency caps.
func (s *Service) tryStart(tn, k string, now time.Time, set HealthSettings) (started, full bool) {
	m := s.hm
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.recs[k]
	if rec == nil || rec.inflight || now.Before(rec.next) {
		return false, false
	}
	if m.running >= set.Concurrency || m.perTenant[tn] >= set.PerTenant {
		return false, true
	}
	m.running++
	m.perTenant[tn]++
	rec.inflight = true
	return true, false
}

func (s *Service) releaseLocked(tn string) {
	m := s.hm
	m.running--
	if m.perTenant[tn]--; m.perTenant[tn] <= 0 {
		delete(m.perTenant, tn)
	}
}

func (s *Service) probe(tn, id string, set HealthSettings) {
	m := s.hm
	m.mu.Lock()
	var startSig string
	if rec := m.recs[hkey(tn, id)]; rec != nil {
		startSig = rec.sig
	}
	m.mu.Unlock()
	// X43.2 scheduler hook: a probe is background work, so it gets its own correlation id and trace (nothing started it).
	ctx, psp := corr.Start(corr.Detached(tenant.WithPrincipal(m.ctx, tenant.Principal{TenantID: tn, Scopes: []string{"query"}})), "scheduler.health_probe")
	psp.Set("datasource.id", id).Set("component", "datasource.health")
	defer func() { psp.End(nil) }()
	ok, msg, code := true, "", ""
	c, in, _, err := s.instance(ctx, id)
	if err == nil {
		_, terr := s.run(ctx, func(ctx context.Context) ([]connector.Frame, error) { return nil, c.Test(ctx, in) })
		if terr != nil {
			err = s.mapErr(ctx, terr, in.Secrets)
		}
	}
	if err != nil {
		ae := apierr.From(err)
		ok, msg = false, ae.Message
		code, _ = errorReason(ae)
		if len(msg) > 300 {
			msg = msg[:300]
		}
	}
	now := s.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	s.releaseLocked(tn)
	rec := m.recs[hkey(tn, id)]
	if rec == nil { // deleted while probing
		return
	}
	rec.inflight = false
	if rec.sig != startSig { // credentials or settings changed while the probe ran: its answer is about the old ones, the next sweep probes again
		return
	}
	rec.checked = now
	if ok {
		rec.status, rec.reason, rec.message, rec.fails = "ok", "", "", 0
		rec.next = now.Add(set.Interval)
		return
	}
	rec.status, rec.reason, rec.message = "error", code, msg
	rec.fails++
	rec.next = now.Add(s.backoff(set, rec.fails))
}

// backoff is the wait after the n-th failure in a row: the longer of the interval and the failure floor, doubled per further failure, capped.
func (s *Service) backoff(set HealthSettings, fails int) time.Duration {
	base := max(set.Interval, s.failureFloor())
	d := base
	for i := 1; i < fails && d < set.MaxBackoff; i++ {
		d *= 2
	}
	return min(max(d, base), max(set.MaxBackoff, base))
}

// Health returns the stored health of the caller's datasources. It performs no outbound call and writes no audit event.
func (s *Service) Health(ctx context.Context) (*HealthReport, error) {
	return s.healthReport(ctx, false)
}

func (s *Service) healthReport(ctx context.Context, refreshing bool) (*HealthReport, error) {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return nil, apierr.Unauthorized("missing or invalid credentials")
	}
	rows, err := s.allRows(ctx, tn)
	if err != nil {
		return nil, err
	}
	set := s.healthSettings()
	rep := &HealthReport{Items: []HealthItem{}, IntervalSeconds: int(set.Interval / time.Second), Refreshing: refreshing}
	m := s.hm
	p, _ := tenant.PrincipalFrom(ctx)
	admin := p.HasScope("admin")
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range rows {
		if !s.allowed(ctx, r.id) {
			continue
		}
		it := HealthItem{ID: r.id, Type: r.typ, Status: "unknown"}
		if reason, known := s.skipReason(r.typ, set); known && reason != "" {
			it.Status, it.Reason = "skipped", reason
		} else if rec := m.recs[hkey(tn, r.id)]; rec != nil && rec.sig == m.sigLocked(hkey(tn, r.id), r.cfg) {
			it.Status, it.Reason = rec.status, rec.reason
			if rec.status == "error" { // the detail can name internal addresses: only an administrator gets it (R28-01)
				if it.Message = rec.message; !admin {
					it.Message = genericMessage(rec.reason)
				}
			}
			if !rec.checked.IsZero() {
				it.CheckedAt = rec.checked.UTC().Format(time.RFC3339)
			}
			if !rec.next.IsZero() && set.Interval > 0 && rec.status != "skipped" {
				it.NextCheckAt = rec.next.UTC().Format(time.RFC3339)
			}
		}
		rep.Items = append(rep.Items, it)
	}
	return rep, nil
}

func genericMessage(reason string) string {
	if g, ok := genericMessages[reason]; ok {
		return g
	}
	return "the connection test failed"
}

var genericMessages = map[string]string{"blocked": "the datasource address is not allowed", "auth_failed": "the datasource rejected the credentials",
	"timeout": "the datasource did not answer in time", "unreachable": "the datasource could not be reached"}

// RefreshHealth is the explicit "check connections" of an administrator: it probes the tenant's datasources now (ignoring backoff, never
// the metered rule) and returns at once with the current record; the new results appear in Health. It is limited to one call per tenant
// per HealthSettings.RefreshMin and is audited.
func (s *Service) RefreshHealth(ctx context.Context, dryRun bool) (*HealthReport, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return nil, apierr.Unauthorized("missing or invalid credentials")
	}
	if !p.HasScope("admin") {
		return nil, apierr.Forbidden("forbidden", "refreshing connection health needs the admin scope", "")
	}
	if dryRun {
		return s.healthReport(ctx, false)
	}
	set := s.healthSettings()
	m, now := s.hm, s.now()
	m.mu.Lock()
	if last, ok := m.lastRefresh[p.TenantID]; ok && now.Sub(last) < set.RefreshMin {
		wait := set.RefreshMin - now.Sub(last)
		m.mu.Unlock()
		return nil, apierr.RateLimited("connections were checked a moment ago", "Wait "+wait.Round(time.Second).String()+" before checking again; the stored results are in GET /v1/datasources/health.", wait)
	}
	m.lastRefresh[p.TenantID] = now
	for k, rec := range m.recs {
		if strings.HasPrefix(k, p.TenantID+"\x00") && !rec.inflight {
			rec.next = time.Time{}
		}
	}
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		s.sweep(m.ctx, s.now(), p.TenantID, true)
	}()
	s.audit(ctx, AuditEvent{Action: "health_refresh", Outcome: "ok"})
	return s.healthReport(ctx, true)
}

// healthForget drops the record of a datasource that was deleted, or marks one that was edited as due.
func (s *Service) healthForget(tn, id string, drop bool) {
	m := s.hm
	m.mu.Lock()
	defer m.mu.Unlock()
	if drop {
		delete(m.recs, hkey(tn, id))
		delete(m.gen, hkey(tn, id))
	} else {
		k := hkey(tn, id)
		m.gen[k]++ // credentials are not part of the config row: a new generation invalidates the record, status and backoff included
	}
}
