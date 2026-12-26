package translate

import "strings"

// Bool is a boolean condition tree whose leaves are already rendered predicates. OpenSearch 2.x PPL does not
// accept parentheses in a where condition, so RenderFlat writes the tree in the normal form that engine reads correctly.
type Bool struct {
	Op   string // and | or | not | leaf
	Kids []*Bool
	Text string
}

func Leaf(t string) *Bool    { return &Bool{Op: "leaf", Text: t} }
func And(a, b *Bool) *Bool   { return &Bool{Op: "and", Kids: []*Bool{a, b}} }
func Or(a, b *Bool) *Bool    { return &Bool{Op: "or", Kids: []*Bool{a, b}} }
func Not(a *Bool) *Bool      { return &Bool{Op: "not", Kids: []*Bool{a}} }
func (b *Bool) IsLeaf() bool { return b.Op == "leaf" }

// AndAll joins non nil conditions with and (nil when there are none).
func AndAll(bs []*Bool) *Bool {
	var out *Bool
	for _, b := range bs {
		if b == nil {
			continue
		}
		if out == nil {
			out = b
		} else {
			out = And(out, b)
		}
	}
	return out
}

type lit struct {
	text string
	neg  bool
}

// norm puts b into a normal form whose outer operator is outer ("and": conjunction of disjunctions, CNF; "or": DNF),
// negation pushed to the leaves. Each inner slice is one group.
func norm(b *Bool, neg bool, outer string, limit int) ([][]lit, bool) {
	switch b.Op {
	case "leaf":
		return [][]lit{{{b.Text, neg}}}, true
	case "not":
		return norm(b.Kids[0], !neg, outer, limit)
	}
	op := b.Op
	if neg {
		if op == "and" {
			op = "or"
		} else {
			op = "and"
		}
	}
	l, ok := norm(b.Kids[0], neg, outer, limit)
	if !ok {
		return nil, false
	}
	r, ok := norm(b.Kids[1], neg, outer, limit)
	if !ok {
		return nil, false
	}
	if op == outer {
		return append(l, r...), len(l)+len(r) <= limit
	}
	if len(l)*len(r) > limit {
		return nil, false
	}
	var out [][]lit
	for _, x := range l {
		for _, y := range r {
			out = append(out, append(append([]lit{}, x...), y...))
		}
	}
	return out, true
}

// RenderFlat writes the tree without parentheses for OpenSearch 2.x PPL. That grammar has no grouping and, as
// measured against 2.17, binds `or` tighter than `and` (and `not` tighter than both), so a condition is written
// as a conjunction of disjunction groups: `a or b and c or d` means (a or b) and (c or d). ok is false when the
// normal form would exceed 32 groups.
func (b *Bool) RenderFlat() (string, bool) {
	groups, ok := norm(b, false, "and", 32)
	if !ok {
		return "", false
	}
	var ands []string
	for _, g := range groups {
		var ors []string
		for _, l := range g {
			if l.neg {
				ors = append(ors, "not "+l.text)
			} else {
				ors = append(ors, l.text)
			}
		}
		ands = append(ands, strings.Join(ors, " or "))
	}
	return strings.Join(ands, " and "), true
}

// RenderGrouped writes the tree with parentheses where precedence needs them.
func (b *Bool) RenderGrouped() string { return boolText(b, "") }

func boolText(b *Bool, parent string) string {
	switch b.Op {
	case "leaf":
		return b.Text
	case "not":
		k := b.Kids[0]
		if k.IsLeaf() {
			return "not " + k.Text
		}
		return "not (" + boolText(k, "") + ")"
	}
	s := boolText(b.Kids[0], b.Op) + " " + b.Op + " " + boolText(b.Kids[1], b.Op)
	if parent != "" && parent != b.Op {
		return "(" + s + ")"
	}
	return s
}
