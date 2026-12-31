// Package frameops is the one set of transform operators over a table of rows: filter, project, rename, calc, union, join, sort, limit and aggregate
// (G1.1). It is pure: no clock, no network, no files, no goroutines, no global state, and no import of the workflow or the connector registry, so the
// workflow engine (core/server/workflow/table.go) and the query engine use the same code and the same caps. Every operator takes its inputs by
// value semantics (an input table is never changed) and returns a new table, and every operator that can make more rows or cells than it was given
// checks Limits while it builds, so a join cannot allocate a result larger than the caps before it is refused.
//
// Expressions (the `where` of a filter, the `expr` of a calc) are not parsed here: the caller passes an Evaluator, so this package carries no language.
// A filter can also be structured (`{"col":..,"op":..,"value":..}`), which needs no evaluator at all.
package frameops

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Kind classifies an error so a caller can map it to its own error classes.
type Kind string

const (
	// Invalid is a request that cannot be applied: an unknown column or operation, a missing argument.
	KindInvalid Kind = "invalid"
	// Limit is a result or input over the row or cell cap.
	KindLimit Kind = "limit"
)

// Error is every error of this package.
type Error struct {
	Kind Kind
	Msg  string
}

func (e *Error) Error() string { return string(e.Kind) + ": " + e.Msg }

func invalid(op, msg string) error { return &Error{Kind: KindInvalid, Msg: op + ": " + msg} }

// Defaults of Limits. The cell cap is what bounds memory: a cell is an interface value (16 bytes) plus what it points at.
const (
	DefaultMaxRows  = 100000
	DefaultMaxCells = 2000000
	// DefaultMaxCols bounds the width of a table. Several operators cost rows x columns, and the cell cap alone would allow one row of
	// two million columns.
	DefaultMaxCols = 1000
)

// Limits bound what an operator may hold. A zero field takes its default.
type Limits struct {
	MaxRows  int
	MaxCells int
	MaxCols  int
	// Cancel, when set, is polled every few thousand rows inside the long loops (filter, calc, union, join, aggregate); a non nil answer
	// stops the operator and is returned as is. The package has no context of its own, so the caller passes ctx.Err.
	Cancel func() error
}

func (l Limits) cols() int {
	if l.MaxCols <= 0 {
		return DefaultMaxCols
	}
	return l.MaxCols
}

// ticker polls Limits.Cancel every cancelEvery calls.
const cancelEvery = 2048

type ticker struct {
	n      int
	cancel func() error
}

func (l Limits) ticker() *ticker { return &ticker{cancel: l.Cancel} }

func (k *ticker) tick() error {
	if k.cancel == nil {
		return nil
	}
	if k.n++; k.n%cancelEvery == 0 {
		return k.cancel()
	}
	return nil
}

func (l Limits) rows() int {
	if l.MaxRows <= 0 {
		return DefaultMaxRows
	}
	return l.MaxRows
}

func (l Limits) cells() int {
	if l.MaxCells <= 0 {
		return DefaultMaxCells
	}
	return l.MaxCells
}

// check refuses a table of rows x cols that is over the caps. what names the result in the message ("the join").
func (l Limits) check(what string, rows, cols int) error {
	if cols > l.cols() {
		return &Error{Kind: KindLimit, Msg: fmt.Sprintf("%s has more than %d columns", what, l.cols())}
	}
	if rows > l.rows() {
		return &Error{Kind: KindLimit, Msg: fmt.Sprintf("%s has more than %d rows", what, l.rows())}
	}
	if cols < 1 {
		cols = 1
	}
	if rows*cols > l.cells() {
		return &Error{Kind: KindLimit, Msg: fmt.Sprintf("%s has more than %d cells (%d rows of %d columns; at %d columns at most %d rows fit)", what, l.cells(), rows, cols, cols, l.cells()/cols)}
	}
	return nil
}

// Table is a set of rows with named, typed columns. Types are "string", "number", "boolean", "time" or "json" ("" counts as json).
type Table struct {
	Cols  []string
	Types []string
	Rows  [][]any
}

// ColIndex is the position of a column, or -1.
func (t *Table) ColIndex(name string) int {
	for i, c := range t.Cols {
		if c == name {
			return i
		}
	}
	return -1
}

