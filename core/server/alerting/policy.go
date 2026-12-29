package alerting

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

// The routing policy (X34.2d-2, ALERTING 7): one per workspace, owned by administration, every version kept. Until an administrator writes one the
// only receiver is "banner": alerts show in the product and nothing leaves (secure default). A rule author never reads or changes it.

const policyID = "default"

// DefaultPolicy is the policy of a workspace that has none: banner only.
func DefaultPolicy() Policy {
	return Policy{Receivers: []Receiver{{ID: "banner"}}, Routes: []Route{}, Default: "banner"}
}

// normalized makes the lists of a policy empty lists, never null (the API schema says arrays).
func (p Policy) normalized() Policy {
	if p.Receivers == nil {
		p.Receivers = []Receiver{}
	}
	if p.Routes == nil {
		p.Routes = []Route{}
	}
	routes := make([]Route, len(p.Routes))
	copy(routes, p.Routes)
	for i := range routes {
		if routes[i].Match == nil {
			routes[i].Match = []Matcher{}
		}
	}
	p.Routes = routes
	return p
}

// PolicyView is a stored policy version.
type PolicyView struct {
	Policy
	Version   int       `json:"version"`
	Hash      string    `json:"hash"`
	UpdatedBy string    `json:"updatedBy,omitempty"`
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
	Default   bool      `json:"builtin"` // true: no policy was ever written, this is the built in banner only policy
}

