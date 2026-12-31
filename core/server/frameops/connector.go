package frameops

import "nebula.dev/nebula/core/server/connector"

// FromFrame is the table of a connector frame, refused when over the caps.
func FromFrame(f connector.Frame, lim Limits) (*Table, error) {
	names := make([]string, len(f.Fields))
	types := make([]string, len(f.Fields))
	for i, fd := range f.Fields {
		names[i], types[i] = fd.Name, string(fd.Type)
	}
	return FromColumns(names, types, f.Values, lim)
}

// ToFrame is the connector frame of a table. like is the frame the table came from: a column that keeps its name keeps its labels and unit, and
// the frame keeps its name and meta (Truncated and Warnings still hold after a transform; the executed query is still the query that ran).
func ToFrame(t *Table, like connector.Frame) connector.Frame {
	names, types, cols := t.Columns()
	out := connector.Frame{Name: like.Name, Meta: like.Meta, Values: cols, Fields: make([]connector.Field, len(names))}
	for i, n := range names {
		out.Fields[i] = connector.Field{Name: n, Type: connector.FieldType(types[i])}
		for _, lf := range like.Fields {
			if lf.Name == n {
				out.Fields[i].Labels, out.Fields[i].Unit = lf.Labels, lf.Unit
				break
			}
		}
	}
	return out
}
