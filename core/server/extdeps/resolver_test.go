package extdeps

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/manifest"
)

// mf builds a manifest: id, version and a raw JSON fragment of extra fields ("" for none).
func mf(t *testing.T, id, version, extra string) *manifest.Manifest {
	t.Helper()
	raw := fmt.Sprintf(`{"id":%q,"version":%q,"engines":{"nebula":"^0.1.0"}%s}`, id, version, map[bool]string{true: "," + extra, false: ""}[extra != ""])
	m, err := manifest.Parse([]byte(raw))
	if err != nil {
		t.Fatalf("manifest %s: %v\n%s", id, err, raw)
	}
	return m
}

func dep(id, rng string, opt bool) string {
	return fmt.Sprintf(`{"id":%q,"range":%q,"optional":%v}`, id, rng, opt)
}

func deps(ds ...string) string { return `"dependencies":[` + strings.Join(ds, ",") + `]` }

type world struct {
	t         *testing.T
	installed map[string]Installed
	avail     map[string]*manifest.Manifest
}

func newWorld(t *testing.T) *world {
	return &world{t: t, installed: map[string]Installed{}, avail: map[string]*manifest.Manifest{}}
}

func (w *world) have(policy string, m *manifest.Manifest) *world {
	w.installed[m.ID] = Installed{ID: m.ID, Version: m.Version, Policy: policy, Manifest: m}
	return w
}
func (w *world) offer(ms ...*manifest.Manifest) *world {
	for _, m := range ms {
		w.avail[m.ID] = m
	}
	return w
}
func (w *world) u() Universe {
	return Universe{Installed: w.installed, Candidate: func(id string) (*manifest.Manifest, bool) { m, ok := w.avail[id]; return m, ok }}
}

func codes(p Plan) []string {
	var out []string
	for _, pr := range p.Problems {
		out = append(out, pr.Code+":"+pr.ID)
	}
	slices.Sort(out)
	return out
}

func stepIDs(p Plan) []string {
	var out []string
	for _, s := range p.Steps {
		out = append(out, s.Action+" "+s.ID)
	}
	return out
}

func wantCodes(t *testing.T, p Plan, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := codes(p); !slices.Equal(got, want) {
		t.Errorf("problems = %v, want %v\nplan %+v", got, want, p)
	}
	if p.OK != (len(want) == 0) {
		t.Errorf("OK = %v with problems %v", p.OK, want)
	}
}

func wantSteps(t *testing.T, p Plan, want ...string) {
	t.Helper()
	if got := stepIDs(p); !slices.Equal(got, want) {
		t.Errorf("steps = %v, want %v", got, want)
	}
}

func TestInstallNoDependencies(t *testing.T) {
	w := newWorld(t).offer(mf(t, "a.app", "1.0.0", ""))
	p := PlanInstall(w.u(), "a.app", false)
	wantCodes(t, p)
	wantSteps(t, p, "install a.app")
	if p.RequiresConfirmation {
		t.Error("a single install needs no confirmation")
	}
}

func TestInstallMissingRequiredDependencyIsListed(t *testing.T) {
	w := newWorld(t).offer(mf(t, "a.app", "1.0.0", deps(dep("a.base", "^1.0.0", false))))
	p := PlanInstall(w.u(), "a.app", false)
	wantCodes(t, p, "missing_dependency:a.app")
	if p.Problems[0].Detail["dependency"] != "a.base" {
		t.Errorf("detail = %v", p.Problems[0].Detail)
	}
}

func TestInstallPullsDependenciesInOrder(t *testing.T) {
	w := newWorld(t).offer(
		mf(t, "a.app", "1.0.0", deps(dep("a.mid", "^1.0.0", false))),
		mf(t, "a.mid", "1.2.0", deps(dep("a.base", ">=1", false))),
		mf(t, "a.base", "1.0.0", ""))
	p := PlanInstall(w.u(), "a.app", false)
	wantCodes(t, p)
	wantSteps(t, p, "install a.base", "install a.mid", "install a.app")
	if !p.RequiresConfirmation {
		t.Error("installing others on the caller's behalf needs confirmation")
	}
	if p.Steps[0].RequiredBy[0] != "a.mid" {
		t.Errorf("requiredBy = %v", p.Steps[0].RequiredBy)
	}
}

