// Package dashformat validates the dashboard document, schema versions 2 and 3 (docs/adr/0012-dashboard-format.md, G11.2, G11.3).
//
// It is the strict, write-path validator: provisioning (G7.1), the API write of an agent and `nebula dashboard validate` use it, and the stored
// documents of older builds are read leniently by their readers instead (the ADR's decision 4). A document is checked in four steps, and the problems of
// the first step that fails are returned:
//
//  1. Limits and shape of the JSON text: size, valid UTF-8 and one JSON object, nesting depth, token count, a duplicate key anywhere, and the keys that
//     must never appear anywhere in a document, whatever object they are in: __proto__, constructor, prototype (prototype pollution when a reader
//     merges the document into a plain object) and the reference keywords of JSON Schema ($ref, $dynamicRef, $recursiveRef, $id, $anchor, $schema,
//     $defs). The open objects of the format (viz.options and a query) are the only places a document carries text of another system, and these
//     rules reach into them too.
//  2. The embedded schema (schema/dashboard.schema.json): closed objects, types, patterns, enums and the caps on lengths and counts.
//  3. The rules a schema cannot say: panel ids and variable names are unique, a panel fits the 12 column grid, and (G11.3) what only version 3 may
//     use (a datasource variable, a panel repeat, a datasource id written as a variable) is not in a version 2 document and names a variable that
//     exists and has the right kind.
//
// A problem names a place and a rule, never the value that broke it: the value can be a credential, and the text of a document is untrusted.
package dashformat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"

	"nebula.dev/nebula/core/schemasafe"
	"nebula.dev/nebula/schema"
)

// Limits.
const (
	// MaxDocBytes is the size of one document: the default of extstorage.max_value_bytes, the cap of the stored value.
	MaxDocBytes = 256 << 10
	// MaxDepth is the deepest nesting of the JSON text. The closed part of the format is 6 levels; a query of a datasource type can be deeper.
	MaxDepth = 32
	// MaxTokens bounds the work of the checks (every key, value and bracket is a token).
	MaxTokens = 100000
	// MaxProblems bounds the answer.
	MaxProblems = 50
	// Cols is the width of the dashboard grid.
	Cols = 12

	schemaURL = "https://nebula.local/schema/dashboard.schema.json"
)

// Problem is one thing wrong with a document: a JSON path and what rule it breaks.
type Problem struct {
	Path  string `json:"path"`
	Issue string `json:"issue"`
}

// String is "PATH: what is wrong"; a problem with no place (the text is not JSON, too large) is only the sentence, not ": :" (X25.p32-4).
func (p Problem) String() string {
	if p.Path == "" {
		return p.Issue
	}
	return p.Path + ": " + p.Issue
}

// forbiddenKeys never appear in a document. The first three are the names that reach a prototype; the rest are the keywords of JSON Schema that make a
// schema read something else.
var forbiddenKeys = map[string]string{
	"__proto__": "a key that reaches the prototype of an object", "constructor": "a key that reaches the prototype of an object", "prototype": "a key that reaches the prototype of an object",
	"$ref": "a reference", "$dynamicRef": "a reference", "$recursiveRef": "a reference", "$id": "a reference", "$anchor": "a reference", "$schema": "a reference", "$defs": "a reference",
}

var (
	once     sync.Once
	envelope *jsonschema.Schema
	bare     *jsonschema.Schema
	compErr  error
)

func compile() {
	once.Do(func() {
		c := schemasafe.NewCompiler()
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema.Dashboard))
		if err != nil {
			compErr = err
			return
		}
		if err = c.AddResource(schemaURL, doc); err != nil {
			compErr = err
			return
		}
		if envelope, err = c.Compile(schemaURL); err != nil {
			compErr = err
			return
		}
		bare, compErr = c.Compile(schemaURL + "#/properties/dashboard")
	})
}

