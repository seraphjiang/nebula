package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"nebula.dev/nebula/core/server/apierr"
)

const (
	defaultMaxLength = 4096
	defaultMaxItems  = 100
	maxObjectBytes   = 64 << 10
	maxItemLength    = 1024
)

// ResolveParams validates and coerces run parameters before a worker sees them (WORKFLOWS 3.2): unknown names are refused, missing
// required ones too, defaults are filled, sizes are bounded (there is no unbounded input type) and a value of the wrong type is an
// error, never converted silently.
func ResolveParams(def *Definition, in map[string]any) (map[string]any, error) {
	var details []apierr.Detail
	bad := func(name, issue string) {
		details = append(details, apierr.Detail{Path: "params." + name, Issue: issue})
	}
	out := map[string]any{}
	names := make([]string, 0, len(in))
	for n := range in {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if _, ok := def.Params[n]; !ok {
			bad(n, "this workflow has no such parameter")
		}
	}
	decls := make([]string, 0, len(def.Params))
	for n := range def.Params {
		decls = append(decls, n)
	}
	sort.Strings(decls)
	for _, n := range decls {
		p := def.Params[n]
		v, have := in[n]
		if !have || v == nil {
			if p.Default != nil {
				v = p.Default
			} else if p.Required {
				bad(n, "required")
				continue
			} else {
				continue
			}
		}
		cv, issue := coerce(p, v)
		if issue != "" {
			bad(n, issue)
			continue
		}
		if len(p.Enum) > 0 {
			ok := false
			for _, e := range p.Enum {
				if equal(e, cv) {
					ok = true
				}
			}
			if !ok {
				bad(n, "not one of the allowed values")
				continue
			}
		}
		out[n] = cv
	}
	if len(details) > 0 {
		return nil, apierr.Validation("the parameters are not valid for this workflow", "Check the names, types and limits of the workflow's parameters.", details...)
	}
	return out, nil
}

func coerce(p Param, v any) (any, string) {
	switch p.Type {
	case "string":
		s, ok := v.(string)
		if !ok {
			return nil, "must be text"
		}
		max := p.MaxLength
		if max <= 0 {
			max = defaultMaxLength
		}
		if utf8.RuneCountInString(s) > max || !utf8.ValidString(s) {
			return nil, fmt.Sprintf("must be at most %d characters", max)
		}
		if strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 && r != '\t' || r == 0x7f }) {
			return nil, "must not contain control characters"
		}
		return s, ""
	case "number", "integer":
		f, ok := v.(float64)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, "must be a number"
		}
		if p.Type == "integer" && f != math.Trunc(f) {
			return nil, "must be a whole number"
		}
		if p.Min != nil && f < *p.Min {
			return nil, fmt.Sprintf("must be at least %v", *p.Min)
		}
		if p.Max != nil && f > *p.Max {
			return nil, fmt.Sprintf("must be at most %v", *p.Max)
		}
		return f, ""
	case "boolean":
		b, ok := v.(bool)
		if !ok {
			return nil, "must be true or false"
		}
		return b, ""
	case "duration":
		s, ok := v.(string)
		if !ok {
			return nil, "must be a duration such as 15m"
		}
		d, err := parseDuration(s)
		if err != nil {
			return nil, "must be a duration such as 500ms, 30s, 5m, 2h or 1d"
		}
		if p.Min != nil && d.Seconds() < *p.Min {
			return nil, fmt.Sprintf("must be at least %v seconds", *p.Min)
		}
		if p.Max != nil && d.Seconds() > *p.Max {
			return nil, fmt.Sprintf("must be at most %v seconds", *p.Max)
		}
		return s, ""
	case "string[]":
		l, ok := v.([]any)
		if !ok {
			return nil, "must be a list of text"
		}
		max := p.MaxItems
		if max <= 0 {
			max = defaultMaxItems
		}
		if len(l) > max {
			return nil, fmt.Sprintf("must have at most %d items", max)
		}
		out := make([]any, len(l))
		for i, e := range l {
			s, ok := e.(string)
			if !ok || utf8.RuneCountInString(s) > maxItemLength {
				return nil, "every item must be text of at most 1024 characters"
			}
			out[i] = s
		}
		return out, ""
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return nil, "must be an object"
		}
		b, _ := json.Marshal(m)
		if len(b) > maxObjectBytes || jsonDepth(m, 0) > 8 {
			return nil, "is too large or nested too deeply"
		}
		return m, ""
	}
	return nil, "unknown parameter type"
}

func jsonDepth(v any, d int) int {
	switch x := v.(type) {
	case map[string]any:
		m := d + 1
		for _, e := range x {
			m = max(m, jsonDepth(e, d+1))
		}
		return m
	case []any:
		m := d + 1
		for _, e := range x {
			m = max(m, jsonDepth(e, d+1))
		}
		return m
	}
	return d
}

// neededScopes are the credential scopes the step kinds of a definition need: the ceiling of a run credential (never `admin`, `run`,
// `agent` or `approve:auto`).
func neededScopes(d *Definition) []string {
	need := map[string]bool{"read": true}
	Walk(d.Steps, 1, func(s Step, _ int) {
		switch s.Type {
		case "query":
			need["query"] = true
		case "write", "visualization.refresh", "metric.refresh", "dashboard.refresh", "report.render", "action.call":
			need["write"] = true
		}
	})
	out := make([]string, 0, len(need))
	for k := range need {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// needs is neededScopes including the workflow.call children, resolved from the store (depth bounded): a run credential must cover
// what its children do, and never more.
func (s *Service) needs(ctx context.Context, tenantID string, d *Definition) []string {
	set := map[string]bool{}
	var visit func(d *Definition, depth int)
	visit = func(d *Definition, depth int) {
		for _, sc := range neededScopes(d) {
			set[sc] = true
		}
		if depth >= MaxCallDepth {
			return
		}
		for _, c := range d.ChildWorkflows() {
			if w, err := s.db.getDef(ctx, tenantID, c, 0); err == nil {
				if cd, err := ParseDefinition(w.Definition); err == nil {
					visit(cd, depth+1)
				}
			}
		}
	}
	visit(d, 0)
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