func TestInstallSkipsAlreadyInstalledDependency(t *testing.T) {
	w := newWorld(t).have("opt-in", mf(t, "a.base", "1.4.0", "")).offer(mf(t, "a.app", "1.0.0", deps(dep("a.base", "^1.2.0", false))))
	p := PlanInstall(w.u(), "a.app", false)
	wantCodes(t, p)
	wantSteps(t, p, "install a.app")
}

func TestInstallVersionOutOfRange(t *testing.T) {
	t.Run("installed", func(t *testing.T) {
		w := newWorld(t).have("opt-in", mf(t, "a.base", "2.0.0", "")).offer(mf(t, "a.app", "1.0.0", deps(dep("a.base", "^1.0.0", false))))
		p := PlanInstall(w.u(), "a.app", false)
		wantCodes(t, p, "version_out_of_range:a.app")
		if d := p.Problems[0].Detail; d["have"] != "2.0.0" || d["range"] != "^1.0.0" {
			t.Errorf("detail = %v", d)
		}
	})
	t.Run("available", func(t *testing.T) {
		w := newWorld(t).offer(mf(t, "a.app", "1.0.0", deps(dep("a.base", "^2.0.0", false))), mf(t, "a.base", "1.9.0", ""))
		wantCodes(t, PlanInstall(w.u(), "a.app", false), "version_out_of_range:a.app")
	})
	t.Run("prerelease does not satisfy caret", func(t *testing.T) {
		w := newWorld(t).offer(mf(t, "a.app", "1.0.0", deps(dep("a.base", "^1.0.0", false))), mf(t, "a.base", "2.0.0-rc.1", ""))
		wantCodes(t, PlanInstall(w.u(), "a.app", false), "version_out_of_range:a.app")
	})
}

func TestInstallAPIVersionAndPointRanges(t *testing.T) {
	base := mf(t, "a.base", "1.0.0", `"provides":{"apiVersion":"1.3.0","points":[{"id":"base.thing","version":"2.1.0","schema":{"type":"object"}}]}`)
	cases := map[string]struct {
		dep  string
		want []string
	}{
		"api ok":          {`{"id":"a.base","api":"^1.2.0"}`, nil},
		"api too old":     {`{"id":"a.base","api":"^2.0.0"}`, []string{"version_out_of_range:a.app"}},
		"point ok":        {`{"id":"a.base","points":{"base.thing":"^2.0.0"}}`, nil},
		"point too new":   {`{"id":"a.base","points":{"base.thing":"^3.0.0"}}`, []string{"version_out_of_range:a.app"}},
		"point not there": {`{"id":"a.base","points":{"base.other":"^1.0.0"}}`, []string{"missing_point:a.app"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t).have("opt-in", base).offer(mf(t, "a.app", "1.0.0", deps(c.dep)))
			wantCodes(t, PlanInstall(w.u(), "a.app", false), c.want...)
		})
	}
	t.Run("no apiVersion fails an api range", func(t *testing.T) {
		w := newWorld(t).have("opt-in", mf(t, "a.base", "1.0.0", "")).offer(mf(t, "a.app", "1.0.0", deps(`{"id":"a.base","api":"^1"}`)))
		wantCodes(t, PlanInstall(w.u(), "a.app", false), "version_out_of_range:a.app")
	})
}

