package workflow

import (
	"errors"
	"fmt"
	"strings"

	"nebula.dev/nebula/core/server/frameops"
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

// wfEval is the workflow expression language as the frameops Evaluator.
type wfEval struct{}

func (wfEval) Bool(expr string, row map[string]any) (bool, error) {
	ok, err := EvalBool(expr, Env{Root: map[string]any{"row": row}})
	if err != nil {
		return false, errors.New(errText(err))
	}
	return ok, nil
}

func (wfEval) Value(expr string, row map[string]any) (any, error) {
	v, err := Eval(expr, Env{Root: map[string]any{"row": row}})
	if err != nil {
		return nil, errors.New(errText(err))
	}
	return v, nil
}

func toOps(t *table) *frameops.Table {
	return &frameops.Table{Cols: t.cols, Types: t.types, Rows: t.rows}
}

// transform applies one operation through the shared operator package (core/server/frameops), which enforces the row and cell caps.
// args are already rendered.
func transform(op string, ins []*table, args map[string]any, maxRows int) (*table, error) {
	ops := make([]*frameops.Table, len(ins))
	for i, t := range ins {
		ops[i] = toOps(t)
	}
	out, err := frameops.Apply(op, ops, args, wfEval{}, frameops.Limits{MaxRows: maxRows})
	if err != nil {
		var fe *frameops.Error
		if errors.As(err, &fe) {
			class := ClassInvalid
			if fe.Kind == frameops.KindLimit {
				class = ClassLimit
			}
			return nil, &stepErr{Class: class, Message: fe.Msg}
		}
		return nil, err
	}
	return &table{cols: out.Cols, types: out.Types, rows: out.Rows}, nil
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
