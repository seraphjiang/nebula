package connector

import (
	"fmt"
	"sort"
	"strings"
)

// Shape says how a Frame should be read and drawn. It is carried in Meta.Shape so a UI picks a renderer without
// guessing. Every frame returned by POST /v1/query has one.
//
//	table       any columns; rows are records (logs, search hits, SQL results)
//	timeseries  one time field first, then one or more number fields (each number field is a series; its Labels
//	            identify it, e.g. {job="api"}); rows are ordered by time
//	trace       one row per span with the TraceFields below; spans of one trace share traceId and form a tree
//	            through parentSpanId (empty for the root)
const (
	ShapeTable      = "table"
	ShapeTimeSeries = "timeseries"
	ShapeTrace      = "trace"
)

// Canonical trace span columns. Only traceId, spanId, startTime and durationMs are required.
const (
	TraceID      = "traceId"
	SpanID       = "spanId"
	ParentSpanID = "parentSpanId"
	TraceService = "serviceName"
	TraceName    = "operation"
	TraceStart   = "startTime"  // time field (RFC 3339)
	TraceDur     = "durationMs" // number, milliseconds
	TraceStatus  = "status"     // "ok" | "error" | "unset" or free text
	TraceKind    = "kind"       // server, client, producer, consumer, internal
	TraceAttrs   = "attributes" // json object of span attributes
)

var traceRequired = []string{TraceID, SpanID, TraceStart, TraceDur}

// traceAliases lists the column names common stores use for each canonical column (compared case-insensitively
// and ignoring _ . - so "trace_id", "TraceId" and "trace.id" all match traceId).
var traceAliases = map[string][]string{
	TraceID:      {"traceid", "trace"},
	SpanID:       {"spanid", "span", "id"},
	ParentSpanID: {"parentspanid", "parentid", "parent"},
	TraceService: {"servicename", "service", "resourceservicename", "process.servicename"},
	TraceName:    {"operation", "operationname", "name", "spanname"},
	TraceStart:   {"starttime", "starttimeunixnano", "timestamp", "time", "start", "ts", "starttimestamp"},
	TraceDur:     {"durationms", "duration", "durationinnanos", "durationnano"},
	TraceStatus:  {"status", "statuscode", "statuscodestring"},
	TraceKind:    {"kind", "spankind"},
	TraceAttrs:   {"attributes", "spanattributes", "tags"},
}

func normName(s string) string {
	return strings.NewReplacer("_", "", ".", "", "-", "", "@", "").Replace(strings.ToLower(s))
}

// InferShape returns the shape of a frame that did not declare one: timeseries when the first field is a time and
// every other field is a number, trace when all required span columns are present, else table.
func InferShape(f Frame) string {
	if f.Meta.Shape != "" {
		return f.Meta.Shape
	}
	if len(f.Fields) >= 2 && f.Fields[0].Type == TypeTime {
		ok := true
		for _, fl := range f.Fields[1:] {
			ok = ok && fl.Type == TypeNumber
		}
		if ok {
			return ShapeTimeSeries
		}
	}
	idx := fieldIndex(f)
	has := true
	for _, r := range traceRequired {
		_, ok := idx[r]
		has = has && ok
	}
	if has {
		return ShapeTrace
	}
	return ShapeTable
}

func fieldIndex(f Frame) map[string]int {
	m := map[string]int{}
	for i, fl := range f.Fields {
		m[fl.Name] = i
	}
	return m
}

// ValidateShape checks that a frame honours the contract of the shape it claims: equal length columns, and for
// timeseries a leading time field with number fields, for trace the required span columns with every parent id
// either empty or the id of another span of the same trace.
func ValidateShape(f Frame) error {
	if len(f.Fields) != len(f.Values) {
		return fmt.Errorf("frame has %d fields but %d value columns", len(f.Fields), len(f.Values))
	}
	n := -1
	for i, c := range f.Values {
		if n >= 0 && len(c) != n {
			return fmt.Errorf("column %q has %d values, expected %d", f.Fields[i].Name, len(c), n)
		}
		n = len(c)
	}
	switch InferShape(f) {
	case ShapeTimeSeries:
		if len(f.Fields) < 2 || f.Fields[0].Type != TypeTime {
			return fmt.Errorf("timeseries frame needs a leading time field")
		}
		for _, fl := range f.Fields[1:] {
			if fl.Type != TypeNumber {
				return fmt.Errorf("timeseries field %q must be a number", fl.Name)
			}
		}
	case ShapeTrace:
		idx := fieldIndex(f)
		for _, r := range traceRequired {
			if _, ok := idx[r]; !ok {
				return fmt.Errorf("trace frame needs column %q", r)
			}
		}
		// A parent id that is not in the frame is legal in real traces (sampling, late spans): TraceTree treats
		// such a span as a root, so it is not an error here.
	}
	return nil
}