func TestInstallOptionalDependency(t *testing.T) {
	app := mf(t, "a.app", "1.0.0", deps(dep("a.extra", "^1.0.0", true)))
	t.Run("absent is fine", func(t *testing.T) {
		w := newWorld(t).offer(app, mf(t, "a.extra", "1.0.0", ""))
		p := PlanInstall(w.u(), "a.app", false)
		wantCodes(t, p)
		wantSteps(t, p, "install a.app")
		if !slices.Equal(p.OptionalMissing, []string{"a.extra"}) {
			t.Errorf("optionalMissing = %v", p.OptionalMissing)
		}
	})
	t.Run("includeOptional installs it", func(t *testing.T) {
		w := newWorld(t).offer(app, mf(t, "a.extra", "1.0.0", ""))
		wantSteps(t, PlanInstall(w.u(), "a.app", true), "install a.extra", "install a.app")
	})
	t.Run("present but out of range still blocks", func(t *testing.T) {
		w := newWorld(t).have("opt-in", mf(t, "a.extra", "2.0.0", "")).offer(app)
		wantCodes(t, PlanInstall(w.u(), "a.app", false), "version_out_of_range:a.app")
	})
	t.Run("optional and unavailable is not an error", func(t *testing.T) {
		w := newWorld(t).offer(app)
		wantCodes(t, PlanInstall(w.u(), "a.app", true))
	})
}

func TestInstallDiamond(t *testing.T) {
	w := newWorld(t).offer(
		mf(t, "a.top", "1.0.0", deps(dep("a.left", "", false), dep("a.right", "", false))),
		mf(t, "a.left", "1.0.0", deps(dep("a.base", "^1.0.0", false))),
		mf(t, "a.right", "1.0.0", deps(dep("a.base", ">=1.0.0 <1.5.0", false))),
		mf(t, "a.base", "1.2.0", ""))
	p := PlanInstall(w.u(), "a.top", false)
	wantCodes(t, p)
	if got := stepIDs(p); len(got) != 4 || got[0] != "install a.base" || got[3] != "install a.top" {
		t.Errorf("steps = %v", got)
	}
	if !slices.Equal(p.Steps[0].RequiredBy, []string{"a.left", "a.right"}) {
		t.Errorf("shared dependency requiredBy = %v", p.Steps[0].RequiredBy)
	}
	t.Run("conflicting ranges", func(t *testing.T) {
		w.offer(mf(t, "a.base", "1.7.0", ""))
		wantCodes(t, PlanInstall(w.u(), "a.top", false), "version_out_of_range:a.right")
	})
}

func TestInstallCycle(t *testing.T) {
	w := newWorld(t).offer(
		mf(t, "a.one", "1.0.0", deps(dep("a.two", "", false))),
		mf(t, "a.two", "1.0.0", deps(dep("a.three", "", false))),
		mf(t, "a.three", "1.0.0", deps(dep("a.one", "", false))))
	p := PlanInstall(w.u(), "a.one", false)
	wantCodes(t, p, "dependency_cycle:a.one")
	if c := p.Problems[0].Detail["cycle"].([]string); !slices.Equal(c, []string{"a.one", "a.three", "a.two"}) {
		t.Errorf("cycle = %v", c)
	}
	t.Run("through an optional edge too", func(t *testing.T) {
		w := newWorld(t).offer(mf(t, "a.one", "1.0.0", deps(dep("a.two", "", false))), mf(t, "a.two", "1.0.0", deps(dep("a.one", "", true))))
		wantCodes(t, PlanInstall(w.u(), "a.one", false), "dependency_cycle:a.one")
	})
	t.Run("a cycle that already exists does not block an unrelated install", func(t *testing.T) {
		w := newWorld(t).have("blocked", mf(t, "a.x", "1.0.0", deps(dep("a.y", "", false)))).have("blocked", mf(t, "a.y", "1.0.0", deps(dep("a.x", "", false)))).offer(mf(t, "a.free", "1.0.0", ""))
		wantCodes(t, PlanInstall(w.u(), "a.free", false))
	})
}

func TestInstallAlreadyInstalledAndUnknown(t *testing.T) {
	w := newWorld(t).have("opt-in", mf(t, "a.app", "1.0.0", ""))
	wantCodes(t, PlanInstall(w.u(), "a.app", false), "already_installed:a.app")
	wantCodes(t, PlanInstall(w.u(), "a.nope", false), "not_found:a.nope")
}

