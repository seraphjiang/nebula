package translate

import "strings"

// Bool is a boolean condition tree whose leaves are already rendered predicates. OpenSearch 2.x PPL does not
// accept parentheses in a where condition, so Render can flatten the tree to disjunctive normal form.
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

func dnf(b *Bool, neg bool, limit int) ([][]lit, bool) {
	switch b.Op {
	case "leaf":
		return [][]lit{{{b.Text, neg}}}, true
	case "not":
		return dnf(b.Kids[0], !neg, limit)
	}
	op := b.Op
	if neg {
		if op == "and" {
			op = "or"
		} else {
			op = "and"
		}
	}
	l, ok := dnf(b.Kids[0], neg, limit)
	if !ok {
		return nil, false
	}
	r, ok := dnf(b.Kids[1], neg, limit)
	if !ok {
		return nil, false
	}
	if op == "or" {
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

// RenderFlat writes the tree without parentheses (or, and, not on leaves only). ok is false when the
// normal form would exceed 32 terms.
func (b *Bool) RenderFlat() (string, bool) {
	terms, ok := dnf(b, false, 32)
	if !ok {
		return "", false
	}
	var ors []string
	for _, t := range terms {
		var ands []string
		for _, l := range t {
			if l.neg {
				ands = append(ands, "not "+l.text)
			} else {
				ands = append(ands, l.text)
			}
		}
		ors = append(ors, strings.Join(ands, " and "))
	}
	return strings.Join(ors, " or "), true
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
