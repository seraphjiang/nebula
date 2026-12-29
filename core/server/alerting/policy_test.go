package alerting

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

// channel registers a notification channel owned by p (the owner holds `use`) with a recipient allowlist.
func (e *env) channel(p tenant.Principal, id string, allowed ...string) string {
	e.t.Helper()
	ref := authz.Ref{Tenant: p.TenantID, Type: authz.ChannelType, ID: id}
	if err := e.w.Eng.Create(context.Background(), authz.FromTenant(p), ref, authz.CreateOpts{}); err != nil {
		e.t.Fatalf("channel: %v", err)
	}
	e.channels[id] = allowed
	return id
}

func twoReceivers(ch string) Policy {
	return Policy{
		Receivers: []Receiver{{ID: "banner"}, {ID: "oncall", Channel: ch, Recipients: []string{"ops@example.com"}, SendResolved: true, LabelsIncluded: []string{"team"}}},
		Routes:    []Route{{Match: []Matcher{eq("severity", "critical")}, Receiver: "oncall"}},
		Default:   "banner",
	}
}

// Route is a pure function of labels and severity: first match wins unless continue; nothing matching goes to the default.
func TestRouteIsFirstMatchUnlessContinue(t *testing.T) {
	p := Policy{
		Receivers: []Receiver{{ID: "banner"}, {ID: "a"}, {ID: "b"}, {ID: "c"}},
		Routes: []Route{
			{Match: []Matcher{eq("team", "core")}, Receiver: "a", Continue: true},
			{Match: []Matcher{eq("severity", "critical")}, Receiver: "b"},
			{Match: []Matcher{eq("severity", "critical")}, Receiver: "c"},
		},
		Default: "banner",
	}
	ids := func(l map[string]string, sev string) []string {
		var out []string
		for _, r := range RouteInstance(p, l, sev) {
			out = append(out, r.ID)
		}
		return out
	}
	for name, c := range map[string]struct {
		labels map[string]string
		sev    string
		want   []string
	}{
		"continue then first match": {map[string]string{"team": "core"}, "critical", []string{"a", "b"}},
		"first match only":          {map[string]string{"team": "web"}, "critical", []string{"b"}},
		"continue then default":     {map[string]string{"team": "core"}, "warning", []string{"a"}},
		"default":                   {map[string]string{"team": "web"}, "warning", []string{"banner"}},
		"no labels":                 {nil, "info", []string{"banner"}},
	} {
		if got := ids(c.labels, c.sev); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// Until an admin writes a policy the only receiver is "banner only": alerts show in the UI, nothing leaves (secure default).
func TestNoPolicyMeansBannerOnly(t *testing.T) {
	e := newEnv(t)
	ad := adminP("A", "alice")
	v, err := e.svc.GetPolicy(as(ad))
	if err != nil || !v.Default || v.Version != 0 || len(v.Receivers) != 1 || v.Receivers[0].Channel != "" {
		t.Fatalf("default policy: %+v %v", v, err)
	}
	if _, ok := e.svc.ResolveReceiver(context.Background(), "A", "banner"); !ok {
		t.Fatal("the default receiver does not resolve")
	}
	if rt, _ := e.svc.ResolveReceiver(context.Background(), "A", "banner"); rt.Channel != "" {
		t.Fatalf("the default receiver has a channel: %+v", rt)
	}
	if _, err := e.svc.GetPolicy(as(editor("A", "ed"))); err == nil {
		t.Fatal("an editor read the routing policy (a rule author must not learn where notifications go)")
	}
}

func TestPolicyWriteRights(t *testing.T) {
	e := newEnv(t)
	e.level = "standard" // step-up applies from standard
	ad, ad2, ed := adminP("A", "alice"), adminP("A", "ann"), editor("A", "ed")
	ch := e.channel(ad, "nc_aaaaaaaaaaaaaaaaaaaaaaaaaa", "ops@example.com")
	pol := twoReceivers(ch)
	if _, err := e.svc.PutPolicy(as(ed), pol, false); err == nil {
		t.Fatal("an editor wrote the policy")
	}
	if _, err := e.svc.PutPolicy(as(ad), pol, false); code(err) != "step_up_required" {
		t.Fatalf("no step up: %v", err)
	}
	e.stepUp = true
	tok := ad
	tok.AuthMethod = tenant.AuthToken
	if _, err := e.svc.PutPolicy(as(tok), pol, false); err == nil {
		t.Fatal("a token wrote the policy (session only)")
	}
	v, err := e.svc.PutPolicy(as(ad), pol, false)
	if err != nil || v.Version != 1 || v.Default {
		t.Fatalf("put: %v %+v", err, v)
	}
	// versions are kept, another admin may change it (the policy belongs to administration, not to a person)
	pol.Routes[0].Receiver = "banner"
	if _, err := e.svc.PutPolicy(as(ad2), pol, false); err == nil { // the author must hold `use` on every channel the policy names
		t.Fatal("an admin without use on the channel saved a policy that names it")
	}
	if err := e.w.Share(authz.FromTenant(ad), authz.Ref{Tenant: "A", Type: authz.ChannelType, ID: ch}, authz.KindUser, "ann", authz.Use); err != nil {
		t.Fatal(err)
	}
	v2, err := e.svc.PutPolicy(as(ad2), pol, false)
	if err != nil || v2.Version != 2 {
		t.Fatalf("second put by another admin: %v %+v", err, v2)
	}
	if hs, _ := e.svc.PolicyVersions(as(ad)); len(hs) != 2 {
		t.Fatalf("versions kept: %d", len(hs))
	}
	if n := e.aud.count("alerting.policy.update"); n != 2 {
		t.Fatalf("audit rows: %d", n)
	}
	// the audit row carries a diff hash, not the recipients
	if strings.Contains(e.aud.all(), "ops@example.com") {
		t.Fatal("a recipient address is in the audit log")
	}
	// another tenant sees its own (default) policy
	if g, _ := e.svc.GetPolicy(as(adminP("B", "alice"))); g == nil || !g.Default {
		t.Fatalf("tenant B sees %+v", g)
	}
}

func TestPolicyChecksChannelsRecipientsAndLabels(t *testing.T) {
	e := newEnv(t)
	e.stepUp = true
	ad, ad2 := adminP("A", "alice"), adminP("A", "ann")
	ch := e.channel(ad2, "nc_bbbbbbbbbbbbbbbbbbbbbbbbbb", "ops@example.com") // owned by ann: alice holds no `use`
	pol := twoReceivers(ch)
	if _, err := e.svc.PutPolicy(as(ad), pol, false); code(err) != "validation_failed" && code(err) != "not_found" && code(err) != "forbidden_resource" {
		t.Fatalf("a channel the author may not use: %v", err)
	}
	if err := e.w.Share(authz.FromTenant(ad2), authz.Ref{Tenant: "A", Type: authz.ChannelType, ID: ch}, authz.KindUser, "alice", authz.Use); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.PutPolicy(as(ad), pol, false); err != nil {
		t.Fatalf("with use: %v", err)
	}
	bad := twoReceivers(ch)
	bad.Receivers[1].Recipients = []string{"stranger@example.org"}
	if _, err := e.svc.PutPolicy(as(ad), bad, false); code(err) != "validation_failed" {
		t.Fatalf("a recipient off the channel's allowlist: %v", err)
	}
	missing := twoReceivers("nc_cccccccccccccccccccccccccc")
	if _, err := e.svc.PutPolicy(as(ad), missing, false); err == nil {
		t.Fatal("a channel that does not exist")
	}
	unknownRoute := twoReceivers(ch)
	unknownRoute.Routes[0].Receiver = "nobody"
	if _, err := e.svc.PutPolicy(as(ad), unknownRoute, false); code(err) != "validation_failed" {
		t.Fatalf("route to an unknown receiver: %v", err)
	}
	badLabel := twoReceivers(ch)
	badLabel.Receivers[1].LabelsIncluded = []string{"password"}
	if _, err := e.svc.PutPolicy(as(ad), badLabel, false); code(err) != "validation_failed" {
		t.Fatalf("label outside the registry: %v", err)
	}
	// the channel is in use: the notification service refuses to delete it
	if in := e.svc.ChannelsInUse(context.Background(), "A", ch); len(in) != 1 {
		t.Fatalf("in use: %v", in)
	}
	if in := e.svc.ChannelsInUse(context.Background(), "B", ch); len(in) != 0 {
		t.Fatalf("in use in another tenant: %v", in)
	}
}

// A receiver resolves to a channel and recipients for the dispatcher.
func TestResolveReceiver(t *testing.T) {
	e := newEnv(t)
	e.stepUp = true
	ad := adminP("A", "alice")
	ch := e.channel(ad, "nc_aaaaaaaaaaaaaaaaaaaaaaaaaa", "ops@example.com")
	if _, err := e.svc.PutPolicy(as(ad), twoReceivers(ch), false); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rt, ok := e.svc.ResolveReceiver(ctx, "A", "oncall")
	if !ok || rt.Channel != ch || !reflect.DeepEqual(rt.Recipients, []string{"ops@example.com"}) || !rt.SendResolved {
		t.Fatalf("oncall: %+v %v", rt, ok)
	}
	if _, ok := e.svc.ResolveReceiver(ctx, "A", "nobody"); ok {
		t.Fatal("an unknown receiver resolves")
	}
	if _, ok := e.svc.ResolveReceiver(ctx, "B", "oncall"); ok {
		t.Fatal("a receiver of another tenant resolves")
	}
}

// The dry run shows which existing instances would route where, before saving.
func TestPolicyDryRunShowsWhereExistingAlertsWouldGo(t *testing.T) {
	e := newEnv(t)
	e.stepUp = true
	ad, ed := adminP("A", "alice"), editor("A", "ed", "prom")
	ch := e.channel(ad, "nc_aaaaaaaaaaaaaaaaaaaaaaaaaa", "ops@example.com")
	r, _ := e.firing(ed, "api") // severity critical, label team=core
	rep, err := e.svc.PolicyDryRun(as(ad), twoReceivers(ch))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Instances) != 1 || rep.Changed != 1 {
		t.Fatalf("report: %+v", rep)
	}
	x := rep.Instances[0]
	if x.Rule != r.ID || !reflect.DeepEqual(x.Current, []string{"banner"}) || !reflect.DeepEqual(x.Proposed, []string{"oncall"}) {
		t.Fatalf("instance: %+v", x)
	}
	// nothing was saved
	if v, _ := e.svc.GetPolicy(as(ad)); !v.Default {
		t.Fatal("the dry run saved the policy")
	}
	// the report holds no label values and no recipients
	if strings.Contains(strings.ToLower(toJSON(rep)), "ops@example.com") {
		t.Fatal("recipients in the dry run")
	}
	if _, err := e.svc.PolicyDryRun(as(ed), twoReceivers(ch)); err == nil {
		t.Fatal("an editor ran the policy dry run")
	}
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// The API schema says arrays: a policy never serializes a list as null, and carries only documented properties (the vanilla contract test checks
// the live answer against api/openapi.yaml).
func TestPolicyAnswersAreSchemaShaped(t *testing.T) {
	e := newEnv(t)
	e.level = "open"
	ad := adminP("A", "alice")
	check := func(what string, v any) {
		var m map[string]any
		if err := json.Unmarshal([]byte(toJSON(v)), &m); err != nil {
			t.Fatal(err)
		}
		allowed := map[string]bool{"receivers": true, "routes": true, "default": true, "escalation": true, "builtin": true, "version": true, "hash": true, "updatedBy": true, "updatedAt": true}
		for k := range m {
			if !allowed[k] {
				t.Errorf("%s: undocumented property %q", what, k)
			}
		}
		for _, k := range []string{"receivers", "routes"} {
			if _, ok := m[k].([]any); !ok {
				t.Errorf("%s: %s is %v, want an array", what, k, m[k])
			}
		}
		if _, ok := m["updatedAt"]; ok && m["builtin"] == true {
			t.Errorf("%s: the built in policy has no update time", what)
		}
		for _, r := range m["routes"].([]any) {
			if _, ok := r.(map[string]any)["match"].([]any); !ok {
				t.Errorf("%s: a route without matchers must say []", what)
			}
		}
	}
	v, err := e.svc.GetPolicy(as(ad))
	if err != nil {
		t.Fatal(err)
	}
	check("default", v)
	// a saved policy whose lists were left out of the request
	if _, err := e.svc.PutPolicy(as(ad), Policy{Receivers: []Receiver{{ID: "banner"}}, Default: "banner", Routes: []Route{{Receiver: "banner"}}}, false); err != nil {
		t.Fatal(err)
	}
	v, _ = e.svc.GetPolicy(as(ad))
	check("saved", v)
	vs, _ := e.svc.PolicyVersions(as(ad))
	for _, x := range vs {
		check("version", x)
	}
	// no empty policy at all
	if _, err := e.svc.PutPolicy(as(ad), Policy{Default: "banner"}, false); err == nil {
		t.Fatal("a policy without receivers was accepted")
	}
}