func TestUpdateRechecksDependents(t *testing.T) {
	base1 := mf(t, "a.base", "1.0.0", `"provides":{"apiVersion":"1.0.0","points":[{"id":"base.thing","version":"1.0.0","schema":{"type":"object"}}]}`)
	w := newWorld(t).have("default-on", base1).
		have("default-on", mf(t, "a.app", "1.0.0", deps(dep("a.base", "^1.0.0", false)))).
		have("opt-in", mf(t, "a.soft", "1.0.0", deps(dep("a.base", "^1.0.0", true))))
	t.Run("in range", func(t *testing.T) {
		p := PlanUpdate(w.u(), "a.base", mf(t, "a.base", "1.9.0", `"provides":{"apiVersion":"1.0.0","points":[{"id":"base.thing","version":"1.0.0","schema":{"type":"object"}}]}`))
		wantCodes(t, p)
		wantSteps(t, p, "update a.base")
		if !slices.Equal(p.Dependents, []string{"a.app"}) {
			t.Errorf("dependents = %v", p.Dependents)
		}
	})
	t.Run("breaks required and optional dependents", func(t *testing.T) {
		p := PlanUpdate(w.u(), "a.base", mf(t, "a.base", "2.0.0", ""))
		wantCodes(t, p, "version_out_of_range:a.app", "version_out_of_range:a.soft")
	})
	t.Run("new version needs a new dependency", func(t *testing.T) {
		w.offer(mf(t, "a.lib", "1.0.0", ""))
		p := PlanUpdate(w.u(), "a.base", mf(t, "a.base", "1.1.0", deps(dep("a.lib", "^1", false))))
		wantCodes(t, p)
		wantSteps(t, p, "install a.lib", "raise-policy a.lib", "update a.base")
	})
	t.Run("new version with unavailable dependency", func(t *testing.T) {
		p := PlanUpdate(w.u(), "a.base", mf(t, "a.base", "1.1.0", deps(dep("a.gone", "", false))))
		wantCodes(t, p, "missing_dependency:a.base")
	})
	t.Run("not installed", func(t *testing.T) {
		wantCodes(t, PlanUpdate(w.u(), "a.zzz", mf(t, "a.zzz", "1.0.0", "")), "not_installed:a.zzz")
	})
	t.Run("point removed from a version a dependent pins", func(t *testing.T) {
		w2 := newWorld(t).have("opt-in", base1).have("opt-in", mf(t, "a.app", "1.0.0", deps(`{"id":"a.base","points":{"base.thing":"^1"}}`)))
		wantCodes(t, PlanUpdate(w2.u(), "a.base", mf(t, "a.base", "1.1.0", "")), "missing_point:a.app")
	})
	t.Run("update closes a cycle", func(t *testing.T) {
		w2 := newWorld(t).have("opt-in", mf(t, "a.base", "1.0.0", "")).have("opt-in", mf(t, "a.app", "1.0.0", deps(dep("a.base", "", false))))
		wantCodes(t, PlanUpdate(w2.u(), "a.base", mf(t, "a.base", "1.1.0", deps(dep("a.app", "", false)))), "dependency_cycle:a.app")
	})
}

