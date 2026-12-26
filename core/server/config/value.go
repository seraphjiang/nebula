package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Redacted is what secret values look like in any output.
const Redacted = "[redacted]"

// Secret is a string that refuses to print itself. Use Reveal at the single place that needs the value.
type Secret string

func (Secret) String() string               { return Redacted }
func (Secret) GoString() string             { return "config.Secret(" + Redacted + ")" }
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + Redacted + `"`), nil }
func (Secret) MarshalText() ([]byte, error) { return []byte(Redacted), nil }
func (Secret) LogValue() slog.Value         { return slog.StringValue(Redacted) }
func (s Secret) Reveal() string             { return string(s) }
func (s Secret) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(Redacted)) }

// JSONValue is canonical JSON text for a Type JSON key.
type JSONValue string

func (j JSONValue) Raw() json.RawMessage { return json.RawMessage(j) }

// parseValue converts a raw value (text from env/flags, or a decoded YAML/JSON value from a file, or a Go value
// from a default or API call) into the key's typed value and validates it.
func parseValue(k *Key, raw any) (any, error) {
	v, err := convert(k, raw)
	if err != nil {
		return nil, err
	}
	if len(k.Enum) > 0 {
		s, _ := v.(string)
		if !slices.Contains(k.Enum, s) {
			return nil, fmt.Errorf("must be one of %s", strings.Join(k.Enum, ", "))
		}
	}
	if k.Min != nil || k.Max != nil {
		var n int64
		switch x := v.(type) {
		case int64:
			n = x
		case time.Duration:
			n = int64(x / time.Second)
		}
		if k.Min != nil && n < *k.Min {
			return nil, fmt.Errorf("must be at least %d", *k.Min)
		}
		if k.Max != nil && n > *k.Max {
			return nil, fmt.Errorf("must be at most %d", *k.Max)
		}
	}
	if k.Validate != nil {
		if err := k.Validate(v); err != nil {
			return nil, err
		}
	}
	return v, nil
}

func convert(k *Key, raw any) (any, error) {
	switch k.Type {
	case String:
		switch x := raw.(type) {
		case string:
			return x, nil
		case Secret:
			return string(x), nil
		case int, int64, float64, bool:
			return nil, fmt.Errorf("expected a string, got %v", x)
		}
	case Bool:
		switch x := raw.(type) {
		case bool:
			return x, nil
		case string:
			b, err := strconv.ParseBool(strings.TrimSpace(x))
			if err != nil {
				return nil, fmt.Errorf("expected true or false, got %q", x)
			}
			return b, nil
		}
	case Int:
		switch x := raw.(type) {
		case int:
			return int64(x), nil
		case int64:
			return x, nil
		case float64:
			if x != math.Trunc(x) || math.Abs(x) > 1<<53 {
				return nil, fmt.Errorf("expected a whole number, got %v", x)
			}
			return int64(x), nil
		case string:
			n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("expected a whole number, got %q", x)
			}
			return n, nil
		}
	case Duration:
		switch x := raw.(type) {
		case time.Duration:
			return x, nil
		case string:
			d, err := time.ParseDuration(strings.TrimSpace(x))
			if err != nil {
				return nil, fmt.Errorf("expected a duration like 30s or 5m, got %q", x)
			}
			return d, nil
		}
	case List:
		switch x := raw.(type) {
		case []string:
			return slices.Clone(x), nil
		case []any:
			out := make([]string, 0, len(x))
			for _, e := range x {
				s, ok := e.(string)
				if !ok {
					return nil, fmt.Errorf("list items must be strings, got %v", e)
				}
				out = append(out, s)
			}
			return out, nil
		case string:
			out := []string{}
			for _, p := range strings.Split(x, ",") {
				if p = strings.TrimSpace(p); p != "" {
					out = append(out, p)
				}
			}
			return out, nil
		}
	case Map:
		switch x := raw.(type) {
		case map[string]string:
			m := make(map[string]string, len(x))
			for a, b := range x {
				m[a] = b
			}
			return m, nil
		case map[string]any:
			m := make(map[string]string, len(x))
			for a, b := range x {
				switch s := b.(type) {
				case string:
					m[a] = s
				case bool, float64, int, int64:
					m[a] = fmt.Sprint(s)
				default:
					return nil, fmt.Errorf("map value for %q must be a scalar", a)
				}
			}
			return m, nil
		case string:
			m := map[string]string{}
			for _, p := range strings.Split(x, ",") {
				if p = strings.TrimSpace(p); p == "" {
					continue
				}
				a, b, ok := strings.Cut(p, "=")
				if !ok || strings.TrimSpace(a) == "" {
					return nil, fmt.Errorf("expected key=value pairs, got %q", p)
				}
				m[strings.TrimSpace(a)] = strings.TrimSpace(b)
			}
			return m, nil
		}
	case JSON:
		switch x := raw.(type) {
		case JSONValue:
			return canonicalJSON([]byte(x))
		case string:
			return canonicalJSON([]byte(x))
		default:
			b, err := json.Marshal(x)
			if err != nil {
				return nil, fmt.Errorf("not representable as JSON: %v", err)
			}
			return canonicalJSON(b)
		}
	}
	return nil, fmt.Errorf("expected a %s, got %T", k.Type, raw)
}

func canonicalJSON(b []byte) (JSONValue, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&v); err != nil {
		return "", fmt.Errorf("invalid JSON: %v", err)
	}
	if dec.More() {
		return "", fmt.Errorf("invalid JSON: trailing data")
	}
	out, _ := json.Marshal(v) // map keys sorted: canonical
	return JSONValue(out), nil
}

// format renders a typed value for display. It does NOT redact; callers use Display.
func format(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case time.Duration:
		return x.String()
	case []string:
		return strings.Join(x, ",")
	case map[string]string:
		ks := make([]string, 0, len(x))
		for k := range x {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		parts := make([]string, len(ks))
		for i, k := range ks {
			parts[i] = k + "=" + x[k]
		}
		return strings.Join(parts, ",")
	case JSONValue:
		return string(x)
	}
	return fmt.Sprint(v)
}

// jsonOf converts a typed value to what the API returns for it.
func jsonOf(v any) any {
	switch x := v.(type) {
	case time.Duration:
		return x.String()
	case JSONValue:
		var out any
		_ = json.Unmarshal([]byte(x), &out)
		return out
	}
	return v
}

func isZero(v any) bool {
	switch x := v.(type) {
	case string:
		return x == ""
	case []string:
		return len(x) == 0
	case map[string]string:
		return len(x) == 0
	case JSONValue:
		return x == "null" || x == ""
	}
	return false
}

func equal(a, b any) bool { return format(a) == format(b) }
