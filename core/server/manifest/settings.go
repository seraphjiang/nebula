package manifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"regexp/syntax"
	"sort"
	"strings"
	"unicode/utf8"

	"nebula.dev/nebula/core/server/redact"
)

// contributes.settings (G9.1): the settings an extension declares, as a CLOSED subset of JSON Schema. The subset is deliberately small: one flat
// object of scalar (or scalar-array) properties, each with a scope, so the server can validate a value with a few lines of code and nothing in the
// declaration can reference, recurse or backtrack. Everything outside the subset is refused at install, not ignored.
const (
	MaxSettingProps     = 32
	MaxSettingsDecl     = 32 << 10 // bytes of the settings declaration
	MaxSettingString    = 4096     // largest maxLength a declaration may ask for
	MaxSettingEnum      = 50
	MaxSettingArray     = 50
	MaxSettingPattern   = 120
	MaxSettingRepeat    = 100 // largest counted repeat ({n,m}) inside a pattern
	MaxSettingRepeats   = 2   // one budget for every repeat that can match a variable length: *, +, ?, {n,m} with n != m (R176-02, R177-01): a sequence of them backtracks polynomially in the browser's engine. A fixed {n} costs nothing
	MaxSettingValueSize = 8 << 10
	// settingsMaxDepth bounds the JSON nesting of the declaration (object > properties > key > items > keyword).
	settingsMaxDepth = 6
)

// Setting scopes: who a value belongs to.
const (
	ScopeTenant     = "tenant"     // one value for the whole tenant; administrators write it
	ScopeUser       = "user"       // one value per person; the person writes their own
	ScopeDatasource = "datasource" // one value per datasource; administrators write it
)

// SettingProp is one declared setting.
type SettingProp struct {
	Key         string   `json:"key"`
	Type        string   `json:"type"` // string | integer | number | boolean | array
	Scope       string   `json:"scope"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Default     any      `json:"default,omitempty"`
	Enum        []any    `json:"enum,omitempty"`
	MinLength   *int     `json:"minLength,omitempty"`
	MaxLength   *int     `json:"maxLength,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
	Minimum     *float64 `json:"minimum,omitempty"`
	Maximum     *float64 `json:"maximum,omitempty"`
	MaxItems    *int     `json:"maxItems,omitempty"`
	UniqueItems bool     `json:"uniqueItems,omitempty"`
	// ItemType is the scalar type of an array's items (string | integer | number | boolean).
	ItemType string `json:"itemType,omitempty"`

	re *regexp.Regexp
}

// SettingsSchema is the parsed contributes.settings; Props is in declaration-sorted key order.
type SettingsSchema struct {
	Props []*SettingProp
	byKey map[string]*SettingProp
}

// Prop returns the declared setting named key.
func (s *SettingsSchema) Prop(key string) (*SettingProp, bool) {
	if s == nil {
		return nil, false
	}
	p, ok := s.byKey[key]
	return p, ok
}

var settingKeyRe = regexp.MustCompile(`^[a-z][A-Za-z0-9]{0,39}$`)

// settingReserved are names that mean something special to JavaScript objects; a property named so could poison a plain-object copy of the values.
var settingReserved = map[string]bool{"constructor": true, "prototype": true, "proto": true, "hasownproperty": true, "tostring": true, "valueof": true, "tolocalestring": true, "isprototypeof": true, "propertyisenumerable": true}

// ValidSettingKey reports whether name may be a setting key at all (declared or sent).
func ValidSettingKey(name string) bool {
	return settingKeyRe.MatchString(name) && !settingReserved[strings.ToLower(name)]
}

var settingKeywords = map[string]bool{"type": true, "scope": true, "title": true, "description": true, "default": true, "enum": true, "minLength": true, "maxLength": true,
	"pattern": true, "minimum": true, "maximum": true, "maxItems": true, "uniqueItems": true, "items": true}