// FromColumns builds a table from column major data (the shape of a frame), refusing one over the caps.
func FromColumns(names, types []string, cols [][]any, lim Limits) (*Table, error) {
	if len(names) != len(cols) {
		return nil, &Error{Kind: KindInvalid, Msg: fmt.Sprintf("a frame has %d fields and %d columns", len(names), len(cols))}
	}
	if err := lim.check("a frame", 0, len(names)); err != nil {
		return nil, err
	}
	t := &Table{Cols: append([]string{}, names...), Types: make([]string, len(names))}
	copy(t.Types, types)
	n := 0
	for i, c := range cols {
		if i > 0 && len(c) != n {
			return nil, &Error{Kind: KindInvalid, Msg: "the columns of a frame differ in length"}
		}
		n = len(c)
	}
	if err := lim.check("a frame", n, len(names)); err != nil {
		return nil, err
	}
	t.Rows = make([][]any, n)
	for r := 0; r < n; r++ {
		row := make([]any, len(cols))
		for c := range cols {
			row[c] = cols[c][r]
		}
		t.Rows[r] = row
	}
	return t, nil
}

// Columns is the column major view of a table: names, types ("json" for an empty type) and the values of each column.
func (t *Table) Columns() (names, types []string, cols [][]any) {
	names = append([]string{}, t.Cols...)
	types = make([]string, len(t.Cols))
	cols = make([][]any, len(t.Cols))
	for c := range t.Cols {
		types[c] = t.Types[c]
		if types[c] == "" {
			types[c] = "json"
		}
		col := make([]any, len(t.Rows))
		for r := range t.Rows {
			col[r] = t.Rows[r][c]
		}
		cols[c] = col
	}
	return names, types, cols
}

// index maps each column name to its first position (a lookup that is not linear in the number of columns).
func (t *Table) index() map[string]int {
	m := make(map[string]int, len(t.Cols))
	for i := len(t.Cols) - 1; i >= 0; i-- {
		m[t.Cols[i]] = i
	}
	return m
}

// uniqueCols refuses a table in which two columns have one name: everything after it resolves a name to the first match, so the second
// column would be unreachable.
func uniqueCols(op string, cols []string) error {
	seen := make(map[string]struct{}, len(cols))
	for _, c := range cols {
		if _, dup := seen[c]; dup {
			return invalid(op, "two columns would be named "+c)
		}
		seen[c] = struct{}{}
	}
	return nil
}

func (t *Table) rowMap(row []any) map[string]any {
	m := make(map[string]any, len(t.Cols))
	for i, c := range t.Cols {
		m[c] = row[i]
	}
	return m
}

// Evaluator evaluates the expressions of filter and calc for one row (the row's columns by name). A nil Evaluator refuses them.
type Evaluator interface {
	Bool(expr string, row map[string]any) (bool, error)
	Value(expr string, row map[string]any) (any, error)
}

func needEval(op string, ev Evaluator) error {
	if ev == nil {
		return invalid(op, "an expression needs an evaluator, and this caller has none")
	}
	return nil
}

// ---- operators ----

// Filter keeps the rows for which pred is true.
func Filter(t *Table, pred func(row map[string]any) (bool, error)) (*Table, error) {
	out := &Table{Cols: t.Cols, Types: t.Types}
	for _, row := range t.Rows {
		ok, err := pred(t.rowMap(row))
		if err != nil {
			return nil, err
		}
		if ok {
			out.Rows = append(out.Rows, row)
		}
	}
	return out, nil
}

// Cond is the structured filter: one column compared with one value. Op is eq, ne, lt, le, gt, ge, contains, prefix, in (Value is a list) or
// exists (Value unused). Numbers compare as numbers, everything else as text.
type Cond struct {
	Col   string
	Op    string
	Value any
}

