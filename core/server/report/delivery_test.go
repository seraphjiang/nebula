package report

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/notify"
	"nebula.dev/nebula/core/server/scheduler"
	"nebula.dev/nebula/core/server/tenant"
)

const chanID = "nc_aaaaaaaaaaaaaaaaaaaaaaaaaa"

type fakeSender struct {
	mu   sync.Mutex
	sent []notify.SendRequest
	fail error
	res  *notify.SendResult
}

func (f *fakeSender) SendCore(_ context.Context, _, _ string, req notify.SendRequest) (*notify.SendResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	f.sent = append(f.sent, req)
	if f.res != nil {
		return f.res, nil
	}
	return &notify.SendResult{ID: "nd_1", Status: "queued"}, nil
}

type fakeDir map[string]string

func (d fakeDir) Address(_ context.Context, _, id string) (string, bool) {
	a, ok := d[id]
	return a, ok
}

// dEnv is an env with a channel, a directory, a sender and the delivery wiring.
type dEnv struct {
	*env
	snd    *fakeSender
	pol    Policy
	step   bool
	author context.Context
}

func newDEnv(t *testing.T) *dEnv {
	e := newEnv(t)
	d := &dEnv{env: e, snd: &fakeSender{}}
	e.s.o.Notify = d.snd
	e.s.o.Directory = fakeDir{"carol": "carol@corp.example", "dave": "dave@corp.example"}
	e.s.o.Policy = func(context.Context, string) Policy { return d.pol }
	e.s.o.StepUp = func(context.Context, tenant.Principal) bool { return d.step }
	d.author = e.person("A", "alice", "editor")
	e.person("A", "chanadmin", "admin")
	cref := authz.Ref{Tenant: "A", Type: authz.ChannelType, ID: chanID}
	cap := authz.FromTenant(e.ppl.m["A/chanadmin"])
	if err := e.eng.Create(context.Background(), cap, cref, authz.CreateOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.eng.Grant(context.Background(), cap, cref, authz.GrantSpec{Kind: authz.KindUser, ID: "alice", Level: "use"}); err != nil {
		t.Fatal(err)
	}
	e.data["ds-a"] = tbl("a", "1", "2")
	return d
}

func (d *dEnv) spec(rs ...Recipient) Spec {
	return Spec{Name: "Errors by service", Source: Source{Type: SourceQuery, Datasource: "ds-a", Language: "sql", Text: "select 1"}, Format: FormatCSV,
		Delivery: &Delivery{Channel: chanID, Recipients: rs}}
}

func (d *dEnv) share(user string, r *Report) {
	ap := authz.FromTenant(d.ppl.m["A/alice"])
	if _, err := d.eng.Grant(context.Background(), ap, authz.Ref{Tenant: "A", Type: authz.ReportType, ID: r.ID}, authz.GrantSpec{Kind: authz.KindUser, ID: user, Level: "read"}); err != nil {
		d.t.Fatal(err)
	}
}

func issue(err error) string {
	var ae *apierr.Error
	if errors.As(err, &ae) && len(ae.Details) > 0 {
		return ae.Details[0].Issue
	}
	return ""
}

// RPT-2: an external address without an approval is refused at create; the allowlists are empty by default.
func TestExternalRecipientNeedsApprovalAndTheAllowlistIsEmpty(t *testing.T) {
	d := newDEnv(t)
	_, err := d.s.Create(d.author, d.spec(Recipient{RecipientEmail, "eve@outside.example"}))
	if issue(err) != "external_not_approved" {
		t.Fatalf("%v", err)
	}
	// wildcards, templates and lists are not recipients
	for _, v := range []string{"*@outside.example", "{{row.email}}", "a@b.example,c@d.example", "${x}@y.example", "a b@c.example"} {
		if _, err := d.s.Create(d.author, d.spec(Recipient{RecipientEmail, v})); err == nil {
			t.Fatalf("%q was accepted", v)
		}
	}
	if _, err := d.s.Create(d.author, d.spec(Recipient{RecipientUser, "nobody"})); issue(err) != "recipient_unknown" {
		t.Fatalf("%v", err)
	}
	// the allowlist of the workspace admits a domain and an address, exactly
	d.pol = Policy{Domains: []string{"partner.example"}, Addresses: []string{"one@other.example"}}
	for _, v := range []string{"x@partner.example", "ONE@other.example"} {
		if _, err := d.s.Create(d.author, d.spec(Recipient{RecipientEmail, v})); err != nil {
			t.Fatalf("%s: %v", v, err)
		}
	}
	for _, v := range []string{"x@sub.partner.example", "two@other.example", "x@partner.example.evil.example"} {
		if _, err := d.s.Create(d.author, d.spec(Recipient{RecipientEmail, v})); err == nil {
			t.Fatalf("%s was accepted", v)
		}
	}
	many := make([]Recipient, 26)
	for i := range many {
		many[i] = Recipient{RecipientEmail, "u" + string(rune('a'+i)) + "@partner.example"}
	}
	if _, err := d.s.Create(d.author, d.spec(many...)); err == nil {
		t.Fatal("26 recipients accepted")
	}
}

func TestApprovalNeedsAdminSessionStepUpAndAShortExpiry(t *testing.T) {
	d := newDEnv(t)
	r, err := d.s.Create(d.author, d.spec())
	if err != nil {
		t.Fatal(err)
	}
	admin := d.person("A", "root", "admin")
	// the admin must be able to read the report: grant
	d.share("root", r)
	if _, err := d.s.ApproveRecipient(d.author, r.ID, "eve@outside.example", 3); err == nil {
		t.Fatal("an editor approved an external recipient")
	}
	if _, err := d.s.ApproveRecipient(admin, r.ID, "eve@outside.example", 3); err == nil || !strings.Contains(err.Error(), "confirm") {
		t.Fatalf("no step-up: %v", err)
	}
	d.step = true
	if _, err := d.s.ApproveRecipient(admin, r.ID, "eve@outside.example", 400); err == nil {
		t.Fatal("a year was accepted")
	}
	if _, err := d.s.ApproveRecipient(admin, r.ID, "not an address", 3); err == nil {
		t.Fatal("a bad address was accepted")
	}
	svc := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "svc:x", AuthMethod: tenant.AuthService, Scopes: []string{"admin"}})
	if _, err := d.s.ApproveRecipient(svc, r.ID, "eve@outside.example", 3); err == nil {
		t.Fatal("a service principal approved")
	}
	ap, err := d.s.ApproveRecipient(admin, r.ID, "Eve@Outside.example", 3)
	if err != nil {
		t.Fatal(err)
	}
	if d.aud.count("report.recipient.approve") != 1 {
		t.Fatal("no audit row")
	}
	for _, row := range d.aud.rows {
		if strings.Contains(strings.ToLower(fmt.Sprint(row.Detail, row.Target)), "eve@") {
			t.Fatal("an address is in an audit row")
		}
	}
	if _, err := d.s.Update(d.author, r.ID, r.Version, d.spec(Recipient{RecipientEmail, "eve@outside.example"})); err != nil {
		t.Fatalf("an approved address: %v", err)
	}
	// the approval is for this report only
	other, _ := d.s.Create(d.author, d.spec())
	if _, err := d.s.Update(d.author, other.ID, other.Version, d.spec(Recipient{RecipientEmail, "eve@outside.example"})); err == nil {
		t.Fatal("an approval of one report worked for another")
	}
	if list, _ := d.s.Approvals(d.author, r.ID); len(list) != 1 {
		t.Fatalf("%v", list)
	}
	if err := d.s.RevokeApproval(admin, r.ID, ap.ID); err != nil {
		t.Fatal(err)
	}
	cur, _ := d.s.Get(d.author, r.ID)
	if _, err := d.s.Update(d.author, r.ID, cur.Version, d.spec(Recipient{RecipientEmail, "eve@outside.example"})); err == nil {
		t.Fatal("a revoked approval still worked")
	}
}

