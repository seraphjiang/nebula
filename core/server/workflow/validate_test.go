package workflow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func examples(t *testing.T) map[string]map[string]any {
	t.Helper()
	files, _ := filepath.Glob("../../../docs/examples/workflows/*.json")
	if len(files) != 5 {
		t.Fatalf("want 5 examples, found %d", len(files))
	}
	out := map[string]map[string]any{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(f)] = m
	}
	return out
}

func clone(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var o map[string]any
	_ = json.Unmarshal(b, &o)
	return o
}

func codes(m map[string]any) []string {
	b, _ := json.Marshal(m)
	ps, _ := Validate(b, ValidateOptions{})
	var out []string
	for _, p := range ps {
		if !slices.Contains(out, p.Code) {
			out = append(out, p.Code)
		}
	}
	return out
}

func TestExamplesAreValid(t *testing.T) {
	for f, m := range examples(t) {
		if c := codes(m); len(c) > 0 {
			b, _ := json.Marshal(m)
			ps, _ := Validate(b, ValidateOptions{})
			t.Errorf("%s: %v", f, ps)
		}
	}
}

// the same mutations as tests/unit/workflow-schema.test.mjs: each rule code can be provoked
func TestEveryRuleCodeCanBeProvoked(t *testing.T) {
	ex := examples(t)
	A := func() map[string]any { return clone(ex["refresh-dashboard-from-promql.json"]) }
	B := func() map[string]any { return clone(ex["fanout-merge-write.json"]) }
	L := func() map[string]any { return clone(ex["loop-services-decision.json"]) }
	steps := func(w map[string]any) []any { return w["steps"].([]any) }
	step := func(w map[string]any, i int) map[string]any { return steps(w)[i].(map[string]any) }
	run := func(w map[string]any) map[string]any { return w["run"].(map[string]any) }
	cases := map[string]func() map[string]any{
		"WF001": func() map[string]any { w := A(); delete(w, "run"); return w },
		"WF002": func() map[string]any { w := A(); w["stpes"] = 1; return w },
		"WF003": func() map[string]any { w := A(); w["format"] = 2; return w },
		"WF004": func() map[string]any { w := A(); w["id"] = "Bad Id"; return w },
		"WF005": func() map[string]any { w := A(); w["title"] = ""; return w },
		"WF006": func() map[string]any { w := A(); step(w, 1)["id"] = step(w, 0)["id"]; return w },
		"WF007": func() map[string]any { w := A(); step(w, 0)["type"] = "shell"; return w },
		"WF008": func() map[string]any {
			w := A()
			s := step(w, 0)
			s["query"] = s["query"].(string) + "${params.nope}"
			return w
		},
		"WF009": func() map[string]any { w := L(); step(w, 0)["maxIterations"] = 100000; return w },
		"WF010": func() map[string]any { w := B(); s := step(w, 0); s["branches"] = s["branches"].([]any)[:1]; return w },
		"WF011": func() map[string]any { w := A(); step(w, 0)["retry"].(map[string]any)["attempts"] = 50; return w },
		"WF012": func() map[string]any { w := A(); step(w, 0)["timeoutMs"] = 999999; return w },
		"WF013": func() map[string]any {
			w := A()
			var s any = map[string]any{"id": "leaf", "type": "wait", "durationMs": 100}
			for i := 0; i < 7; i++ {
				s = map[string]any{"id": "n" + string(rune('a'+i)), "type": "sequence", "steps": []any{s}}
			}
			w["steps"] = []any{s}
			return w
		},
		"WF014": func() map[string]any {
			w := A()
			var top []any
			for j := 0; j < 4; j++ {
				var in []any
				for i := 0; i < 99; i++ {
					in = append(in, map[string]any{"id": "s" + string(rune('a'+j)) + "-" + strings.Repeat("x", i%7) + string(rune('a'+i/7)) + string(rune('a'+i%7)), "type": "wait", "durationMs": 100})
				}
				top = append(top, map[string]any{"id": "g" + string(rune('a'+j)), "type": "sequence", "steps": in})
			}
			w["steps"] = top
			return w
		},
		"WF015": func() map[string]any { w := A(); run(w)["as"] = map[string]any{"kind": "user"}; return w },
		"WF016": func() map[string]any { w := A(); run(w)["as"] = map[string]any{"kind": "service"}; return w },
		"WF017": func() map[string]any { w := A(); step(w, 1)["args"] = map[string]any{"apiKey": "x"}; return w },
		"WF018": func() map[string]any { w := A(); delete(step(w, 2), "key"); return w },
		"WF019": func() map[string]any { w := A(); step(w, 0)["query"] = "up # http://127.0.0.1:9090"; return w },
		"WF020": func() map[string]any {
			w := A()
			s := step(w, 0)
			s["query"] = s["query"].(string) + "${nosuchvar}"
			return w
		},
		"WF021": func() map[string]any {
			w := A()
			s := step(w, 0)
			s["query"] = s["query"].(string) + "${steps.refresh.output}"
			return w
		},
		"WF023": func() map[string]any { w := A(); run(w)["mode"] = "sync"; run(w)["maxRuntimeMs"] = 600000; return w },
		"WF024": func() map[string]any { w := A(); run(w)["memoryMb"] = 99999; return w },
		"WF025": func() map[string]any {
			w := B()
			w["triggers"] = []any{map[string]any{"type": "mcp", "approval": "never"}}
			return w
		},
		"WF026": func() map[string]any {
			w := A()
			tr := w["triggers"].([]any)
			w["triggers"] = append(tr, tr[0])
			return w
		},
	}
	for code, mk := range cases {
		if got := codes(mk()); !slices.Contains(got, code) {
			t.Errorf("%s not raised, got %v", code, got)
		}
	}
}

