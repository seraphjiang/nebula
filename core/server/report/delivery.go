package report

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/notify"
	"nebula.dev/nebula/core/server/scheduler"
	"nebula.dev/nebula/core/server/tenant"
)

// Delivery of a report (REPORTING 4): a message with a link goes through a notification channel to the recipients. The data never travels in the
// message (mode `link`); a person who opens the link needs `read` on the report at that moment.

// Recipient kinds. A recipient is never taken from a query result and never templated.
const (
	RecipientUser  = "user"  // a person of this workspace: the directory gives the address
	RecipientEmail = "email" // an address: on the allowlist of the workspace, or approved for this report
)

// Recipient is one named receiver of a report.
type Recipient struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// Delivery says where the message of a run goes. No Recipients: one message to the channel (a channel that posts to a room).
type Delivery struct {
	Channel    string      `json:"channel"`
	Recipients []Recipient `json:"recipients,omitempty"`
}

// MaxRecipients per report (REPORTING 4).
const MaxRecipients = 25

// Policy is the allowlist of the workspace: both lists are empty until an administrator fills them (R72-16).
type Policy struct {
	Domains   []string // exact domains, no wildcards
	Addresses []string
}

// Directory gives the address of a person of the workspace.
type Directory interface {
	Address(ctx context.Context, tenantID, userID string) (addr string, ok bool)
}

// Sender is the send interface of the notification core (notify.Service.SendCore).
type Sender interface {
	SendCore(ctx context.Context, tenantID, sender string, req notify.SendRequest) (*notify.SendResult, error)
}

// Approval lets one external address receive one report until Until (an administrator's decision).
type Approval struct {
	ID         string    `json:"id"`
	ReportID   string    `json:"reportId"`
	Address    string    `json:"address"`
	ApprovedBy string    `json:"approvedBy"`
	CreatedAt  time.Time `json:"createdAt"`
	Until      time.Time `json:"until"`
}

// DeliveryState is the state of one recipient for one run.
type DeliveryState struct {
	Kind      string    `json:"kind"`
	Value     string    `json:"value,omitempty"`
	Status    string    `json:"status"` // pending | sent | failed
	Reason    string    `json:"reason,omitempty"`
	Opened    bool      `json:"opened"`
	UpdatedAt time.Time `json:"updatedAt"`
}

var emailRe = regexp.MustCompile(`^[a-z0-9._+\-]{1,64}@[a-z0-9][a-z0-9.\-]{0,200}$`)

