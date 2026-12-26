package graph

import "fmt"

// BuildFunc runs one target and returns a hash of what it produced ("" for checks).
type BuildFunc func(t *Target) (outputHash string, err error)

type Result struct {
	Ran     []string
	Fresh   []string          // up to date, nothing to do
	Failed  map[string]error  // targets that ran and failed
	Skipped map[string]string // target -> failed or skipped dependency that blocked it
}

func (r Result) OK() bool { return len(r.Failed) == 0 }

// Run brings every stale target up to date, dependencies first. A target whose inputs (including dependency
// results) hash the same as its last successful run is skipped. When a dependency is rebuilt but produces
// identical output, its dependents see no change and are skipped too. A failed target leaves its previous
// recorded state untouched, so the last good build stays valid; its dependents are skipped, while independent
// targets still run.
func (g *Graph) Run(st *State, build BuildFunc) (Result, error) { return g.RunSubset(st, nil, build) }

// RunSubset is Run restricted to the given targets (nil means all). Targets outside the subset are not even hashed,
// which keeps a one-file change from re-reading the whole repository. Their recorded state is assumed current.
func (g *Graph) RunSubset(st *State, only map[string]bool, build BuildFunc) (Result, error) {
	res := Result{Failed: map[string]error{}, Skipped: map[string]string{}}
	blocked := map[string]string{}
	memo := map[string]string{}
	for _, id := range g.order {
		if only != nil && !only[id] {
			continue
		}
		t := g.targets[id]
		var by string
		for _, d := range t.Deps {
			if _, bad := res.Failed[d]; bad {
				by = d
			} else if _, bad := blocked[d]; bad {
				by = d
			}
		}
		if by != "" {
			blocked[id] = by
			res.Skipped[id] = by
			continue
		}
		// hashes of dependencies may have changed after they were rebuilt, so never reuse a stale memo
		for k := range memo {
			delete(memo, k)
		}
		h, err := g.hash(id, st, memo)
		if err != nil {
			return res, fmt.Errorf("hashing %s: %w", id, err)
		}
		if st.Inputs[id] == h {
			res.Fresh = append(res.Fresh, id)
			continue
		}
		out, err := build(t)
		if err != nil {
			res.Failed[id] = err
			continue
		}
		st.Record(id, h, out)
		res.Ran = append(res.Ran, id)
	}
	return res, nil
}
