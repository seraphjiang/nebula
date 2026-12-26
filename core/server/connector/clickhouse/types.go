package clickhouse

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/connector"
)

// baseType strips Nullable(...) and LowCardinality(...) wrappers.
func baseType(t string) string {
	for {
		switch {
		case strings.HasPrefix(t, "Nullable(") && strings.HasSuffix(t, ")"):
			t = t[len("Nullable(") : len(t)-1]
		case strings.HasPrefix(t, "LowCardinality(") && strings.HasSuffix(t, ")"):
			t = t[len("LowCardinality(") : len(t)-1]
		default:
			return t
		}
	}
}

// mapType maps a ClickHouse type name to a Frame field type.
func mapType(chType string) connector.FieldType {
	t := baseType(chType)
	switch {
	case t == "Bool":
		return connector.TypeBool
	case strings.HasPrefix(t, "Int"), strings.HasPrefix(t, "UInt"), strings.HasPrefix(t, "Float"),
		strings.HasPrefix(t, "Decimal"), strings.HasPrefix(t, "BFloat"):
		return connector.TypeNumber
	case strings.HasPrefix(t, "DateTime"), strings.HasPrefix(t, "Date"):
		return connector.TypeTime
	case strings.HasPrefix(t, "Array("), strings.HasPrefix(t, "Tuple("), strings.HasPrefix(t, "Map("),
		strings.HasPrefix(t, "Nested("), t == "JSON", strings.HasPrefix(t, "JSON("), t == "Object('json')",
		strings.HasPrefix(t, "Variant("), strings.HasPrefix(t, "Dynamic"):
		return connector.TypeJSON
	}
	return connector.TypeString
}

// timeZone extracts the zone of DateTime('Zone') / DateTime64(3, 'Zone'); empty means UTC.
func timeZone(t string) string {
	i := strings.IndexByte(t, '\'')
	j := strings.LastIndexByte(t, '\'')
	if i < 0 || j <= i {
		return ""
	}
	return t[i+1 : j]
}

// convert turns one decoded JSON value into the Go value stored in the Frame.
func convert(chType string, ft connector.FieldType, v any) any {
	if v == nil {
		return nil
	}
	switch ft {
	case connector.TypeNumber:
		switch x := v.(type) {
		case json.Number:
			if f, err := x.Float64(); err == nil {
				return f
			}
			return x.String()
		case string: // 64-bit ints and decimals may be quoted; NaN/Inf come as strings
			if f, err := strconv.ParseFloat(x, 64); err == nil {
				return f
			}
			return x
		}
	case connector.TypeTime:
		if s, ok := v.(string); ok {
			return parseTime(chType, s)
		}
		if n, ok := v.(json.Number); ok { // numeric timestamps (rare)
			if f, err := n.Float64(); err == nil {
				return time.Unix(int64(f), 0).UTC().Format(time.RFC3339Nano)
			}
		}
	case connector.TypeBool:
		if b, ok := v.(bool); ok {
			return b
		}
	case connector.TypeJSON:
		return normalizeJSON(v)
	case connector.TypeString:
		if s, ok := v.(string); ok {
			return s
		}
		return normalizeJSON(v)
	}
	return v
}

func normalizeJSON(v any) any {
	switch x := v.(type) {
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	case []any:
		for i := range x {
			x[i] = normalizeJSON(x[i])
		}
	case map[string]any:
		for k := range x {
			x[k] = normalizeJSON(x[k])
		}
	}
	return v
}

func parseTime(chType, s string) any {
	loc := time.UTC
	if z := timeZone(baseType(chType)); z != "" {
		if l, err := time.LoadLocation(z); err == nil {
			loc = l
		}
	}
	for _, layout := range []string{"2006-01-02 15:04:05.999999999", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t.UTC().Format(time.RFC3339Nano)
		}
	}
	return s
}
