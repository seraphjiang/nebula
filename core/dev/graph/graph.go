// Package graph is the build graph behind `nebula dev`. Targets declare their inputs; a changed file selects the
// targets it feeds and everything downstream. Input hashes decide what is actually stale, and an unchanged output
// stops the chain (early cutoff), so the minimum is rebuilt.
package graph

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Kind separates things that produce artifacts from checks that only report.
type Kind string

const (
	Build Kind = "build"
	Check Kind = "check"
)

// Target is one unit of work.
type Target struct {
	ID string
	// Inputs are globs relative to the root. A pattern starting with "!" excludes files matched by earlier patterns.
	Inputs  []string
	Deps    []string // targets that must be up to date first; their results feed this target's hash
	Outputs []string // paths relative to the root, for assembly and parity checks
	Kind    Kind
	// Action names what the supervisor runs (for example "go-build", "esbuild-ext"). It is part of the hash.
	Action string
	Args   []string
	// Reaction tells the supervisor what to do in the running app after a successful build
	// (for example "restart-server", "reload-shell", "hot-swap-extension", "refresh-boot").
	Reaction string
}

// Ignore are paths that never trigger work (docs, tests, lock files). They are matched before targets.
type Graph struct {
	root       string
	targets    map[string]*Target
	order      []string // topological: dependencies first
	dependents map[string][]string
	ignore     []string
}

// Skipped directories are never walked or hashed.
var skipDirs = map[string]bool{".git": true, "node_modules": true, "dist": true, "bin": true, ".nebula": true}

// SkipDir reports whether a directory name is never watched, walked or hashed.
func SkipDir(name string) bool { return skipDirs[name] }

func New(root string, targets []Target, ignore []string) (*Graph, error) {
	g := &Graph{root: root, targets: map[string]*Target{}, dependents: map[string][]string{}, ignore: ignore}
	for i := range targets {
		t := targets[i]
		if t.ID == "" {
			return nil, fmt.Errorf("target without id")
		}
		if _, dup := g.targets[t.ID]; dup {
			return nil, fmt.Errorf("duplicate target %q", t.ID)
		}
		if t.Kind == "" {
			t.Kind = Build
		}
		g.targets[t.ID] = &t
	}
	for _, t := range g.targets {
		for _, d := range t.Deps {
			if _, ok := g.targets[d]; !ok {
				return nil, fmt.Errorf("target %q depends on unknown target %q", t.ID, d)
			}
			g.dependents[d] = append(g.dependents[d], t.ID)
		}
	}
	ids := make([]string, 0, len(g.targets))
	for id := range g.targets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	state := map[string]int{} // 1 visiting, 2 done
	var visit func(id string, trail []string) error
	visit = func(id string, trail []string) error {
		switch state[id] {
		case 1:
			return fmt.Errorf("dependency cycle: %s", strings.Join(append(trail, id), " -> "))
		case 2:
			return nil
		}
		state[id] = 1
		deps := append([]string(nil), g.targets[id].Deps...)
		sort.Strings(deps)
		for _, d := range deps {
			if err := visit(d, append(trail, id)); err != nil {
				return err
			}
		}
		state[id] = 2
		g.order = append(g.order, id)
		return nil
	}
	for _, id := range ids {
		if err := visit(id, nil); err != nil {
			return nil, err
		}
	}
	for d := range g.dependents {
		sort.Strings(g.dependents[d])
	}
	return g, nil
}

func (g *Graph) Target(id string) (*Target, bool) { t, ok := g.targets[id]; return t, ok }

// Order returns all target ids, dependencies first.
func (g *Graph) Order() []string { return append([]string(nil), g.order...) }

func norm(p string) string { return strings.TrimPrefix(filepath.ToSlash(filepath.Clean(p)), "./") }

func (g *Graph) ignored(path string) bool {
	for _, p := range g.ignore {
		if Match(p, path) {
			return true
		}
	}
	return false
}

func (t *Target) matches(path string) bool {
	hit := false
	for _, p := range t.Inputs {
		if strings.HasPrefix(p, "!") {
			if hit && Match(p[1:], path) {
				hit = false
			}
		} else if Match(p, path) {
			hit = true
		}
	}
	return hit
}

// Classification says what a set of changed files means.
type Classification struct {
	Direct    []string // targets whose own inputs changed
	Affected  []string // Direct plus everything downstream, dependencies first
	Ignored   []string // files that are known to need no work
	Unmatched []string // files no target and no ignore rule claims: the supervisor should be conservative and say so
}

