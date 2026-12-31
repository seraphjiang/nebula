package frameops

import (
	"encoding/json"
	"errors"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
)

// Golden contract tests: each operator's exact output, as JSON, for a fixed input. A change to an operator's behaviour changes a golden string,
// and has to be made on purpose.

func people() *Table {
	return &Table{Cols: []string{"id", "name", "age"}, Types: []string{"number", "string", "number"}, Rows: [][]any{
		{1.0, "ann", 31.0}, {2.0, "bob", 25.0}, {3.0, "cy", 40.0}, {4.0, "dee", 25.0},
	}}
}

func orders() *Table {
	return &Table{Cols: []string{"id", "item"}, Types: []string{"number", "string"}, Rows: [][]any{
		{1.0, "pen"}, {1.0, "ink"}, {3.0, "pad"}, {9.0, "orphan"},
	}}
}

func js(t *testing.T, tb *Table) string {
	t.Helper()
	b, err := json.Marshal(struct {
		Cols  []string `json:"cols"`
		Types []string `json:"types"`
		Rows  [][]any  `json:"rows"`
	}{tb.Cols, tb.Types, tb.Rows})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func golden(t *testing.T, got *Table, err error, want string) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if g := js(t, got); g != want {
		t.Fatalf("golden mismatch\n got: %s\nwant: %s", g, want)
	}
}

type fakeEval struct{}

// Bool understands "age > N", Value understands "age * 2" and "name".
func (fakeEval) Bool(expr string, row map[string]any) (bool, error) {
	if expr == "age > 30" {
		return row["age"].(float64) > 30, nil
	}
	return false, errors.New("bad expression")
}
func (fakeEval) Value(expr string, row map[string]any) (any, error) {
	switch expr {
	case "age * 2":
		return row["age"].(float64) * 2, nil
	case "name":
		return row["name"], nil
	}
	return nil, errors.New("bad expression")
}

func TestFilterGolden(t *testing.T) {
	got, err := Apply("filter", []*Table{people()}, map[string]any{"where": "age > 30"}, fakeEval{}, Limits{})
	golden(t, got, err, `{"cols":["id","name","age"],"types":["number","string","number"],"rows":[[1,"ann",31],[3,"cy",40]]}`)

	got, err = Apply("filter", []*Table{people()}, map[string]any{"where": map[string]any{"col": "age", "op": "eq", "value": 25.0}}, nil, Limits{})
	golden(t, got, err, `{"cols":["id","name","age"],"types":["number","string","number"],"rows":[[2,"bob",25],[4,"dee",25]]}`)

	// Several structured conditions all have to hold.
	got, err = Apply("filter", []*Table{people()}, map[string]any{"where": []any{
		map[string]any{"col": "age", "op": "ge", "value": 25.0}, map[string]any{"col": "name", "op": "prefix", "value": "d"}}}, nil, Limits{})
	golden(t, got, err, `{"cols":["id","name","age"],"types":["number","string","number"],"rows":[[4,"dee",25]]}`)
}

func TestFilterRefusals(t *testing.T) {
	for name, args := range map[string]map[string]any{
		"expression with no evaluator": {"where": "age > 30"},
		"unknown column":               {"where": map[string]any{"col": "nope", "op": "eq", "value": 1.0}},
		"unknown op":                   {"where": map[string]any{"col": "age", "op": "regex", "value": "x"}},
		"in without a list":            {"where": map[string]any{"col": "age", "op": "in", "value": 1.0}},
		"no condition":                 {},
	} {
		_, err := Apply("filter", []*Table{people()}, args, nil, Limits{})
		var fe *Error
		if !errors.As(err, &fe) || fe.Kind != KindInvalid {
			t.Errorf("%s: want an invalid error, got %v", name, err)
		}
	}
	if _, err := Apply("filter", []*Table{people()}, map[string]any{"where": "oops"}, fakeEval{}, Limits{}); err == nil {
		t.Error("an evaluator error must surface")
	}
}

func TestRenameGolden(t *testing.T) {
	got, err := Apply("rename", []*Table{people()}, map[string]any{"map": map[string]any{"name": "who", "nope": "x"}}, nil, Limits{})
	golden(t, got, err, `{"cols":["id","who","age"],"types":["number","string","number"],"rows":[[1,"ann",31],[2,"bob",25],[3,"cy",40],[4,"dee",25]]}`)
	if _, err := Apply("rename", []*Table{people()}, map[string]any{"map": map[string]any{"name": "id"}}, nil, Limits{}); err == nil {
		t.Error("a rename that makes two columns share a name must be refused")
	}
}