func TestHardenedAllowsNoExternalApproval(t *testing.T) {
	d := newDEnv(t)
	d.s.o.Level = func(context.Context, string) string { return "hardened" }
	r, _ := d.s.Create(d.author, d.spec())
	admin := d.person("A", "root", "admin")
	d.share("root", r)
	d.step = true
	if _, err := d.s.ApproveRecipient(admin, r.ID, "eve@outside.example", 1); err == nil {
		t.Fatal("hardened approved an external recipient")
	}
}

// RPT-2: the policy changed after the approval: the run does not send, and says why.
func TestRunRechecksTheRecipientsAndSendsOncePerRunKey(t *testing.T) {
	d := newDEnv(t)
	d.pol = Policy{Addresses: []string{"x@partner.example"}}
	d.person("A", "carol", "editor")
	r, err := d.s.Create(d.author, d.spec(Recipient{RecipientUser, "carol"}, Recipient{RecipientEmail, "x@partner.example"}))
	if err != nil {
		t.Fatal(err)
	}
	d.share("carol", r)
	j := d.job(r, "alice", "alice")
	j.WorkflowHash = r.ContentHash
	if _, err := run(d.env, svcCtx("A", []string{"ds-a"}), j, "k1"); err != nil {
		t.Fatal(err)
	}
	if len(d.snd.sent) != 2 {
		t.Fatalf("sent %d", len(d.snd.sent))
	}
	got := d.snd.sent[0]
	if got.Template != "report.ready" || !strings.HasPrefix(got.Vars["link"].(string), "/reports/"+r.ID+"/runs/r_k1") || got.Target.Channel != chanID {
		t.Fatalf("%+v", got)
	}
	if got.Vars["rows"] != 2 {
		t.Fatalf("%v", got.Vars)
	}
	for _, s := range d.snd.sent { // the data is never in the message
		for _, v := range s.Vars {
			if x, ok := v.(string); ok && strings.Contains(x, "select") {
				t.Fatal("query text in a message")
			}
		}
	}
	// a replayed run key sends nothing new
	if _, err := run(d.env, svcCtx("A", []string{"ds-a"}), j, "k1"); err != nil {
		t.Fatal(err)
	}
	if len(d.snd.sent) != 2 {
		t.Fatalf("a replay sent again: %d", len(d.snd.sent))
	}
	// the allowlist shrank: the next run (a new key) sends only to the person
	d.pol = Policy{}
	if _, err := run(d.env, svcCtx("A", []string{"ds-a"}), j, "k2"); err != nil {
		t.Fatal(err)
	}
	if len(d.snd.sent) != 3 {
		t.Fatalf("sent %d", len(d.snd.sent))
	}
	st, err := d.s.Deliveries(d.author, "r_k2")
	if err != nil || len(st) != 2 {
		t.Fatalf("%v %v", st, err)
	}
	failed := 0
	for _, x := range st {
		if x.Status == "failed" && x.Reason == "external_not_approved" {
			failed++
		}
	}
	if failed != 1 {
		t.Fatalf("%+v", st[0])
	}
}

