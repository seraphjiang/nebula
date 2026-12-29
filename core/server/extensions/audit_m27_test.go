package extensions

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/audit"
)

// M2.7: local install, the per user enable switch and policy changes each write one audit row, with tenant and actor, ids and versions only.

func rowsOf(t *testing.T, al *audit.Log, action string) []audit.Event {
	t.Helper()
	pg, err := al.Query(admin(), audit.Filter{Action: action, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return pg.Items
}

func detailOf(t *testing.T, e audit.Event) map[string]any {
	t.Helper()
	var m map[string]any
	if len(e.Detail) > 0 {
		if err := json.Unmarshal(e.Detail, &m); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func TestLocalInstallWritesOneRowAndRefusalsWriteOne(t *testing.T) {
	s, al := newDepsSvc(t)
	if _, err := s.Install(admin(), InstallRequest{ID: "x.base"}, true); err != nil { // a dry run installs nothing and writes no success row
		t.Fatal(err)
	}
	if n := len(rowsOf(t, al, "extension.install")); n != 0 {
		t.Fatalf("a dry run wrote %d rows", n)
	}
	if _, err := s.Install(admin(), InstallRequest{ID: "x.base", GrantPermissions: nil}, false); err != nil {
		t.Fatal(err)
	}
	rs := rowsOf(t, al, "extension.install")
	if len(rs) != 1 {
		t.Fatalf("one install, %d rows", len(rs))
	}
	if e := rs[0]; e.Tenant != "A" || e.Actor != "adm" || e.Target != "x.base" || e.Outcome != "ok" {
		t.Fatalf("row %+v", e)
	}
	d := detailOf(t, rs[0])
	if d["version"] != "1.2.0" {
		t.Fatalf("detail %v", d)
	}
	for k := range d { // ids and versions only, never a manifest body or file content
		if k == "manifest" || k == "web" || k == "body" {
			t.Fatalf("detail carries %s", k)
		}
	}
	// a person who is not an administrator is refused, and that is a row with the person as the actor
	if _, err := s.Install(user1(), InstallRequest{ID: "x.mid"}, false); code(err) != "admin_required" {
		t.Fatalf("%v", err)
	}
	// an id nobody offers is a refusal row, not silence
	if _, err := s.Install(admin(), InstallRequest{ID: "x.nothing"}, false); err == nil {
		t.Fatal("installed a ghost")
	}
	rs = rowsOf(t, al, "extension.install")
	byActor := map[string]audit.Event{}
	for _, e := range rs {
		if e.Outcome != "ok" {
			byActor[e.Actor+" "+e.Target] = e
		}
	}
	if e, ok := byActor["u1 x.mid"]; !ok || e.Outcome != "denied" || e.Tenant != "A" {
		t.Fatalf("the denial: %+v (%v)", e, byActor)
	}
	if e, ok := byActor["adm x.nothing"]; !ok || e.Outcome != "failed" {
		t.Fatalf("the failure: %+v (%v)", e, byActor)
	}
	// a refusal that the dependency check already audited is still ONE row
	if _, err := s.Install(admin(), InstallRequest{ID: "x.top"}, false); err == nil {
		t.Fatal("x.top has dependencies: it needs the plan confirmed")
	}
	n := 0
	for _, e := range rowsOf(t, al, "extension.install") {
		if e.Target == "x.top" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("a refused install wrote %d rows", n)
	}
}

func TestPolicyChangesAreAuditedEvenWithoutAPolicyWord(t *testing.T) {
	s, al := newDepsSvc(t)
	if _, err := s.Install(admin(), InstallRequest{ID: "x.base"}, false); err != nil {
		t.Fatal(err)
	}
	pin := "1.2.0"
	if _, err := s.Patch(admin(), "x.base", PolicyPatch{PinVersion: &pin}, true); err != nil {
		t.Fatal(err)
	}
	if n := len(rowsOf(t, al, "extension.policy")); n != 0 {
		t.Fatalf("a dry run wrote %d rows", n)
	}
	if _, err := s.Patch(admin(), "x.base", PolicyPatch{PinVersion: &pin}, false); err != nil {
		t.Fatal(err)
	}
	pol := "opt-in"
	if _, err := s.Patch(admin(), "x.base", PolicyPatch{Policy: &pol}, false); err != nil {
		t.Fatal(err)
	}
	rs := rowsOf(t, al, "extension.policy")
	if len(rs) != 2 {
		t.Fatalf("two changes, %d rows", len(rs))
	}
	var sawPin, sawPolicy bool
	for _, e := range rs {
		d := detailOf(t, e)
		if e.Tenant != "A" || e.Actor != "adm" || e.Target != "x.base" || e.Outcome != "ok" {
			t.Fatalf("row %+v", e)
		}
		sawPin = sawPin || d["pinVersion"] == "1.2.0"
		sawPolicy = sawPolicy || d["policy"] == "opt-in"
	}
	if !sawPin || !sawPolicy {
		t.Fatalf("the rows say what changed: %s %s", rs[0].Detail, rs[1].Detail)
	}
	// refusals: not an administrator (denied) and a version nobody offers (failed)
	if _, err := s.Patch(user1(), "x.base", PolicyPatch{Policy: &pol}, false); code(err) != "admin_required" {
		t.Fatalf("%v", err)
	}
	bad := "9.9.9"
	if _, err := s.Patch(admin(), "x.base", PolicyPatch{PinVersion: &bad}, false); err == nil {
		t.Fatal("pinned a version nobody offers")
	}
	var denied, failed int
	for _, e := range rowsOf(t, al, "extension.policy") {
		switch e.Outcome {
		case "denied":
			denied++
			if e.Actor != "u1" {
				t.Fatalf("denied actor %q", e.Actor)
			}
		case "failed":
			failed++
		}
	}
	if denied != 1 || failed != 1 {
		t.Fatalf("denied %d failed %d", denied, failed)
	}
}

func TestTheUserSwitchIsAudited(t *testing.T) {
	s, al := newDepsSvc(t)
	for _, id := range []string{"x.base", "x.mid"} {
		if _, err := s.Install(admin(), InstallRequest{ID: id, WithDependencies: id == "x.mid", Confirm: planToken(t, s, id)}, false); err != nil {
			t.Fatal(err)
		}
	}
	pol := "opt-in"
	for _, id := range []string{"x.base", "x.mid"} {
		if _, err := s.Patch(admin(), id, PolicyPatch{Policy: &pol, WithDependencies: true}, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SetMine(user1(), "x.mid", true); err != nil {
		t.Fatal(err)
	}
	en := rowsOf(t, al, "extension.enable-mine")
	if len(en) != 1 || en[0].Actor != "u1" || en[0].Tenant != "A" || en[0].Target != "x.mid" || en[0].Outcome != "ok" {
		t.Fatalf("enable rows: %+v", en)
	}
	// disabling the dependency while x.mid runs is refused; it is one row, not two
	if _, err := s.SetMine(user1(), "x.base", false); code(err) != "has_dependents" {
		t.Fatalf("%v", err)
	}
	if n := len(rowsOf(t, al, "extension.disable-mine")); n != 1 {
		t.Fatalf("the refusal wrote %d rows", n)
	}
	if _, err := s.SetMine(user1(), "x.mid", false); err != nil {
		t.Fatal(err)
	}
	ok := 0
	for _, e := range rowsOf(t, al, "extension.disable-mine") {
		if e.Outcome == "ok" && e.Actor == "u1" && e.Target == "x.mid" {
			ok++
		}
	}
	if ok != 1 {
		t.Fatalf("disable rows: %+v", rowsOf(t, al, "extension.disable-mine"))
	}
	// an extension that is blocked is not even visible to the person: the refusal is a row with the person as the actor
	blocked := "blocked"
	if _, err := s.Patch(admin(), "x.mid", PolicyPatch{Policy: &blocked}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetMine(user1(), "x.mid", true); err == nil {
		t.Fatal("enabled a blocked extension")
	}
	last := rowsOf(t, al, "extension.enable-mine")
	var refused int
	for _, e := range last {
		if e.Outcome != "ok" && e.Actor == "u1" && e.Tenant == "A" {
			refused++
		}
	}
	if refused != 1 {
		t.Fatalf("the refusal: %+v", last)
	}
	for _, e := range append(rowsOf(t, al, "extension.enable-mine"), rowsOf(t, al, "extension.disable-mine")...) {
		if strings.Contains(string(e.Detail), "manifest") {
			t.Fatalf("detail: %s", e.Detail)
		}
	}
}

// searchStore over registries: an administrator (the same right that lists registries) also sees what the registries offer; everyone else sees the local catalog only.
type fakeRegistries struct {
	offers []RegistryOffer
	calls  int
}

func (f *fakeRegistries) search(_ context.Context, q string) []RegistryOffer {
	f.calls++
	return f.offers
}

func TestSearchStoreListsRegistryOffersForAdministratorsOnly(t *testing.T) {
	s, _ := newDepsSvc(t)
	f := &fakeRegistries{offers: []RegistryOffer{
		{Registry: "corp", ID: "z.remote", Name: "Remote", LatestVersion: "2.0.0", Publisher: "corp", Categories: []string{"ops"}, Permissions: []string{"kv"}},
		{Registry: "corp", ID: "x.base", Name: "Base again", LatestVersion: "9.0.0", Publisher: "corp"}, // already in the local catalog: the local entry stays
		{Registry: "corp", ID: "a.first", Name: "First", LatestVersion: "1.0.0", Publisher: "corp"},
	}}
	s.SetRegistrySearch(f.search)
	if _, err := s.Install(admin(), InstallRequest{ID: "x.opt"}, false); err != nil {
		t.Fatal(err)
	}
	pg, err := s.Search(admin(), "", "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	byID := map[string]StoreEntry{}
	for _, it := range pg.Items {
		got = append(got, it.ID)
		byID[it.ID] = it
	}
	if got[0] != "a.first" || got[len(got)-1] != "z.remote" {
		t.Fatalf("registry offers merge in id order: %v", got)
	}
	if byID["z.remote"].Registry != "corp" || byID["z.remote"].LatestVersion != "2.0.0" || byID["z.remote"].Installed || len(byID["z.remote"].RequestedPermissions) != 1 {
		t.Fatalf("a registry entry says where it is from: %+v", byID["z.remote"])
	}
	if byID["x.base"].Registry != "" || byID["x.base"].LatestVersion != "1.2.0" {
		t.Fatalf("a local entry wins over a registry entry of the same id: %+v", byID["x.base"])
	}
	if !byID["x.opt"].Installed {
		t.Fatal("installed flag")
	}
	n := 0
	for _, id := range got {
		if id == "x.base" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("x.base listed %d times", n)
	}
	// a category filter applies to registry entries too, and paging still works across the merge
	if pg, _ = s.Search(admin(), "", "ops", "", 0); len(pg.Items) != 1 || pg.Items[0].ID != "z.remote" {
		t.Fatalf("category: %+v", pg.Items)
	}
	pg1, _ := s.Search(admin(), "", "", "", 2)
	if len(pg1.Items) != 2 || pg1.NextCursor == nil {
		t.Fatalf("page: %+v", pg1)
	}
	pg2, _ := s.Search(admin(), "", "", *pg1.NextCursor, 100)
	if pg2.Items[0].ID <= pg1.Items[1].ID {
		t.Fatalf("second page starts at %s after %s", pg2.Items[0].ID, pg1.Items[1].ID)
	}
	// a person who is not an administrator never reaches the registries
	calls := f.calls
	pg, err = s.Search(user1(), "", "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range pg.Items {
		if it.Registry != "" || it.ID == "z.remote" || it.ID == "a.first" {
			t.Fatalf("a non administrator sees a registry entry: %+v", it)
		}
	}
	if f.calls != calls {
		t.Fatal("the registries were asked for a non administrator")
	}
}

// R105-02: a refused or failed dry run is a row that says it was a dry run; a successful dry run writes none; a real call carries no marker.
func TestARefusedDryRunSaysSo(t *testing.T) {
	s, al := newDepsSvc(t)
	has := func(e audit.Event) (bool, bool) {
		d := detailOf(t, e)
		v, ok := d["dryRun"]
		return ok, v == true
	}
	// a dry run with a plan problem (x.top needs its dependencies confirmed)
	if _, err := s.Install(admin(), InstallRequest{ID: "x.top"}, true); err == nil {
		t.Fatal("a dry run of an install with an unconfirmed plan should be refused")
	}
	// a dry run refused for the person (denied)
	if _, err := s.Install(user1(), InstallRequest{ID: "x.base"}, true); code(err) != "admin_required" {
		t.Fatalf("%v", err)
	}
	// a successful dry run: no row
	if _, err := s.Install(admin(), InstallRequest{ID: "x.base"}, true); err != nil {
		t.Fatal(err)
	}
	rs := rowsOf(t, al, "extension.install")
	if len(rs) != 2 {
		t.Fatalf("two refused dry runs, %d rows", len(rs))
	}
	outcomes := map[string]bool{}
	for _, e := range rs {
		if ok, v := has(e); !ok || !v {
			t.Fatalf("a dry run row without the marker: %s", e.Detail)
		}
		outcomes[e.Outcome] = true
	}
	if !outcomes["failed"] || !outcomes["denied"] {
		t.Fatalf("outcomes %v", outcomes)
	}
	// a real install carries no marker
	if _, err := s.Install(admin(), InstallRequest{ID: "x.base"}, false); err != nil {
		t.Fatal(err)
	}
	for _, e := range rowsOf(t, al, "extension.install") {
		if e.Outcome == "ok" {
			if ok, _ := has(e); ok {
				t.Fatalf("a real install says dryRun: %s", e.Detail)
			}
		}
	}
	// the policy change the same way
	bad := "9.9.9"
	if _, err := s.Patch(admin(), "x.base", PolicyPatch{PinVersion: &bad}, true); err == nil {
		t.Fatal("pin")
	}
	pin := "1.2.0"
	if _, err := s.Patch(admin(), "x.base", PolicyPatch{PinVersion: &pin}, true); err != nil {
		t.Fatal(err)
	}
	ps := rowsOf(t, al, "extension.policy")
	if len(ps) != 1 {
		t.Fatalf("policy rows: %d", len(ps))
	}
	if ok, v := has(ps[0]); !ok || !v || ps[0].Outcome != "failed" {
		t.Fatalf("%+v", ps[0])
	}
}