// Validate checks one document, an export file (`{"kind": "nebula.dashboard", "schemaVersion": 2, "dashboard": {...}}`) or a bare dashboard object, and
// returns what is wrong with it (none: it is valid).
func Validate(raw []byte) []Problem {
	if ps := checkText(raw); len(ps) > 0 {
		return ps
	}
	compile()
	if compErr != nil {
		return []Problem{{"", "the dashboard schema could not be loaded"}}
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return []Problem{{"", "the document is not valid JSON"}}
	}
	top, _ := inst.(map[string]any)
	sch, prefix := bare, ""
	if _, ok := top["kind"]; ok || top["dashboard"] != nil {
		sch, prefix = envelope, "/dashboard"
	}
	if err := sch.Validate(inst); err != nil {
		ve, ok := err.(*jsonschema.ValidationError)
		if !ok {
			return []Problem{{"", "the document does not match the format"}}
		}
		var ps []Problem
		collect(ve, "", &ps)
		// X25.p32-4: the rules a schema cannot say (a duplicate id, the grid) are checked in the same pass, so one run lists every problem, not the next one after each fix
		dash := top
		if d, ok := top["dashboard"].(map[string]any); ok && sch == envelope {
			dash = d
		}
		ps = dedupe(append(append(ps, semantics(dash, prefix)...), versionMismatch(top, sch == envelope)...))
		if len(ps) > MaxProblems {
			ps = ps[:MaxProblems]
		}
		return ps
	}
	dash := top
	if d, ok := top["dashboard"].(map[string]any); ok && sch == envelope {
		dash = d
	}
	return append(semantics(dash, prefix), versionMismatch(top, sch == envelope)...)
}

// versionMismatch: an export file says its version twice (the envelope and the dashboard); they must be the same number (G11.3).
func versionMismatch(top map[string]any, enveloped bool) []Problem {
	if !enveloped {
		return nil
	}
	d, _ := top["dashboard"].(map[string]any)
	a, b := num(top["schemaVersion"]), num(d["schemaVersion"])
	if top["schemaVersion"] != nil && d["schemaVersion"] != nil && a != b {
		return []Problem{{"/schemaVersion", "is not the schemaVersion of the dashboard inside it"}}
	}
	return nil
}

// checkText is step 1. It walks the tokens once, so no tree of the document is built before the limits have held.
func checkText(raw []byte) []Problem {
	if len(raw) == 0 {
		return []Problem{{"", "the document is empty"}}
	}
	if len(raw) > MaxDocBytes {
		return []Problem{{"", fmt.Sprintf("the document is larger than %d KiB", MaxDocBytes>>10)}}
	}
	if !utf8.Valid(raw) {
		return []Problem{{"", "the document is not valid UTF-8"}}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	type level struct {
		obj       bool
		expectKey bool
		keys      map[string]bool
		name      string // the key this container is the value of (for a path), or the array index counter
		index     int
	}
	var stack []level
	var ps []Problem
	add := func(p, issue string) {
		if len(ps) < MaxProblems {
			ps = append(ps, Problem{p, issue})
		}
	}
	path := func() string {
		var b strings.Builder
		for _, l := range stack {
			if l.name != "" {
				b.WriteString("/" + shown(l.name))
			}
		}
		return b.String()
	}
	tokens := 0
	pending := "" // the key (or index) the next container or scalar is the value of
	valueDone := func() {
		if n := len(stack); n > 0 {
			if stack[n-1].obj {
				stack[n-1].expectKey = true
			} else {
				stack[n-1].index++
			}
		}
	}
	first := true
	for {
		t, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return []Problem{{"", "the document is not valid JSON"}}
		}
		if tokens++; tokens > MaxTokens {
			return []Problem{{"", "the document has too many values"}}
		}
		if first {
			first = false
			if d, ok := t.(json.Delim); !ok || d != '{' {
				return []Problem{{"", "the document must be a JSON object"}}
			}
		} else if len(stack) == 0 {
			return []Problem{{"", "the document must be one JSON object"}}
		}
		switch x := t.(type) {
		case json.Delim:
			switch x {
			case '{', '[':
				name := pending
				if n := len(stack); n > 0 && !stack[n-1].obj {
					name = fmt.Sprint(stack[n-1].index)
				}
				if len(stack)+1 > MaxDepth {
					return []Problem{{path(), fmt.Sprintf("is nested deeper than %d levels", MaxDepth)}}
				}
				stack = append(stack, level{obj: x == '{', expectKey: x == '{', keys: map[string]bool{}, name: name})
				pending = ""
			default:
				stack = stack[:len(stack)-1]
				valueDone()
			}
		case string:
			if n := len(stack); n > 0 && stack[n-1].obj && stack[n-1].expectKey {
				if stack[n-1].keys[x] {
					add(path(), fmt.Sprintf("has the key %s twice", shown(x)))
				}
				stack[n-1].keys[x] = true
				stack[n-1].expectKey = false
				if why, bad := forbiddenKeys[x]; bad {
					add(path()+"/"+shown(x), "is "+why+" and is not allowed anywhere in a dashboard")
				}
				pending = x
				continue
			}
			valueDone()
		default:
			valueDone()
		}
	}
	if len(stack) != 0 {
		return []Problem{{"", "the document is not valid JSON"}}
	}
	return ps
}