// ParseSettings validates a contributes.settings declaration and returns it parsed. A nil or empty raw is no settings.
func ParseSettings(raw json.RawMessage) (*SettingsSchema, error) {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return nil, nil
	}
	if len(raw) > MaxSettingsDecl {
		return nil, fmt.Errorf("contributes.settings is %d bytes, over the %d byte limit", len(raw), MaxSettingsDecl)
	}
	if d := jsonDepth(raw); d > settingsMaxDepth {
		return nil, fmt.Errorf("contributes.settings is nested %d levels deep, the limit is %d", d, settingsMaxDepth)
	}
	var top map[string]json.RawMessage
	if err := strictUnmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("contributes.settings must be an object: %w", err)
	}
	for k := range top {
		if k != "type" && k != "properties" && k != "title" && k != "description" {
			if k == "$ref" || k == "$defs" || k == "definitions" || k == "$schema" || k == "$id" {
				return nil, fmt.Errorf("contributes.settings: %q is not supported; the schema subset has no references", k)
			}
			return nil, fmt.Errorf("contributes.settings: %q is not supported (allowed: type, properties, title, description)", k)
		}
	}
	var typ string
	if t, ok := top["type"]; !ok || json.Unmarshal(t, &typ) != nil || typ != "object" {
		return nil, fmt.Errorf(`contributes.settings: "type" must be "object"`)
	}
	var props map[string]json.RawMessage
	if err := strictUnmarshal(top["properties"], &props); err != nil || props == nil {
		return nil, fmt.Errorf(`contributes.settings: "properties" must be an object`)
	}
	if len(props) == 0 {
		return nil, nil
	}
	if len(props) > MaxSettingProps {
		return nil, fmt.Errorf("contributes.settings declares %d properties, the limit is %d", len(props), MaxSettingProps)
	}
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	s := &SettingsSchema{byKey: map[string]*SettingProp{}}
	for _, name := range []string{"title", "description"} { // the group's own title and description are drawn too
		var t string
		if r, ok := top[name]; ok {
			if json.Unmarshal(r, &t) != nil || utf8.RuneCountInString(t) > map[string]int{"title": 120, "description": 500}[name] {
				return nil, fmt.Errorf("contributes.settings.%s must be a string of at most %d characters", name, map[string]int{"title": 120, "description": 500}[name])
			}
			if name == "title" && t != "" {
				if err := ValidSettingTitle(t); err != nil {
					return nil, fmt.Errorf("contributes.settings.title: %w", err)
				}
			}
			if name == "description" {
				if err := ValidSettingDescription(t); err != nil {
					return nil, fmt.Errorf("contributes.settings.description: %w", err)
				}
			}
		}
	}
	titles := map[string]string{}
	for _, k := range keys {
		p, err := parseSettingProp(k, props[k])
		if err != nil {
			return nil, fmt.Errorf("contributes.settings.%s: %w", k, err)
		}
		if p.Title != "" { // two settings that read the same to a person are one setting to them
			if other, dup := titles[titleKey(p.Title)]; dup {
				return nil, fmt.Errorf("contributes.settings.%s: the title is the same as the title of %s; titles must be unique within an extension", k, other)
			}
			titles[titleKey(p.Title)] = k
		}
		s.Props = append(s.Props, p)
		s.byKey[k] = p
	}
	return s, nil
}