func TestCreatorNeedsDelegationAndSecretsAreRefused(t *testing.T) {
	ex := examples(t)
	w := clone(ex["refresh-dashboard-from-promql.json"])
	w["run"].(map[string]any)["as"] = map[string]any{"kind": "creator", "delegation": "dlg-nightly"}
	if c := codes(w); len(c) > 0 {
		t.Fatalf("creator with a delegation reference must pass: %v", c)
	}
	w["run"].(map[string]any)["as"] = map[string]any{"kind": "creator"}
	if !slices.Contains(codes(w), "WF016") {
		t.Fatal("creator without delegation must be WF016")
	}
	v := clone(ex["refresh-dashboard-from-promql.json"])
	v["params"] = map[string]any{"apiToken": map[string]any{"type": "string"}}
	if !slices.Contains(codes(v), "WF017") {
		t.Fatal("a credential named parameter must be refused")
	}
	// a secret value is never echoed in the message
	u := clone(ex["refresh-dashboard-from-promql.json"])
	u["description"] = "use Bearer abcdefgh12345678 here"
	b, _ := json.Marshal(u)
	ps, _ := Validate(b, ValidateOptions{})
	for _, p := range ps {
		if strings.Contains(p.Message, "abcdefgh") {
			t.Fatalf("problem echoes the value: %v", p)
		}
	}
}

func TestQueryTextCannotUseStepOutputs(t *testing.T) {
	w := clone(examples(t)["fanout-merge-write.json"])
	b, _ := json.Marshal(w)
	if ps, _ := Validate(b, ValidateOptions{}); len(ps) != 0 {
		t.Fatal(ps)
	}
	// a second query after the merge that splices a step output into its text
	steps := w["steps"].([]any)
	steps = append(steps, map[string]any{"id": "q3", "type": "query", "datasource": "logs-main", "language": "ppl", "query": "source = x | where a = '${steps.save.rowsWritten}'"})
	w["steps"] = steps
	if !slices.Contains(codes(w), "WF020") {
		t.Fatal("a query must not splice step output")
	}
}

func TestCallCycleAndDepth(t *testing.T) {
	mk := func(id, child string) *Definition {
		return &Definition{ID: id, Steps: []Step{{ID: "c", Type: "workflow.call", Workflow: child}}}
	}
	defs := map[string]*Definition{"a": mk("a", "b"), "b": mk("b", "c"), "c": mk("c", "d"), "d": mk("d", "e"), "e": {ID: "e"}}
	c := &collector{seen: map[string]bool{}}
	checkCalls(defs["a"], func(id string) (*Definition, bool) { d, ok := defs[id]; return d, ok }, c)
	if len(c.out) != 1 || c.out[0].Code != "WF022" {
		t.Fatalf("depth: %v", c.out)
	}
	defs["e"] = mk("e", "a")
	c = &collector{seen: map[string]bool{}}
	checkCalls(defs["a"], func(id string) (*Definition, bool) { d, ok := defs[id]; return d, ok }, c)
	if len(c.out) != 1 {
		t.Fatalf("cycle: %v", c.out)
	}
}