func TestCalcGolden(t *testing.T) {
	got, err := Apply("derive", []*Table{people()}, map[string]any{"as": "double", "expr": "age * 2"}, fakeEval{}, Limits{})
	golden(t, got, err, `{"cols":["id","name","age","double"],"types":["number","string","number","number"],"rows":[[1,"ann",31,62],[2,"bob",25,50],[3,"cy",40,80],[4,"dee",25,50]]}`)
	if _, err := Apply("calc", []*Table{people()}, map[string]any{"as": "age", "expr": "age * 2"}, fakeEval{}, Limits{}); err == nil {
		t.Error("calc over an existing column name must be refused")
	}
	if _, err := Apply("calc", []*Table{people()}, map[string]any{"as": "x", "expr": "age * 2"}, nil, Limits{}); err == nil {
		t.Error("calc with no evaluator must be refused")
	}
}

func TestUnionGolden(t *testing.T) {
	got, err := Apply("union", []*Table{orders(), {Cols: []string{"item", "qty"}, Types: []string{"string", "number"}, Rows: [][]any{{"cap", 5.0}}}}, nil, nil, Limits{})
	golden(t, got, err, `{"cols":["id","item","qty"],"types":["number","string","number"],"rows":[[1,"pen",null],[1,"ink",null],[3,"pad",null],[9,"orphan",null],[null,"cap",5]]}`)
}

func TestJoinGolden(t *testing.T) {
	got, err := Apply("join", []*Table{people(), orders()}, map[string]any{"on": []any{"id"}}, nil, Limits{})
	golden(t, got, err, `{"cols":["id","name","age","item"],"types":["number","string","number","string"],"rows":[[1,"ann",31,"pen"],[1,"ann",31,"ink"],[3,"cy",40,"pad"]]}`)
	got, err = Apply("join", []*Table{people(), orders()}, map[string]any{"on": "id", "kind": "left"}, nil, Limits{})
	golden(t, got, err, `{"cols":["id","name","age","item"],"types":["number","string","number","string"],"rows":[[1,"ann",31,"pen"],[1,"ann",31,"ink"],[2,"bob",25,null],[3,"cy",40,"pad"],[4,"dee",25,null]]}`)
	// A clashing non-key column gets _right.
	l := &Table{Cols: []string{"k", "v"}, Types: []string{"string", "number"}, Rows: [][]any{{"a", 1.0}}}
	r := &Table{Cols: []string{"k", "v"}, Types: []string{"string", "number"}, Rows: [][]any{{"a", 2.0}}}
	got, err = Join(l, r, []string{"k"}, "inner", Limits{})
	golden(t, got, err, `{"cols":["k","v","v_right"],"types":["string","number","number"],"rows":[["a",1,2]]}`)
}

func TestSortAndLimitGolden(t *testing.T) {
	got, err := Apply("sort", []*Table{people()}, map[string]any{"by": []any{"age", "name"}, "desc": true}, nil, Limits{})
	golden(t, got, err, `{"cols":["id","name","age"],"types":["number","string","number"],"rows":[[3,"cy",40],[1,"ann",31],[4,"dee",25],[2,"bob",25]]}`)
	got, err = Apply("limit", []*Table{people()}, map[string]any{"rows": 2.0}, nil, Limits{})
	golden(t, got, err, `{"cols":["id","name","age"],"types":["number","string","number"],"rows":[[1,"ann",31],[2,"bob",25]]}`)
	// Sort is stable: equal ages keep their input order.
	got, err = Sort(people(), []string{"age"}, false)
	golden(t, got, err, `{"cols":["id","name","age"],"types":["number","string","number"],"rows":[[2,"bob",25],[4,"dee",25],[1,"ann",31],[3,"cy",40]]}`)
}

func TestAggregateAndProjectGolden(t *testing.T) {
	got, err := Apply("aggregate", []*Table{people()}, map[string]any{"by": []any{"age"}, "aggregations": []any{
		map[string]any{"fn": "count"}, map[string]any{"fn": "sum", "col": "id", "as": "ids"}}}, nil, Limits{})
	golden(t, got, err, `{"cols":["age","count","ids"],"types":["number","number","number"],"rows":[[31,1,1],[25,2,6],[40,1,3]]}`)
	got, err = Apply("project", []*Table{people()}, map[string]any{"columns": []any{"age", "id"}}, nil, Limits{})
	golden(t, got, err, `{"cols":["age","id"],"types":["number","number"],"rows":[[31,1],[25,2],[40,3],[25,4]]}`)
}

