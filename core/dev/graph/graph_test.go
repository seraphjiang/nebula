package graph

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestMatch(t *testing.T) {
	cases := []struct {
		pat, path string
		want      bool
	}{
		{"a/b.go", "a/b.go", true},
		{"a/b.go", "a/c.go", false},
		{"a/*.go", "a/b.go", true},
		{"a/*.go", "a/b/c.go", false},
		{"a/**", "a/b/c/d.go", true},
		{"a/**", "a", true},
		{"a/**/c.go", "a/c.go", true},
		{"a/**/c.go", "a/x/y/c.go", true},
		{"a/**/c.go", "a/x/y/d.go", false},
		{"**/*_test.go", "core/server/x_test.go", true},
		{"**/*_test.go", "x_test.go", true},
		{"**/*_test.go", "core/server/x.go", false},
		{"extensions/*/nebula.json", "extensions/hello-ext/nebula.json", true},
		{"extensions/*/nebula.json", "extensions/a/b/nebula.json", false},
		{"a?c", "abc", true},
		{"a?c", "ac", false},
		{"*.md", "README.md", true},
		{"*.md", "docs/x.md", false},
		{"**", "anything/at/all", true},
	}
	for _, c := range cases {
		if got := Match(c.pat, c.path); got != c.want {
			t.Errorf("Match(%q, %q) = %v, want %v", c.pat, c.path, got, c.want)
		}
	}
}

func TestNewValidates(t *testing.T) {
	if _, err := New(".", []Target{{ID: "a"}, {ID: "a"}}, nil); err == nil {
		t.Error("duplicate id accepted")
	}
	if _, err := New(".", []Target{{ID: "a", Deps: []string{"zzz"}}}, nil); err == nil {
		t.Error("unknown dependency accepted")
	}
	_, err := New(".", []Target{{ID: "a", Deps: []string{"b"}}, {ID: "b", Deps: []string{"c"}}, {ID: "c", Deps: []string{"a"}}}, nil)
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Errorf("cycle accepted: %v", err)
	}
	if _, err := New(".", []Target{{ID: ""}}, nil); err == nil {
		t.Error("empty id accepted")
	}
}

