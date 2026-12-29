package extdeps

import "testing"

// R92-03 (EC10): a dependency of an extension that came from a center is offered only by that center (and the first-party local registry)
// unless the caller names another source. Equal trust is not enough.
func TestCenterParentGetsItsDependenciesOnlyFromItsOwnSource(t *testing.T) {
	app := mf(t, "acme.app", "1.0.0", deps(dep("acme.lib", "", false)))
	lib := mf(t, "acme.lib", "1.0.0", "")
	centerApp := func(specs ...offerSpec) Universe {
		u := offersWorld(t, specs...)
		inner := u.Offers
		u.Offers = func(id string) []Offer {
			out := inner(id)
			for i := range out {
				out[i].Center = out[i].Source == "ctr"
			}
			return out
		}
		return u
	}
	// only another tenant source of the same trust offers the library: refused, with the way out named
	u := centerApp(offerSpec{app, "ctr", TrustTenant, "d-app", true}, offerSpec{lib, "mine", TrustTenant, "d-lib", true})
	p := PlanInstall(u, "acme.app", false)
	wantCodes(t, p, "untrusted_source:acme.app")
	// naming the other source explicitly is the administrator's decision
	u.Pick = map[string]string{"acme.lib": "mine"}
	wantCodes(t, PlanInstall(u, "acme.app", false))
	// the center itself offering it is fine, also next to another source with the same content
	u2 := centerApp(offerSpec{app, "ctr", TrustTenant, "d-app", true}, offerSpec{lib, "ctr", TrustTenant, "d-lib", true}, offerSpec{lib, "mine", TrustTenant, "d-evil", true})
	p2 := PlanInstall(u2, "acme.app", false)
	wantCodes(t, p2)
	if p2.Steps[0].Source != "ctr" {
		t.Errorf("source = %s", p2.Steps[0].Source)
	}
	// the first-party local registry still counts
	u3 := centerApp(offerSpec{app, "ctr", TrustTenant, "d-app", true}, offerSpec{lib, "local", TrustBuiltin, "d-lib", true})
	wantCodes(t, PlanInstall(u3, "acme.app", false))
	// a parent that is not from a center keeps the old rule
	u4 := offersWorld(t, offerSpec{app, "mine", TrustTenant, "d-app", true}, offerSpec{lib, "other", TrustTenant, "d-lib", true})
	wantCodes(t, PlanInstall(u4, "acme.app", false))
}

// The same rule holds for the dependencies of an update.
func TestCenterUpdateGetsItsDependenciesOnlyFromItsOwnSource(t *testing.T) {
	next := mf(t, "acme.app", "1.1.0", deps(dep("acme.lib", "", false)))
	lib := mf(t, "acme.lib", "1.0.0", "")
	u := offersWorld(t, offerSpec{lib, "mine", TrustTenant, "d-lib", true})
	u.Installed = map[string]Installed{"acme.app": {ID: "acme.app", Version: "1.0.0", Policy: "opt-in", Manifest: mf(t, "acme.app", "1.0.0", "")}}
	wantCodes(t, PlanUpdateOffer(u, "acme.app", Offer{Manifest: next, Source: "ctr", Trust: TrustTenant, Center: true}), "untrusted_source:acme.app")
	wantCodes(t, PlanUpdate(u, "acme.app", next))
}