// shown makes a key or an index fit one line of an answer: never more than 40 characters, nothing a terminal acts on.
func shown(s string) string { return Shown(s, 40) }

// Shown is shown with a limit of max characters (a file name in the CLI can be longer than a key). R176-04: every control (U+0000..U+001F, U+007F, and
// the C1 controls such as U+009B, a CSI), every format character (zero width, bidirectional marks and overrides, the BOM) and the line and paragraph
// separators are replaced by "?", so an untrusted key or file name cannot move the cursor, start an escape sequence or reorder the line it is printed in.
func Shown(s string, max int) string {
	r := []rune(s)
	if len(r) > max {
		r = append(r[:max], '…')
	}
	return strings.Map(func(c rune) rune {
		if unicode.In(c, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return '?'
		}
		return c
	}, string(r))
}

// collect turns the leaves of a schema error into problems that say a place and a rule.
func collect(e *jsonschema.ValidationError, base string, out *[]Problem) {
	if len(e.Causes) > 0 {
		for _, c := range e.Causes {
			collect(c, base, out)
		}
		return
	}
	p := base
	for _, s := range e.InstanceLocation {
		p += "/" + shown(s)
	}
	var issue string
	switch k := e.ErrorKind.(type) {
	case *kind.AdditionalProperties:
		names := make([]string, 0, len(k.Properties))
		for _, n := range k.Properties {
			names = append(names, shown(n))
		}
		sort.Strings(names)
		issue = "has a key that is not part of the format: " + strings.Join(names, ", ")
	case *kind.Required:
		issue = "is missing: " + strings.Join(k.Missing, ", ")
	case *kind.Type:
		issue = "has the wrong type, expected " + strings.Join(k.Want, " or ")
	case *kind.Enum:
		issue = "is not one of the allowed values" + allowed(k.Want)
	case *kind.Const:
		issue = "is not one of the allowed values" + allowed([]any{k.Want})
	case *kind.Pattern:
		issue = "does not have the required form"
	case *kind.MinLength:
		issue = "is too short, at least " + strconv.Itoa(k.Want) + " characters"
	case *kind.MaxLength:
		issue = "is too long, at most " + strconv.Itoa(k.Want) + " characters"
	case *kind.MinItems:
		issue = "has too few items, at least " + strconv.Itoa(k.Want)
	case *kind.MaxItems:
		issue = "has too many items, at most " + strconv.Itoa(k.Want)
	case *kind.Minimum:
		issue = "is too small, the smallest allowed is " + ratText(k.Want)
	case *kind.Maximum:
		issue = "is too large, the largest allowed is " + ratText(k.Want)
	default:
		issue = "does not match the format"
	}
	if p == "" {
		p = "/"
	}
	if len(*out) < MaxProblems {
		*out = append(*out, Problem{p, issue})
	}
}

// allowed lists the values a closed set takes (from the embedded schema, so trusted text): ": a, b, c", at most 12, so the person can fix it without opening the schema (X25.p32-4).
func allowed(want []any) string {
	var l []string
	for i, w := range want {
		if i == 12 {
			l = append(l, "...")
			break
		}
		l = append(l, fmt.Sprint(w))
	}
	if len(l) == 0 {
		return ""
	}
	return ": " + strings.Join(l, ", ")
}