func parseSettingProp(key string, raw json.RawMessage) (*SettingProp, error) {
	if !ValidSettingKey(key) {
		return nil, fmt.Errorf("the name must be camelCase letters and digits (at most 40, starting lower case) and not a JavaScript object word like constructor")
	}
	if redact.SecretFieldName(key) {
		return nil, fmt.Errorf("the name looks like a credential; settings are stored as plain values, keep credentials in the extension's credential store (secret:<name> permission) instead")
	}
	var kw map[string]json.RawMessage
	if err := strictUnmarshal(raw, &kw); err != nil || kw == nil {
		return nil, fmt.Errorf("must be an object")
	}
	for k := range kw {
		if !settingKeywords[k] {
			if strings.HasPrefix(k, "$") {
				return nil, fmt.Errorf("%q is not supported; the schema subset has no references", k)
			}
			return nil, fmt.Errorf("keyword %q is not supported", k)
		}
	}
	p := &SettingProp{Key: key, Scope: ScopeTenant}
	str := func(name string, dst *string, max int) error {
		r, ok := kw[name]
		if !ok {
			return nil
		}
		if json.Unmarshal(r, dst) != nil || !utf8.ValidString(*dst) {
			return fmt.Errorf("%s must be a string", name)
		}
		if utf8.RuneCountInString(*dst) > max {
			return fmt.Errorf("%s is longer than %d characters", name, max)
		}
		return nil
	}
	if err := str("type", &p.Type, 16); err != nil {
		return nil, err
	}
	if err := str("scope", &p.Scope, 16); err != nil {
		return nil, err
	}
	if p.Scope != ScopeTenant && p.Scope != ScopeUser && p.Scope != ScopeDatasource {
		return nil, fmt.Errorf("scope must be tenant, user or datasource")
	}
	if err := str("title", &p.Title, 120); err != nil {
		return nil, err
	}
	if err := str("description", &p.Description, 500); err != nil {
		return nil, err
	}
	if p.Title != "" {
		if err := ValidSettingTitle(p.Title); err != nil {
			return nil, fmt.Errorf("title: %w", err)
		}
	}
	if err := ValidSettingDescription(p.Description); err != nil {
		return nil, fmt.Errorf("description: %w", err)
	}
	switch p.Type {
	case "string", "integer", "number", "boolean":
		if _, ok := kw["items"]; ok {
			return nil, fmt.Errorf("items is only for type array")
		}
		if _, ok := kw["maxItems"]; ok {
			return nil, fmt.Errorf("maxItems is only for type array")
		}
		if _, ok := kw["uniqueItems"]; ok {
			return nil, fmt.Errorf("uniqueItems is only for type array")
		}
	case "array":
		var it map[string]json.RawMessage
		if err := strictUnmarshal(kw["items"], &it); err != nil || it == nil {
			return nil, fmt.Errorf("an array needs items: {type: ...}")
		}
		var itype string
		if len(it) != 1 || json.Unmarshal(it["type"], &itype) != nil {
			return nil, fmt.Errorf(`items may only be {"type": string|integer|number|boolean}`)
		}
		if itype != "string" && itype != "integer" && itype != "number" && itype != "boolean" {
			return nil, fmt.Errorf("items.type must be string, integer, number or boolean (arrays do not nest)")
		}
		p.ItemType = itype
		p.MaxItems = new(int)
		*p.MaxItems = MaxSettingArray
		if r, ok := kw["maxItems"]; ok {
			var n int
			if json.Unmarshal(r, &n) != nil || n < 1 || n > MaxSettingArray {
				return nil, fmt.Errorf("maxItems must be 1..%d", MaxSettingArray)
			}
			*p.MaxItems = n
		}
		if r, ok := kw["uniqueItems"]; ok && json.Unmarshal(r, &p.UniqueItems) != nil {
			return nil, fmt.Errorf("uniqueItems must be true or false")
		}
	default:
		return nil, fmt.Errorf("type must be string, integer, number, boolean or array")
	}
	elem := p.Type
	if p.Type == "array" {
		elem = p.ItemType
	}
	intKW := func(name string, dst **int, lo, hi int) error {
		r, ok := kw[name]
		if !ok {
			return nil
		}
		var n int
		if json.Unmarshal(r, &n) != nil || n < lo || n > hi {
			return fmt.Errorf("%s must be an integer %d..%d", name, lo, hi)
		}
		*dst = &n
		return nil
	}
	numKW := func(name string, dst **float64) error {
		r, ok := kw[name]
		if !ok {
			return nil
		}
		var f float64
		if json.Unmarshal(r, &f) != nil || math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) > 1<<53 {
			return fmt.Errorf("%s must be a number within +-2^53", name)
		}
		*dst = &f
		return nil
	}
	for _, name := range []string{"minLength", "maxLength", "pattern", "enum"} {
		_ = name
	}
	if elem == "string" {
		if err := intKW("minLength", &p.MinLength, 0, MaxSettingString); err != nil {
			return nil, err
		}
		if err := intKW("maxLength", &p.MaxLength, 0, MaxSettingString); err != nil {
			return nil, err
		}
		if p.MinLength != nil && p.MaxLength != nil && *p.MinLength > *p.MaxLength {
			return nil, fmt.Errorf("minLength is larger than maxLength")
		}
		if p.MaxLength == nil {
			p.MaxLength = new(int)
			*p.MaxLength = MaxSettingString
		}
		if r, ok := kw["pattern"]; ok {
			if json.Unmarshal(r, &p.Pattern) != nil {
				return nil, fmt.Errorf("pattern must be a string")
			}
			re, err := CompileSettingPattern(p.Pattern)
			if err != nil {
				return nil, fmt.Errorf("pattern: %w", err)
			}
			p.re = re
		}
	} else {
		for _, k := range []string{"minLength", "maxLength", "pattern"} {
			if _, ok := kw[k]; ok {
				return nil, fmt.Errorf("%s is only for strings", k)
			}
		}
	}
	if elem == "integer" || elem == "number" {
		if err := numKW("minimum", &p.Minimum); err != nil {
			return nil, err
		}
		if err := numKW("maximum", &p.Maximum); err != nil {
			return nil, err
		}
		if p.Minimum != nil && p.Maximum != nil && *p.Minimum > *p.Maximum {
			return nil, fmt.Errorf("minimum is larger than maximum")
		}
	} else {
		for _, k := range []string{"minimum", "maximum"} {
			if _, ok := kw[k]; ok {
				return nil, fmt.Errorf("%s is only for numbers", k)
			}
		}
	}
	if r, ok := kw["enum"]; ok {
		if p.Type == "array" {
			return nil, fmt.Errorf("enum is not allowed on an array; put the choices on the items' property by using a string setting")
		}
		var vals []json.RawMessage
		if strictUnmarshal(r, &vals) != nil || len(vals) == 0 || len(vals) > MaxSettingEnum {
			return nil, fmt.Errorf("enum must list 1..%d values", MaxSettingEnum)
		}
		seen := map[string]bool{}
		for _, v := range vals {
			x, err := decodeScalar(v)
			if err != nil {
				return nil, fmt.Errorf("enum: %w", err)
			}
			if err := p.checkScalar(p.Type, x, false); err != nil {
				return nil, fmt.Errorf("enum value %s: %w", string(v), err)
			}
			if seen[string(v)] {
				return nil, fmt.Errorf("enum lists %s twice", string(v))
			}
			seen[string(v)] = true
			p.Enum = append(p.Enum, x)
		}
	}
	if r, ok := kw["default"]; ok {
		x, err := decodeValue(r)
		if err != nil {
			return nil, fmt.Errorf("default: %w", err)
		}
		if err := p.Validate(x); err != nil {
			return nil, fmt.Errorf("default does not fit the property: %w", err)
		}
		p.Default = x
	}
	return p, nil
}