func lower(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// recipientHash is the stable name of a recipient in effect records and acknowledgements: no address is stored in them.
func recipientHash(tn, kind, value string) string {
	sum := sha256.Sum256([]byte(tn + "\x00" + kind + "\x00" + lower(value)))
	return hex.EncodeToString(sum[:12])
}

func userHash(tn, userID string) string {
	sum := sha256.Sum256([]byte(tn + "\x00" + RecipientUser + "\x00" + lower(userID)))
	return hex.EncodeToString(sum[:12])
}

func (s *Service) policy(ctx context.Context, tn string) Policy {
	if s.o.Policy == nil {
		return Policy{}
	}
	return s.o.Policy(ctx, tn)
}

func containsFold(list []string, v string) bool {
	return slices.ContainsFunc(list, func(x string) bool { return lower(x) == v })
}

// addressReason says why an address may not receive reportID now (empty: it may). The workspace allowlist comes first; an approval is the
// exception an administrator made for this report.
func (s *Service) addressReason(ctx context.Context, tn, reportID, addr string) string {
	a := lower(addr)
	if !emailRe.MatchString(a) || strings.Contains(a, "..") {
		return "address_invalid"
	}
	pol := s.policy(ctx, tn)
	if containsFold(pol.Addresses, a) || containsFold(pol.Domains, a[strings.LastIndex(a, "@")+1:]) {
		return ""
	}
	if s.level(ctx, tn) == "hardened" {
		return "external_not_allowed" // no external recipient at all at hardened
	}
	if reportID != "" {
		if ok, _ := s.db.approved(ctx, tn, reportID, a, s.o.Now()); ok {
			return ""
		}
	}
	return "external_not_approved"
}

// recipientReason is the live decision for one recipient. reportID may be empty on create (the report does not exist yet, so the read of a named
// person is checked when the report is saved again and at every run).
func (s *Service) recipientReason(ctx context.Context, tn, reportID string, r Recipient) (addr, reason string) {
	switch r.Kind {
	case RecipientUser:
		if !idRe.MatchString(r.Value) || s.o.Directory == nil {
			return "", "recipient_unknown"
		}
		a, ok := s.o.Directory.Address(ctx, tn, r.Value)
		if !ok || a == "" {
			return "", "recipient_unknown"
		}
		if reportID != "" {
			if ok, why := s.MayRun(ctx, tn, r.Value, reportID); !ok {
				if why == "read_lost" {
					return "", "no_read" // the person cannot read the report: share it first
				}
				return "", "recipient_unknown"
			}
		}
		return a, ""
	case RecipientEmail:
		if why := s.addressReason(ctx, tn, reportID, r.Value); why != "" {
			return "", why
		}
		return lower(r.Value), ""
	}
	return "", "recipient_kind"
}

// validateDelivery checks the delivery of a spec for the person who saves it: the channel exists for them (`use`), at most 25 recipients, no
// duplicates, every one allowed now.
func (s *Service) validateDelivery(ctx context.Context, p tenant.Principal, reportID string, d *Delivery) error {
	if d == nil {
		return nil
	}
	if !notify.ChannelIDPattern.MatchString(d.Channel) {
		return invalid("delivery.channel", "the id of a notification channel")
	}
	if s.o.Authz == nil {
		return apierr.Internal()
	}
	if dec := s.o.Authz.Can(ctx, authz.FromTenant(p), authz.Use, authz.Ref{Tenant: p.TenantID, Type: authz.ChannelType, ID: d.Channel}); !dec.Allow {
		return invalid("delivery.channel", "no such channel, or you may not use it") // the same words for both: no oracle
	}
	if len(d.Recipients) > MaxRecipients {
		return invalid("delivery.recipients", fmt.Sprintf("at most %d", MaxRecipients))
	}
	seen := map[string]bool{}
	for i, r := range d.Recipients {
		path := fmt.Sprintf("delivery.recipients[%d]", i)
		if strings.ContainsAny(r.Value, "*{}$%<>\\ \t\r\n,;") || len(r.Value) > 254 {
			return invalid(path, "a plain address or user id: no wildcards, templates or lists")
		}
		k := r.Kind + "\x00" + lower(r.Value)
		if seen[k] {
			return invalid(path, "listed twice")
		}
		seen[k] = true
		if _, why := s.recipientReason(ctx, p.TenantID, reportID, r); why != "" {
			return apierr.Validation("a recipient cannot receive this report", "Ask an administrator to approve an external address, or share the report first.",
				apierr.Detail{Path: path, Issue: why})
		}
	}
	return nil
}

// ---- approvals (an administrator's decision about one external address and one report) ----

func adminSession(ctx context.Context) (tenant.Principal, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return p, err
	}
	if p.AuthMethod != tenant.AuthSession {
		return p, apierr.Forbidden("session_required", "external recipients are approved by a signed-in administrator", "Sign in.")
	}
	if !p.HasScope("admin") {
		return p, apierr.Forbidden("insufficient_scope", "approving an external recipient needs the admin permission", "Ask an administrator.")
	}
	return p, nil
}

// strong is the approval strength of REPORTING 4: none at open, step-up at standard and strict (fail closed while it is not wired), and no
// external recipient at hardened.
func (s *Service) strong(ctx context.Context, p tenant.Principal) error {
	switch s.level(ctx, p.TenantID) {
	case "hardened":
		return apierr.New(422, "external_not_allowed", "external recipients are not allowed at this security level", "Put the domain on the allowlist instead.")
	case "standard", "strict":
		if s.o.StepUp == nil || !s.o.StepUp(ctx, p) {
			return apierr.Forbidden("step_up_required", "confirm your identity again to approve an external recipient", "Sign in again and retry.")
		}
	}
	return nil
}

