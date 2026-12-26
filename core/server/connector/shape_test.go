package connector

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestInferShape(t *testing.T) {
	ts := Frame{Fields: []Field{{Name: "t", Type: TypeTime}, {Name: "a", Type: TypeNumber}, {Name: "b", Type: TypeNumber}}, Values: [][]any{{}, {}, {}}}
	if InferShape(ts) != ShapeTimeSeries {
		t.Fatal("time + numbers is a time series")
	}
	mixed := Frame{Fields: []Field{{Name: "t", Type: TypeTime}, {Name: "host", Type: TypeString}}, Values: [][]any{{}, {}}}
	if InferShape(mixed) != ShapeTable {
		t.Fatal("a string column makes it a table")
	}
	only := Frame{Fields: []Field{{Name: "t", Type: TypeTime}}, Values: [][]any{{}}}
	if InferShape(only) != ShapeTable {
		t.Fatal("one time column is a table")
	}
	tr := Frame{Fields: []Field{{Name: TraceID}, {Name: SpanID}, {Name: TraceStart, Type: TypeTime}, {Name: TraceDur, Type: TypeNumber}}, Values: [][]any{{}, {}, {}, {}}}
	if InferShape(tr) != ShapeTrace {
		t.Fatal("span columns make a trace")
	}
	tr.Meta.Shape = ShapeTable
	if InferShape(tr) != ShapeTable {
		t.Fatal("a declared shape wins")
	}
}

func TestValidateShape(t *testing.T) {
	if err := ValidateShape(Frame{Fields: []Field{{Name: "a"}}, Values: [][]any{}}); err == nil {
		t.Fatal("field/column count mismatch")
	}
	if err := ValidateShape(Frame{Fields: []Field{{Name: "a"}, {Name: "b"}}, Values: [][]any{{1}, {1, 2}}}); err == nil || !strings.Contains(err.Error(), `"b"`) {
		t.Fatalf("ragged columns: %v", err)
	}
	if err := ValidateShape(Frame{Fields: []Field{{Name: "a", Type: TypeNumber}}, Values: [][]any{{1}}, Meta: Meta{Shape: ShapeTimeSeries}}); err == nil {
		t.Fatal("declared timeseries without time field")
	}
	if err := ValidateShape(Frame{Fields: []Field{{Name: "a"}}, Values: [][]any{{1}}, Meta: Meta{Shape: ShapeTrace}}); err == nil {
		t.Fatal("declared trace without span columns")
	}
	if err := ValidateShape(Frame{Fields: []Field{{Name: "a", Type: TypeString}}, Values: [][]any{{"x"}}}); err != nil {
		t.Fatal(err)
	}
}

func spanFrame() Frame {
	return Frame{Fields: []Field{{Name: "trace_id"}, {Name: "span_id"}, {Name: "parent_span_id"}, {Name: "service_name"}, {Name: "span_name"}, {Name: "start_time", Type: TypeString}, {Name: "duration_ms", Type: TypeString}, {Name: "extra"}},
		Values: [][]any{
			{"t1", "t1", "t1", "t1", "t2"},
			{"a", "b", "c", "d", "x"},
			{"", "a", "a", "zzz", ""}, // d's parent does not exist in the frame: becomes a root
			{"api", "api", "db", "db", "web"},
			{"GET /", "auth", "q1", "q2", "GET /x"},
			{"2026-01-01T00:00:00Z", "2026-01-01T00:00:00.001Z", "2026-01-01T00:00:00.002Z", "2026-01-01T00:00:00.003Z", "2026-01-01T00:00:00Z"},
			{10.0, 2.0, 3.0, 1.0, 5.0},
			{1, 2, 3, 4, 5},
		}}
}

func TestAsTraceMapsAliasesAndExplicitColumns(t *testing.T) {
	out, err := AsTrace(spanFrame(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.Meta.Shape != ShapeTrace || InferShape(out) != ShapeTrace {
		t.Fatal("shape not set")
	}
	want := map[string]FieldType{TraceID: TypeString, SpanID: TypeString, ParentSpanID: TypeString, TraceService: TypeString, TraceName: TypeString, TraceStart: TypeTime, TraceDur: TypeNumber}
	got := map[string]FieldType{}
	for _, f := range out.Fields {
		got[f.Name] = f.Type
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("column %s type %q, want %q (have %v)", k, got[k], v, got)
		}
	}
	if _, ok := got["extra"]; ok {
		t.Error("a non span column leaked into the trace frame")
	}
	if err := ValidateShape(out); err != nil {
		t.Fatal(err)
	}
	// explicit mapping beats aliases; a mapping to a missing column is an error naming it
	f := spanFrame()
	f.Fields[7].Name = "my_dur"
	if _, err := AsTrace(f, map[string]string{TraceDur: "my_dur"}); err != nil {
		t.Fatal(err)
	}
	if _, err := AsTrace(f, map[string]string{TraceDur: "nope"}); err == nil || !strings.Contains(err.Error(), "durationMs (mapped to nope)") {
		t.Fatalf("%v", err)
	}
	if _, err := AsTrace(Frame{Fields: []Field{{Name: "a"}}, Values: [][]any{{1}}}, nil); err == nil || !strings.Contains(err.Error(), "traceId") || !strings.Contains(err.Error(), "columns are a") {
		t.Fatalf("%v", err)
	}
}

func TestTraceTree(t *testing.T) {
	f, err := AsTrace(spanFrame(), nil)
	if err != nil {
		t.Fatal(err)
	}
	trees, err := TraceTree(f)
	if err != nil {
		t.Fatal(err)
	}
	t1 := trees["t1"]
	if len(t1) != 2 || t1[0].SpanID != "a" || len(t1[0].Children) != 2 || t1[0].Children[0].SpanID != "b" || t1[1].SpanID != "d" {
		b, _ := json.Marshal(t1)
		t.Fatalf("t1 tree: %s", b)
	}
	if len(trees["t2"]) != 1 {
		t.Fatalf("t2: %v", trees["t2"])
	}
	// the same span id in two traces does not mix
	g := Frame{Fields: []Field{{Name: TraceID}, {Name: SpanID}, {Name: ParentSpanID}, {Name: TraceStart, Type: TypeTime}, {Name: TraceDur, Type: TypeNumber}},
		Values: [][]any{{"A", "A", "B", "B"}, {"1", "2", "1", "2"}, {"", "1", "", "1"}, {"t", "t", "t", "t"}, {1.0, 1.0, 1.0, 1.0}}}
	tg, _ := TraceTree(g)
	if len(tg["A"]) != 1 || len(tg["B"]) != 1 || len(tg["A"][0].Children) != 1 || tg["A"][0].Children[0].Row != 1 {
		t.Fatalf("%v", tg)
	}
	// a cycle and a self parent are broken, never an infinite loop
	cyc := Frame{Fields: g.Fields, Values: [][]any{{"A", "A", "A"}, {"1", "2", "3"}, {"2", "1", "3"}, {"t", "t", "t"}, {1.0, 1.0, 1.0}}}
	tc, _ := TraceTree(cyc)
	if len(tc["A"]) == 0 {
		t.Fatalf("a cycle left no root: %v", tc)
	}
	if _, err := TraceTree(Frame{Fields: []Field{{Name: "a"}}, Values: [][]any{{1}}}); err == nil {
		t.Fatal("a table is not a trace")
	}
}
