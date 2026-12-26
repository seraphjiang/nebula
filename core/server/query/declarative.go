package query

import (
	"errors"
	"regexp"
	"strings"
)

// Spec declares a query language in data, which is how an extension contributes one without shipping server code
// (manifest `contributes.queryLanguages`). The language it describes is deliberately simple: free text made of
// words, quoted strings and brackets. Core validates what it can know from the declaration: size, balanced brackets,
// terminated strings, the words a statement may start with, words that are never allowed (for example write
// keywords), and it offers the declared keywords and functions as completions. The datasource type behind it remains
// the judge of the real syntax. A language that needs more writes Go code implementing Language and registers it
// through Registry.Replace the same way; the router and the API do not care which kind it is.
type Spec struct {
	ID           string   `json:"id"`
	Label        string   `json:"label"`
	Keywords     []string `json:"keywords"`
	Functions    []string `json:"functions"`
	StartsWith   []string `json:"startsWith"`   // the first word must be one of these (case insensitive); empty: anything
	Forbidden    []string `json:"forbidden"`    // words that are never allowed anywhere (case insensitive)
	LineComments []string `json:"lineComments"` // e.g. "--" or "#"
}

var langIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// NewDeclarative builds a Language from a Spec.
func NewDeclarative(s Spec) (Language, error) {
	if !langIDPattern.MatchString(s.ID) {
		return nil, errors.New("a query language id is lowercase letters, digits and dashes, starting with a letter")
	}
	if s.Label == "" {
		return nil, errors.New("a query language needs a label")
	}
	d := &declared{spec: s, starts: lowerSet(s.StartsWith), forbid: lowerSet(s.Forbidden)}
	return d, nil
}

func lowerSet(in []string) map[string]bool {
	m := map[string]bool{}
	for _, w := range in {
		m[strings.ToLower(w)] = true
	}
	return m
}

type declared struct {
	spec           Spec
	starts, forbid map[string]bool
}

func (d *declared) ID() string    { return d.spec.ID }
func (d *declared) Label() string { return d.spec.Label }

func (d *declared) lex(text string) []token {
	return lex(text, lexOpts{backtick: true, lineComment: d.spec.LineComments, word: func(b byte) bool { return isIdentByte(b) || b == '.' || b == '$' }})
}

func (d *declared) Validate(text string) []Diagnostic {
	if x := checkSize(text); x != nil {
		return x
	}
	if strings.TrimSpace(text) == "" {
		return []Diagnostic{errAt(text, 0, 0, "the query is empty")}
	}
	toks := d.lex(text)
	ds := append(badTokens(text, toks), balanced(text, toks)...)
	if len(toks) == 0 {
		return append(ds, errAt(text, 0, 0, "the query is empty"))
	}
	if len(d.starts) > 0 && !d.starts[strings.ToLower(toks[0].text)] {
		ds = append(ds, errAt(text, toks[0].off, len(toks[0].text), "a %s query starts with %s, not %q", d.spec.Label, strings.Join(d.spec.StartsWith, " or "), toks[0].text))
	}
	for _, t := range toks {
		if t.kind == tWord && d.forbid[strings.ToLower(t.text)] {
			ds = append(ds, errAt(text, t.off, len(t.text), "%q is not allowed in a read-only query", t.text))
		}
	}
	return ds
}

func (d *declared) Normalize(text string) (string, error) {
	if ds := d.Validate(text); HasErrors(ds) {
		return "", &ValidationError{Diagnostics: ds}
	}
	return joinTokens(text, d.lex(text)), nil
}

func (d *declared) Explain(text string) Explanation {
	fns := lowerSet(d.spec.Functions)
	var used []string
	toks := d.lex(text)
	for i, t := range toks {
		if t.kind == tWord && fns[strings.ToLower(t.text)] && i+1 < len(toks) && toks[i+1].text == "(" {
			used = append(used, strings.ToLower(t.text))
		}
	}
	return Explanation{Summary: d.spec.Label + " query", Functions: uniqSorted(used)}
}

func (d *declared) Complete(text string, pos int, cx CompleteContext) []Completion {
	word, _ := wordBefore(text, pos, func(b byte) bool { return isIdentByte(b) || b == '.' })
	var out []Completion
	for _, k := range d.spec.Keywords {
		out = append(out, Completion{Label: k, Kind: "keyword"})
	}
	for _, f := range d.spec.Functions {
		out = append(out, Completion{Label: f, Kind: "function", Insert: f + "("})
	}
	for _, f := range uniqSorted(cx.Fields) {
		out = append(out, Completion{Label: f, Kind: "field"})
	}
	return filterPrefix(out, word)
}

// ---- registry: languages that come from an extension ----

// Replace registers l for extension source. A built-in language is never replaced, and an extension may only replace
// a language that the same extension registered (so a reload works and takeover does not).
func (r *Registry) Replace(l Language, source string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !langIDPattern.MatchString(l.ID()) || l.Label() == "" {
		return errors.New("a query language needs a lowercase id (letters, digits, dashes) and a label")
	}
	if source == "" {
		return errors.New("an extension language needs its extension id as source")
	}
	if _, exists := r.m[l.ID()]; exists && r.src[l.ID()] != source {
		if r.src[l.ID()] == "" {
			return errors.New("query language " + l.ID() + " is built in and cannot be replaced")
		}
		return errors.New("query language " + l.ID() + " is already provided by " + r.src[l.ID()])
	}
	r.m[l.ID()] = l
	r.src[l.ID()] = source
	return nil
}

// UnregisterSource removes every language provided by extension source.
func (r *Registry) UnregisterSource(source string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, s := range r.src {
		if s == source {
			delete(r.m, id)
			delete(r.src, id)
		}
	}
}

// Source returns the extension id that provides the language, or "builtin".
func (r *Registry) Source(id string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if s := r.src[id]; s != "" {
		return s
	}
	return "builtin"
}
