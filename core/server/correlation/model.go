// Package correlation holds the records that connect one signal to another by data, not by code (G8.1): "a row of this datasource whose field has this
// value opens that page with this query". A record is tenant scoped, validated on every write, and made of data only: a match rule and a target page
// with parameter templates whose only dynamic part is a named substitution ({{value}}, {{row.service}}). There is no expression, no code and no
// evaluation; a template is copied with its names replaced, once, so a substituted value is never read again as a template.
package correlation

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"nebula.dev/nebula/core/server/redact"
)

// Limits. They bound what one record and one workspace can hold; the numbers are in docs/INTERFACES.md.
const (
	MaxPerTenant     = 200
	MaxBody          = 16 << 10
	MaxJSONDepth     = 8
	MaxTitle         = 80
	MaxParams        = 8
	MaxTemplate      = 500
	MaxSubstitutions = 12 // per template
	MaxMatchValue    = 200
	MaxValue         = 1024 // one substituted value (a row value handed to Expand)
	MaxRowFields     = 64
)

var (
	nameRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	dsRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
	fieldRe    = regexp.MustCompile(`^[A-Za-z_@][A-Za-z0-9_.@-]{0,119}$`)
	rowFieldRe = regexp.MustCompile(`^[A-Za-z_@][A-Za-z0-9_.@-]{0,63}$`)
	paramRe    = regexp.MustCompile(`^[a-z][a-zA-Z0-9_]{0,31}$`)
	pageRe     = regexp.MustCompile(`^/[a-z0-9][a-z0-9/_-]{0,79}$`)
	// the first segment of a page is a page of the shell, never an API, an extension file, a sign-in route or an internal one
	reservedPages = map[string]bool{"v1": true, "auth": true, "ext": true, "login": true, "logout": true, "api": true, "oauth": true, "integrations": true, "healthz": true, "_sbx": true, "static": true}
	fixedNames    = map[string]bool{"value": true, "field": true, "datasource": true, "from": true, "to": true}
)

// Match says which values of the source field the record applies to.
type Match struct {
	Type  string `json:"type"`            // any (the field has a value), equals, prefix
	Value string `json:"value,omitempty"` // for equals and prefix
}

// Source is where the record applies: a field of the rows of a datasource (empty: every datasource).
type Source struct {
	Datasource string `json:"datasource,omitempty"`
	Field      string `json:"field"`
	Match      Match  `json:"match"`
}

// Target is the page the link opens and the parameters it carries. Each parameter is a template.
type Target struct {
	Page   string            `json:"page"`
	Params map[string]string `json:"params,omitempty"`
}

// Input is what a write carries.
type Input struct {
	Title  string `json:"title"`
	Source Source `json:"source"`
	Target Target `json:"target"`
}

// Record is a stored correlation.
type Record struct {
	Name string `json:"name"`
	Input
	UpdatedAt string `json:"updatedAt"`
	UpdatedBy string `json:"updatedBy,omitempty"`
}

// Problem is one thing wrong with a record.
type Problem struct{ Path, Issue string }

func (p Problem) String() string { return p.Path + ": " + p.Issue }

// CheckDepth refuses a JSON document nested deeper than MaxJSONDepth before it is decoded (strings are skipped, so a bracket in text does not count).
func CheckDepth(raw []byte) error {
	depth, inStr, esc := 0, false, false
	for _, c := range raw {
		switch {
		case inStr:
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
		case c == '"':
			inStr = true
		case c == '{' || c == '[':
			if depth++; depth > MaxJSONDepth {
				return fmt.Errorf("the document is nested more than %d levels deep", MaxJSONDepth)
			}
		case c == '}' || c == ']':
			depth--
		}
	}
	return nil
}