// ApproveRecipient lets an external address receive one report for days (at most what the security level allows). Needs the admin permission, a
// session, step-up, and a report the administrator can read.
func (s *Service) ApproveRecipient(ctx context.Context, reportID, address string, days int) (*Approval, error) {
	p, err := adminSession(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Read, reportID); err != nil {
		return nil, err
	}
	a := lower(address)
	if !emailRe.MatchString(a) || strings.Contains(a, "..") {
		return nil, invalid("address", "an address")
	}
	if err := s.strong(ctx, p); err != nil {
		return nil, err
	}
	max := notify.LevelLimitsFor(s.level(ctx, p.TenantID)).ExternalRecipientMaxDays
	if max <= 0 {
		return nil, apierr.New(422, "external_not_allowed", "external recipients are not allowed at this security level", "Put the domain on the allowlist instead.")
	}
	if days < 1 || days > max {
		return nil, invalid("days", fmt.Sprintf("1 to %d at this security level", max))
	}
	if _, err := s.db.getReport(ctx, p.TenantID, reportID); err != nil {
		return nil, mapErr(err)
	}
	now := s.o.Now()
	ap := &Approval{ID: newID("ap_"), ReportID: reportID, Address: a, ApprovedBy: p.UserID, CreatedAt: now, Until: now.Add(time.Duration(days) * 24 * time.Hour)}
	err = s.auditThen(ctx, audit.Entry{Action: "report.recipient.approve", Target: "report/" + reportID, Tenant: p.TenantID, Actor: p.UserID,
		Detail: map[string]any{"recipient": recipientHash(p.TenantID, RecipientEmail, a), "days": days}}, func() error { return s.db.insertApproval(ctx, p.TenantID, ap) })
	if err != nil {
		return nil, mapErr(err)
	}
	return ap, nil
}

// Approvals lists the live approvals of a report for someone who may change it.
func (s *Service) Approvals(ctx context.Context, reportID string) ([]*Approval, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Write, reportID); err != nil {
		return nil, err
	}
	out, err := s.db.listApprovals(ctx, p.TenantID, reportID, s.o.Now())
	if err != nil {
		return nil, apierr.Internal()
	}
	if out == nil {
		out = []*Approval{}
	}
	return out, nil
}

// RevokeApproval ends an approval at once. It needs the admin permission and a session (taking access away needs no step-up).
func (s *Service) RevokeApproval(ctx context.Context, reportID, id string) error {
	p, err := adminSession(ctx)
	if err != nil {
		return err
	}
	if err := s.need(ctx, p, authz.Read, reportID); err != nil {
		return err
	}
	err = s.auditThen(ctx, audit.Entry{Action: "report.recipient.revoke", Target: "report/" + reportID, Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"approval": id}},
		func() error { return s.db.deleteApproval(ctx, p.TenantID, reportID, id) })
	if err != nil {
		return mapErr(err)
	}
	return nil
}

// ---- the send of a run ----

