package notify

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// p22-5: the admin notice inbox. Every kind goes in through the real Notice hook, with no channel configured; the text holds only what the
// template says; one workspace never sees another's; retention and the bound hold.

var inboxCases = []struct {
	kind string
	vars map[string]any
	want string
}{
	{"audit.chain_broken", map[string]any{"link": "/"}, "audit log"},
	{"store.source_unreachable", map[string]any{"source": "acme-registry", "link": "/store"}, "acme-registry"},
	{"store.version_blocked", map[string]any{"extension": "acme.reports", "version": "1.2.0", "link": "/store"}, "acme.reports 1.2.0"},
	{"store.extension_not_loaded", map[string]any{"extension": "acme.reports", "link": "/admin/extensions"}, "acme.reports was not loaded"},
	{"store.extension_id_long", map[string]any{"extension": "acme.reports", "link": "/admin/extensions"}, "acme.reports has an id longer"},
	{"audit.row_key_unreadable", map[string]any{"link": "/"}, "signing key"},
	{"notify.channel_no_recipients", map[string]any{"channel": "Ops room", "link": "/notifications"}, "Ops room"},
}

func TestEveryKindLandsInTheInboxWithoutAnyChannel(t *testing.T) {
	e := newEnv(t, "open")
	ctx := context.Background()
	for i, c := range inboxCases {
		e.svc.Notice(ctx, "A", fmt.Sprintf("k%d", i), c.kind, c.vars, "", true) // no channel exists in workspace A
	}
	pg, err := e.svc.Inbox(as(admin("A", "alice")), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(pg.Items) != len(inboxCases) || pg.Unread != len(inboxCases) {
		t.Fatalf("%+v", pg)
	}
	seen := map[string]InboxItem{}
	for _, it := range pg.Items {
		seen[it.Kind] = it
		if it.Read || it.Resolved || it.Link == "" || it.Title == "" || !strings.HasPrefix(it.ID, "ni_") {
			t.Errorf("%+v", it)
		}
	}
	for _, c := range inboxCases {
		it, ok := seen[c.kind]
		if !ok || !strings.Contains(it.Text, c.want) {
			t.Errorf("%s: %+v", c.kind, it)
		}
		if c.kind == "store.source_unreachable" && !strings.Contains(it.Title, c.want) {
			t.Errorf("the source name belongs in the title: %q", it.Title)
		}
		if strings.Contains(it.Text, "{{") || strings.Contains(it.Text, "@") {
			t.Errorf("%s: text %q", c.kind, it.Text)
		}
	}
	// the same event is one row
	e.svc.Notice(ctx, "A", "k0", "audit.chain_broken", map[string]any{"link": "/"}, "", true)
	if pg, _ := e.svc.Inbox(as(admin("A", "alice")), 0); len(pg.Items) != len(inboxCases) {
		t.Fatalf("a repeat of the same event wrote a second row: %d", len(pg.Items))
	}
}

func TestInboxIsAdminOnlyTenantFilteredAndReadMarksOneNotice(t *testing.T) {
	e := newEnv(t, "open")
	ctx := context.Background()
	e.svc.Notice(ctx, "A", "ka", "audit.chain_broken", map[string]any{"link": "/"}, "", true)
	e.svc.Notice(ctx, "B", "kb", "audit.chain_broken", map[string]any{"link": "/"}, "", true)
	a := as(admin("A", "alice"))
	if _, err := e.svc.Inbox(as(sender("A", "bot")), 0); code(err) != "admin_required" {
		t.Fatalf("a non administrator read the inbox: %v", err)
	}
	pgA, _ := e.svc.Inbox(a, 0)
	pgB, _ := e.svc.Inbox(as(admin("B", "bob")), 0)
	if len(pgA.Items) != 1 || len(pgB.Items) != 1 || pgA.Items[0].ID == pgB.Items[0].ID {
		t.Fatalf("A %+v B %+v", pgA, pgB)
	}
	if err := e.svc.MarkNoticeRead(a, pgB.Items[0].ID); code(err) != "not_found" {
		t.Fatalf("another workspace's notice was marked: %v", err)
	}
	if err := e.svc.MarkNoticeRead(as(sender("A", "bot")), pgA.Items[0].ID); code(err) != "admin_required" {
		t.Fatalf("a non administrator marked a notice: %v", err)
	}
	if pgB2, _ := e.svc.Inbox(as(admin("B", "bob")), 0); pgB2.Unread != 1 {
		t.Fatal("A's attempt changed B's notice")
	}
	if err := e.svc.MarkNoticeRead(a, pgA.Items[0].ID); err != nil {
		t.Fatal(err)
	}
	pg, _ := e.svc.Inbox(a, 0)
	if pg.Unread != 0 || !pg.Items[0].Read {
		t.Fatalf("%+v", pg)
	}
	e.svc.ResolveNotices(ctx, "A", "audit.chain_broken")
	if pg, _ := e.svc.Inbox(a, 0); !pg.Items[0].Resolved {
		t.Fatal("not resolved")
	}
	if pgB3, _ := e.svc.Inbox(as(admin("B", "bob")), 0); pgB3.Items[0].Resolved {
		t.Fatal("resolving A's notices resolved B's")
	}
}

func TestInboxKeepsNinetyDaysAndAtMostFiveHundred(t *testing.T) {
	e := newEnv(t, "open")
	ctx := context.Background()
	e.svc.Notice(ctx, "A", "old", "audit.chain_broken", map[string]any{"link": "/"}, "", true)
	e.now = e.now.Add(91 * 24 * time.Hour)
	e.svc.Notice(ctx, "A", "new", "audit.chain_broken", map[string]any{"link": "/"}, "", true)
	pg, _ := e.svc.Inbox(as(admin("A", "alice")), 0)
	if len(pg.Items) != 1 {
		t.Fatalf("a notice older than 90 days stayed: %d", len(pg.Items))
	}
	for i := 0; i < inboxMax+30; i++ {
		e.now = e.now.Add(time.Second)
		e.svc.Notice(ctx, "A", fmt.Sprintf("n%d", i), "store.source_unreachable", map[string]any{"source": fmt.Sprintf("s%d", i), "link": "/store"}, "", true)
	}
	var n int
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_inbox WHERE tenant='A'`).Scan(&n)
	if n != inboxMax {
		t.Fatalf("rows kept: %d", n)
	}
	pg, _ = e.svc.Inbox(as(admin("A", "alice")), 200)
	if len(pg.Items) != 200 || !strings.Contains(pg.Items[0].Text, fmt.Sprintf("s%d ", inboxMax+29)) {
		t.Fatalf("newest first: %d %q", len(pg.Items), pg.Items[0].Text)
	}
}

func TestOnlyTheFourSystemKindsAndOnlyForAdministratorsAreKept(t *testing.T) {
	e := newEnv(t, "open")
	ctx := context.Background()
	e.svc.Notice(ctx, "A", "c1", "center.submission_waiting", centerVars("center.submission_waiting"), "", true)                                         // a center notice: channels only
	e.svc.Notice(ctx, "A", "c2", "store.version_blocked", map[string]any{"extension": "a.b", "version": "1", "link": "/store"}, "pub@x.example", false)  // not for administrators
	e.svc.Notice(ctx, "A", "c3", "store.version_blocked", map[string]any{"extension": "a.b", "version": "1", "link": "https://evil.example/"}, "", true) // a variable that fails its check
	if pg, _ := e.svc.Inbox(as(admin("A", "alice")), 0); len(pg.Items) != 0 {
		t.Fatalf("%+v", pg.Items)
	}
}

// R157-02: an incident that comes back after its notice was resolved (and read) is a new incident. The same key opens the row again, unread.
func TestARepeatedIncidentAfterResolveRaisesAFreshUnreadNotice(t *testing.T) {
	e := newEnv(t, "open")
	ctx := context.Background()
	a := as(admin("A", "alice"))
	for _, tpl := range []struct{ key, kind string }{{"audit-chain:A:checkpoint_missing:0", "audit.chain_broken"}, {"audit-rowkey:A", "audit.row_key_unreadable"}} {
		e.svc.Notice(ctx, "A", tpl.key, tpl.kind, map[string]any{"link": "/"}, "", true)
		pg, _ := e.svc.Inbox(a, 0)
		var id string
		for _, it := range pg.Items {
			if it.Kind == tpl.kind {
				id = it.ID
			}
		}
		if id == "" {
			t.Fatalf("%s: no notice", tpl.kind)
		}
		_ = e.svc.MarkNoticeRead(a, id)
		e.svc.ResolveNotices(ctx, "A", tpl.kind)
		e.now = e.now.Add(time.Hour)
		e.svc.Notice(ctx, "A", tpl.key, tpl.kind, map[string]any{"link": "/"}, "", true)
		pg, _ = e.svc.Inbox(a, 0)
		found := false
		for _, it := range pg.Items {
			if it.Kind == tpl.kind {
				found = true
				if it.Read || it.Resolved || it.Created.Before(e.now.Add(-time.Second)) {
					t.Fatalf("%s: the repeat did not open the notice again: %+v", tpl.kind, it)
				}
			}
		}
		if !found || pg.Unread < 1 {
			t.Fatalf("%s: %+v", tpl.kind, pg)
		}
	}
	// a repeat while the incident is open and unread stays one row; after a read it opens the notice again (R158-01)
	pg, _ := e.svc.Inbox(a, 0)
	for _, it := range pg.Items {
		_ = e.svc.MarkNoticeRead(a, it.ID)
	}
	e.svc.Notice(ctx, "A", "audit-rowkey:A", "audit.row_key_unreadable", map[string]any{"link": "/"}, "", true)
	if pg, _ = e.svc.Inbox(a, 0); pg.Unread != 1 || len(pg.Items) != 2 {
		t.Fatalf("a repeat after a read: %+v", pg)
	}
	e.svc.Notice(ctx, "A", "audit-rowkey:A", "audit.row_key_unreadable", map[string]any{"link": "/"}, "", true)
	if pg, _ = e.svc.Inbox(a, 0); pg.Unread != 1 || len(pg.Items) != 2 {
		t.Fatalf("an open incident was raised twice: %+v", pg)
	}
}

// R157-04: a flood of one kind (an administrator can make channel_no_recipients notices at will) must not push out the notice of another.
func TestAFloodOfOneKindDoesNotEvictAnUnreadNoticeOfAnother(t *testing.T) {
	e := newEnv(t, "open")
	ctx := context.Background()
	a := as(admin("A", "alice"))
	e.svc.Notice(ctx, "A", "audit-chain:A:row_changed:7", "audit.chain_broken", map[string]any{"link": "/"}, "", true)
	for i := 0; i < inboxMax+5; i++ {
		e.now = e.now.Add(time.Second)
		e.svc.Notice(ctx, "A", fmt.Sprintf("nr%d", i), "notify.channel_no_recipients", map[string]any{"channel": fmt.Sprintf("c%d", i), "link": "/notifications"}, "", true)
	}
	var broken, total int
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_inbox WHERE tenant='A' AND kind='audit.chain_broken'`).Scan(&broken)
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_inbox WHERE tenant='A'`).Scan(&total)
	if broken != 1 || total != inboxMax {
		t.Fatalf("chain_broken rows %d, total %d (want 1 and %d)", broken, total, inboxMax)
	}
	// read and resolved rows go first: with the flood read, the old unread ones of the same kind outlive them
	pg, _ := e.svc.Inbox(a, 200)
	for _, it := range pg.Items[:100] {
		_ = e.svc.MarkNoticeRead(a, it.ID)
	}
	e.now = e.now.Add(time.Second)
	e.svc.Notice(ctx, "A", "nr-last", "notify.channel_no_recipients", map[string]any{"channel": "last", "link": "/notifications"}, "", true)
	var readLeft int
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_inbox WHERE tenant='A' AND read_at>0`).Scan(&readLeft)
	if readLeft != 99 {
		t.Fatalf("a read row was kept over an unread one: %d read rows left (want 99)", readLeft)
	}
	// another workspace is untouched
	e.svc.Notice(ctx, "B", "kb", "audit.chain_broken", map[string]any{"link": "/"}, "", true)
	if pgB, _ := e.svc.Inbox(as(admin("B", "bob")), 0); len(pgB.Items) != 1 {
		t.Fatalf("%+v", pgB)
	}
}