func TestOperatorsDoNotChangeTheirInputs(t *testing.T) {
	in := people()
	before := js(t, in)
	for _, op := range []struct {
		name string
		args map[string]any
	}{
		{"sort", map[string]any{"by": "age", "desc": true}},
		{"rename", map[string]any{"map": map[string]any{"name": "who"}}},
		{"limit", map[string]any{"rows": 1.0}},
		{"derive", map[string]any{"as": "d", "expr": "age * 2"}},
		{"filter", map[string]any{"where": "age > 30"}},
	} {
		if _, err := Apply(op.name, []*Table{in}, op.args, fakeEval{}, Limits{}); err != nil {
			t.Fatal(op.name, err)
		}
		if js(t, in) != before {
			t.Fatalf("%s changed its input", op.name)
		}
	}
}

func TestUnknownOperationAndNoInput(t *testing.T) {
	if _, err := Apply("pivot", []*Table{people()}, nil, nil, Limits{}); err == nil {
		t.Error("unknown op")
	}
	if _, err := Apply("sort", nil, nil, nil, Limits{}); err == nil {
		t.Error("no input")
	}
}

// ---- caps ----

func big(n int) *Table {
	tb := &Table{Cols: []string{"k", "v"}, Types: []string{"number", "number"}}
	for i := 0; i < n; i++ {
		tb.Rows = append(tb.Rows, []any{1.0, float64(i)})
	}
	return tb
}

func wantLimit(t *testing.T, err error, what string) {
	t.Helper()
	var fe *Error
	if !errors.As(err, &fe) || fe.Kind != KindLimit {
		t.Fatalf("%s: want a limit error, got %v", what, err)
	}
}

func TestRowCap(t *testing.T) {
	lim := Limits{MaxRows: 10}
	// 4 x 4 rows on one key is 16 joined rows: over 10, refused while it is built.
	_, err := Apply("join", []*Table{big(4), big(4)}, map[string]any{"on": "k"}, nil, lim)
	wantLimit(t, err, "join")
	_, err = Apply("union", []*Table{big(6), big(6)}, nil, nil, lim)
	wantLimit(t, err, "union")
	_, err = FromColumns([]string{"a"}, []string{"number"}, [][]any{make([]any, 11)}, lim)
	wantLimit(t, err, "frame")
	// At the cap is allowed.
	if _, err := Apply("union", []*Table{big(5), big(5)}, nil, nil, lim); err != nil {
		t.Fatalf("10 rows at a cap of 10 must pass: %v", err)
	}
	// The cap applies to every operator's result, not only to the growing ones: a calc cannot push a table past the cap by adding columns, below.
	_, err = Apply("filter", []*Table{big(11)}, map[string]any{"where": map[string]any{"col": "k", "op": "eq", "value": 1.0}}, nil, lim)
	wantLimit(t, err, "filter result")
}

func TestMemoryCap(t *testing.T) {
	// 6 rows x 2 columns = 12 cells; a cap of 10 cells refuses it though the rows cap allows it.
	lim := Limits{MaxRows: 1000, MaxCells: 10}
	_, err := Apply("union", []*Table{big(3), big(3)}, nil, nil, lim)
	wantLimit(t, err, "union cells")
	_, err = Apply("join", []*Table{big(2), big(2)}, map[string]any{"on": "k"}, nil, Limits{MaxRows: 1000, MaxCells: 6})
	wantLimit(t, err, "join cells") // 4 rows x 3 columns = 12
	_, err = FromColumns([]string{"a", "b"}, nil, [][]any{make([]any, 6), make([]any, 6)}, lim)
	wantLimit(t, err, "frame cells")
	// Calc widens a table: 5 rows x 2 columns is 10 cells and passes the input, 5 x 3 = 15 does not.
	_, err = Apply("derive", []*Table{big(5)}, map[string]any{"as": "w", "expr": "name"}, fakeEvalName{}, lim)
	wantLimit(t, err, "calc widening")
}

type fakeEvalName struct{ fakeEval }

func (fakeEvalName) Value(string, map[string]any) (any, error) { return "x", nil }

