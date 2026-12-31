package workflow

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
)

func frameOf(rows int, cols ...string) map[string]any {
	fields := make([]any, len(cols))
	values := make([]any, len(cols))
	for i, c := range cols {
		fields[i] = map[string]any{"name": c, "type": "number"}
		values[i] = make([]any, rows)
	}
	return map[string]any{"fields": fields, "values": values}
}

func wantClass(t *testing.T, err error, class string) *stepErr {
	t.Helper()
	var se *stepErr
	if !errors.As(err, &se) || se.Class != class {
		t.Fatalf("want a %s step error, got %v", class, err)
	}
	return se
}

// R165-05: a frame over the cell cap is refused before the row view is built, and the message says how many rows fit.
func TestTableOfChecksCellsBeforeCopyingRows(t *testing.T) {
	var before, after runtime.MemStats
	f := frameOf(1000000, "a", "b", "c")
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err := tableOf(f, 1000000)
	runtime.ReadMemStats(&after)
	se := wantClass(t, err, ClassLimit)
	if !strings.Contains(se.Message, "at most 666666 rows fit") {
		t.Fatalf("message: %s", se.Message)
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 1<<20 {
		t.Fatalf("the refusal allocated %d bytes: the rows were copied first", grew)
	}
}

// R165-03: a frame wider than the column cap is a limit error, and 20,000 fields do not cost a second.
func TestTableOfRefusesAWideFrame(t *testing.T) {
	cols := make([]string, 20000)
	for i := range cols {
		cols[i] = "c"
	}
	_, err := tableOf(frameOf(1, cols...), 1000)
	wantClass(t, err, ClassLimit)
}

func TestTableOfStillRefusesRowsOverTheRunCap(t *testing.T) {
	_, err := tableOf(frameOf(11, "a"), 10)
	se := wantClass(t, err, ClassLimit)
	if se.Message != "a frame has more than 10 rows" {
		t.Fatalf("message: %s", se.Message)
	}
}

// R165-04 through the step vocabulary: duplicate output names are an invalid step, not a silently unreachable column.
func TestTransformRefusesDuplicateOutputNames(t *testing.T) {
	in := &table{cols: []string{"k", "v"}, types: []string{"string", "number"}, rows: [][]any{{"a", 1.0}}}
	_, err := transform(context.Background(), "project", []*table{in}, map[string]any{"columns": []any{"v", "v"}}, 100)
	wantClass(t, err, ClassInvalid)
	_, err = transform(context.Background(), "aggregate", []*table{in}, map[string]any{"aggregations": []any{map[string]any{"fn": "count"}, map[string]any{"fn": "count"}}}, 100)
	wantClass(t, err, ClassInvalid)
	out, err := transform(context.Background(), "join", []*table{in, in}, map[string]any{"on": "k"}, 100)
	if err != nil || strings.Join(out.cols, ",") != "k,v,v_right" {
		t.Fatalf("join: %v %v", err, out)
	}
}

// A cancelled run stops a long transform at the next poll instead of running it to the end.
func TestTransformStopsWhenTheRunIsCancelled(t *testing.T) {
	in := &table{cols: []string{"v"}, types: []string{"number"}}
	for i := 0; i < 20000; i++ {
		in.rows = append(in.rows, []any{float64(i)})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := transform(ctx, "filter", []*table{in}, map[string]any{"where": "row.v >= 0"}, 100000)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}
