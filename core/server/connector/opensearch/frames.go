package opensearch

import (
	"sort"
	"time"

	"nebula.dev/nebula/core/server/connector"
)

// inferType picks a Frame type from the non-nil values of one column.
func inferType(col []any) connector.FieldType {
	var num, str, boo, other, tm, n int
	for _, v := range col {
		switch x := v.(type) {
		case nil:
			continue
		case float64:
			num++
		case string:
			str++
			if _, err := time.Parse(time.RFC3339Nano, x); err == nil {
				tm++
			}
		case bool:
			boo++
		default:
			other++
		}
		n++
	}
	switch {
	case n == 0:
		return connector.TypeString
	case num == n:
		return connector.TypeNumber
	case boo == n:
		return connector.TypeBool
	case str == n && tm == n:
		return connector.TypeTime
	case str == n:
		return connector.TypeString
	}
	return connector.TypeJSON
}

// rowsToFrame builds a column-major Frame from row maps with the given column order.
func rowsToFrame(name string, cols []string, rows []map[string]any) connector.Frame {
	f := connector.Frame{Name: name, Fields: make([]connector.Field, len(cols)), Values: make([][]any, len(cols))}
	for i, c := range cols {
		col := make([]any, len(rows))
		for r, row := range rows {
			col[r] = row[c]
		}
		f.Fields[i] = connector.Field{Name: c, Type: inferType(col)}
		f.Values[i] = col
	}
	return f
}

// flatten turns nested objects into dotted keys; arrays are kept whole (JSON type).
func flatten(prefix string, in map[string]any, out map[string]any) {
	for k, v := range in {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		if m, ok := v.(map[string]any); ok && len(m) > 0 {
			flatten(key, m, out)
			continue
		}
		out[key] = v
	}
}

func sortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