// R158-01: one rule for all five kinds: a notice resolves when its incident ends, and a repeat after a read opens it again.
func TestARepeatAfterAReadOpensTheNoticeAgain(t *testing.T) {
	e := newEnv(t, "open")
	ctx := context.Background()
	a := as(admin("A", "alice"))
	e.svc.Notice(ctx, "A", "store-source-unreachable:A:down", "store.source_unreachable", map[string]any{"source": "down", "link": "/store"}, "", true)
	pg, _ := e.svc.Inbox(a, 0)
	_ = e.svc.MarkNoticeRead(a, pg.Items[0].ID)
	e.now = e.now.Add(24 * time.Hour)
	e.svc.Notice(ctx, "A", "store-source-unreachable:A:down", "store.source_unreachable", map[string]any{"source": "down", "link": "/store"}, "", true)
	pg, _ = e.svc.Inbox(a, 0)
	if len(pg.Items) != 1 || pg.Unread != 1 || pg.Items[0].Read || pg.Items[0].Created.Before(e.now.Add(-time.Second)) {
		t.Fatalf("a repeat after a read stayed silent: %+v", pg)
	}
}

func TestResolveNoticeKeyAndPrefixTouchOnlyTheirWorkspaceAndKey(t *testing.T) {
	e := newEnv(t, "open")
	ctx := context.Background()
	v := map[string]any{"extension": "acme.reports", "version": "1.0.0", "link": "/store"}
	e.svc.Notice(ctx, "A", "store-revoked:A:acme.reports@1.0.0", "store.version_blocked", v, "", true)
	e.svc.Notice(ctx, "A", "store-revoked:A:acme.reports@1.1.0", "store.version_blocked", v, "", true)
	e.svc.Notice(ctx, "B", "store-revoked:B:acme.reports@1.0.0", "store.version_blocked", v, "", true)
	e.svc.ResolveNoticeKey(ctx, "A", "store-revoked:A:acme.reports@1.0.0", false)
	n := func(tn string) (open int) {
		_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_inbox WHERE tenant=? AND resolved=0`, tn).Scan(&open)
		return
	}
	if n("A") != 1 || n("B") != 1 {
		t.Fatalf("exact key: A open %d, B open %d", n("A"), n("B"))
	}
	e.svc.ResolveNoticeKey(ctx, "A", "store-revoked:A:acme.reports@", true)
	if n("A") != 0 || n("B") != 1 {
		t.Fatalf("prefix: A open %d, B open %d", n("A"), n("B"))
	}
}

// A channel emptied by a removal raises its notice; adding a recipient or deleting the channel ends it.
func TestAChannelNoticeEndsWhenTheChannelHasARecipientAgainOrIsDeleted(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	ctx := context.Background()
	mk := func(name string) *Channel {
		c := e.mk(a, name)
		r := Recipients{Users: []string{"carol"}, Domains: []string{}, External: []External{}}
		if _, err := e.svc.Update(as(a), c.ID, UpdateRequest{Recipients: &r}); err != nil {
			t.Fatal(err)
		}
		return c
	}
	open := func(name string) bool {
		var r int
		err := e.svc.db.QueryRow(`SELECT resolved FROM nt_inbox WHERE tenant='A' AND kind='notify.channel_no_recipients' AND text LIKE ?`, "%"+name+"%").Scan(&r)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return r == 0
	}
	one, two := mk("Alpha"), mk("Beta")
	if err := e.svc.EraseUser(ctx, "A", "carol", nil); err != nil {
		t.Fatal(err)
	}
	if !open("Alpha") || !open("Beta") {
		t.Fatal("the emptied channels raised no open notice")
	}
	r := Recipients{Users: []string{"dave"}, Domains: []string{}, External: []External{}}
	if _, err := e.svc.Update(as(a), one.ID, UpdateRequest{Recipients: &r}); err != nil {
		t.Fatal(err)
	}
	if open("Alpha") || !open("Beta") {
		t.Fatalf("a recipient again must end only that channel's notice: Alpha open %v, Beta open %v", open("Alpha"), open("Beta"))
	}
	if err := e.svc.Delete(as(a), two.ID, false); err != nil {
		t.Fatal(err)
	}
	if open("Beta") {
		t.Fatal("a deleted channel's notice stayed open")
	}
}

// R158-01 across two processes: incident, read, recovery, restart, second incident, unread again.
func TestNoticeLifecycleCrossesARestart(t *testing.T) {
	e := newEnv(t, "open")
	ctx := context.Background()
	a := as(admin("A", "alice"))
	key, vars := "store-source-unreachable:A:down", map[string]any{"source": "down", "link": "/store"}
	e.svc.Notice(ctx, "A", key, "store.source_unreachable", vars, "", true)
	pg, _ := e.svc.Inbox(a, 0)
	_ = e.svc.MarkNoticeRead(a, pg.Items[0].ID)
	e.svc.ResolveNoticeKey(ctx, "A", key, false) // the source answers again
	e.restart()
	if pg, _ = e.svc.Inbox(a, 0); len(pg.Items) != 1 || !pg.Items[0].Resolved || pg.Unread != 0 {
		t.Fatalf("after the restart: %+v", pg)
	}
	e.now = e.now.Add(24 * time.Hour)
	e.svc.Notice(ctx, "A", key, "store.source_unreachable", vars, "", true)
	pg, _ = e.svc.Inbox(a, 0)
	if len(pg.Items) != 1 || pg.Unread != 1 || pg.Items[0].Read || pg.Items[0].Resolved {
		t.Fatalf("the second incident is silent: %+v", pg)
	}
}

// R179-01: the notice of an extension id over the limit is written with the id shortened, for every length, through the real Notice hook.
func TestANoticeNamingALongIdIsWrittenWithTheIdShortened(t *testing.T) {
	e := newEnv(t, "open")
	ctx := context.Background()
	for i, n := range []int{70, 80, 81, 100, 400} {
		id := "acme." + strings.Repeat("a", n-5)
		for j, kind := range []string{"store.extension_id_long", "store.extension_not_loaded", "store.version_blocked"} {
			vars := map[string]any{"extension": id, "link": "/admin/extensions"}
			if kind == "store.version_blocked" {
				vars["version"] = "1.0.0"
			}
			e.svc.Notice(ctx, "A", fmt.Sprintf("long-%d-%d", i, j), kind, vars, "", true)
		}
	}
	pg, err := e.svc.Inbox(as(admin("A", "alice")), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(pg.Items) != 15 {
		t.Fatalf("%d rows for 15 notices", len(pg.Items))
	}
	for _, it := range pg.Items {
		if !strings.HasPrefix(it.Text, "acme.aaaa") || len(it.Text) > 400 {
			t.Errorf("%q", it.Text)
		}
		if strings.Contains(it.Text, strings.Repeat("a", 90)) || (strings.Contains(it.Text, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa") && !strings.Contains(it.Text, "...")) {
			t.Errorf("the whole id is in the text: %q", it.Text)
		}
	}
	// the ids of 81, 100 and 400 characters (three notices each) say they were cut; the ids of 70 and 80 are named whole
	cut := 0
	for _, it := range pg.Items {
		if strings.Contains(it.Text, "aaa... ") {
			cut++
		}
	}
	if cut != 9 {
		t.Errorf("%d notices say the id was cut, want 9", cut)
	}
	// a name within its limit is never touched, and a value that is not text is still refused
	e.svc.Notice(ctx, "A", "ok", "store.extension_id_long", map[string]any{"extension": "acme.reports", "link": "/x"}, "", true)
	e.svc.Notice(ctx, "A", "bad", "store.extension_id_long", map[string]any{"extension": 5, "link": "/x"}, "", true)
	e.svc.Notice(ctx, "A", "badchar", "store.extension_id_long", map[string]any{"extension": "acme\x00" + strings.Repeat("a", 200), "link": "/x"}, "", true)
	pg, _ = e.svc.Inbox(as(admin("A", "alice")), 0)
	if len(pg.Items) != 16 {
		t.Fatalf("%d rows: a bad value was let in or the good one lost", len(pg.Items))
	}
	if got := fitText(Templates["store.extension_id_long"], map[string]any{"extension": "acme.reports"}); got["extension"] != "acme.reports" {
		t.Errorf("%v", got)
	}
}

// X25.p51-1 and X25.p51-2: the words of a notice name the place the link lands on and what to do there.
func TestNoticeWordsMatchTheirDestination(t *testing.T) {
	e := newEnv(t, "open")
	ctx := context.Background()
	e.svc.Notice(ctx, "A", "w1", "notify.channel_no_recipients", map[string]any{"channel": "Ops room", "link": "/access/notifications"}, "", true)
	e.svc.Notice(ctx, "A", "w2", "store.version_blocked", map[string]any{"extension": "acme.reports", "version": "1.2.0", "link": "/admin/extensions?tab=revocations"}, "", true)
	pg, err := e.svc.Inbox(as(admin("A", "alice")), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range pg.Items {
		switch it.Kind {
		case "notify.channel_no_recipients":
			if !strings.Contains(it.Text, "Recipients") || strings.Contains(it.Text, "notifications page") {
				t.Errorf("no-recipients text %q must name the Recipients list of the channel on Access, Notifications", it.Text)
			}
		case "store.version_blocked":
			if !strings.Contains(it.Text, "Revocations") || strings.Contains(it.Text, "Open the store") {
				t.Errorf("blocked text %q must name the Revocations tab", it.Text)
			}
		}
	}
}