func dedupe(ps []Problem) []Problem {
	seen := map[Problem]bool{}
	out := ps[:0]
	for _, p := range ps {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// semantics is step 3: what a schema cannot say.
func semantics(d map[string]any, base string) []Problem {
	var ps []Problem
	add := func(p, issue string) {
		if len(ps) < MaxProblems {
			ps = append(ps, Problem{base + p, issue})
		}
	}
	if n, ok := d["name"].(string); ok && blank(n) { // R176-03: a name that shows nothing is no name (the reader refuses it too)
		add("/name", "must contain a visible character, not only spaces and invisible characters")
	}
	ver := int(num(d["schemaVersion"]))
	// the variables first: a repeat and a datasource reference of a panel name one of them
	type variable struct {
		kind  string
		multi bool
	}
	vs := map[string]variable{}
	names := map[string]bool{}
	vars, _ := d["variables"].([]any)
	for i, v := range vars {
		vm, _ := v.(map[string]any)
		at := fmt.Sprintf("/variables/%d", i)
		kind, _ := vm["kind"].(string)
		if kind == "" {
			kind = "custom"
		}
		multi, _ := vm["multi"].(bool)
		if n, _ := vm["name"].(string); n != "" {
			if names[n] {
				add(at+"/name", "is used by another variable")
			}
			names[n] = true
			vs[n] = variable{kind, multi}
		}
		if kind == "datasource" {
			if ver < 3 {
				add(at+"/kind", "datasource needs schemaVersion 3")
			}
			if _, ok := vm["source"]; ok {
				add(at+"/source", "is not allowed on a datasource variable: its choices are the data sources")
			}
			if _, ok := vm["options"]; ok {
				add(at+"/options", "is not allowed on a datasource variable: its choices are the data sources")
			}
		} else if _, ok := vm["dsType"]; ok {
			add(at+"/dsType", "is only for a datasource variable")
		}
	}
	ids := map[string]bool{}
	panels, _ := d["panels"].([]any)
	for i, p := range panels {
		pm, _ := p.(map[string]any)
		at := fmt.Sprintf("/panels/%d", i)
		if id, _ := pm["id"].(string); id != "" {
			if ids[id] {
				add(at+"/id", "is used by another panel")
			}
			ids[id] = true
		}
		x, w := num(pm["x"]), num(pm["w"])
		if x+w > Cols {
			add(at, fmt.Sprintf("does not fit the %d column grid (x plus w is over %d)", Cols, Cols))
		}
		if rp, ok := pm["repeat"].(map[string]any); ok {
			if ver < 3 {
				add(at+"/repeat", "needs schemaVersion 3")
			}
			name, _ := rp["variable"].(string)
			v, found := vs[name]
			switch {
			case !found:
				add(at+"/repeat/variable", "must name a variable of this dashboard")
			case !v.multi || v.kind == "text":
				add(at+"/repeat/variable", "must name a variable that allows several values")
			}
		}
		qs, _ := pm["queries"].([]any)
		for j, q := range qs {
			qm, _ := q.(map[string]any)
			ref, _ := qm["datasourceId"].(string)
			if !strings.HasPrefix(ref, "$") {
				continue
			}
			qa := fmt.Sprintf("%s/queries/%d/datasourceId", at, j)
			if ver < 3 {
				add(qa, "a variable reference needs schemaVersion 3")
			}
			if v, found := vs[strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(ref, "$"), "{"), "}")]; !found || v.kind != "datasource" {
				add(qa, "must name a datasource variable of this dashboard")
			}
		}
	}
	return ps
}

// blank reports a string that shows nothing a person can read (R176-03, R177-06). It has to hold at least one base character: a letter, a number, a
// punctuation mark or a symbol that is not one of the fillers that draw nothing. White space, control, format (zero width, bidi, BOM) and separator
// characters and combining marks (a lone U+0301, U+034F, U+FE0F, U+17B4, U+180B, a tag or variation selector) are no base: a name made only of them is blank.
func blank(s string) bool {
	for _, r := range s {
		if !unicode.In(r, unicode.L, unicode.N, unicode.P, unicode.S) {
			continue
		}
		switch r {
		case 0x115F, 0x1160, 0x3164, 0xFFA0, 0x2800, 0xFFFC: // hangul fillers, braille blank, object replacement character
			continue
		}
		return false
	}
	return true
}

// num reads a number of a decoded document (the schema decoder keeps numbers as json.Number).
func num(v any) float64 {
	switch n := v.(type) {
	case json.Number:
		f, _ := n.Float64()
		return f
	case float64:
		return n
	}
	return 0
}

// ratText writes a schema bound; integers without a fraction.
func ratText(r *big.Rat) string {
	if r == nil {
		return "?"
	}
	if r.IsInt() {
		return r.Num().String()
	}
	return r.FloatString(4)
}

// NeededVersion is the lowest schemaVersion that can say this dashboard (ADR 0012, R184-03): 3 when it has a datasource variable, a repeating panel
// or a query that names a variable as its data source ("$name"), else 2. A document that once used those and no longer does goes back to 2, so an older
// build still reads it. The TypeScript twin is neededVersion in extensions/_shared/src/panel-model.ts; both read testdata/needed-version.json.
func NeededVersion(d map[string]any) int {
	vars, _ := d["variables"].([]any)
	for _, v := range vars {
		if vm, _ := v.(map[string]any); vm != nil && vm["kind"] == "datasource" {
			return 3
		}
	}
	panels, _ := d["panels"].([]any)
	for _, p := range panels {
		pm, _ := p.(map[string]any)
		if pm == nil {
			continue
		}
		if _, ok := pm["repeat"].(map[string]any); ok {
			return 3
		}
		qs, _ := pm["queries"].([]any)
		for _, q := range qs {
			if qm, _ := q.(map[string]any); qm != nil {
				if ref, _ := qm["datasourceId"].(string); strings.HasPrefix(ref, "$") {
					return 3
				}
			}
		}
	}
	return 2
}