func TestOrderPutsDependenciesFirst(t *testing.T) {
	g, err := New(".", []Target{{ID: "app", Deps: []string{"lib", "ui"}}, {ID: "ui", Deps: []string{"lib"}}, {ID: "lib"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pos := map[string]int{}
	for i, id := range g.Order() {
		pos[id] = i
	}
	if !(pos["lib"] < pos["ui"] && pos["ui"] < pos["app"]) {
		t.Errorf("order %v", g.Order())
	}
}

// ---- change impact on the real repository layout ----

func repoRoot(t *testing.T) string {
	t.Helper()
	_, f, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(f), "..", "..", "..")
}

func TestImpactTable(t *testing.T) {
	g, err := Default(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	const hello = "ext:hello-ext:"
	cases := []struct {
		name    string
		changed string
		direct  []string
		must    []string // affected must include
		mustNot []string // affected must not include
	}{
		{"go server code", "core/server/httpapi/server.go", []string{"server"}, []string{"server"}, []string{"shell", hello + "web", "sdk"}},
		{"go test file", "core/server/httpapi/server_test.go", nil, nil, []string{"server"}},
		{"openapi is embedded in the server", "api/openapi.yaml", []string{"contract", "server"}, []string{"server", "contract"}, []string{hello + "web", "shell"}},
		{"manifest schema", "schema/extension.manifest.schema.json", []string{"contract", "server"}, []string{"server"}, nil},
		{"sdk source", "packages/sdk/src/index.ts", []string{"contract", "sdk"}, []string{"sdk", "ui", "shell", hello + "types"}, []string{hello + "web", hello + "wasm", "server"}},
		{"ui source", "packages/ui/src/button.tsx", []string{"ui"}, []string{"ui", "shell", hello + "types"}, []string{"sdk", hello + "web"}},
		{"shell source", "shell/app.ts", []string{"shell"}, []string{"shell"}, []string{"ui", "server", hello + "web"}},
		{"extension web code", "extensions/hello-ext/web/src/index.ts", []string{hello + "types", hello + "web"}, []string{hello + "web"}, []string{"server", "shell", hello + "wasm"}},
		{"extension server code", "extensions/hello-ext/server/main.go", []string{hello + "wasm"}, []string{hello + "wasm"}, []string{hello + "web", "server"}},
		{"extension manifest", "extensions/hello-ext/nebula.json", []string{"contract", hello + "manifest"}, []string{hello + "manifest"}, []string{hello + "web", "server"}},
		{"supervisor code", "core/dev/graph/graph.go", []string{"supervisor"}, []string{"supervisor"}, []string{"server", "shell"}},
		{"docs", "docs/PLAN.md", nil, nil, []string{"server", "shell"}},
		{"contract test file reruns the contract check only", "tests/contract/check.mjs", []string{"contract"}, []string{"contract"}, []string{"server", "shell"}},
		{"other test files", "tests/e2e/login.spec.ts", nil, nil, []string{"server", "contract"}},
	}
	for _, c := range cases {
		cl := g.Classify([]string{c.changed})
		if len(cl.Unmatched) != 0 {
			t.Errorf("%s: unmatched %v", c.name, cl.Unmatched)
		}
		if !slices.Equal(sorted(cl.Direct), sorted(c.direct)) {
			t.Errorf("%s: direct = %v, want %v", c.name, cl.Direct, c.direct)
		}
		for _, id := range c.must {
			if !slices.Contains(cl.Affected, id) {
				t.Errorf("%s: %s not affected (got %v)", c.name, id, cl.Affected)
			}
		}
		for _, id := range c.mustNot {
			if slices.Contains(cl.Affected, id) {
				t.Errorf("%s: %s must not be rebuilt (got %v)", c.name, id, cl.Affected)
			}
		}
	}
}

func sorted(s []string) []string { c := append([]string(nil), s...); slices.Sort(c); return c }

func TestUnknownFilesAreReported(t *testing.T) {
	g, _ := Default(repoRoot(t))
	cl := g.Classify([]string{"brand/new/dir/file.txt", "docs/x.md"})
	if !reflect.DeepEqual(cl.Unmatched, []string{"brand/new/dir/file.txt"}) || !reflect.DeepEqual(cl.Ignored, []string{"docs/x.md"}) {
		t.Errorf("%+v", cl)
	}
}

// Every file in the repository must be claimed by a target or by an ignore rule. This fails when someone adds a
// directory the dev server would silently not watch.
func TestEveryFileInTheRepoIsAccountedFor(t *testing.T) {
	root := repoRoot(t)
	g, err := Default(root)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] && p != root {
				return filepath.SkipDir
			}
			return nil
		}
		if skipDirs[d.Name()] { // e.g. the .git file of a linked worktree
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if len(files) < 20 {
		t.Fatalf("walked only %d files, wrong root?", len(files))
	}
	cl := g.Classify(files)
	if len(cl.Unmatched) > 0 {
		t.Errorf("files no target or ignore rule claims (add them to core/dev/graph/default.go):\n  %s", strings.Join(cl.Unmatched, "\n  "))
	}
}

// ---- hashing, staleness and early cutoff on a scratch tree ----

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func scratch(t *testing.T) (string, *Graph) {
	t.Helper()
	root := t.TempDir()
	write(t, root, "lib/a.txt", "lib v1")
	write(t, root, "lib/skip_test.txt", "ignored by negation")
	write(t, root, "app/main.txt", "app v1")
	write(t, root, "unrelated/x.txt", "x")
	g, err := New(root, []Target{
		{ID: "lib", Action: "build-lib", Inputs: []string{"lib/**", "!lib/*_test.txt"}},
		{ID: "app", Action: "build-app", Deps: []string{"lib"}, Inputs: []string{"app/**"}},
		{ID: "other", Action: "build-other", Inputs: []string{"unrelated/**"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return root, g
}

// builder records what ran; outputs maps a target to the output hash it "produces".
type builder struct {
	ran     []string
	outputs map[string]string
	fail    map[string]bool
}

func (b *builder) build(t *Target) (string, error) {
	b.ran = append(b.ran, t.ID)
	if b.fail[t.ID] {
		return "", errors.New("boom")
	}
	if o, ok := b.outputs[t.ID]; ok {
		return o, nil
	}
	return "out-of-" + t.ID, nil
}

func TestFirstRunBuildsEverythingInOrderThenNothing(t *testing.T) {
	_, g := scratch(t)
	st, b := NewState(), &builder{}
	res, err := g.Run(st, b.build)
	if err != nil || !res.OK() {
		t.Fatalf("%v %+v", err, res)
	}
	if len(b.ran) != 3 || slices.Index(b.ran, "lib") > slices.Index(b.ran, "app") {
		t.Errorf("ran %v", b.ran)
	}
	b.ran = nil
	res, _ = g.Run(st, b.build)
	if len(b.ran) != 0 || len(res.Fresh) != 3 {
		t.Errorf("second run rebuilt %v", b.ran)
	}
}

func TestOnlyWhatChangedRebuilds(t *testing.T) {
	root, g := scratch(t)
	st, b := NewState(), &builder{}
	g.Run(st, b.build)

	b.ran = nil
	write(t, root, "unrelated/x.txt", "changed")
	g.Run(st, b.build)
	if !slices.Equal(b.ran, []string{"other"}) {
		t.Errorf("unrelated change ran %v", b.ran)
	}

	b.ran = nil
	write(t, root, "app/main.txt", "app v2")
	g.Run(st, b.build)
	if !slices.Equal(b.ran, []string{"app"}) {
		t.Errorf("app change ran %v (lib must not rebuild)", b.ran)
	}

	b.ran = nil
	write(t, root, "lib/skip_test.txt", "excluded file changed")
	g.Run(st, b.build)
	if len(b.ran) != 0 {
		t.Errorf("an excluded file triggered %v", b.ran)
	}

	b.ran = nil
	write(t, root, "lib/new.txt", "a brand new input file")
	g.Run(st, b.build)
	if !slices.Contains(b.ran, "lib") {
		t.Errorf("a new matching file did not rebuild lib: %v", b.ran)
	}
}

func TestDependencyChangeRebuildsDependents(t *testing.T) {
	root, g := scratch(t)
	st := NewState()
	b := &builder{outputs: map[string]string{"lib": "v1"}}
	g.Run(st, b.build)
	b.ran = nil
	b.outputs["lib"] = "v2" // the rebuilt lib really produces something different
	write(t, root, "lib/a.txt", "lib v2")
	g.Run(st, b.build)
	if !slices.Equal(b.ran, []string{"lib", "app"}) {
		t.Errorf("ran %v, want lib then app", b.ran)
	}
}

func TestEarlyCutoffWhenOutputIsIdentical(t *testing.T) {
	root, g := scratch(t)
	st := NewState()
	b := &builder{outputs: map[string]string{"lib": "same"}}
	g.Run(st, b.build)
	b.ran = nil
	write(t, root, "lib/a.txt", "a comment-only edit") // input changed, output will be identical
	res, _ := g.Run(st, b.build)
	if !slices.Equal(b.ran, []string{"lib"}) {
		t.Errorf("ran %v: app must not rebuild when lib's output did not change", b.ran)
	}
	if !slices.Contains(res.Fresh, "app") {
		t.Errorf("app should be fresh: %+v", res)
	}
}

func TestFailureKeepsLastGoodStateAndBlocksDependents(t *testing.T) {
	root, g := scratch(t)
	st := NewState()
	b := &builder{}
	g.Run(st, b.build)
	goodLib := st.Inputs["lib"]

	b.ran = nil
	b.fail = map[string]bool{"lib": true}
	write(t, root, "lib/a.txt", "broken edit")
	write(t, root, "unrelated/x.txt", "independent change")
	res, _ := g.Run(st, b.build)
	if res.OK() || res.Failed["lib"] == nil {
		t.Fatalf("failure not reported: %+v", res)
	}
	if res.Skipped["app"] != "lib" {
		t.Errorf("app should be blocked by lib: %+v", res.Skipped)
	}
	if !slices.Contains(b.ran, "other") {
		t.Errorf("an independent target must still run: %v", b.ran)
	}
	if st.Inputs["lib"] != goodLib {
		t.Error("a failed build overwrote the last good state")
	}
	// fixed, and the rebuilt lib produces the same output as the last good one: app is still valid (early cutoff)
	b.ran, b.fail = nil, nil
	g.Run(st, b.build)
	if !slices.Equal(b.ran, []string{"lib"}) {
		t.Errorf("recovery with identical output ran %v, want only lib", b.ran)
	}
	// had the fix changed lib's output, app must follow
	write(t, root, "lib/a.txt", "a real change")
	b.ran = nil
	b.outputs = map[string]string{"lib": "different"}
	g.Run(st, b.build)
	if !slices.Equal(b.ran, []string{"lib", "app"}) {
		t.Errorf("changed output ran %v, want lib then app", b.ran)
	}
}

func TestHashSensitivity(t *testing.T) {
	root, g := scratch(t)
	st := NewState()
	h1, _ := g.InputHash("lib", st)
	h2, _ := g.InputHash("lib", st)
	if h1 != h2 {
		t.Error("hash is not deterministic")
	}
	write(t, root, "unrelated/x.txt", "other")
	if h3, _ := g.InputHash("lib", st); h3 != h1 {
		t.Error("an unrelated file changed the hash")
	}
	write(t, root, "lib/a.txt", "different")
	if h4, _ := g.InputHash("lib", st); h4 == h1 {
		t.Error("a content change did not change the hash")
	}
	// the same content under a different file name is a different input
	write(t, root, "lib/a.txt", "lib v1")
	if err := os.Rename(filepath.Join(root, "lib/a.txt"), filepath.Join(root, "lib/renamed.txt")); err != nil {
		t.Fatal(err)
	}
	if h5, _ := g.InputHash("lib", st); h5 == h1 {
		t.Error("renaming an input file did not change the hash")
	}
	// the action definition is part of the hash
	g2, _ := New(root, []Target{{ID: "lib", Action: "other-action", Inputs: []string{"lib/**", "!lib/*_test.txt"}}}, nil)
	write(t, root, "lib/a.txt", "lib v1")
	_ = os.Remove(filepath.Join(root, "lib/renamed.txt"))
	hOld, _ := g.InputHash("lib", st)
	hNew, _ := g2.InputHash("lib", st)
	if hOld == hNew {
		t.Error("changing the action did not change the hash")
	}
}

func TestSkipDirsAreNeverHashed(t *testing.T) {
	root := t.TempDir()
	write(t, root, "src/a.txt", "a")
	g, _ := New(root, []Target{{ID: "t", Inputs: []string{"**"}}}, nil)
	h1, _ := g.InputHash("t", NewState())
	write(t, root, "node_modules/pkg/index.js", "huge")
	write(t, root, ".git/HEAD", "ref")
	write(t, root, "dist/out.js", "built")
	h2, _ := g.InputHash("t", NewState())
	if h1 != h2 {
		t.Error("node_modules, .git or dist influenced the hash")
	}
}

func TestRunSubsetOnlyTouchesTheSubset(t *testing.T) {
	root, g := scratch(t)
	st, b := NewState(), &builder{}
	g.Run(st, b.build)
	write(t, root, "lib/a.txt", "lib v2")
	write(t, root, "unrelated/x.txt", "x v2")
	b.ran = nil
	// only "other" is in the subset: lib's change must not be noticed (it was not hashed), app untouched
	res, _ := g.RunSubset(st, map[string]bool{"other": true}, b.build)
	if !slices.Equal(b.ran, []string{"other"}) || len(res.Fresh) != 0 {
		t.Errorf("ran %v fresh %v", b.ran, res.Fresh)
	}
	b.ran = nil
	b.outputs = map[string]string{"lib": "lib-changed"} // lib's output really differs, so app must follow
	g.RunSubset(st, map[string]bool{"lib": true, "app": true}, b.build)
	if !slices.Equal(b.ran, []string{"lib", "app"}) {
		t.Errorf("ran %v", b.ran)
	}
}
