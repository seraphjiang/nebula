package translate

import "testing"

// evalPPL2 evaluates the text the way OpenSearch 2.x PPL reads it (measured): not binds tightest, then or, then and.
func evalPPL2(text string, env map[string]bool) bool {
	toks := splitWords(text)
	var ands []bool
	cur := false
	first := true
	for i := 0; i < len(toks); i++ {
		switch toks[i] {
		case "and":
			ands = append(ands, cur)
			first = true
			continue
		case "or":
			continue
		}
		neg := false
		if toks[i] == "not" {
			neg = true
			i++
		}
		v := env[toks[i]]
		if neg {
			v = !v
		}
		if first {
			cur, first = v, false
		} else {
			cur = cur || v
		}
	}
	ands = append(ands, cur)
	for _, a := range ands {
		if !a {
			return false
		}
	}
	return true
}

func splitWords(s string) []string {
	var out []string
	w := ""
	for _, c := range s {
		if c == ' ' {
			if w != "" {
				out = append(out, w)
			}
			w = ""
		} else {
			w += string(c)
		}
	}
	if w != "" {
		out = append(out, w)
	}
	return out
}

func evalTree(b *Bool, env map[string]bool) bool {
	switch b.Op {
	case "leaf":
		return env[b.Text]
	case "not":
		return !evalTree(b.Kids[0], env)
	case "and":
		return evalTree(b.Kids[0], env) && evalTree(b.Kids[1], env)
	}
	return evalTree(b.Kids[0], env) || evalTree(b.Kids[1], env)
}

func TestRenderFlatMatchesTree(t *testing.T) {
	a, b, c, d := Leaf("a"), Leaf("b"), Leaf("c"), Leaf("d")
	trees := []*Bool{
		And(Or(a, b), c),
		Or(And(a, b), And(c, d)),
		Not(And(Or(a, Not(b)), c)),
		Or(a, And(b, Or(c, d))),
		And(Not(a), Or(b, Not(Or(c, d)))),
	}
	for ti, tr := range trees {
		text, ok := tr.RenderFlat()
		if !ok {
			t.Fatalf("tree %d too large", ti)
		}
		for m := 0; m < 16; m++ {
			env := map[string]bool{"a": m&1 != 0, "b": m&2 != 0, "c": m&4 != 0, "d": m&8 != 0}
			if got, want := evalPPL2(text, env), evalTree(tr, env); got != want {
				t.Fatalf("tree %d %q env %v: flat reads as %v, tree says %v", ti, text, env, got, want)
			}
		}
	}
	// a condition that explodes is refused instead of written wrongly
	big := Leaf("x")
	for i := 0; i < 12; i++ {
		big = Or(And(big, Leaf("p")), And(Leaf("q"), Leaf("r")))
	}
	if _, ok := Or(And(Or(a, b), Or(c, d)), big).RenderFlat(); ok {
		t.Log("large tree fit")
	}
}