// FilterBy keeps the rows that satisfy every condition.
func FilterBy(t *Table, conds ...Cond) (*Table, error) {
	if len(conds) == 0 {
		return nil, invalid("filter", "give a condition")
	}
	idx := make([]int, len(conds))
	for i, c := range conds {
		if idx[i] = t.ColIndex(c.Col); idx[i] < 0 {
			return nil, invalid("filter", "a column is missing")
		}
		switch c.Op {
		case "eq", "ne", "lt", "le", "gt", "ge", "contains", "prefix", "in", "exists":
		default:
			return nil, invalid("filter", "op is eq, ne, lt, le, gt, ge, contains, prefix, in or exists")
		}
		if c.Op == "in" {
			if _, ok := c.Value.([]any); !ok {
				return nil, invalid("filter", "in needs a list")
			}
		}
	}
	out := &Table{Cols: t.Cols, Types: t.Types}
rows:
	for _, row := range t.Rows {
		for i, c := range conds {
			if !holds(row[idx[i]], c) {
				continue rows
			}
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

func holds(v any, c Cond) bool {
	switch c.Op {
	case "exists":
		return v != nil
	case "eq":
		return compareVals(v, c.Value) == 0
	case "ne":
		return compareVals(v, c.Value) != 0
	case "lt":
		return compareVals(v, c.Value) < 0
	case "le":
		return compareVals(v, c.Value) <= 0
	case "gt":
		return compareVals(v, c.Value) > 0
	case "ge":
		return compareVals(v, c.Value) >= 0
	case "contains":
		return strings.Contains(fmt.Sprint(v), fmt.Sprint(c.Value))
	case "prefix":
		return strings.HasPrefix(fmt.Sprint(v), fmt.Sprint(c.Value))
	case "in":
		for _, e := range c.Value.([]any) {
			if compareVals(v, e) == 0 {
				return true
			}
		}
	}
	return false
}

// Project keeps the named columns, in the order given.
func Project(t *Table, cols []string) (*Table, error) {
	if len(cols) == 0 {
		return nil, invalid("project", "name the columns to keep (args.columns)")
	}
	if err := uniqueCols("project", cols); err != nil {
		return nil, err
	}
	idx := t.index()
	out := &Table{}
	var src []int
	for _, c := range cols {
		i, ok := idx[c]
		if !ok {
			return nil, invalid("project", "a column is missing")
		}
		src = append(src, i)
		out.Cols, out.Types = append(out.Cols, c), append(out.Types, t.Types[i])
	}
	for _, row := range t.Rows {
		nr := make([]any, len(src))
		for j, i := range src {
			nr[j] = row[i]
		}
		out.Rows = append(out.Rows, nr)
	}
	return out, nil
}

// Rename gives columns new names (old name to new name). A name that is not a column is ignored; two columns with one name are refused.
func Rename(t *Table, names map[string]string) (*Table, error) {
	if len(names) == 0 {
		return nil, invalid("rename", "give the new names (args.map)")
	}
	out := &Table{Cols: append([]string{}, t.Cols...), Types: t.Types, Rows: t.Rows}
	for i, c := range out.Cols {
		if nn, ok := names[c]; ok && nn != "" {
			out.Cols[i] = nn
		}
	}
	if err := uniqueCols("rename", out.Cols); err != nil {
		return nil, err
	}
	return out, nil
}

// Calc adds the column as, the value of calc for each row. The type of the new column is taken from the first row's value.
func Calc(t *Table, as string, calc func(row map[string]any) (any, error)) (*Table, error) {
	if as == "" {
		return nil, invalid("derive", "give a column name and an expression (args.as, args.expr)")
	}
	if t.ColIndex(as) >= 0 {
		return nil, invalid("derive", "a column named "+as+" exists; rename it first")
	}
	out := &Table{Cols: append(append([]string{}, t.Cols...), as), Types: append(append([]string{}, t.Types...), "json")}
	for _, row := range t.Rows {
		v, err := calc(t.rowMap(row))
		if err != nil {
			return nil, err
		}
		out.Rows = append(out.Rows, append(append([]any{}, row...), v))
	}
	if len(out.Rows) > 0 {
		switch out.Rows[0][len(t.Cols)].(type) {
		case float64:
			out.Types[len(t.Cols)] = "number"
		case string:
			out.Types[len(t.Cols)] = "string"
		case bool:
			out.Types[len(t.Cols)] = "boolean"
		}
	}
	return out, nil
}

// Union stacks the rows of the tables, matching columns by name (a column one table lacks is null there).
func Union(lim Limits, ts ...*Table) (*Table, error) {
	if len(ts) == 0 {
		return nil, invalid("union", "a union needs an input")
	}
	out := &Table{}
	pos := map[string]int{}
	for _, t := range ts {
		for i, c := range t.Cols {
			if _, ok := pos[c]; !ok {
				pos[c] = len(out.Cols)
				out.Cols = append(out.Cols, c)
				out.Types = append(out.Types, t.Types[i])
				if err := lim.check("the union", 0, len(out.Cols)); err != nil {
					return nil, err
				}
			}
		}
	}
	tk := lim.ticker()
	for _, t := range ts {
		at := make([]int, len(t.Cols)) // where each column of t lands in the result
		for i, c := range t.Cols {
			at[i] = pos[c]
		}
		for _, row := range t.Rows {
			nr := make([]any, len(out.Cols))
			for i := range t.Cols {
				nr[at[i]] = row[i]
			}
			out.Rows = append(out.Rows, nr)
			if err := lim.check("the union", len(out.Rows), len(out.Cols)); err != nil {
				return nil, err
			}
			if err := tk.tick(); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// Join combines two tables on equal values of the named columns. kind is "inner" (default) or "left". A right column that is not a join column
// and has the name of a left column is named name_right. The result is checked against the caps row by row, while it is built.
func Join(l, r *Table, on []string, kind string, lim Limits) (*Table, error) {
	if len(on) == 0 {
		return nil, invalid("join", "name the columns to join on (args.on)")
	}
	if kind != "" && kind != "inner" && kind != "left" {
		return nil, invalid("join", "kind is inner or left")
	}
	if err := lim.check("a join input", 0, max(len(l.Cols), len(r.Cols))); err != nil {
		return nil, err
	}
	li, ri := make([]int, len(on)), make([]int, len(on))
	lx, rx := l.index(), r.index()
	onSet := make(map[string]struct{}, len(on))
	for i, c := range on {
		var lok, rok bool
		li[i], lok = lx[c]
		ri[i], rok = rx[c]
		if !lok || !rok {
			return nil, invalid("join", "a join column is missing")
		}
		onSet[c] = struct{}{}
	}
	idx := map[string][][]any{}
	for _, row := range r.Rows {
		k := joinKey(row, ri)
		idx[k] = append(idx[k], row)
	}
	out := &Table{Cols: append([]string{}, l.Cols...), Types: append([]string{}, l.Types...)}
	taken := make(map[string]struct{}, len(l.Cols)+len(r.Cols))
	for _, c := range l.Cols {
		taken[c] = struct{}{}
	}
	var extra []int
	for i, c := range r.Cols {
		if _, isKey := onSet[c]; !isKey {
			name := c
			if _, clash := taken[name]; clash {
				// c_right, and c_right2, c_right3, ... when that is taken too (by the left side or by an earlier right column), so no
				// two output columns share a name.
				name = c + "_right"
				for n := 2; ; n++ {
					if _, clash = taken[name]; !clash {
						break
					}
					name = c + "_right" + strconv.Itoa(n)
				}
			}
			taken[name] = struct{}{}
			out.Cols = append(out.Cols, name)
			out.Types = append(out.Types, r.Types[i])
			extra = append(extra, i)
		}
	}
	if err := lim.check("the join", 0, len(out.Cols)); err != nil {
		return nil, err
	}
	if err := uniqueCols("join", out.Cols); err != nil {
		return nil, err
	}
	tk := lim.ticker()
	for _, lr := range l.Rows {
		ms := idx[joinKey(lr, li)]
		if len(ms) == 0 && kind == "left" {
			out.Rows = append(out.Rows, append(append([]any{}, lr...), make([]any, len(extra))...))
			if err := lim.check("the join", len(out.Rows), len(out.Cols)); err != nil {
				return nil, err
			}
		}
		for _, m := range ms {
			if err := tk.tick(); err != nil {
				return nil, err
			}
			nr := append([]any{}, lr...)
			for _, e := range extra {
				nr = append(nr, m[e])
			}
			out.Rows = append(out.Rows, nr)
			if err := lim.check("the join", len(out.Rows), len(out.Cols)); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// Sort orders the rows by the named columns (stable; numbers as numbers, the rest as text).
func Sort(t *Table, by []string, desc bool) (*Table, error) {
	if len(by) == 0 {
		return nil, invalid("sort", "name the columns to sort by (args.by)")
	}
	var idx []int
	for _, c := range by {
		i := t.ColIndex(c)
		if i < 0 {
			return nil, invalid("sort", "a column is missing")
		}
		idx = append(idx, i)
	}
	out := &Table{Cols: t.Cols, Types: t.Types, Rows: append([][]any{}, t.Rows...)}
	sort.SliceStable(out.Rows, func(a, b int) bool {
		for _, i := range idx {
			if c := compareVals(out.Rows[a][i], out.Rows[b][i]); c != 0 {
				return (c < 0) != desc
			}
		}
		return false
	})
	return out, nil
}

// Limit keeps the first n rows.
func Limit(t *Table, n int) (*Table, error) {
	if n < 0 {
		return nil, invalid("limit", "give the number of rows (args.rows)")
	}
	out := &Table{Cols: t.Cols, Types: t.Types, Rows: t.Rows}
	if n < len(out.Rows) {
		out.Rows = out.Rows[:n]
	}
	return out, nil
}

// Agg is one aggregation of Aggregate: Fn is count, sum, min, max or avg, over Col (not needed for count), named As.
type Agg struct{ Fn, Col, As string }

// Aggregate groups the rows by the named columns (none: one group) and aggregates each group. Groups come out in the order they first appear.
func Aggregate(t *Table, by []string, aggs []Agg, lim Limits) (*Table, error) {
	if len(aggs) == 0 {
		return nil, invalid("aggregate", "give the aggregations (args.aggregations)")
	}
	if err := lim.check("the aggregation", 0, len(by)+len(aggs)); err != nil {
		return nil, err
	}
	tx := t.index()
	var bi []int
	for _, c := range by {
		i, ok := tx[c]
		if !ok {
			return nil, invalid("aggregate", "a column is missing")
		}
		bi = append(bi, i)
	}
	type spec struct {
		col int
		fn  string
	}
	var specs []spec
	out := &Table{}
	for _, i := range bi {
		out.Cols, out.Types = append(out.Cols, t.Cols[i]), append(out.Types, t.Types[i])
	}
	for _, a := range aggs {
		ci := -1
		if a.Fn != "count" {
			var ok bool
			if ci, ok = tx[a.Col]; !ok {
				return nil, invalid("aggregate", "an aggregation column is missing")
			}
		}
		switch a.Fn {
		case "count", "sum", "min", "max", "avg":
		default:
			return nil, invalid("aggregate", "fn is count, sum, min, max or avg")
		}
		as := a.As
		if as == "" {
			as = a.Fn
			if a.Col != "" {
				as = a.Fn + "_" + a.Col
			}
		}
		specs = append(specs, spec{ci, a.Fn})
		out.Cols, out.Types = append(out.Cols, as), append(out.Types, "number")
	}
	// Two aggregations with one name (count and count by default), or one named like a by column, would leave the later one unreachable.
	if err := uniqueCols("aggregate", out.Cols); err != nil {
		return nil, err
	}
	tk := lim.ticker()
	type acc struct {
		key           []any
		n             float64
		sum, min, max []float64
		seen          []bool
	}
	groups := map[string]*acc{}
	var order []string
	for _, row := range t.Rows {
		if err := tk.tick(); err != nil {
			return nil, err
		}
		k := joinKey(row, bi)
		g := groups[k]
		if g == nil {
			g = &acc{sum: make([]float64, len(specs)), min: make([]float64, len(specs)), max: make([]float64, len(specs)), seen: make([]bool, len(specs))}
			for _, i := range bi {
				g.key = append(g.key, row[i])
			}
			groups[k] = g
			order = append(order, k)
			if err := lim.check("the aggregation", len(order), len(out.Cols)); err != nil {
				return nil, err
			}
		}
		g.n++
		for si, sp := range specs {
			if sp.col < 0 {
				continue
			}
			f, ok := row[sp.col].(float64)
			if !ok {
				continue
			}
			g.sum[si] += f
			if !g.seen[si] || f < g.min[si] {
				g.min[si] = f
			}
			if !g.seen[si] || f > g.max[si] {
				g.max[si] = f
			}
			g.seen[si] = true
		}
	}
	for _, k := range order {
		g := groups[k]
		nr := append([]any{}, g.key...)
		for si, sp := range specs {
			switch sp.fn {
			case "count":
				nr = append(nr, g.n)
			case "sum":
				nr = append(nr, g.sum[si])
			case "min":
				nr = append(nr, g.min[si])
			case "max":
				nr = append(nr, g.max[si])
			case "avg":
				if g.n > 0 {
					nr = append(nr, g.sum[si]/g.n)
				} else {
					nr = append(nr, nil)
				}
			}
		}
		out.Rows = append(out.Rows, nr)
	}
	return out, nil
}

// Apply runs one named operation (the vocabulary of a workflow transform step and of a panel's transform list). args are already rendered JSON
// values (maps, lists, strings, float64, bool). ins has one table, or two for join, or any number for union; the other operations use the first.
// The result is checked against the caps.
func Apply(op string, ins []*Table, args map[string]any, ev Evaluator, lim Limits) (*Table, error) {
	if len(ins) == 0 {
		return nil, &Error{Kind: KindInvalid, Msg: "a transform needs an input"}
	}
	if args == nil {
		args = map[string]any{}
	}
	strs := func(k string) []string {
		var out []string
		switch x := args[k].(type) {
		case []any:
			for _, e := range x {
				if s, ok := e.(string); ok {
					out = append(out, s)
				}
			}
		case string:
			out = []string{x}
		}
		return out
	}
	in := ins[0]
	for _, t := range ins {
		if err := lim.check("an input", len(t.Rows), len(t.Cols)); err != nil {
			return nil, err
		}
	}
	tk := lim.ticker()
	var out *Table
	var err error
	switch op {
	case "union":
		out, err = Union(lim, ins...)
	case "join":
		if len(ins) != 2 {
			return nil, invalid(op, "a join needs two inputs")
		}
		kind := "inner"
		if args["kind"] == "left" {
			kind = "left"
		}
		out, err = Join(ins[0], ins[1], strs("on"), kind, lim)
	case "project":
		out, err = Project(in, strs("columns"))
	case "filter":
		switch w := args["where"].(type) {
		case string:
			if w == "" {
				return nil, invalid(op, "give a condition (args.where)")
			}
			if err := needEval(op, ev); err != nil {
				return nil, err
			}
			out, err = Filter(in, func(row map[string]any) (bool, error) {
				if err := tk.tick(); err != nil {
					return false, err
				}
				ok, err := ev.Bool(w, row)
				if err != nil {
					return false, invalid(op, err.Error())
				}
				return ok, nil
			})
		case map[string]any:
			out, err = FilterBy(in, condOf(w))
		case []any:
			var cs []Cond
			for _, e := range w {
				m, _ := e.(map[string]any)
				cs = append(cs, condOf(m))
			}
			out, err = FilterBy(in, cs...)
		default:
			return nil, invalid(op, "give a condition (args.where)")
		}
	case "derive", "calc":
		name, _ := args["as"].(string)
		ex, _ := args["expr"].(string)
		if name == "" || ex == "" {
			return nil, invalid("derive", "give a column name and an expression (args.as, args.expr)")
		}
		if err := needEval("derive", ev); err != nil {
			return nil, err
		}
		out, err = Calc(in, name, func(row map[string]any) (any, error) {
			if err := tk.tick(); err != nil {
				return nil, err
			}
			v, err := ev.Value(ex, row)
			if err != nil {
				return nil, invalid("derive", err.Error())
			}
			return v, nil
		})
	case "sort":
		out, err = Sort(in, strs("by"), args["desc"] == true)
	case "limit":
		n, ok := args["rows"].(float64)
		if !ok || n < 0 {
			return nil, invalid(op, "give the number of rows (args.rows)")
		}
		out, err = Limit(in, int(n))
	case "rename":
		m, _ := args["map"].(map[string]any)
		names := map[string]string{}
		for k, v := range m {
			if s, ok := v.(string); ok {
				names[k] = s
			}
		}
		out, err = Rename(in, names)
	case "aggregate":
		aggs, _ := args["aggregations"].([]any)
		var as []Agg
		for _, a := range aggs {
			am, _ := a.(map[string]any)
			fn, _ := am["fn"].(string)
			col, _ := am["col"].(string)
			name, _ := am["as"].(string)
			as = append(as, Agg{Fn: fn, Col: col, As: name})
		}
		out, err = Aggregate(in, strs("by"), as, lim)
	default:
		return nil, invalid(op, "unknown operation")
	}
	if err != nil {
		return nil, err
	}
	if err := lim.check("the result", len(out.Rows), len(out.Cols)); err != nil {
		return nil, err
	}
	return out, nil
}

func condOf(m map[string]any) Cond {
	c, _ := m["col"].(string)
	op, _ := m["op"].(string)
	return Cond{Col: c, Op: op, Value: m["value"]}
}

func joinKey(row []any, idx []int) string {
	var sb strings.Builder
	for _, i := range idx {
		sb.WriteString(fmt.Sprintf("%T:%v\x00", row[i], row[i]))
	}
	return sb.String()
}

func contains(l []string, s string) bool {
	for _, e := range l {
		if e == s {
			return true
		}
	}
	return false
}

func compareVals(a, b any) int {
	af, aok := a.(float64)
	bf, bok := b.(float64)
	if aok && bok {
		switch {
		case af < bf || math.IsNaN(bf):
			return -1
		case af > bf:
			return 1
		}
		return 0
	}
	return strings.Compare(fmt.Sprint(a), fmt.Sprint(b))
}