func TestDefaultLimitsApply(t *testing.T) {
	if (Limits{}).rows() != DefaultMaxRows || (Limits{}).cells() != DefaultMaxCells {
		t.Fatal("zero Limits must take the defaults")
	}
	// A table of exactly the default cell cap passes, one cell more does not.
	lim := Limits{MaxRows: 5000000}
	if err := lim.check("x", 1000000, 2); err != nil {
		t.Fatal(err)
	}
	wantLimit(t, lim.check("x", 1000001, 2), "default cells")
	if (Limits{}).cols() != DefaultMaxCols {
		t.Fatal("zero MaxCols must take the default")
	}
}

// ---- connector frames ----

func TestFrameRoundTripKeepsLabelsAndUnit(t *testing.T) {
	f := connector.Frame{Name: "cpu", Meta: connector.Meta{Truncated: true},
		Fields: []connector.Field{{Name: "t", Type: connector.TypeTime}, {Name: "v", Type: connector.TypeNumber, Unit: "percent", Labels: map[string]string{"host": "a"}}},
		Values: [][]any{{"2026-01-01T00:00:00Z", "2026-01-01T00:01:00Z"}, {1.0, 9.0}}}
	tb, err := FromFrame(f, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	out, err := Apply("filter", []*Table{tb}, map[string]any{"where": map[string]any{"col": "v", "op": "gt", "value": 5.0}}, nil, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	g := ToFrame(out, f)
	b, _ := json.Marshal(g)
	want := `{"name":"cpu","fields":[{"name":"t","type":"time"},{"name":"v","type":"number","labels":{"host":"a"},"unit":"percent"}],"values":[["2026-01-01T00:01:00Z"],[9]],"meta":{"truncated":true}}`
	if string(b) != want {
		t.Fatalf("\n got: %s\nwant: %s", b, want)
	}
	if _, err := FromColumns([]string{"a", "b"}, nil, [][]any{{1.0}, {1.0, 2.0}}, Limits{}); err == nil {
		t.Error("ragged columns must be refused")
	}
}

func TestJoinStopsAtTheCapWhileBuilding(t *testing.T) {
	// 1000 x 1000 rows on one key would be a million joined rows. With a cap of 100 the join must stop at row 101, not build them all and check after.
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err := Join(big(1000), big(1000), []string{"k"}, "inner", Limits{MaxRows: 100})
	runtime.ReadMemStats(&after)
	wantLimit(t, err, "join")
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 20<<20 {
		t.Fatalf("the join allocated %d bytes before it refused", grew)
	}
}

func TestSortIsStableOnManyRows(t *testing.T) {
	tb := &Table{Cols: []string{"g", "n"}, Types: []string{"number", "number"}}
	for i := 0; i < 500; i++ {
		tb.Rows = append(tb.Rows, []any{float64(i % 2), float64(i)})
	}
	got, err := Sort(tb, []string{"g"}, false)
	if err != nil {
		t.Fatal(err)
	}
	last := map[float64]float64{0: -1, 1: -1}
	for _, r := range got.Rows {
		g, n := r[0].(float64), r[1].(float64)
		if n < last[g] {
			t.Fatal("equal keys left their input order")
		}
		last[g] = n
	}
}

func TestComparisonOpsGolden(t *testing.T) {
	for op, want := range map[string]string{
		"eq": "[[2,25]]", "ne": "[[1,20],[3,30]]", "lt": "[[1,20]]", "le": "[[1,20],[2,25]]", "gt": "[[3,30]]", "ge": "[[2,25],[3,30]]",
		"contains": "[[2,25]]", "prefix": "[[2,25]]", "in": "[[1,20],[3,30]]", "exists": "[[1,20],[2,25],[3,30]]",
	} {
		tb := &Table{Cols: []string{"id", "v"}, Types: []string{"number", "number"}, Rows: [][]any{{1.0, 20.0}, {2.0, 25.0}, {3.0, 30.0}}}
		val := any(25.0)
		if op == "in" {
			val = []any{20.0, 30.0}
		}
		if op == "contains" {
			val = "5"
		}
		if op == "prefix" {
			val = "25"
		}
		got, err := FilterBy(tb, Cond{Col: "v", Op: op, Value: val})
		if err != nil {
			t.Fatal(op, err)
		}
		if b, _ := json.Marshal(got.Rows); string(b) != want {
			t.Errorf("%s: got %s want %s", op, b, want)
		}
	}
}

// ---- hostile input (R165-03, R165-04, R165-05) ----

func wide(n int, name string) *Table {
	tb := &Table{Cols: make([]string, n), Types: make([]string, n), Rows: [][]any{make([]any, n)}}
	for i := range tb.Cols {
		tb.Cols[i] = name + strconv.Itoa(i)
	}
	return tb
}

func TestColumnCap(t *testing.T) {
	start := time.Now()
	_, err := Apply("union", []*Table{wide(50000, "a"), wide(50000, "b")}, nil, nil, Limits{})
	wantLimit(t, err, "union of 100000 columns")
	if d := time.Since(start); d > time.Second {
		t.Fatalf("refusing 100,000 columns took %v", d)
	}
	_, err = FromColumns(make([]string, 1001), nil, make([][]any, 1001), Limits{})
	wantLimit(t, err, "frame of 1001 columns")
	if _, err = FromColumns(make([]string, 1000), nil, make([][]any, 1000), Limits{}); err != nil {
		t.Fatalf("1000 columns is at the cap: %v", err)
	}
	// Join refuses a result wider than the cap before it reads a row.
	rw := wide(801, "r")
	rw.Cols[0] = "l0"
	_, err = Join(wide(800, "l"), rw, []string{"l0"}, "inner", Limits{})
	wantLimit(t, err, "join width")
	// The width is refused even when there are no rows to trip the per row check.
	rw.Rows = nil
	lw := wide(800, "l")
	lw.Rows = nil
	_, err = Join(lw, rw, []string{"l0"}, "inner", Limits{})
	wantLimit(t, err, "join width with no rows")
	// An input over the cap is refused by Apply, whatever the operation.
	_, err = Apply("limit", []*Table{wide(1001, "c")}, map[string]any{"rows": 1.0}, nil, Limits{})
	wantLimit(t, err, "wide input")
	// ... also when the operation would shrink it below the cap (limit 1 of 11 rows at a cap of 10).
	_, err = Apply("limit", []*Table{big(11)}, map[string]any{"rows": 1.0}, nil, Limits{MaxRows: 10})
	wantLimit(t, err, "long input")
}

func TestWideTablesAreNotQuadratic(t *testing.T) {
	// With the cap raised, 20,000 columns used to take 2.6 s in union (a linear name lookup per column and per cell).
	lim := Limits{MaxCols: 100000}
	n := 20000
	a, b := wide(n, "a"), wide(n, "b")
	for i := 0; i < n/2; i++ { // half the names are shared
		b.Cols[i] = a.Cols[i]
	}
	start := time.Now()
	u, err := Union(lim, a, b)
	if err != nil || len(u.Cols) != n+n/2 {
		t.Fatalf("union: %v %d", err, len(u.Cols))
	}
	cols := append([]string{}, a.Cols...)
	if _, err := Project(a, cols); err != nil {
		t.Fatal(err)
	}
	if _, err := Join(a, b, []string{"a0"}, "inner", lim); err != nil {
		t.Fatal(err)
	}
	if _, err := Aggregate(a, nil, []Agg{{Fn: "count"}}, lim); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("union, project, join and aggregate over 20,000 columns took %v", d)
	}
}

func TestManyToManyJoinOfWideRowsStopsAtTheCap(t *testing.T) {
	mk := func(rows, cols int) *Table {
		tb := &Table{Cols: make([]string, cols), Types: make([]string, cols)}
		tb.Cols[0] = "k"
		for i := 1; i < cols; i++ {
			tb.Cols[i] = "c" + strconv.Itoa(i)
		}
		for r := 0; r < rows; r++ {
			row := make([]any, cols)
			row[0] = 1.0
			tb.Rows = append(tb.Rows, row)
		}
		return tb
	}
	l, r := mk(3000, 40), mk(3000, 40)
	r.Cols = append([]string{"k"}, func() []string {
		o := make([]string, 39)
		for i := range o {
			o[i] = "r" + strconv.Itoa(i)
		}
		return o
	}()...)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	_, err := Join(l, r, []string{"k"}, "inner", Limits{MaxRows: 1000, MaxCells: 100000})
	runtime.ReadMemStats(&after)
	wantLimit(t, err, "9,000,000 row join")
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 20<<20 || time.Since(start) > time.Second {
		t.Fatalf("the join built %d bytes in %v before it refused", grew, time.Since(start))
	}
}

func TestDuplicateOutputNamesAreRefusedOrSuffixed(t *testing.T) {
	// Join: collisions get a numeric suffix, so every column stays reachable.
	l := &Table{Cols: []string{"v", "v_right", "k"}, Types: []string{"", "", ""}, Rows: [][]any{{1.0, 2.0, "a"}}}
	r := &Table{Cols: []string{"k", "v", "v"}, Types: []string{"", "", ""}, Rows: [][]any{{"a", 3.0, 4.0}}}
	got, err := Join(l, r, []string{"k"}, "inner", Limits{})
	golden(t, got, err, `{"cols":["v","v_right","k","v_right2","v_right3"],"types":["","","","",""],"rows":[[1,2,"a",3,4]]}`)
	// Project, aggregate and rename refuse.
	for name, run := range map[string]func() error{
		"project twice": func() error { _, err := Project(people(), []string{"age", "age"}); return err },
		"two counts": func() error {
			_, err := Aggregate(people(), nil, []Agg{{Fn: "count"}, {Fn: "count"}}, Limits{})
			return err
		},
		"as like by": func() error {
			_, err := Aggregate(people(), []string{"age"}, []Agg{{Fn: "count", As: "age"}}, Limits{})
			return err
		},
		"by twice": func() error {
			_, err := Aggregate(people(), []string{"age", "age"}, []Agg{{Fn: "count"}}, Limits{})
			return err
		},
		"rename to an existing": func() error { _, err := Rename(people(), map[string]string{"name": "id"}); return err },
		"left side duplicates": func() error {
			d := &Table{Cols: []string{"k", "k"}, Types: []string{"", ""}, Rows: [][]any{{1.0, 2.0}}}
			_, err := Join(d, orders(), []string{"k"}, "inner", Limits{})
			return err
		},
	} {
		var fe *Error
		if err := run(); !errors.As(err, &fe) || fe.Kind != KindInvalid {
			t.Errorf("%s: want an invalid error, got %v", name, err)
		}
	}
	// The same through Apply.
	if _, err := Apply("project", []*Table{people()}, map[string]any{"columns": []any{"id", "id"}}, nil, Limits{}); err == nil {
		t.Error("apply project twice")
	}
}

func TestCellCapIsCheckedBeforeTheRowCopy(t *testing.T) {
	// 1,000,000 rows of 3 columns against a cap of 2,000,000 cells. The columns exist already (the caller's own data); building the row
	// view would allocate about 70 MB more. The refusal has to come first, and it has to say how many rows fit.
	const n = 1000000
	cols := [][]any{make([]any, n), make([]any, n), make([]any, n)}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err := FromColumns([]string{"a", "b", "c"}, nil, cols, Limits{MaxRows: n})
	runtime.ReadMemStats(&after)
	wantLimit(t, err, "1,000,000 x 3")
	if !strings.Contains(err.Error(), "at most 666666 rows fit") {
		t.Fatalf("the message must say the effective row limit: %v", err)
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 1<<20 {
		t.Fatalf("the refusal allocated %d bytes: the rows were copied first", grew)
	}
}

func TestCancelStopsLongLoops(t *testing.T) {
	stop := errors.New("stopped")
	tb := &Table{Cols: []string{"k", "v"}, Types: []string{"", ""}}
	for i := 0; i < 50000; i++ {
		tb.Rows = append(tb.Rows, []any{1.0, float64(i)})
	}
	calls := 0
	lim := Limits{MaxRows: 1000000, Cancel: func() error { calls++; return stop }}
	for name, run := range map[string]func() error{
		"filter": func() error {
			_, err := Apply("filter", []*Table{tb}, map[string]any{"where": "x"}, anyEval{}, lim)
			return err
		},
		"derive": func() error {
			_, err := Apply("derive", []*Table{tb}, map[string]any{"as": "d", "expr": "x"}, anyEval{}, lim)
			return err
		},
		"union": func() error { _, err := Union(lim, tb, tb); return err },
		"join": func() error {
			_, err := Join(tb, &Table{Cols: []string{"k"}, Types: []string{""}, Rows: [][]any{{1.0}}}, []string{"k"}, "inner", lim)
			return err
		},
		"aggregate": func() error { _, err := Aggregate(tb, []string{"v"}, []Agg{{Fn: "count"}}, lim); return err },
	} {
		calls = 0
		if err := run(); !errors.Is(err, stop) || calls != 1 {
			t.Errorf("%s: err=%v polls=%d: must stop at the first poll", name, err, calls)
		}
	}
	// No Cancel set: the same work completes.
	if _, err := Union(Limits{MaxRows: 1000000}, tb, tb); err != nil {
		t.Fatal(err)
	}
}

type anyEval struct{}

func (anyEval) Bool(string, map[string]any) (bool, error) { return true, nil }
func (anyEval) Value(string, map[string]any) (any, error) { return 1.0, nil }
