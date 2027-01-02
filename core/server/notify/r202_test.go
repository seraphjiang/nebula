package notify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// legacyHash is the hash format before R201-04: an outside address counted by its address alone (no expiry, no approver). It is written out here
// on purpose, independent of the production code, so the test pins what rows approved under that format look like.
func legacyHash(ct ChannelType, c *Channel) string {
	rec := c.Recipients
	us, ds := slices.Clone(rec.Users), slices.Clone(rec.Domains)
	slices.Sort(us)
	slices.Sort(ds)
	ex := []string{}
	for _, x := range rec.External {
		ex = append(ex, x.Address)
	}
	slices.Sort(ex)
	cfg, _ := json.Marshal(c.Config)
	sum := sha256.Sum256([]byte(strings.Join([]string{c.Type, c.EgressHost, ct.Format, strings.Join(us, ","), strings.Join(ds, ","), strings.Join(ex, ","), string(cfg), adapterDigest(ct)}, "\x00")))
	return hex.EncodeToString(sum[:])
}

// plant stores the channel with the given recipients and approved hash, as a row written by an earlier build would be.
func (e *env) plant(ctx context.Context, c *Channel, rec Recipients, approved func(ChannelType, *Channel) string) (*Channel, ChannelType) {
	e.t.Helper()
	ct, ok := e.svc.channelType(ctx, c.Type)
	if !ok {
		e.t.Fatal("channel type missing")
	}
	got, err := e.svc.db.channel(ctx, c.Tenant, c.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	prev := got.Version
	got.Version++
	got.Recipients = rec
	got.Hash = hashOf(ct, got)
	got.ApprovedHash = approved(ct, got)
	if err := e.svc.db.saveChannel(ctx, got, prev, e.now); err != nil {
		e.t.Fatal(err)
	}
	return got, ct
}

// R202-04a: a channel approved under the old hash format, and not edited since, keeps sending after the upgrade (and says so in the audit log).
func TestLegacyHashFormatIsMigratedNotSilentlyPending(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	ctx := as(a)
	c := e.ready(a, "Ops")
	rec := Recipients{Users: []string{}, Domains: []string{}, External: []External{{Address: "out@side.example", Until: e.now.Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)}}}
	got, ct := e.plant(ctx, c, rec, legacyHash)
	if got.ApprovedHash == got.Hash {
		t.Fatal("test setup: the old and the new format must differ")
	}
	cur, _ := e.svc.db.channel(ctx, c.Tenant, c.ID)
	if !e.svc.guard(ctx, cur, ct) || cur.State != ChannelActive {
		t.Fatalf("a channel approved before the format change went to %v", cur.State)
	}
	after, _ := e.svc.db.channel(ctx, c.Tenant, c.ID)
	if after.State != ChannelActive || after.ApprovedHash != cur.Hash {
		t.Fatalf("stored state %v approved %s", after.State, after.ApprovedHash)
	}
	if !strings.Contains(e.aud.all(), "notify.channel.rehash") {
		t.Fatalf("no audit row for the migration: %s", e.aud.all())
	}
	if strings.Contains(e.aud.all(), "side.example") {
		t.Fatal("an address is in the audit rows")
	}
}

// R202-04a: a channel that was edited after its approval is not adopted: the old hash must still describe what it does now.
func TestLegacyHashFormatDoesNotApproveAnEdit(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	ctx := as(a)
	c := e.ready(a, "Ops")
	until := e.now.Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	first := Recipients{Users: []string{}, Domains: []string{}, External: []External{{Address: "out@side.example", Until: until}}}
	_, ct := e.plant(ctx, c, first, legacyHash)
	stale, _ := e.svc.db.channel(ctx, c.Tenant, c.ID)
	approved := stale.ApprovedHash
	second := first
	second.External = append(slices.Clone(first.External), External{Address: "more@side.example", Until: until})
	e.plant(ctx, c, second, func(ChannelType, *Channel) string { return approved })
	cur, _ := e.svc.db.channel(ctx, c.Tenant, c.ID)
	if e.svc.guard(ctx, cur, ct) || cur.State != ChannelPendingReview {
		t.Fatalf("an added address kept sending: %v", cur.State)
	}
}

