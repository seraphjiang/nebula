package workflow

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// Frame sets as steps see them: generic JSON values (maps and lists), so expressions can walk them. A table is the row view the
// transform operations work on. Everything is bounded by a row cap before it is built.

type table struct {
	cols  []string
	types []string
	rows  [][]any
}

func (t *table) colIndex(name string) int {
	for i, c := range t.cols {
		if c == name {
			return i
		}
	}
	return -1
}

// framesOf extracts the frames of a step output (an object with frames, or a frame itself, or a list of either).
func framesOf(v any) ([]map[string]any, error) {
	switch x := v.(type) {
	case map[string]any:
		if fs, ok := x["frames"].([]any); ok {
			var out []map[string]any
			for _, f := range fs {
				fm, ok := f.(map[string]any)
				if !ok {
					return nil, fmt.Errorf("a frame must be an object")
				}
				out = append(out, fm)
			}
			return out, nil
		}
		if _, ok := x["fields"]; ok {
			return []map[string]any{x}, nil
		}
	case []any:
		var out []map[string]any
		for _, e := range x {
			fs, err := framesOf(e)
			if err != nil {
				return nil, err
			}
			out = append(out, fs...)
		}
		return out, nil
	}
	return nil, fmt.Errorf("the input is not a frame set")
}

func tableOf(f map[string]any, maxRows int) (*table, error) {
	fields, _ := f["fields"].([]any)
	values, _ := f["values"].([]any)
	if len(fields) != len(values) {
		return nil, fmt.Errorf("a frame has %d fields and %d columns", len(fields), len(values))
	}
	t := &table{}
	n := -1
	for i, fv := range fields {
		fm, _ := fv.(map[string]any)
		name, _ := fm["name"].(string)
		typ, _ := fm["type"].(string)
		t.cols = append(t.cols, name)
		t.types = append(t.types, typ)
		col, _ := values[i].([]any)
		if n >= 0 && len(col) != n {
			return nil, fmt.Errorf("the columns of a frame differ in length")
		}
		n = len(col)
	}
	if n < 0 {
		n = 0
	}
	if n > maxRows {
		return nil, &stepErr{Class: ClassLimit, Message: fmt.Sprintf("a frame has more than %d rows", maxRows)}
	}
	t.rows = make([][]any, n)
	for r := 0; r < n; r++ {
		row := make([]any, len(fields))
		for c := range fields {
			row[c] = values[c].([]any)[r]
		}
		t.rows[r] = row
	}
	return t, nil
}

func (t *table) frame(name string) map[string]any {
	fields := make([]any, len(t.cols))
	values := make([]any, len(t.cols))
	for c := range t.cols {
		typ := t.types[c]
		if typ == "" {
			typ = "json"
		}
		fields[c] = map[string]any{"name": t.cols[c], "type": typ}
		col := make([]any, len(t.rows))
		for r := range t.rows {
			col[r] = t.rows[r][c]
		}
		values[c] = col
	}
	return map[string]any{"name": name, "fields": fields, "values": values}
}

// output wraps frames as the output object of a query or transform step.
func tableOutput(tabs ...*table) map[string]any {
	frames := make([]any, 0, len(tabs))
	rows := 0
	for _, t := range tabs {
		frames = append(frames, t.frame(""))
		rows += len(t.rows)
	}
	out := map[string]any{"frames": frames, "rows": float64(rows)}
	out["last"] = lastValue(tabs)
	return out
}

// lastValue is the last value of the last number column of the first frame (the "current value" of a series), or null.
func lastValue(tabs []*table) any {
	if len(tabs) == 0 || len(tabs[0].rows) == 0 {
		return nil
	}
	t := tabs[0]
	for c := len(t.cols) - 1; c >= 0; c-- {
		if t.types[c] == "number" {
			return t.rows[len(t.rows)-1][c]
		}
	}
	return nil
}

func frameOutput(frames []any) map[string]any {
	rows := 0
	var last any
	for i, f := range frames {
		fm, _ := f.(map[string]any)
		vals, _ := fm["values"].([]any)
		if len(vals) > 0 {
			col, _ := vals[0].([]any)
			rows += len(col)
		}
		if i == 0 {
			fields, _ := fm["fields"].([]any)
			for c := len(fields) - 1; c >= 0; c-- {
				fmeta, _ := fields[c].(map[string]any)
				if fmeta["type"] == "number" && c < len(vals) {
					if col, _ := vals[c].([]any); len(col) > 0 {
						last = col[len(col)-1]
					}
					break
				}
			}
		}
	}
	return map[string]any{"frames": frames, "rows": float64(rows), "last": last}
}