// CompileSettingPattern compiles a pattern of the subset: RE2 syntax limited to what JavaScript reads the same way, short, with bounded repeats and no
// repeat inside a repeat. Go's regexp is linear time anyway; the limits keep the declaration honest and the browser's engine (which backtracks) safe.
func CompileSettingPattern(pat string) (*regexp.Regexp, error) {
	if pat == "" || len(pat) > MaxSettingPattern || !utf8.ValidString(pat) {
		return nil, fmt.Errorf("must be 1..%d characters", MaxSettingPattern)
	}
	for _, bad := range []string{"(?", `\p`, `\P`, `\z`, `\A`, `\Q`, `\E`, `\C`, "[[:"} {
		if strings.Contains(pat, bad) && !(bad == "(?" && strings.Count(pat, "(?:") == strings.Count(pat, "(?")) {
			return nil, fmt.Errorf("%q is not supported (no flags, named groups, lookaround, backreferences or property classes)", bad)
		}
	}
	re, err := syntax.Parse(pat, syntax.Perl)
	if err != nil {
		return nil, fmt.Errorf("not a valid pattern: %v", err)
	}
	variable := 0
	if err := walkRepeat(re, false, &variable); err != nil {
		return nil, err
	}
	// R178-03: alternation is counted in the text as written. The parser factors `a|a|a` to `a`, so the tree would see nothing, yet a backtracking
	// engine (the browser's) takes the alternatives one by one: sixteen `(a|a|a)` in a row took a second, eighteen twelve. Every group that holds a
	// `|` (the pattern itself counts as a group) is one variable repeat in the same budget, and such a group may not carry a quantifier.
	alts, err := alternationGroups(pat)
	if err != nil {
		return nil, err
	}
	variable += alts
	if variable > MaxSettingRepeats {
		return nil, fmt.Errorf("at most %d repeats that can match a variable length (*, +, ?, {n,m}) are allowed in a pattern, it has %d; a fixed {n} is free", MaxSettingRepeats, variable)
	}
	c, err := regexp.Compile(pat)
	if err != nil {
		return nil, fmt.Errorf("not a valid pattern: %v", err)
	}
	return c, nil
}

