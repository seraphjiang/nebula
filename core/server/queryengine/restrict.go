package queryengine

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sort"
	"strings"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
)

// Restriction is the typed restriction the policy engine computes for a principal and a datasource (QUERY-ENGINE 6). It is data,
// never text: nothing here is ever concatenated into a query.
type Restriction struct {
	Fields []FieldRule `json:"fields,omitempty"`
	// RowFilter is reserved. A connector that can enforce a typed predicate declares it (X42.6); until one does, a non nil filter
	// makes the request fail with restriction_unsupported rather than run unfiltered.
	RowFilter *Predicate `json:"rowFilter,omitempty"`
}

// Field actions.
const (
	FieldDeny = "deny" // the field is not returned
	FieldMask = "mask" // the field is returned with its value replaced
)

// MaskValue replaces a masked value in a result.
const MaskValue = "[masked]"

// FieldRule restricts one field (a column, or a label name for a metric).
type FieldRule struct {
	Name   string `json:"name"`
	Action string `json:"action"` // deny | mask
}

// Predicate is a typed row filter AST (comparisons over named fields, and/or/not). Reserved shape, no evaluator yet.
type Predicate struct {
	Op    string      `json:"op"` // eq ne lt le gt ge in and or not
	Field string      `json:"field,omitempty"`
	Value any         `json:"value,omitempty"`
	Args  []Predicate `json:"args,omitempty"`
}

// Empty reports whether the restriction restricts nothing.
func (r *Restriction) Empty() bool { return r == nil || (len(r.Fields) == 0 && r.RowFilter == nil) }

// Fingerprint is a stable hash of the effective restriction (the cache key part of later steps, and the audit field). It never
// reveals the rules.
func (r *Restriction) Fingerprint() string {
	if r.Empty() {
		return ""
	}
	var parts []string
	for _, f := range r.Fields {
		parts = append(parts, strings.ToLower(strings.TrimSpace(f.Name))+"\x00"+f.Action)
	}
	sort.Strings(parts)
	h := sha256.New()
	h.Write([]byte(strings.Join(parts, "\x01")))
	if r.RowFilter != nil {
		h.Write([]byte("\x02rowfilter"))
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func (r *Restriction) rules() map[string]string {
	m := map[string]string{}
	if r == nil {
		return m
	}
	for _, f := range r.Fields {
		n := normName(f.Name)
		if n == "" {
			continue
		}
		// deny wins over mask when a name is listed twice
		if m[n] != FieldDeny {
			m[n] = f.Action
		}
	}
	return m
}

func unsupported() *apierr.Error {
	return apierr.New(http.StatusUnprocessableEntity, CodeRestrictionUnsupported,
		"this query cannot be run because it uses a restricted field in a way that cannot be allowed",
		"Restricted fields may only be selected as plain columns. Remove them from filters, sorting, grouping and calculations.")
}

// Validate refuses a malformed restriction (unknown action).
func (r *Restriction) Validate() error {
	if r == nil {
		return nil
	}
	for _, f := range r.Fields {
		if (f.Action != FieldDeny && f.Action != FieldMask) || normName(f.Name) == "" {
			return apierr.New(http.StatusInternalServerError, CodePlanInvalid, "the restriction is not valid", "")
		}
	}
	return nil
}

// checkSource is the R54-06 rule: a restricted or masked field may appear only as a plain column of the projection. A field in a
// predicate, HAVING, join condition, ORDER BY, GROUP BY, DISTINCT, window, top-k, a calculation, a subquery or a string that names
// it is refused with restriction_unsupported, because filtering, sorting or grouping on it reads it by search. A language the
// engine has no parser for, and a native query, cannot be proven and is refused. The check is conservative: it may refuse a safe
// query, never allow an unsafe one it recognizes.
func (r *Restriction) checkSource(s SourceQuery) (map[string]string, error) {
	if r.Empty() {
		return nil, nil
	}
	if r.RowFilter != nil {
		return nil, unsupported() // no connector declares rowFilter yet
	}
	rules := r.rules()
	if len(rules) == 0 {
		return nil, nil
	}
	if len(s.Native) > 0 && s.Query == "" {
		return nil, unsupported()
	}
	var ok bool
	var aliases map[string]string
	switch s.Language {
	case connector.LangSQL:
		ok, aliases = sqlProjectionOnly(s.Query, rules)
	case connector.LangPPL:
		ok, aliases = pplProjectionOnly(s.Query, rules)
	case connector.LangPromQL:
		ok, aliases = promqlNoMention(s.Query, rules)
	}
	// a restricted name as a parameter key or as the time field is a position the engine cannot see
	if ok {
		for k := range s.Params {
			if _, hit := rules[normName(k)]; hit {
				ok = false
			}
		}
		if _, hit := rules[normName(s.TimeField)]; hit && s.TimeField != "" {
			ok = false
		}
	}
	if !ok {
		return nil, unsupported()
	}
	return aliases, nil
}

// applyToFrames enforces the field rules on frames after the fetch (engine side, exact for a projection of plain columns): a denied
// field is removed, a masked one keeps its name and loses its values. Labels follow the same rules. It returns whether it changed
// anything.
func (r *Restriction) applyToFrames(frames []connector.Frame, aliases map[string]string) bool {
	rules := r.rules()
	if len(rules) == 0 {
		return false
	}
	for a, act := range aliases {
		if cur := rules[a]; cur != FieldDeny {
			rules[a] = act
		}
	}
	changed := false
	for i := range frames {
		f := &frames[i]
		var keepF []connector.Field
		var keepV [][]any
		for j, fld := range f.Fields {
			act := rules[normName(fld.Name)]
			if act == FieldDeny {
				changed = true
				continue
			}
			if act == FieldMask && j < len(f.Values) {
				col := make([]any, len(f.Values[j]))
				for k := range col {
					col[k] = MaskValue
				}
				f.Values[j] = col
				fld.Type = connector.TypeString
				changed = true
			}
			if len(fld.Labels) > 0 {
				nl := map[string]string{}
				for k, v := range fld.Labels {
					switch rules[normName(k)] {
					case FieldDeny:
						changed = true
						continue
					case FieldMask:
						v = MaskValue
						changed = true
					}
					nl[k] = v
				}
				fld.Labels = nl
			}
			keepF = append(keepF, fld)
			if j < len(f.Values) {
				keepV = append(keepV, f.Values[j])
			}
		}
		f.Fields, f.Values = keepF, keepV
		f.Meta.ExecutedQuery = "" // it may name the restricted field in a position the user did not write
	}
	return changed
}

// verify is the defence in depth of QUERY-ENGINE 6.2 for what the shell can check: no denied field name and no unmasked value of a
// masked field in the frames. A violation means a bug in the shell or a connector; the result is dropped by the caller.
func (r *Restriction) verify(frames []connector.Frame) bool {
	rules := r.rules()
	for _, f := range frames {
		for j, fld := range f.Fields {
			act := rules[normName(fld.Name)]
			if act == FieldDeny {
				return false
			}
			if act == FieldMask && j < len(f.Values) {
				for _, v := range f.Values[j] {
					if s, ok := v.(string); !ok || s != MaskValue {
						return false
					}
				}
			}
			for k := range fld.Labels {
				if rules[normName(k)] == FieldDeny {
					return false
				}
			}
		}
	}
	return true
}