// Decode reads a write body: size and depth checked first, unknown fields refused, one document only.
func Decode(raw []byte) (*Input, error) {
	if len(raw) > MaxBody {
		return nil, fmt.Errorf("the record is larger than %d KB", MaxBody>>10)
	}
	if err := CheckDepth(raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var in Input
	if err := dec.Decode(&in); err != nil {
		return nil, fmt.Errorf("the body does not match the record shape: %v", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("the body holds more than one document")
	}
	return &in, nil
}

// ValidName reports whether name is a usable record name.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// Validate lists everything wrong with in (nil when it is sound).
func (in *Input) Validate() []Problem {
	var ps []Problem
	add := func(path, issue string) { ps = append(ps, Problem{path, issue}) }
	if t := strings.TrimSpace(in.Title); t == "" || t != in.Title || utf8.RuneCountInString(t) > MaxTitle || plainText(t) != nil {
		add("title", fmt.Sprintf("is 1 to %d characters of plain text, without leading or trailing spaces", MaxTitle))
	} else if redact.LooksSecret(t) {
		add("title", "must not hold a credential, address or long token")
	}
	if in.Source.Datasource != "" && !dsRe.MatchString(in.Source.Datasource) {
		add("source.datasource", "is a datasource id (lower case letters, digits, dots, dashes), or empty for every datasource")
	}
	switch {
	case !fieldRe.MatchString(in.Source.Field):
		add("source.field", "is a field name: letters, digits and . _ - @, at most 120 characters, not starting with a digit")
	case redact.SecretFieldName(in.Source.Field):
		add("source.field", "names a credential field; a correlation cannot match on one")
	}
	switch in.Source.Match.Type {
	case "any":
		if in.Source.Match.Value != "" {
			add("source.match.value", "is not used by match type any")
		}
	case "equals", "prefix":
		if v := in.Source.Match.Value; v == "" || utf8.RuneCountInString(v) > MaxMatchValue || plainText(v) != nil {
			add("source.match.value", fmt.Sprintf("is 1 to %d characters of plain text", MaxMatchValue))
		}
	default:
		add("source.match.type", "is any, equals or prefix")
	}
	if !pageRe.MatchString(in.Target.Page) || strings.Contains(in.Target.Page, "//") || strings.HasSuffix(in.Target.Page, "/") || reservedPages[strings.SplitN(in.Target.Page[1:], "/", 2)[0]] {
		add("target.page", "is a page of the shell: a lower case path such as /explorer or /trace/open, not an API, extension, sign-in or internal route")
	}
	if len(in.Target.Params) > MaxParams {
		add("target.params", fmt.Sprintf("has at most %d parameters", MaxParams))
	}
	names := make([]string, 0, len(in.Target.Params))
	for n := range in.Target.Params {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		at := "target.params." + n
		if !paramRe.MatchString(n) || redact.BannedName(n) {
			add(at, "is a parameter name: a lower case letter then letters, digits or _ (at most 32), and not a credential name")
			continue
		}
		for _, p := range checkTemplate(in.Target.Params[n]) {
			add(at, p)
		}
	}
	return ps
}

// plainText refuses control, format (zero width, bidi), private use and unassigned characters.
func plainText(s string) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("not valid UTF-8")
	}
	for _, r := range s {
		if r == ' ' {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Co, r) || unicode.Is(unicode.Cs, r) || unicode.Is(unicode.Cn, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return fmt.Errorf("holds a control or invisible character")
		}
	}
	return nil
}

type piece struct {
	lit  string // literal text, when name is empty
	name string // a substitution name
}

// parseTemplate splits a template into literal text and named substitutions. Only {{name}} with a known name is a substitution; a stray {{ or }} is an
// error, so no half written placeholder is ever passed through.
func parseTemplate(t string) ([]piece, []string) {
	var out []piece
	var probs []string
	rest, subs := t, 0
	for rest != "" {
		i := strings.Index(rest, "{{")
		lit := rest
		if i >= 0 {
			lit = rest[:i]
		}
		if strings.Contains(lit, "}}") {
			probs = append(probs, "has a }} that closes nothing")
			break
		}
		if lit != "" {
			out = append(out, piece{lit: lit})
		}
		if i < 0 {
			break
		}
		after := rest[i+2:]
		end := strings.Index(after, "}}")
		if end < 0 {
			probs = append(probs, "has a {{ that is never closed")
			break
		}
		name := after[:end]
		if strings.Contains(name, "{{") {
			probs = append(probs, "nests a substitution inside another")
			break
		}
		if subs++; subs > MaxSubstitutions {
			probs = append(probs, fmt.Sprintf("has more than %d substitutions", MaxSubstitutions))
			break
		}
		if !knownName(name) {
			probs = append(probs, "uses the unknown name {{"+shown(name)+"}}; the names are value, field, datasource, from, to and row.<field>")
		}
		out = append(out, piece{name: name})
		rest = after[end+2:]
	}
	return out, probs
}

func shown(s string) string {
	r := []rune(s)
	if len(r) > 40 {
		r = append(r[:40], '…')
	}
	return strings.Map(func(c rune) rune {
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) {
			return '?'
		}
		return c
	}, string(r))
}

func knownName(n string) bool {
	if fixedNames[n] {
		return true
	}
	if f, ok := strings.CutPrefix(n, "row."); ok {
		return rowFieldRe.MatchString(f) && !redact.SecretFieldName(f)
	}
	return false
}