// alternationGroups counts the groups of a pattern that contain an alternation (`|` outside a character class and not escaped), the whole pattern included,
// and refuses a group with an alternation that is followed by a quantifier (* + ? {n,m}). It reads the text, not the parsed tree, because the parser
// merges equal alternatives.
func alternationGroups(pat string) (int, error) {
	has := []bool{false} // one entry per open group; [0] is the pattern itself
	n := 0
	rs := []rune(pat)
	for i := 0; i < len(rs); i++ {
		switch c := rs[i]; c {
		case '\\':
			i++
		case '[': // a class: up to the closing ], where a ] right after [ or [^ is a member
			i++
			if i < len(rs) && rs[i] == '^' {
				i++
			}
			if i < len(rs) && rs[i] == ']' {
				i++
			}
			for i < len(rs) && rs[i] != ']' {
				if rs[i] == '\\' {
					i++
				}
				i++
			}
		case '(':
			has = append(has, false)
		case '|':
			has[len(has)-1] = true
		case ')':
			if len(has) == 1 {
				return 0, fmt.Errorf("not a valid pattern: unbalanced )")
			}
			h := has[len(has)-1]
			has = has[:len(has)-1]
			if h {
				n++
				if i+1 < len(rs) {
					switch q := rs[i+1]; {
					case q == '*' || q == '+' || q == '?':
						return 0, fmt.Errorf("an alternation inside a repeat is not allowed")
					case q == '{' && i+2 < len(rs) && rs[i+2] >= '0' && rs[i+2] <= '9':
						return 0, fmt.Errorf("an alternation inside a repeat is not allowed")
					}
				}
			}
		}
	}
	if has[0] {
		n++
	}
	return n, nil
}

func walkRepeat(re *syntax.Regexp, inRepeat bool, variable *int) error {
	rep := false
	switch re.Op {
	case syntax.OpStar, syntax.OpPlus:
		rep = true
		*variable++
	case syntax.OpQuest:
		*variable++   // R177-01: a ? is a repeat of length 0 or 1 and costs like one
		if inRepeat { // (?:a?){100}a{100} is as costly as a nested repeat
			return fmt.Errorf("an optional part inside a repeat is not allowed")
		}
	case syntax.OpRepeat:
		if re.Max < 0 || re.Max > MaxSettingRepeat || re.Min > MaxSettingRepeat {
			return fmt.Errorf("a counted repeat may not exceed %d", MaxSettingRepeat)
		}
		rep = re.Max != 1
		if re.Min != re.Max { // R177-01: a counted repeat of a variable length is not linear in a sequence: five of {0,100} take seconds in a browser
			*variable++
		}
	}
	if rep && inRepeat {
		return fmt.Errorf("a repeat inside a repeat is not allowed")
	}
	if re.Op == syntax.OpAlternate && inRepeat {
		return fmt.Errorf("an alternation inside a repeat is not allowed")
	}
	for _, sub := range re.Sub {
		if err := walkRepeat(sub, inRepeat || rep, variable); err != nil {
			return err
		}
	}
	return nil
}

// Validate checks one value (decoded with decodeValue: strings, bool, json.Number, []any) against the property.
func (p *SettingProp) Validate(v any) error {
	if p.Type == "array" {
		arr, ok := v.([]any)
		if !ok {
			return fmt.Errorf("must be an array")
		}
		if p.MaxItems != nil && len(arr) > *p.MaxItems {
			return fmt.Errorf("has %d items, the limit is %d", len(arr), *p.MaxItems)
		}
		seen := map[string]bool{}
		for _, it := range arr {
			if err := p.checkScalar(p.ItemType, it, true); err != nil {
				return err
			}
			if p.UniqueItems {
				b, _ := json.Marshal(it)
				if seen[string(b)] {
					return fmt.Errorf("items must be unique")
				}
				seen[string(b)] = true
			}
		}
		return nil
	}
	return p.checkScalar(p.Type, v, true)
}

func (p *SettingProp) checkScalar(typ string, v any, constraints bool) error {
	switch typ {
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("must be true or false")
		}
	case "string":
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("must be a string")
		}
		if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
			return fmt.Errorf("must be valid text")
		}
		if !constraints {
			return nil
		}
		n := utf8.RuneCountInString(s)
		if p.MinLength != nil && n < *p.MinLength {
			return fmt.Errorf("is shorter than %d characters", *p.MinLength)
		}
		if p.MaxLength != nil && n > *p.MaxLength {
			return fmt.Errorf("is longer than %d characters", *p.MaxLength)
		}
		if p.re != nil && !p.re.MatchString(s) {
			return fmt.Errorf("does not match the required pattern")
		}
	case "integer", "number":
		n, ok := v.(json.Number)
		if !ok {
			return fmt.Errorf("must be a number")
		}
		f, err := n.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) > 1<<53 {
			return fmt.Errorf("must be a number within +-2^53")
		}
		if typ == "integer" && f != math.Trunc(f) {
			return fmt.Errorf("must be a whole number")
		}
		if !constraints {
			return nil
		}
		if p.Minimum != nil && f < *p.Minimum {
			return fmt.Errorf("is below %v", *p.Minimum)
		}
		if p.Maximum != nil && f > *p.Maximum {
			return fmt.Errorf("is above %v", *p.Maximum)
		}
	}
	if constraints && p.Type != "array" && len(p.Enum) > 0 {
		b, _ := json.Marshal(v)
		for _, e := range p.Enum {
			if eb, _ := json.Marshal(e); string(eb) == string(b) || sameNumber(e, v) {
				return nil
			}
		}
		return fmt.Errorf("is not one of the allowed values")
	}
	return nil
}