// deliver sends the message of one run to every recipient once. Every recipient has an effect record (tenant, run key, "deliver", recipient hash):
// a retry of the run, a replayed trigger or a crash between the file and the send never sends twice. A refusal is final for that recipient and
// is written in plain words in the history; an error of the send itself leaves the record pending and asks the scheduler for a retry.
func (s *Service) deliver(ctx context.Context, j *scheduler.Job, rep *Report, a *Artifact) (map[string]int, error) {
	d := rep.Delivery
	if d == nil || d.Channel == "" {
		return nil, nil
	}
	list := d.Recipients
	if len(list) == 0 {
		list = []Recipient{{Kind: "channel", Value: d.Channel}}
	}
	counts := map[string]int{"sent": 0, "failed": 0, "pending": 0}
	now := s.o.Now()
	pending := false
	// the author must still use the channel: an authority they lost ends delivery (the file stays)
	chanOK := s.authorMayUse(ctx, j.Tenant, rep.Owner, d.Channel)
	for _, r := range list {
		h := recipientHash(j.Tenant, r.Kind, r.Value)
		cur, err := s.db.claimDelivery(ctx, j.Tenant, a.RunKey, h, rep.ID, a.RunID, r.Kind, r.Value, now)
		if err != nil {
			return counts, scheduler.Transient("delivery_store", "the delivery record could not be written")
		}
		if cur.Status != "pending" { // already decided by an earlier attempt
			counts[cur.Status]++
			continue
		}
		fin := func(status, reason, nid string) {
			_ = s.db.finishDelivery(ctx, j.Tenant, a.RunKey, h, status, reason, nid, s.o.Now())
			counts[status]++
		}
		if s.o.Notify == nil || !chanOK {
			fin("failed", map[bool]string{true: "channel_unavailable", false: "channel_not_allowed"}[chanOK], "")
			continue
		}
		var to []string
		if r.Kind != "channel" {
			addr, why := s.recipientReason(ctx, j.Tenant, rep.ID, r)
			if why != "" {
				fin("failed", why, "")
				continue
			}
			to = []string{addr}
		}
		vars := map[string]any{"report": rep.Name, "rows": a.Rows, "link": "/reports/" + rep.ID + "/runs/" + a.RunID}
		res, err := s.o.Notify.SendCore(ctx, j.Tenant, "report:"+rep.ID, notify.SendRequest{Template: "report.ready", Vars: vars,
			Target: notify.Target{Channel: d.Channel, Recipients: to}, IdempotencyKey: "rpt:" + a.RunKey + ":" + h, Purpose: "report.deliver"})
		switch {
		case err != nil:
			pending = true
			counts["pending"]++
		case res == nil:
			fin("failed", "channel_unavailable", "")
		case res.Status == "refused" && res.Reason == notify.RefRate:
			pending = true // the channel is busy: the next attempt tries again
			counts["pending"]++
		case res.Status == "refused":
			fin("failed", string(res.Reason), "")
		default:
			fin("sent", "", res.ID)
		}
	}
	if s.o.Audit != nil {
		_ = s.o.Audit.Record(ctx, audit.Entry{Action: "report.deliver", Target: "report/" + rep.ID, Tenant: j.Tenant, Actor: "scheduler", Outcome: "ok",
			Detail: map[string]any{"run": a.RunID, "artifact": a.SHA256, "sent": counts["sent"], "failed": counts["failed"], "pending": counts["pending"]}})
	}
	if pending {
		return counts, scheduler.Transient("delivery_pending", "the notification could not be queued yet; it is tried again")
	}
	return counts, nil
}

func (s *Service) authorMayUse(ctx context.Context, tn, userID, channel string) bool {
	if s.o.Authz == nil || s.o.Principals == nil {
		return false
	}
	p, ok, err := s.o.Principals.Resolve(ctx, tn, userID)
	if err != nil || !ok {
		return false
	}
	ap := authz.FromTenant(p)
	ap.Session = true
	return s.o.Authz.Can(ctx, ap, authz.Use, authz.Ref{Tenant: tn, Type: authz.ChannelType, ID: channel}).Allow
}

// ---- history and acknowledgement ----

// RunInfo is what the link page shows: the file's metadata and the report's name, never the data.
type RunInfo struct {
	Artifact   *Artifact `json:"artifact"`
	ReportID   string    `json:"reportId"`
	ReportName string    `json:"reportName"`
	Expired    bool      `json:"expired"`
}

// Run is the link page of REPORTING 4: the caller needs `read` on the report now. The first open of a person is recorded (a hash of their id).
// A report or run the caller may not see answers the same 404.
func (s *Service) Run(ctx context.Context, runID string) (*RunInfo, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	a, _, err := s.db.artifactByRun(ctx, p.TenantID, runID)
	if err != nil {
		return nil, mapErr(err)
	}
	if err := s.need(ctx, p, authz.Read, a.ReportID); err != nil {
		return nil, err
	}
	rep, err := s.db.getReport(ctx, p.TenantID, a.ReportID)
	if err != nil {
		return nil, mapErr(err)
	}
	_ = s.db.recordOpen(ctx, p.TenantID, a.RunID, userHash(p.TenantID, p.UserID), s.o.Now())
	return &RunInfo{Artifact: a, ReportID: rep.ID, ReportName: rep.Name, Expired: !a.ExpiresAt.After(s.o.Now())}, nil
}

// Deliveries is the per recipient state of one run, for someone who may change the report.
func (s *Service) Deliveries(ctx context.Context, runID string) ([]*DeliveryState, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	a, _, err := s.db.artifactByRun(ctx, p.TenantID, runID)
	if err != nil {
		return nil, mapErr(err)
	}
	if err := s.need(ctx, p, authz.Write, a.ReportID); err != nil {
		return nil, err
	}
	out, err := s.db.deliveries(ctx, p.TenantID, a.RunID)
	if err != nil {
		return nil, apierr.Internal()
	}
	if out == nil {
		out = []*DeliveryState{}
	}
	return out, nil
}