func TestRemoveDependentsAndCascade(t *testing.T) {
	w := newWorld(t).
		have("default-on", mf(t, "a.base", "1.0.0", "")).
		have("default-on", mf(t, "a.mid", "1.0.0", deps(dep("a.base", "", false)))).
		have("opt-in", mf(t, "a.top", "1.0.0", deps(dep("a.mid", "", false)))).
		have("opt-in", mf(t, "a.soft", "1.0.0", deps(dep("a.base", "", true)))).
		have("blocked", mf(t, "a.off", "1.0.0", deps(dep("a.base", "", false))))
	t.Run("refused without cascade", func(t *testing.T) {
		p := PlanRemove(w.u(), "a.base", "uninstall", false)
		wantCodes(t, p, "has_dependents:a.base")
		if !slices.Equal(p.Dependents, []string{"a.top", "a.mid", "a.off"}) {
			t.Errorf("dependents = %v (optional dependents never block; furthest first)", p.Dependents)
		}
		if p.Problems[0].Detail["confirm"] != ConfirmToken("a.base", p.Dependents) {
			t.Error("the problem must tell the caller which confirm token to send")
		}
	})
	t.Run("disable ignores dependents that are already blocked", func(t *testing.T) {
		p := PlanRemove(w.u(), "a.base", "disable", true)
		wantCodes(t, p)
		wantSteps(t, p, "disable a.top", "disable a.mid", "disable a.base")
		if !p.RequiresConfirmation || p.Confirm != ConfirmToken("a.base", []string{"a.top", "a.mid"}) {
			t.Errorf("confirm = %q, requires = %v", p.Confirm, p.RequiresConfirmation)
		}
	})
	t.Run("uninstall cascade removes dependents first", func(t *testing.T) {
		p := PlanRemove(w.u(), "a.base", "uninstall", true)
		wantCodes(t, p)
		wantSteps(t, p, "uninstall a.top", "uninstall a.mid", "uninstall a.off", "uninstall a.base")
	})
	t.Run("leaf has no dependents", func(t *testing.T) {
		p := PlanRemove(w.u(), "a.top", "uninstall", false)
		wantCodes(t, p)
		wantSteps(t, p, "uninstall a.top")
		if p.RequiresConfirmation {
			t.Error("no confirmation for a leaf")
		}
	})
	t.Run("optional dependents survive and their contributions go inert", func(t *testing.T) {
		w2 := newWorld(t).
			have("opt-in", mf(t, "a.owner", "1.0.0", `"provides":{"points":[{"id":"own.pt","version":"1.0.0","schema":{"type":"object"}}]}`)).
			have("opt-in", mf(t, "a.contrib", "1.0.0", deps(dep("a.owner", "", true))+`,"contributes":{"points":{"own.pt":[{"a":1}]}}`))
		p := PlanRemove(w2.u(), "a.owner", "uninstall", false)
		wantCodes(t, p)
		if !slices.Equal(p.Inert, []string{"a.contrib:own.pt"}) {
			t.Errorf("inert = %v", p.Inert)
		}
	})
	t.Run("transitive diamond dependents appear once", func(t *testing.T) {
		w2 := newWorld(t).have("opt-in", mf(t, "a.base", "1.0.0", "")).
			have("opt-in", mf(t, "a.l", "1.0.0", deps(dep("a.base", "", false)))).
			have("opt-in", mf(t, "a.r", "1.0.0", deps(dep("a.base", "", false)))).
			have("opt-in", mf(t, "a.top", "1.0.0", deps(dep("a.l", "", false), dep("a.r", "", false))))
		p := PlanRemove(w2.u(), "a.base", "uninstall", true)
		if len(p.Dependents) != 3 {
			t.Errorf("dependents = %v", p.Dependents)
		}
		if p.Steps[len(p.Steps)-1].ID != "a.base" || p.Steps[0].ID != "a.top" {
			t.Errorf("order = %v", stepIDs(p))
		}
	})
}