func sameNumber(a, b any) bool {
	x, ok1 := a.(json.Number)
	y, ok2 := b.(json.Number)
	if !ok1 || !ok2 {
		return false
	}
	fx, e1 := x.Float64()
	fy, e2 := y.Float64()
	return e1 == nil && e2 == nil && fx == fy
}

// DecodeSettingValue decodes one JSON value for Validate: numbers stay json.Number, objects are refused (a setting is never an object).
func DecodeSettingValue(raw json.RawMessage) (any, error) { return decodeValue(raw) }

func decodeValue(raw json.RawMessage) (any, error) {
	if len(raw) > MaxSettingValueSize {
		return nil, fmt.Errorf("value is over %d bytes", MaxSettingValueSize)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("not valid JSON")
	}
	if dec.More() {
		return nil, fmt.Errorf("not a single JSON value")
	}
	switch x := v.(type) {
	case nil:
		return nil, fmt.Errorf("null is not a value")
	case map[string]any:
		return nil, fmt.Errorf("an object is not a valid setting value")
	case []any:
		for _, e := range x {
			switch e.(type) {
			case string, bool, json.Number:
			default:
				return nil, fmt.Errorf("array items must be strings, numbers or booleans")
			}
		}
	}
	return v, nil
}

func decodeScalar(raw json.RawMessage) (any, error) {
	v, err := decodeValue(raw)
	if err != nil {
		return nil, err
	}
	if _, isArr := v.([]any); isArr {
		return nil, fmt.Errorf("must be a single value")
	}
	return v, nil
}

// strictUnmarshal decodes JSON into v refusing duplicate object keys at the top level of the value (a duplicate would let two readers disagree).
func strictUnmarshal(raw []byte, v any) error {
	if len(raw) == 0 {
		return fmt.Errorf("missing")
	}
	if err := noDupKeys(raw); err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

func noDupKeys(raw []byte) error {
	type level struct {
		obj       bool
		expectKey bool
		keys      map[string]bool
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var stack []level
	valueDone := func() { // a scalar or a closed container finished the value of the enclosing object's key
		if n := len(stack); n > 0 && stack[n-1].obj {
			stack[n-1].expectKey = true
		}
	}
	for {
		t, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch x := t.(type) {
		case json.Delim:
			switch x {
			case '{':
				stack = append(stack, level{obj: true, expectKey: true, keys: map[string]bool{}})
			case '[':
				stack = append(stack, level{})
			default:
				stack = stack[:len(stack)-1]
				valueDone()
			}
		case string:
			if n := len(stack); n > 0 && stack[n-1].obj && stack[n-1].expectKey {
				if stack[n-1].keys[x] {
					return fmt.Errorf("duplicate key %q", x)
				}
				stack[n-1].keys[x] = true
				stack[n-1].expectKey = false
				continue
			}
			valueDone()
		default:
			valueDone()
		}
	}
}

// jsonDepth is the nesting depth of a JSON text (scalars 0), computed without decoding into a tree.
func jsonDepth(raw []byte) int {
	d, max := 0, 0
	inStr, esc := false, false
	for _, c := range raw {
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{', '[':
			d++
			if d > max {
				max = d
			}
		case '}', ']':
			d--
		}
	}
	return max
}

// NoDupKeys exposes the duplicate-key check for the settings API body.
func NoDupKeys(raw []byte) error { return noDupKeys(raw) }

// Defaults returns the declared defaults by key (properties without a default are absent).
func (s *SettingsSchema) Defaults() map[string]any {
	out := map[string]any{}
	if s == nil {
		return out
	}
	for _, p := range s.Props {
		if p.Default != nil {
			out[p.Key] = p.Default
		}
	}
	return out
}