func (d *db) policies(ctx context.Context, tn string) ([]PolicyView, error) {
	rows, err := d.QueryContext(ctx, `SELECT version,body,hash,created_by,created_at FROM al_policy WHERE tenant=? ORDER BY version DESC`, tn)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PolicyView
	for rows.Next() {
		var v PolicyView
		var body string
		var at int64
		if err := rows.Scan(&v.Version, &body, &v.Hash, &v.UpdatedBy, &at); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(body), &v.Policy)
		v.Policy = v.Policy.normalized()
		v.UpdatedAt = fromMS(at)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (d *db) currentPolicy(ctx context.Context, tn string) (*PolicyView, error) {
	var v PolicyView
	var body string
	var at int64
	err := d.QueryRowContext(ctx, `SELECT version,body,hash,created_by,created_at FROM al_policy WHERE tenant=? ORDER BY version DESC LIMIT 1`, tn).Scan(&v.Version, &body, &v.Hash, &v.UpdatedBy, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(body), &v.Policy)
	v.Policy = v.Policy.normalized()
	v.UpdatedAt = fromMS(at)
	return &v, nil
}

// current is the policy in force for a tenant (the default when none was written).
func (s *Service) current(ctx context.Context, tn string) Policy {
	v, err := s.db.currentPolicy(ctx, tn)
	if err != nil || v == nil {
		return DefaultPolicy()
	}
	return v.Policy
}

func policyHash(p Policy) string {
	b, _ := json.Marshal(p)
	return hashHex(string(b))
}

func adminSession(p tenant.Principal) error {
	return sessionAdmin(p, "the routing policy is managed by an administrator who is signed in")
}

// GetPolicy returns the policy in force. Only an alert administrator reads it.
func (s *Service) GetPolicy(ctx context.Context) (*PolicyView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if !isAlertAdmin(p) {
		return nil, apierr.Forbidden("forbidden_resource", "the routing policy is read by an administrator", "Ask a workspace administrator.")
	}
	v, err := s.db.currentPolicy(ctx, p.TenantID)
	if err != nil {
		return nil, apierr.Internal()
	}
	if v == nil {
		return &PolicyView{Policy: DefaultPolicy(), Default: true, Hash: policyHash(DefaultPolicy())}, nil
	}
	if err := s.need(ctx, p, authz.Read, authz.AlertPolicyType, policyID); err != nil {
		return nil, err
	}
	return v, nil
}

// PolicyVersions lists every kept version, newest first.
func (s *Service) PolicyVersions(ctx context.Context) ([]PolicyView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if !isAlertAdmin(p) {
		return nil, apierr.Forbidden("forbidden_resource", "the routing policy is read by an administrator", "Ask a workspace administrator.")
	}
	vs, err := s.db.policies(ctx, p.TenantID)
	if err != nil {
		return nil, apierr.Internal()
	}
	if vs == nil {
		vs = []PolicyView{}
	}
	return vs, nil
}

// checkPolicy validates the shape and then what only the service knows: the author holds `use` on every channel now, and every recipient is on
// the channel's allowlist.
func (s *Service) checkPolicy(ctx context.Context, p tenant.Principal, pol Policy) error {
	if err := ValidatePolicy(pol, s.labels(ctx, p.TenantID)); err != nil {
		return apierr.Validation(err.Error(), "")
	}
	for _, r := range pol.Receivers {
		if r.Channel == "" {
			continue
		}
		if d := s.o.Authz.Can(ctx, authz.FromTenant(p), authz.Use, authz.Ref{Tenant: p.TenantID, Type: authz.ChannelType, ID: r.Channel}); !d.Allow {
			return denial(d, authz.ChannelType)
		}
		if s.o.ChannelCheck == nil {
			return apierr.Validation("notification channels are not available on this server", "")
		}
		if err := s.o.ChannelCheck(ctx, p.TenantID, r.Channel, r.Recipients); err != nil {
			return apierr.Validation("receiver "+r.ID+": "+err.Error(), "Use a recipient on the channel's allowlist.")
		}
	}
	return nil
}

// PutPolicy saves a new version of the policy (session, alert administrator, step-up). It takes effect on the next evaluation round. With dry
// the policy is checked and nothing is stored.
func (s *Service) PutPolicy(ctx context.Context, pol Policy, dry bool) (*PolicyView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	if err := adminSession(p); err != nil {
		return nil, err
	}
	cur, err := s.db.currentPolicy(ctx, p.TenantID)
	if err != nil {
		return nil, apierr.Internal()
	}
	if cur != nil {
		if err := s.need(ctx, p, authz.Write, authz.AlertPolicyType, policyID); err != nil {
			return nil, err
		}
	}
	if err := s.checkPolicy(ctx, p, pol); err != nil {
		return nil, err
	}
	if err := s.strong(ctx, p, "change the routing policy"); err != nil {
		return nil, err
	}
	now := s.o.Now().UTC()
	pol = pol.normalized()
	v := &PolicyView{Policy: pol, Version: 1, Hash: policyHash(pol), UpdatedBy: p.UserID, UpdatedAt: now}
	prevHash := ""
	if cur != nil {
		v.Version, prevHash = cur.Version+1, cur.Hash
	}
	if dry {
		return v, nil
	}
	ref := authz.Ref{Tenant: p.TenantID, Type: authz.AlertPolicyType, ID: policyID}
	// the audit row carries the hashes of both versions (a diff can be recomputed from the kept versions), never recipients or addresses
	err = s.auditThen(ctx, audit.Entry{Action: "alerting.policy.update", Target: "policy/" + policyID, Tenant: p.TenantID, Actor: p.UserID,
		Detail: map[string]any{"version": v.Version, "hash": v.Hash, "previousHash": prevHash, "receivers": len(pol.Receivers), "routes": len(pol.Routes)}}, func() error {
		if cur == nil {
			if err := s.o.Authz.Create(ctx, authz.FromTenant(p), ref, authz.CreateOpts{Workspace: true}); err != nil {
				return err
			}
		}
		b, _ := json.Marshal(pol)
		_, err := s.db.ExecContext(ctx, `INSERT INTO al_policy (tenant,version,body,hash,created_by,created_at) VALUES (?,?,?,?,?,?)`, p.TenantID, v.Version, string(b), v.Hash, p.UserID, ms(now))
		if isUnique(err) {
			return errConflict
		}
		return err
	})
	if err != nil {
		return nil, mapErr(err, "policy")
	}
	return v, nil
}

// ---- routing ----

// RouteInstance is a pure function of the labels and the severity of an instance: the first route that matches wins unless it continues; an instance that
// matches no route goes to the default receiver. The severity is matched as the label `severity`.
func RouteInstance(p Policy, labels map[string]string, severity string) []Receiver {
	lb := map[string]string{}
	for k, v := range labels {
		lb[k] = v
	}
	lb["severity"] = severity // last: no label of the data can speak for the rule's severity (R93-01)
	byID := map[string]Receiver{}
	for _, r := range p.Receivers {
		byID[r.ID] = r
	}
	var out []Receiver
	seen := map[string]bool{}
	add := func(id string) {
		if r, ok := byID[id]; ok && !seen[id] {
			seen[id] = true
			out = append(out, r)
		}
	}
	for _, rt := range p.Routes {
		match := true
		for _, m := range rt.Match {
			if ok, err := m.Match(lb); err != nil || !ok {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		add(rt.Receiver)
		if !rt.Continue {
			return out
		}
	}
	if len(out) == 0 {
		add(p.Default)
	}
	return out
}

// RouteFor routes with the policy in force for the tenant (the router and the dispatcher use it).
func (s *Service) RouteFor(ctx context.Context, tn string, labels map[string]string, severity string) []Receiver {
	return RouteInstance(s.current(ctx, tn), labels, severity)
}

// ReceiverTarget is where a receiver of the policy in force sends.
type ReceiverTarget struct {
	ID             string
	Channel        string // empty: the banner and Home only, nothing leaves
	Recipients     []string
	SendResolved   bool
	LabelsIncluded []string
}

// ResolveReceiver finds a receiver of the policy in force. The notification service uses it to turn `Target.Receiver` into a channel and
// recipients; the channel's own state, host policy and allowlist are checked again when it sends.
func (s *Service) ResolveReceiver(ctx context.Context, tn, id string) (ReceiverTarget, bool) {
	for _, r := range s.current(ctx, tn).Receivers {
		if r.ID == id {
			return ReceiverTarget{ID: r.ID, Channel: r.Channel, Recipients: append([]string(nil), r.Recipients...), SendResolved: r.SendResolved, LabelsIncluded: append([]string(nil), r.LabelsIncluded...)}, true
		}
	}
	return ReceiverTarget{}, false
}

// ChannelsInUse names what in the policy refers to a channel; the notification service refuses to delete a channel that is in use.
func (s *Service) ChannelsInUse(ctx context.Context, tn, channel string) []string {
	var out []string
	for _, r := range s.current(ctx, tn).Receivers {
		if r.Channel == channel {
			out = append(out, "routing policy receiver "+r.ID)
		}
	}
	return out
}

// ---- dry run ----

// RoutedInstance is one existing alert instance and where the current and the proposed policy would send it.
type RoutedInstance struct {
	Rule        string   `json:"rule"`
	Fingerprint string   `json:"fingerprint"`
	State       State    `json:"state"`
	Severity    string   `json:"severity"`
	Current     []string `json:"current"`
	Proposed    []string `json:"proposed"`
}

// PolicyReport is the answer of a dry run.
type PolicyReport struct {
	Instances []RoutedInstance `json:"instances"`
	Changed   int              `json:"changed"`
}

func receiverIDs(rs []Receiver) []string {
	out := []string{}
	for _, r := range rs {
		out = append(out, r.ID)
	}
	return out
}

// PolicyDryRun shows which existing alert instances would route where under a proposed policy, before it is saved. It carries rule ids, states and
// receiver ids only: no label values, values or recipients. An alert administrator runs it (it is part of managing the policy).
func (s *Service) PolicyDryRun(ctx context.Context, pol Policy) (*PolicyReport, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	if err := adminSession(p); err != nil {
		return nil, err
	}
	if err := s.checkPolicy(ctx, p, pol); err != nil {
		return nil, err
	}
	cur := s.current(ctx, p.TenantID)
	rules, err := s.db.rules(ctx, p.TenantID, "")
	if err != nil {
		return nil, apierr.Internal()
	}
	rep := &PolicyReport{Instances: []RoutedInstance{}}
	for _, r := range rules {
		if r.Approved == nil {
			continue
		}
		xs, err := s.db.instances(ctx, p.TenantID, r.Body.ID)
		if err != nil {
			return nil, apierr.Internal()
		}
		for _, x := range xs {
			if x.State == StateNormal || x.State == StateResolved {
				continue
			}
			lb := map[string]string{}
			for k, v := range r.Body.Labels {
				lb[k] = v
			}
			for k, v := range x.Labels {
				lb[k] = v
			}
			ri := RoutedInstance{Rule: r.Body.ID, Fingerprint: x.Fingerprint, State: x.State, Severity: r.Body.Severity,
				Current: receiverIDs(RouteInstance(cur, lb, r.Body.Severity)), Proposed: receiverIDs(RouteInstance(pol, lb, r.Body.Severity))}
			if !sameStrings(ri.Current, ri.Proposed) {
				rep.Changed++
			}
			rep.Instances = append(rep.Instances, ri)
		}
	}
	sort.Slice(rep.Instances, func(i, j int) bool {
		if rep.Instances[i].Rule != rep.Instances[j].Rule {
			return rep.Instances[i].Rule < rep.Instances[j].Rule
		}
		return rep.Instances[i].Fingerprint < rep.Instances[j].Fingerprint
	})
	return rep, nil
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