// checkTemplate holds one parameter template to the rules: bounded, plain text, only known named substitutions, and no credential in its literal text.
func checkTemplate(t string) []string {
	if t == "" {
		return []string{"is empty"}
	}
	if utf8.RuneCountInString(t) > MaxTemplate {
		return []string{fmt.Sprintf("is longer than %d characters", MaxTemplate)}
	}
	if err := plainText(t); err != nil {
		return []string{err.Error()}
	}
	pieces, probs := parseTemplate(t)
	if len(probs) > 0 {
		return probs
	}
	for _, p := range pieces {
		if p.name == "" && (redact.LooksSecret(p.lit) || redact.Credentials(p.lit) != p.lit) {
			return []string{"holds text that looks like a credential, a key, an address or a connection string; a template never carries one (use {{row.<field>}} for data)"}
		}
	}
	if pw := credLiteral(pieces); pw != "" {
		return []string{pw}
	}
	return nil
}

// credLiteral catches a credential written as name=value in the literal text ("password=hunter2", "api_key: x").
func credLiteral(pieces []piece) string {
	var lit strings.Builder
	for _, p := range pieces {
		if p.name == "" {
			lit.WriteString(p.lit)
		} else {
			lit.WriteString("\x00")
		}
	}
	for _, m := range kvRe.FindAllStringSubmatch(lit.String(), -1) {
		if redact.SecretFieldName(m[1]) || redact.BannedName(m[1]) {
			return "names a credential (" + shown(m[1]) + ") in its text"
		}
	}
	return ""
}

var kvRe = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_.-]{1,40})\s*[=:]\s*\S`)

// Values are what a caller hands to Expand: the row the link is built from.
type Values struct {
	Datasource string
	Field      string
	Value      string
	From, To   string
	Row        map[string]string
}

// Matches reports whether the record applies to the row's field value on the datasource.
func (r *Input) Matches(datasource, field, value string) bool {
	if field != r.Source.Field || (r.Source.Datasource != "" && r.Source.Datasource != datasource) || value == "" {
		return false
	}
	switch r.Source.Match.Type {
	case "any":
		return true
	case "equals":
		return value == r.Source.Match.Value
	case "prefix":
		return strings.HasPrefix(value, r.Source.Match.Value)
	}
	return false
}

// Expand builds the parameters of the link for one row: each template is copied once with its named substitutions replaced by the row's values. A
// substituted value is data: it is never parsed again (a value holding {{value}} stays that text), it is length capped and may not hold control or
// invisible characters, and a row field the template names must be present. The result is a map, so a value cannot add or change a parameter; Link
// encodes it.
func (r *Input) Expand(v Values) (map[string]string, error) {
	if !r.Matches(v.Datasource, v.Field, v.Value) {
		return nil, fmt.Errorf("the record does not apply to this row")
	}
	if len(v.Row) > MaxRowFields {
		return nil, fmt.Errorf("the row has more than %d fields", MaxRowFields)
	}
	get := func(name string) (string, error) {
		var s string
		switch name {
		case "value":
			s = v.Value
		case "field":
			s = v.Field
		case "datasource":
			s = v.Datasource
		case "from":
			s = v.From
		case "to":
			s = v.To
		default:
			f, ok := strings.CutPrefix(name, "row.")
			if !ok {
				return "", fmt.Errorf("unknown name %s", shown(name))
			}
			if s, ok = v.Row[f]; !ok {
				return "", fmt.Errorf("the row has no field %s", shown(f))
			}
		}
		if len(s) > MaxValue {
			return "", fmt.Errorf("the value of %s is longer than %d bytes", name, MaxValue)
		}
		if plainText(s) != nil {
			return "", fmt.Errorf("the value of %s holds a control or invisible character", name)
		}
		return s, nil
	}
	out := make(map[string]string, len(r.Target.Params))
	for n, t := range r.Target.Params {
		pieces, probs := parseTemplate(t)
		if len(probs) > 0 {
			return nil, fmt.Errorf("the template of %s is not valid", n)
		}
		var b strings.Builder
		for _, p := range pieces {
			if p.name == "" {
				b.WriteString(p.lit)
				continue
			}
			s, err := get(p.name)
			if err != nil {
				return nil, err
			}
			b.WriteString(s)
		}
		out[n] = b.String()
	}
	return out, nil
}

// Link is the path and query the shell opens: the page and the parameters, encoded, so a value holding & = # or % stays one value.
func (r *Input) Link(params map[string]string) string {
	q := url.Values{}
	for n, v := range params {
		q.Set(n, v)
	}
	if len(q) == 0 {
		return r.Target.Page
	}
	return r.Target.Page + "?" + q.Encode()
}