// RPT-5 and RPT-7: a send that errors leaves the record pending and the run retries; the retry sends once.
func TestDeliveryRetryDoesNotSendTwice(t *testing.T) {
	d := newDEnv(t)
	d.person("A", "carol", "editor")
	r, _ := d.s.Create(d.author, d.spec(Recipient{RecipientUser, "carol"}))
	d.share("carol", r)
	j := d.job(r, "alice", "alice")
	d.snd.fail = errors.New("channel store down")
	_, err := run(d.env, svcCtx("A", []string{"ds-a"}), j, "k1")
	if code(err) != "delivery_pending" {
		t.Fatalf("%v", err)
	}
	if n, _ := d.s.db.countArtifacts(context.Background(), "A", r.ID); n != 1 {
		t.Fatal("the file must stay when the send fails")
	}
	d.snd.fail = nil
	if _, err := run(d.env, svcCtx("A", []string{"ds-a"}), j, "k1"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(d.env, svcCtx("A", []string{"ds-a"}), j, "k1"); err != nil {
		t.Fatal(err)
	}
	if len(d.snd.sent) != 1 {
		t.Fatalf("sent %d", len(d.snd.sent))
	}
	if n, _ := d.s.db.countArtifacts(context.Background(), "A", r.ID); n != 1 {
		t.Fatal("a retry made a second file")
	}
}

func TestRefusedByTheChannelIsFinalAndNamed(t *testing.T) {
	d := newDEnv(t)
	d.snd.res = &notify.SendResult{Status: "refused", Reason: notify.RefRecipientNotOK}
	r, _ := d.s.Create(d.author, d.spec())
	j := d.job(r, "alice", "alice")
	if _, err := run(d.env, svcCtx("A", []string{"ds-a"}), j, "k1"); err != nil {
		t.Fatal(err)
	}
	st, _ := d.s.Deliveries(d.author, "r_k1")
	if len(st) != 1 || st[0].Status != "failed" || st[0].Reason != "recipient_not_allowed" || st[0].Kind != "channel" {
		t.Fatalf("%+v", st)
	}
	// a busy channel is tried again
	d.snd.res = &notify.SendResult{Status: "refused", Reason: notify.RefRate}
	if _, err := run(d.env, svcCtx("A", []string{"ds-a"}), j, "k2"); code(err) != "delivery_pending" {
		t.Fatalf("%v", err)
	}
}

func TestAuthorWhoLostTheChannelSendsNothing(t *testing.T) {
	d := newDEnv(t)
	r, _ := d.s.Create(d.author, d.spec())
	ap := authz.FromTenant(d.ppl.m["A/alice"])
	_ = ap
	if err := d.eng.Remove(context.Background(), authz.Ref{Tenant: "A", Type: authz.ChannelType, ID: chanID}); err != nil {
		t.Fatal(err)
	}
	if _, err := run(d.env, svcCtx("A", []string{"ds-a"}), d.job(r, "alice", "alice"), "k1"); err != nil {
		t.Fatal(err)
	}
	if len(d.snd.sent) != 0 {
		t.Fatal("sent through a channel the author may not use")
	}
	st, _ := d.s.Deliveries(d.author, "r_k1")
	if len(st) != 1 || st[0].Reason != "channel_not_allowed" {
		t.Fatalf("%+v", st)
	}
	if _, err := d.s.Create(d.author, d.spec()); err == nil {
		t.Fatal("a channel the author may not use was accepted")
	}
}

// RPT-2: a recipient without read cannot open the link; the access dies with the grant; the first open is recorded.
func TestLinkPageNeedsReadNowAndRecordsTheFirstOpen(t *testing.T) {
	d := newDEnv(t)
	carol := d.person("A", "carol", "editor")
	r, _ := d.s.Create(d.author, d.spec(Recipient{RecipientUser, "carol"}))
	_ = r
	r2, err := d.s.Create(d.author, d.spec())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.s.Update(d.author, r2.ID, r2.Version, d.spec(Recipient{RecipientUser, "carol"})); issue(err) != "no_read" {
		t.Fatalf("a recipient who cannot read the report: %v", err)
	}
	d.share("carol", r2)
	cur, _ := d.s.Get(d.author, r2.ID)
	if _, err := d.s.Update(d.author, r2.ID, cur.Version, d.spec(Recipient{RecipientUser, "carol"})); err != nil {
		t.Fatal(err)
	}
	cur, _ = d.s.Get(d.author, r2.ID)
	if _, err := run(d.env, svcCtx("A", []string{"ds-a"}), d.job(cur, "alice", "alice"), "k1"); err != nil {
		t.Fatal(err)
	}
	mallory := d.person("A", "mallory", "editor")
	if _, err := d.s.Run(mallory, "r_k1"); err == nil {
		t.Fatal("a person without read opened the link")
	}
	if _, err := d.s.Run(svcCtx("A", []string{"ds-a"}), "r_k1"); err == nil {
		t.Fatal("a service principal opened the link")
	}
	info, err := d.s.Run(carol, "r_k1")
	if err != nil || info.ReportName != "Errors by service" || info.Artifact.Rows != 2 {
		t.Fatalf("%v %+v", err, info)
	}
	st, _ := d.s.Deliveries(d.author, "r_k1")
	if len(st) != 1 || !st[0].Opened {
		t.Fatalf("no acknowledgement: %+v", st)
	}
	// the grant is revoked after the mail left: the link is dead
	ap := authz.FromTenant(d.ppl.m["A/alice"])
	if err := d.eng.Revoke(context.Background(), ap, authz.Ref{Tenant: "A", Type: authz.ReportType, ID: r2.ID}, authz.KindUser, "carol"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.s.Run(carol, "r_k1"); err == nil {
		t.Fatal("a revoked reader opened the link")
	}
	if _, _, err := d.s.Download(carol, "r_k1"); err == nil {
		t.Fatal("a revoked reader downloaded the file")
	}
	if _, err := d.s.Deliveries(carol, "r_k1"); err == nil {
		t.Fatal("a person without write saw the recipients")
	}
	// at the next run the person without read is not mailed
	if _, err := run(d.env, svcCtx("A", []string{"ds-a"}), d.job(cur, "alice", "alice"), "k2"); err != nil {
		t.Fatal(err)
	}
	st, _ = d.s.Deliveries(d.author, "r_k2")
	if len(st) != 1 || st[0].Status != "failed" || st[0].Reason != "no_read" {
		t.Fatalf("%+v", st)
	}
}

func TestRecipientsAreInTheContentHash(t *testing.T) {
	d := newDEnv(t)
	d.person("A", "carol", "editor")
	r, _ := d.s.Create(d.author, d.spec())
	h0 := r.ContentHash
	d.share("carol", r)
	r1, err := d.s.Update(d.author, r.ID, r.Version, d.spec(Recipient{RecipientUser, "carol"}))
	if err != nil || r1.ContentHash == h0 {
		t.Fatalf("a new recipient kept the hash: %v", err)
	}
	r2, _ := d.s.Update(d.author, r.ID, r1.Version, d.spec(Recipient{RecipientUser, "carol"}))
	if r2.ContentHash != r1.ContentHash {
		t.Fatal("the same recipients changed the hash")
	}
}

func TestDeleteRemovesDeliveryRecords(t *testing.T) {
	d := newDEnv(t)
	r, _ := d.s.Create(d.author, d.spec())
	if _, err := run(d.env, svcCtx("A", []string{"ds-a"}), d.job(r, "alice", "alice"), "k1"); err != nil {
		t.Fatal(err)
	}
	if err := d.s.Delete(d.author, r.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = d.s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM rp_delivery)+(SELECT COUNT(*) FROM rp_open)+(SELECT COUNT(*) FROM rp_approval)`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d rows left", n)
	}
}

// The download route writes the file as an attachment with a fixed type.
func TestRawDownloadHeaders(t *testing.T) {
	d := newDEnv(t)
	r, _ := d.s.Create(d.author, d.spec())
	if _, err := run(d.env, svcCtx("A", []string{"ds-a"}), d.job(r, "alice", "alice"), "k1"); err != nil {
		t.Fatal(err)
	}
	h := d.s.Module().Handlers["getReportArtifact"]
	out, err := h(d.author, &httpapi.Request{Path: map[string]string{"runId": "r_k1"}})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	out.(httpapi.Streamed)(rec)
	hd := rec.Header()
	if !strings.HasPrefix(hd.Get("Content-Type"), "text/csv") || !strings.HasPrefix(hd.Get("Content-Disposition"), "attachment;") || hd.Get("X-Content-Type-Options") != "nosniff" || hd.Get("Cache-Control") != "no-store" {
		t.Fatalf("%v", hd)
	}
	if !strings.Contains(rec.Body.String(), "ds,v") {
		t.Fatalf("%q", rec.Body.String())
	}
	if _, err := h(svcCtx("A", []string{"ds-a"}), &httpapi.Request{Path: map[string]string{"runId": "r_k1"}}); err == nil {
		t.Fatal("service download")
	}
}

var _ = scheduler.KindReportRun