func TestPolicyOrdering(t *testing.T) {
	w := newWorld(t).
		have("blocked", mf(t, "a.base", "1.0.0", "")).
		have("blocked", mf(t, "a.mid", "1.0.0", deps(dep("a.base", "", false)))).
		have("blocked", mf(t, "a.top", "1.0.0", deps(dep("a.mid", "", false), dep("a.soft", "", true)))).
		have("blocked", mf(t, "a.soft", "1.0.0", ""))
	t.Run("approving over a blocked dependency is refused", func(t *testing.T) {
		wantCodes(t, PlanPolicy(w.u(), "a.top", "opt-in", false, false), "policy_conflict:a.top")
	})
	t.Run("opt-in dependent accepts opt-in dependency", func(t *testing.T) {
		w2 := newWorld(t).have("opt-in", mf(t, "a.base", "1.0.0", "")).have("blocked", mf(t, "a.top", "1.0.0", deps(dep("a.base", "", false))))
		wantCodes(t, PlanPolicy(w2.u(), "a.top", "opt-in", false, false))
	})
	t.Run("default-on over opt-in dependency is refused", func(t *testing.T) {
		w2 := newWorld(t).have("opt-in", mf(t, "a.base", "1.0.0", "")).have("blocked", mf(t, "a.top", "1.0.0", deps(dep("a.base", "", false))))
		wantCodes(t, PlanPolicy(w2.u(), "a.top", "default-on", false, false), "policy_conflict:a.top")
	})
	t.Run("required dependent needs required dependency", func(t *testing.T) {
		w2 := newWorld(t).have("default-on", mf(t, "a.base", "1.0.0", "")).have("blocked", mf(t, "a.top", "1.0.0", deps(dep("a.base", "", false))))
		wantCodes(t, PlanPolicy(w2.u(), "a.top", "required", false, false), "policy_conflict:a.top")
	})
	t.Run("raising dependencies fixes it, transitively and in order", func(t *testing.T) {
		p := PlanPolicy(w.u(), "a.top", "default-on", false, true)
		wantCodes(t, p)
		wantSteps(t, p, "raise-policy a.base", "raise-policy a.mid", "raise-policy a.top")
		if !p.RequiresConfirmation {
			t.Error("raising others needs confirmation")
		}
	})
	t.Run("optional dependencies are not raised", func(t *testing.T) {
		p := PlanPolicy(w.u(), "a.top", "opt-in", false, true)
		for _, s := range p.Steps {
			if s.ID == "a.soft" {
				t.Errorf("optional dependency raised: %v", stepIDs(p))
			}
		}
	})
	t.Run("lowering a dependency under an enabled dependent is refused", func(t *testing.T) {
		w2 := newWorld(t).have("default-on", mf(t, "a.base", "1.0.0", "")).have("default-on", mf(t, "a.top", "1.0.0", deps(dep("a.base", "", false))))
		wantCodes(t, PlanPolicy(w2.u(), "a.base", "opt-in", false, false), "policy_conflict:a.top")
	})
	t.Run("blocking goes through the dependents check", func(t *testing.T) {
		w2 := newWorld(t).have("default-on", mf(t, "a.base", "1.0.0", "")).have("default-on", mf(t, "a.top", "1.0.0", deps(dep("a.base", "", false))))
		wantCodes(t, PlanPolicy(w2.u(), "a.base", "blocked", false, false), "has_dependents:a.base")
		wantCodes(t, PlanPolicy(w2.u(), "a.base", "blocked", true, false))
	})
	t.Run("unknown extension", func(t *testing.T) {
		wantCodes(t, PlanPolicy(w.u(), "a.zzz", "opt-in", false, false), "not_installed:a.zzz")
	})
}