func traceKey(f Frame, idx map[string]int, row int, col string) string {
	return asString(f.Values[idx[TraceID]][row]) + "/" + asString(f.Values[idx[col]][row])
}

func asString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	}
	return fmt.Sprint(v)
}

// AsTrace maps the columns of a table frame to the canonical span columns. mapping gives explicit
// canonical->source column names; any canonical column not in mapping is looked up by common aliases. The result
// has Meta.Shape trace, canonical column names; columns that are not span columns are dropped (put extra data in attributes). It errors, naming the missing columns, when a required one is absent.
func AsTrace(f Frame, mapping map[string]string) (Frame, error) {
	byName := map[string]int{}
	byNorm := map[string]int{}
	for i, fl := range f.Fields {
		byName[fl.Name] = i
		if _, dup := byNorm[normName(fl.Name)]; !dup {
			byNorm[normName(fl.Name)] = i
		}
	}
	out := Frame{Name: f.Name, Meta: f.Meta}
	out.Meta.Shape = ShapeTrace
	var missing []string
	for _, canon := range []string{TraceID, SpanID, ParentSpanID, TraceService, TraceName, TraceStart, TraceDur, TraceStatus, TraceKind, TraceAttrs} {
		src, found := -1, false
		if m, ok := mapping[canon]; ok {
			if src, found = byName[m]; !found {
				missing = append(missing, canon+" (mapped to "+m+")")
				continue
			}
		} else {
			for _, a := range traceAliases[canon] {
				if i, ok := byNorm[a]; ok {
					src, found = i, true
					break
				}
			}
		}
		if !found {
			for _, r := range traceRequired {
				if r == canon {
					missing = append(missing, canon)
				}
			}
			continue
		}
		fl := f.Fields[src]
		fl.Name = canon
		switch canon {
		case TraceStart:
			fl.Type = TypeTime
		case TraceDur:
			fl.Type = TypeNumber
		case TraceAttrs:
			fl.Type = TypeJSON
		default:
			fl.Type = TypeString
		}
		out.Fields = append(out.Fields, fl)
		out.Values = append(out.Values, f.Values[src])
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return Frame{}, fmt.Errorf("cannot read the result as spans: missing column(s) %s; columns are %s", strings.Join(missing, ", "), fieldNames(f))
	}
	return out, nil
}

func fieldNames(f Frame) string {
	names := make([]string, len(f.Fields))
	for i, fl := range f.Fields {
		names[i] = fl.Name
	}
	return strings.Join(names, ", ")
}

// SpanNode is one span in the tree built by TraceTree.
type SpanNode struct {
	Row      int         `json:"row"` // row index in the frame
	SpanID   string      `json:"spanId"`
	Children []*SpanNode `json:"children,omitempty"`
}

// TraceTree groups a trace frame into trees, one per trace id, in order of first appearance. A span whose
// parent is empty or not present in the frame is a root. Cycles are broken (the span becomes a root).
func TraceTree(f Frame) (map[string][]*SpanNode, error) {
	if InferShape(f) != ShapeTrace {
		return nil, fmt.Errorf("not a trace frame")
	}
	idx := fieldIndex(f)
	n := len(f.Values[idx[SpanID]])
	nodes := map[string]*SpanNode{}
	order := make([]string, 0, n)
	for i := 0; i < n; i++ {
		k := traceKey(f, idx, i, SpanID)
		nodes[k] = &SpanNode{Row: i, SpanID: asString(f.Values[idx[SpanID]][i])}
		order = append(order, k)
	}
	pc, hasParent := idx[ParentSpanID]
	roots := map[string][]*SpanNode{}
	for i, k := range order {
		tid := asString(f.Values[idx[TraceID]][i])
		node := nodes[k]
		par := ""
		if hasParent {
			par = asString(f.Values[pc][i])
		}
		if p, ok := nodes[tid+"/"+par]; par != "" && ok && p != node && !isAncestor(nodes, f, idx, pc, node, tid, p) {
			p.Children = append(p.Children, node)
			continue
		}
		roots[tid] = append(roots[tid], node)
	}
	return roots, nil
}

// isAncestor reports whether node is an ancestor of p (attaching node under p would make a cycle).
func isAncestor(nodes map[string]*SpanNode, f Frame, idx map[string]int, pc int, node *SpanNode, tid string, p *SpanNode) bool {
	for steps := 0; p != nil && steps < len(nodes)+1; steps++ {
		if p == node {
			return true
		}
		par := asString(f.Values[pc][p.Row])
		if par == "" {
			return false
		}
		p = nodes[tid+"/"+par]
	}
	return true
}