// R202-04b: rows stored before R201-03 (a mail address in users, an expiry far away, no approver) do not block an unrelated edit, and the editor is not
// recorded as the approver of an address they did not add.
func TestLegacyEntriesDoNotBlockAnUnrelatedEdit(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	ctx := as(a)
	c := e.ready(a, "Ops")
	far := e.now.Add(3 * 365 * 24 * time.Hour).UTC().Format(time.RFC3339)
	legacy := Recipients{Users: []string{"old@side.example"}, Domains: []string{}, External: []External{{Address: "out@side.example", Until: far}}}
	e.plant(ctx, c, legacy, func(ct ChannelType, ch *Channel) string { return ch.Hash })
	e.w.Person("A", "carol2", []string{"admin"})
	next := legacy
	next.Domains = []string{"corp.example"}
	got, err := e.rec("carol2", c.ID, next)
	if err != nil {
		t.Fatalf("an unrelated edit was refused: %v", err)
	}
	if got.Recipients.External[0].ApprovedBy != "" {
		t.Fatalf("the editor %q was stamped on an entry they did not add", got.Recipients.External[0].ApprovedBy)
	}
	// a NEW or changed entry is still checked, and the text says which one
	bad := next
	bad.External = []External{legacy.External[0], {Address: "new@side.example", Until: far}}
	if _, err := e.rec("carol2", c.ID, bad); err == nil || !strings.Contains(err.Error(), "entry 2") || strings.Contains(err.Error(), "new@side.example") {
		t.Fatalf("a new far expiry: %v", err)
	}
	moved := next
	moved.External = []External{{Address: "out@side.example", Until: e.now.Add(4 * 365 * 24 * time.Hour).UTC().Format(time.RFC3339)}}
	if _, err := e.rec("carol2", c.ID, moved); err == nil {
		t.Fatal("a changed legacy entry with a far expiry was accepted")
	}
	// another bad user id is still refused
	badUser := next
	badUser.Users = []string{"old@side.example", "new@side.example"}
	if _, err := e.rec("carol2", c.ID, badUser); err == nil {
		t.Fatal("a new address in users was accepted")
	}
}

// R202-04c: a channel that is reviewed carries the reviewer's identity as the approver of its outside addresses, and stays approved.
func TestReviewStampsTheReviewer(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	c := e.ready(a, "Ops")
	if _, err := e.rec("alice", c.ID, Recipients{External: []External{ext("out@side.example", "", e.now.Add(30*24*time.Hour))}}); err != nil {
		t.Fatal(err)
	}
	cur, _ := e.svc.Get(as(a), c.ID)
	if cur.Recipients.External[0].ApprovedBy != "alice" || cur.State != ChannelPendingReview {
		t.Fatalf("editor stamp %q state %v", cur.Recipients.External[0].ApprovedBy, cur.State)
	}
	e.w.Person("A", "bob", []string{"admin"})
	b := admin("A", "bob")
	done, err := e.svc.Review(as(b), c.ID, cur.Hash, false)
	if err != nil || done.State != ChannelActive {
		t.Fatalf("review: %v %+v", err, done)
	}
	if done.Recipients.External[0].ApprovedBy != "bob" {
		t.Fatalf("approvedBy after review = %q", done.Recipients.External[0].ApprovedBy)
	}
	again, _ := e.svc.Get(as(b), c.ID)
	if again.State != ChannelActive || again.Hash != again.ApprovedHash || again.Recipients.External[0].ApprovedBy != "bob" {
		t.Fatalf("stored: state %v approved=%v by %q", again.State, again.Hash == again.ApprovedHash, again.Recipients.External[0].ApprovedBy)
	}
	ct, _ := e.svc.channelType(as(b), again.Type)
	if !e.svc.guard(as(b), again, ct) {
		t.Fatal("the reviewed channel does not send")
	}
}
