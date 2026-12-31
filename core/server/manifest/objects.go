package manifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// contributes.objects (G10.1): the typed object kinds an extension declares. A kind has an id, a version and a schema in the SAME closed subset as
// contributes.settings (one flat object of scalar or scalar-array properties, bounded strings and arrays, patterns only through
// CompileSettingPattern, no references, no nesting), plus `required`. The extension stores objects of the kind in its own storage under the key
// "<kind id>:<object id>"; the server checks every write against the schema, and the object is a managed resource (owner, grants, share scope).
const (
	MaxObjectKinds     = 16
	MaxObjectsDecl     = 64 << 10 // bytes of the whole contributes.objects declaration
	MaxObjectKindID    = 64       // the key "<kind>:<id>" must fit the storage key limit of 128
	MaxObjectBytesCap  = 64 << 10 // the largest maxBytes a kind may ask for
	DefaultObjectBytes = 16 << 10
	MaxObjectCountCap  = 10000 // the largest maxObjects (per workspace) a kind may ask for
	DefaultObjectCount = 1000
	maxObjectDepth     = 3 // object > array > scalar
	maxObjectProblems  = 20
	objectKindNameRe   = `[a-z][a-z0-9-]{0,31}`
)

// ObjectKind is one parsed entry of contributes.objects.
type ObjectKind struct {
	ID          string // "<extension id>.<name>"
	Ext         string
	Version     int
	Title       string
	Description string
	MaxBytes    int // one object, serialized
	MaxObjects  int // all objects of the kind in one workspace
	Props       []*SettingProp
	Required    []string
	byKey       map[string]*SettingProp
}

// Prefix is the storage key prefix of the kind's objects.
func (k *ObjectKind) Prefix() string { return k.ID + ":" }

var objectKindKeys = map[string]bool{"id": true, "version": true, "title": true, "description": true, "maxBytes": true, "maxObjects": true, "schema": true}

// ParseObjects validates a contributes.objects declaration for extension extID. A nil or empty raw declares no kinds.
func ParseObjects(raw json.RawMessage, extID string) ([]*ObjectKind, error) {
	if t := bytes.TrimSpace(raw); len(t) == 0 || string(t) == "null" {
		return nil, nil
	}
	if len(raw) > MaxObjectsDecl {
		return nil, fmt.Errorf("contributes.objects is %d bytes, over the %d byte limit", len(raw), MaxObjectsDecl)
	}
	if d := jsonDepth(raw); d > settingsMaxDepth+2 {
		return nil, fmt.Errorf("contributes.objects is nested %d levels deep, the limit is %d", d, settingsMaxDepth+2)
	}
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("contributes.objects must be an array")
	}
	if len(list) > MaxObjectKinds {
		return nil, fmt.Errorf("contributes.objects declares %d kinds, the limit is %d", len(list), MaxObjectKinds)
	}
	idRe := regexp.MustCompile(`^` + regexp.QuoteMeta(extID) + `\.` + objectKindNameRe + `$`)
	seen, titles := map[string]bool{}, map[string]string{}
	var out []*ObjectKind
	for i, r := range list {
		at := fmt.Sprintf("contributes.objects[%d]", i)
		k, err := parseObjectKind(r, extID, idRe)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", at, err)
		}
		if seen[k.ID] {
			return nil, fmt.Errorf("%s: the kind %s is declared twice", at, k.ID)
		}
		seen[k.ID] = true
		if other, dup := titles[titleKey(k.Title)]; dup { // two kinds that read the same to a person are one kind to them
			return nil, fmt.Errorf("%s: the title is the same as the title of %s; titles must be unique within an extension", at, other)
		}
		titles[titleKey(k.Title)] = k.ID
		out = append(out, k)
	}
	return out, nil
}