func TestPointsOwnerContributorAndSchema(t *testing.T) {
	owner := mf(t, "a.owner", "1.0.0", `"provides":{"apiVersion":"1.0.0","points":[{"id":"own.source","version":"1.0.0","maxContributions":2,"schema":{"type":"object","required":["id","kind"],"properties":{"id":{"type":"string"},"kind":{"enum":["logs","metrics"]}},"additionalProperties":false}}]}`)
	contrib := func(extra string) *manifest.Manifest {
		return mf(t, "a.contrib", "1.0.0", deps(dep("a.owner", "^1.0.0", false))+`,"contributes":{"points":{"own.source":`+extra+`}}`)
	}
	w := newWorld(t).have("opt-in", owner)
	t.Run("valid", func(t *testing.T) {
		wantCodes(t, PlanInstall(w.offer(contrib(`[{"id":"s","kind":"logs"}]`)).u(), "a.contrib", false))
	})
	t.Run("schema violation names the point and index", func(t *testing.T) {
		p := PlanInstall(w.offer(contrib(`[{"id":"s","kind":"logs"},{"id":"t","kind":"traces"}]`)).u(), "a.contrib", false)
		wantCodes(t, p, "invalid_contribution:a.contrib")
		if p.Problems[0].Detail["index"] != 1 || p.Problems[0].Detail["point"] != "own.source" {
			t.Errorf("detail = %v", p.Problems[0].Detail)
		}
	})
	t.Run("unknown field rejected by the owner's schema", func(t *testing.T) {
		wantCodes(t, PlanInstall(w.offer(contrib(`[{"id":"s","kind":"logs","evil":1}]`)).u(), "a.contrib", false), "invalid_contribution:a.contrib")
	})
	t.Run("too many", func(t *testing.T) {
		wantCodes(t, PlanInstall(w.offer(contrib(`[{"id":"1","kind":"logs"},{"id":"2","kind":"logs"},{"id":"3","kind":"logs"}]`)).u(), "a.contrib", false), "too_many_contributions:a.contrib")
	})
	t.Run("owner must be a declared dependency", func(t *testing.T) {
		undeclared := mf(t, "a.sneaky", "1.0.0", `"contributes":{"points":{"own.source":[{"id":"s","kind":"logs"}]}}`)
		wantCodes(t, PlanInstall(w.offer(undeclared).u(), "a.sneaky", false), "point_owner_not_dependency:a.sneaky")
	})
	t.Run("point nobody provides is inert, not an error", func(t *testing.T) {
		w2 := newWorld(t).offer(mf(t, "a.early", "1.0.0", deps(dep("a.owner", "", true))+`,"contributes":{"points":{"own.source":[{"id":"s"}]}}`))
		p := PlanInstall(w2.u(), "a.early", false)
		wantCodes(t, p)
		if !slices.Equal(p.Inert, []string{"a.early:own.source"}) {
			t.Errorf("inert = %v", p.Inert)
		}
	})
	t.Run("two owners of one point", func(t *testing.T) {
		dup := mf(t, "a.dup", "1.0.0", `"provides":{"points":[{"id":"own.source","version":"1.0.0","schema":{}}]}`)
		wantCodes(t, PlanInstall(w.offer(dup).u(), "a.dup", false), "point_conflict:a.owner")
	})
	t.Run("an extension may contribute to its own point", func(t *testing.T) {
		self := mf(t, "a.self", "1.0.0", `"provides":{"points":[{"id":"self.pt","version":"1.0.0","schema":{"type":"object","required":["n"]}}]},"contributes":{"points":{"self.pt":[{"n":1}]}}`)
		wantCodes(t, PlanInstall(newWorld(t).offer(self).u(), "a.self", false))
		bad := mf(t, "a.self", "1.0.0", `"provides":{"points":[{"id":"self.pt","version":"1.0.0","schema":{"type":"object","required":["n"]}}]},"contributes":{"points":{"self.pt":[{}]}}`)
		wantCodes(t, PlanInstall(newWorld(t).offer(bad).u(), "a.self", false), "invalid_contribution:a.self")
	})
	t.Run("owner update that tightens the schema breaks an existing contributor", func(t *testing.T) {
		w2 := newWorld(t).have("opt-in", owner).have("opt-in", contrib(`[{"id":"s","kind":"logs"}]`))
		tighter := mf(t, "a.owner", "1.1.0", `"provides":{"apiVersion":"1.1.0","points":[{"id":"own.source","version":"1.1.0","schema":{"type":"object","required":["id","kind","title"]}}]}`)
		wantCodes(t, PlanUpdate(w2.u(), "a.owner", tighter), "invalid_contribution:a.contrib")
	})
}

func TestPlanJSONAlwaysHasArrays(t *testing.T) {
	w := newWorld(t)
	for _, p := range []Plan{PlanInstall(w.u(), "a.nope", false), PlanRemove(w.u(), "a.nope", "uninstall", false), PlanUpdate(w.u(), "a.nope", mf(t, "a.nope", "1.0.0", "")), PlanPolicy(w.u(), "a.nope", "opt-in", false, false)} {
		if p.Steps == nil || p.Problems == nil || p.Dependents == nil || p.OptionalMissing == nil || p.Inert == nil {
			t.Errorf("%s has a nil slice: %+v", p.Action, p)
		}
	}
}