// transform applies one operation. args are already rendered.
func transform(op string, ins []*table, args map[string]any, maxRows int) (*table, error) {
	if len(ins) == 0 {
		return nil, &stepErr{Class: ClassInvalid, Message: "a transform needs an input"}
	}
	bad := func(msg string) error { return &stepErr{Class: ClassInvalid, Message: op + ": " + msg} }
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
	switch op {
	case "union":
		out := &table{}
		for _, t := range ins {
			for i, c := range t.cols {
				if out.colIndex(c) < 0 {
					out.cols = append(out.cols, c)
					out.types = append(out.types, t.types[i])
				}
			}
		}
		for _, t := range ins {
			for _, row := range t.rows {
				nr := make([]any, len(out.cols))
				for i, c := range t.cols {
					nr[out.colIndex(c)] = row[i]
				}
				out.rows = append(out.rows, nr)
				if len(out.rows) > maxRows {
					return nil, &stepErr{Class: ClassLimit, Message: "the union has too many rows"}
				}
			}
		}
		return out, nil
	case "join":
		if len(ins) != 2 {
			return nil, bad("a join needs two inputs")
		}
		on := strs("on")
		if len(on) == 0 {
			return nil, bad("name the columns to join on (args.on)")
		}
		l, r := ins[0], ins[1]
		li, ri := make([]int, len(on)), make([]int, len(on))
		for i, c := range on {
			li[i], ri[i] = l.colIndex(c), r.colIndex(c)
			if li[i] < 0 || ri[i] < 0 {
				return nil, bad("a join column is missing")
			}
		}
		left := args["kind"] == "left"
		idx := map[string][][]any{}
		for _, row := range r.rows {
			idx[joinKey(row, ri)] = append(idx[joinKey(row, ri)], row)
		}
		out := &table{cols: append([]string{}, l.cols...), types: append([]string{}, l.types...)}
		var extra []int
		for i, c := range r.cols {
			if !contains(on, c) {
				name := c
				if out.colIndex(name) >= 0 {
					name = c + "_right"
				}
				out.cols = append(out.cols, name)
				out.types = append(out.types, r.types[i])
				extra = append(extra, i)
			}
		}
		for _, lr := range l.rows {
			ms := idx[joinKey(lr, li)]
			if len(ms) == 0 && left {
				nr := append(append([]any{}, lr...), make([]any, len(extra))...)
				out.rows = append(out.rows, nr)
			}
			for _, m := range ms {
				nr := append([]any{}, lr...)
				for _, e := range extra {
					nr = append(nr, m[e])
				}
				out.rows = append(out.rows, nr)
				if len(out.rows) > maxRows {
					return nil, &stepErr{Class: ClassLimit, Message: "the join has too many rows"}
				}
			}
		}
		return out, nil
	case "project":
		cols := strs("columns")
		if len(cols) == 0 {
			return nil, bad("name the columns to keep (args.columns)")
		}
		out := &table{}
		var src []int
		for _, c := range cols {
			i := in.colIndex(c)
			if i < 0 {
				return nil, bad("a column is missing")
			}
			src = append(src, i)
			out.cols, out.types = append(out.cols, c), append(out.types, in.types[i])
		}
		for _, row := range in.rows {
			nr := make([]any, len(src))
			for j, i := range src {
				nr[j] = row[i]
			}
			out.rows = append(out.rows, nr)
		}
		return out, nil
	case "filter":
		where, _ := args["where"].(string)
		if where == "" {
			return nil, bad("give a condition (args.where)")
		}
		out := &table{cols: in.cols, types: in.types}
		for _, row := range in.rows {
			ok, err := EvalBool(where, Env{Root: map[string]any{"row": rowMap(in, row)}})
			if err != nil {
				return nil, &stepErr{Class: ClassInvalid, Message: "filter: " + errText(err)}
			}
			if ok {
				out.rows = append(out.rows, row)
			}
		}
		return out, nil
	case "derive":
		name, _ := args["as"].(string)
		ex, _ := args["expr"].(string)
		if name == "" || ex == "" {
			return nil, bad("give a column name and an expression (args.as, args.expr)")
		}
		out := &table{cols: append(append([]string{}, in.cols...), name), types: append(append([]string{}, in.types...), "json")}
		for _, row := range in.rows {
			v, err := Eval(ex, Env{Root: map[string]any{"row": rowMap(in, row)}})
			if err != nil {
				return nil, &stepErr{Class: ClassInvalid, Message: "derive: " + errText(err)}
			}
			out.rows = append(out.rows, append(append([]any{}, row...), v))
		}
		if len(out.rows) > 0 {
			if _, ok := out.rows[0][len(in.cols)].(float64); ok {
				out.types[len(in.cols)] = "number"
			} else if _, ok := out.rows[0][len(in.cols)].(string); ok {
				out.types[len(in.cols)] = "string"
			}
		}
		return out, nil
	case "sort":
		by := strs("by")
		if len(by) == 0 {
			return nil, bad("name the columns to sort by (args.by)")
		}
		desc := args["desc"] == true
		var idx []int
		for _, c := range by {
			i := in.colIndex(c)
			if i < 0 {
				return nil, bad("a column is missing")
			}
			idx = append(idx, i)
		}
		out := &table{cols: in.cols, types: in.types, rows: append([][]any{}, in.rows...)}
		sort.SliceStable(out.rows, func(a, b int) bool {
			for _, i := range idx {
				c := compareVals(out.rows[a][i], out.rows[b][i])
				if c != 0 {
					return (c < 0) != desc
				}
			}
			return false
		})
		return out, nil
	case "limit":
		n, ok := args["rows"].(float64)
		if !ok || n < 0 {
			return nil, bad("give the number of rows (args.rows)")
		}
		out := &table{cols: in.cols, types: in.types, rows: in.rows}
		if int(n) < len(out.rows) {
			out.rows = out.rows[:int(n)]
		}
		return out, nil
	case "rename":
		m, _ := args["map"].(map[string]any)
		if len(m) == 0 {
			return nil, bad("give the new names (args.map)")
		}
		out := &table{cols: append([]string{}, in.cols...), types: in.types, rows: in.rows}
		for i, c := range out.cols {
			if nn, ok := m[c].(string); ok {
				out.cols[i] = nn
			}
		}
		return out, nil
	case "aggregate":
		by := strs("by")
		aggs, _ := args["aggregations"].([]any)
		if len(aggs) == 0 {
			return nil, bad("give the aggregations (args.aggregations)")
		}
		var bi []int
		for _, c := range by {
			i := in.colIndex(c)
			if i < 0 {
				return nil, bad("a column is missing")
			}
			bi = append(bi, i)
		}
		type spec struct {
			col int
			fn  string
			as  string
		}
		var specs []spec
		out := &table{}
		for _, i := range bi {
			out.cols, out.types = append(out.cols, in.cols[i]), append(out.types, in.types[i])
		}
		for _, a := range aggs {
			am, _ := a.(map[string]any)
			fn, _ := am["fn"].(string)
			col, _ := am["col"].(string)
			as, _ := am["as"].(string)
			ci := -1
			if fn != "count" {
				if ci = in.colIndex(col); ci < 0 {
					return nil, bad("an aggregation column is missing")
				}
			}
			switch fn {
			case "count", "sum", "min", "max", "avg":
			default:
				return nil, bad("fn is count, sum, min, max or avg")
			}
			if as == "" {
				as = fn
				if col != "" {
					as = fn + "_" + col
				}
			}
			specs = append(specs, spec{ci, fn, as})
			out.cols, out.types = append(out.cols, as), append(out.types, "number")
		}
		type acc struct {
			key  []any
			n    float64
			sum  []float64
			min  []float64
			max  []float64
			seen []bool
		}
		groups := map[string]*acc{}
		var order []string
		for _, row := range in.rows {
			k := joinKey(row, bi)
			g := groups[k]
			if g == nil {
				g = &acc{sum: make([]float64, len(specs)), min: make([]float64, len(specs)), max: make([]float64, len(specs)), seen: make([]bool, len(specs))}
				for _, i := range bi {
					g.key = append(g.key, row[i])
				}
				groups[k] = g
				order = append(order, k)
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
			out.rows = append(out.rows, nr)
		}
		return out, nil
	}
	return nil, bad("unknown operation")
}

func rowMap(t *table, row []any) map[string]any {
	m := make(map[string]any, len(t.cols))
	for i, c := range t.cols {
		m[c] = row[i]
	}
	return m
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

func errText(err error) string {
	return strings.TrimPrefix(err.Error(), ErrExpr.Error()+": ")
}

// estimate is the rough memory a value holds (for the run's memory accounting), capped so the walk itself stays cheap.
func estimate(v any) int64 {
	var n int64
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if n > 1<<40 || depth > 64 {
			return
		}
		switch x := v.(type) {
		case string:
			n += int64(len(x)) + 16
		case []any:
			n += 24
			for _, e := range x {
				walk(e, depth+1)
			}
		case map[string]any:
			n += 48
			for k, e := range x {
				n += int64(len(k)) + 16
				walk(e, depth+1)
			}
		default:
			n += 16
		}
	}
	walk(v, 0)
	return n
}