func parseObjectKind(raw json.RawMessage, extID string, idRe *regexp.Regexp) (*ObjectKind, error) {
	var kw map[string]json.RawMessage
	if err := strictUnmarshal(raw, &kw); err != nil || kw == nil {
		return nil, fmt.Errorf("must be an object")
	}
	for k := range kw {
		if !objectKindKeys[k] {
			if strings.HasPrefix(k, "$") {
				return nil, fmt.Errorf("%q is not supported; the schema subset has no references", k)
			}
			return nil, fmt.Errorf("%q is not supported (allowed: id, version, title, description, maxBytes, maxObjects, schema)", k)
		}
	}
	k := &ObjectKind{Ext: extID, MaxBytes: DefaultObjectBytes, MaxObjects: DefaultObjectCount, byKey: map[string]*SettingProp{}}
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
	if err := str("id", &k.ID, MaxObjectKindID); err != nil {
		return nil, err
	}
	if !idRe.MatchString(k.ID) || len(k.ID) > MaxObjectKindID {
		return nil, fmt.Errorf("id must be the extension id, a dot and a name of lower case letters, digits and dashes (for example %s.query), at most %d characters", extID, MaxObjectKindID)
	}
	if err := str("title", &k.Title, 120); err != nil {
		return nil, err
	}
	if err := str("description", &k.Description, 500); err != nil {
		return nil, err
	}
	if err := ValidSettingTitle(k.Title); err != nil { // an empty title is refused too
		return nil, fmt.Errorf("title: %w", err)
	}
	if err := ValidSettingDescription(k.Description); err != nil {
		return nil, fmt.Errorf("description: %w", err)
	}
	intKW := func(name string, dst *int, lo, hi int, required bool) error {
		r, ok := kw[name]
		if !ok {
			if required {
				return fmt.Errorf("%s is required", name)
			}
			return nil
		}
		var n int
		if json.Unmarshal(r, &n) != nil || n < lo || n > hi {
			return fmt.Errorf("%s must be an integer %d..%d", name, lo, hi)
		}
		*dst = n
		return nil
	}
	if err := intKW("version", &k.Version, 1, 1<<20, true); err != nil {
		return nil, err
	}
	if err := intKW("maxBytes", &k.MaxBytes, 64, MaxObjectBytesCap, false); err != nil {
		return nil, err
	}
	if err := intKW("maxObjects", &k.MaxObjects, 1, MaxObjectCountCap, false); err != nil {
		return nil, err
	}
	var top map[string]json.RawMessage
	if err := strictUnmarshal(kw["schema"], &top); err != nil || top == nil {
		return nil, fmt.Errorf(`schema must be an object {"type": "object", "properties": {...}}`)
	}
	for name := range top {
		switch name {
		case "type", "properties", "required":
		case "$ref", "$defs", "definitions", "$schema", "$id", "additionalProperties", "patternProperties":
			return nil, fmt.Errorf("schema.%s is not supported; the schema is closed (undeclared fields are always refused) and has no references", name)
		default:
			return nil, fmt.Errorf("schema.%s is not supported (allowed: type, properties, required)", name)
		}
	}
	var typ string
	if json.Unmarshal(top["type"], &typ) != nil || typ != "object" {
		return nil, fmt.Errorf(`schema.type must be "object"`)
	}
	var props map[string]json.RawMessage
	if err := strictUnmarshal(top["properties"], &props); err != nil || len(props) == 0 {
		return nil, fmt.Errorf("schema.properties must be an object with at least one property")
	}
	if len(props) > MaxSettingProps {
		return nil, fmt.Errorf("schema declares %d properties, the limit is %d", len(props), MaxSettingProps)
	}
	names := make([]string, 0, len(props))
	for n := range props {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		var pk map[string]json.RawMessage
		if strictUnmarshal(props[n], &pk) == nil {
			for _, banned := range []string{"scope", "default"} { // a scope belongs to a setting; a default would be a value nobody wrote
				if _, has := pk[banned]; has {
					return nil, fmt.Errorf("schema.properties.%s: keyword %q is not supported for an object property", n, banned)
				}
			}
		}
		p, err := parseSettingProp(n, props[n])
		if err != nil {
			return nil, fmt.Errorf("schema.properties.%s: %w", n, err)
		}
		k.Props = append(k.Props, p)
		k.byKey[n] = p
	}
	if r, ok := top["required"]; ok {
		var req []string
		if strictUnmarshal(r, &req) != nil || len(req) > MaxSettingProps {
			return nil, fmt.Errorf("schema.required must be a list of property names")
		}
		dup := map[string]bool{}
		for _, n := range req {
			if _, ok := k.byKey[n]; !ok || dup[n] {
				return nil, fmt.Errorf("schema.required names %q, which is not a declared property (or is listed twice)", n)
			}
			dup[n] = true
		}
		k.Required = append(k.Required, req...)
		sort.Strings(k.Required)
	}
	return k, nil
}

// Validate checks one stored value against the kind. It returns problems as "<field>: <rule>", never a value of the document, at most 20; nil when it fits.
func (k *ObjectKind) Validate(raw []byte) []string {
	if len(raw) > k.MaxBytes {
		return []string{fmt.Sprintf("the object is %d bytes, the limit for this kind is %d", len(raw), k.MaxBytes)}
	}
	if d := jsonDepth(raw); d > maxObjectDepth {
		return []string{fmt.Sprintf("the object is nested %d levels deep, the limit is %d", d, maxObjectDepth)}
	}
	if err := noDupKeys(raw); err != nil {
		return []string{"the object is not valid JSON, repeats a field name or holds a number out of range"}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil || dec.More() {
		return []string{"the object is not a single JSON value"}
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return []string{"the object must be a JSON object"}
	}
	var out []string
	add := func(s string) {
		if len(out) < maxObjectProblems {
			out = append(out, s)
		}
	}
	keys := make([]string, 0, len(obj))
	for n := range obj {
		keys = append(keys, n)
	}
	sort.Strings(keys)
	undeclared := 0
	for _, n := range keys {
		p, ok := k.byKey[n]
		if !ok {
			undeclared++
			continue
		}
		val := obj[n]
		if val == nil {
			add(n + ": null is not a value; leave the field out")
			continue
		}
		if arr, isArr := val.([]any); isArr { // an array item is a scalar, as for a setting
			for _, e := range arr {
				switch e.(type) {
				case string, bool, json.Number:
				default:
					add(n + ": array items must be strings, numbers or booleans")
				}
			}
		} else if _, isObj := val.(map[string]any); isObj {
			add(n + ": an object is not allowed here")
			continue
		}
		if err := p.Validate(val); err != nil {
			add(n + ": " + err.Error())
		}
	}
	if undeclared > 0 {
		declared := make([]string, 0, len(k.Props))
		for _, p := range k.Props {
			declared = append(declared, p.Key)
		}
		add(fmt.Sprintf("%d field(s) are not declared by the kind (declared: %s)", undeclared, strings.Join(declared, ", ")))
	}
	for _, n := range k.Required {
		if _, has := obj[n]; !has {
			add(n + ": is required")
		}
	}
	return out
}