// Classify maps changed files (relative paths) to the targets they affect.
func (g *Graph) Classify(changed []string) Classification {
	var c Classification
	direct := map[string]bool{}
	for _, raw := range changed {
		p := norm(raw)
		hit := false
		for id, t := range g.targets {
			if t.matches(p) {
				direct[id] = true
				hit = true
			}
		}
		switch {
		case hit:
		case g.ignored(p):
			c.Ignored = append(c.Ignored, p)
		default:
			c.Unmatched = append(c.Unmatched, p)
		}
	}
	affected := map[string]bool{}
	var down func(id string)
	down = func(id string) {
		if affected[id] {
			return
		}
		affected[id] = true
		for _, d := range g.dependents[id] {
			down(d)
		}
	}
	for id := range direct {
		down(id)
	}
	for _, id := range g.order {
		if direct[id] {
			c.Direct = append(c.Direct, id)
		}
		if affected[id] {
			c.Affected = append(c.Affected, id)
		}
	}
	sort.Strings(c.Ignored)
	sort.Strings(c.Unmatched)
	return c
}

// Files lists the files a target reads, sorted.
func (g *Graph) Files(id string) ([]string, error) {
	t, ok := g.targets[id]
	if !ok {
		return nil, fmt.Errorf("unknown target %q", id)
	}
	seen := map[string]bool{}
	for _, p := range t.Inputs {
		if strings.HasPrefix(p, "!") {
			continue
		}
		start := filepath.Join(g.root, filepath.FromSlash(staticDir(p)))
		err := filepath.WalkDir(start, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				if skipDirs[d.Name()] && path != start {
					return filepath.SkipDir
				}
				return nil
			}
			rel, _ := filepath.Rel(g.root, path)
			rel = filepath.ToSlash(rel)
			if t.matches(rel) {
				seen[rel] = true
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	out := make([]string, 0, len(seen))
	for f := range seen {
		out = append(out, f)
	}
	sort.Strings(out)
	return out, nil
}

// State remembers what was last built: the hash of each target's inputs and of its outputs.
type State struct {
	Inputs  map[string]string
	Outputs map[string]string
}

func NewState() *State { return &State{Inputs: map[string]string{}, Outputs: map[string]string{}} }

// Record notes a successful build. outputHash may be empty for checks.
func (s *State) Record(id, inputHash, outputHash string) {
	s.Inputs[id], s.Outputs[id] = inputHash, outputHash
}

// InputHash hashes a target's definition, its input files and its dependencies' results.
// A dependency contributes its recorded output hash when there is one (early cutoff), else its own input hash.
func (g *Graph) InputHash(id string, st *State) (string, error) {
	return g.hash(id, st, map[string]string{})
}

func (g *Graph) hash(id string, st *State, memo map[string]string) (string, error) {
	if h, ok := memo[id]; ok {
		return h, nil
	}
	t := g.targets[id]
	h := sha256.New()
	fmt.Fprintf(h, "id=%s\nkind=%s\naction=%s\nargs=%q\n", t.ID, t.Kind, t.Action, t.Args)
	files, err := g.Files(id)
	if err != nil {
		return "", err
	}
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(g.root, filepath.FromSlash(f)))
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256(b)
		fmt.Fprintf(h, "file=%s %x\n", f, sum)
	}
	deps := append([]string(nil), t.Deps...)
	sort.Strings(deps)
	for _, d := range deps {
		var dh string
		if out := st.Outputs[d]; out != "" && st.Inputs[d] != "" {
			dhIn, err := g.hash(d, st, memo)
			if err != nil {
				return "", err
			}
			if dhIn == st.Inputs[d] { // dep unchanged since it was built: its recorded output is what we depend on
				dh = "out:" + out
			}
		}
		if dh == "" {
			dhIn, err := g.hash(d, st, memo)
			if err != nil {
				return "", err
			}
			dh = "in:" + dhIn
		}
		fmt.Fprintf(h, "dep=%s %s\n", d, dh)
	}
	r := hex.EncodeToString(h.Sum(nil))
	memo[id] = r
	return r, nil
}

// Stale returns the targets that need to run, dependencies first.
func (g *Graph) Stale(st *State) ([]string, error) {
	var out []string
	memo := map[string]string{}
	for _, id := range g.order {
		h, err := g.hash(id, st, memo)
		if err != nil {
			return nil, err
		}
		if st.Inputs[id] != h {
			out = append(out, id)
		}
	}
	return out, nil
}
