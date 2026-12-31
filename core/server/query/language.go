// Package query is the query-language layer of core. A Language knows how to validate, normalize, explain and
// complete the text a user typed (PPL, PromQL, SQL); a Router turns (datasource, language, text, time range,
// params) into the native query of the datasource's type, runs it through the datasource service (so scope,
// allowlist, row cap, timeout, cost guard and audit all apply) and returns frames with a declared shape.
//
// Languages and routes are registered, never switched on by name: a new language or a new datasource type adds
// a Language and a Binding without touching the router.
package query

import (
	"fmt"
	"sort"
	"sync"
)

// MaxTextBytes bounds the text of any query that is parsed or sent.
const MaxTextBytes = 64 * 1024

// Position is a place in the query text: byte offset, 1 based line and column.
type Position struct {
	Offset int `json:"offset"`
	Line   int `json:"line"`
	Column int `json:"column"`
}

// Diagnostic is one problem found while validating a query.
type Diagnostic struct {
	Severity string   `json:"severity"` // error | warning
	Message  string   `json:"message"`
	Pos      Position `json:"pos"`
	Length   int      `json:"length,omitempty"`
}

// Completion is one suggestion for the position after the cursor.
type Completion struct {
	Label  string `json:"label"`
	Kind   string `json:"kind"` // command | function | keyword | field | metric | label | table | operator | snippet
	Detail string `json:"detail,omitempty"`
	Insert string `json:"insert,omitempty"` // text to insert when it differs from the label
}

// CompleteContext carries what the caller knows about the datasource (field names, metric names, tables) so
// completions can name real things. All parts are optional.
type CompleteContext struct {
	Fields  []string `json:"fields,omitempty"`
	Metrics []string `json:"metrics,omitempty"`
	Labels  []string `json:"labels,omitempty"`
	Tables  []string `json:"tables,omitempty"`
}

// Explanation describes what a query does in terms a UI and an agent can show.
type Explanation struct {
	Summary string   `json:"summary"`
	Steps   []string `json:"steps,omitempty"`
	// Sources are the indices, tables or metrics the query reads.
	Sources []string `json:"sources,omitempty"`
	// Fields are the columns, labels or fields it refers to.
	Fields []string `json:"fields,omitempty"`
	// Functions are the functions and aggregations it calls.
	Functions []string `json:"functions,omitempty"`
	Notes     []string `json:"notes,omitempty"`
}

// Language is implemented once per query language.
type Language interface {
	ID() string
	Label() string
	// Validate parses text far enough to find syntax errors and unsafe constructs. It never contacts a datasource.
	// An empty slice means the text is acceptable to send.
	Validate(text string) []Diagnostic
	// Normalize returns a canonical form (whitespace, trailing separators). It is not a formatter.
	Normalize(text string) (string, error)
	// Complete suggests what may come at byte offset pos.
	Complete(text string, pos int, ctx CompleteContext) []Completion
	// Explain summarizes the query; it is best effort and does not fail on text Validate rejects.
	Explain(text string) Explanation
}

// TimeFilterer is implemented by a language that can apply a request's timeField and time range to its text (PPL inserts a where
// command after the source). The router asks the registered language, so it names no grammar. Bounds use the language's own timestamp
// literal format (pplTime).
type TimeFilterer interface {
	FilterTime(text, field, from, to string) (string, error)
}

// Registry holds languages by id.
type Registry struct {
	mu  sync.RWMutex
	m   map[string]Language
	src map[string]string // language id -> providing extension id (absent: built in)
}

func NewRegistry() *Registry { return &Registry{m: map[string]Language{}, src: map[string]string{}} }

// Default holds the languages the process registers into it: the built in grammars (ppl, promql, sql) come from core/server/query/builtin,
// which cmd/nebula registers at start, so this package imports no grammar (G2.1).
var Default = NewRegistry()

// Clone returns an independent copy (built-ins and extension languages), for a server instance or a test that must
// not share extension languages with others.
func (r *Registry) Clone() *Registry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c := NewRegistry()
	for id, l := range r.m {
		c.m[id] = l
	}
	for id, s := range r.src {
		c.src[id] = s
	}
	return c
}

func (r *Registry) Register(l Language) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.m[l.ID()]; dup {
		panic(fmt.Sprintf("query language %q registered twice", l.ID()))
	}
	r.m[l.ID()] = l
}

func (r *Registry) Get(id string) (Language, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	l, ok := r.m[id]
	return l, ok
}

// IDs returns the registered language ids, sorted.
func (r *Registry) IDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.m))
	for id := range r.m {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// posAt converts a byte offset to a Position.
func posAt(text string, off int) Position {
	off = max(0, min(off, len(text)))
	line, col := 1, 1
	for i := 0; i < off; i++ {
		if text[i] == '\n' {
			line, col = line+1, 1
		} else {
			col++
		}
	}
	return Position{Offset: off, Line: line, Column: col}
}

func ErrAt(text string, off, n int, format string, a ...any) Diagnostic {
	return Diagnostic{Severity: "error", Message: fmt.Sprintf(format, a...), Pos: posAt(text, off), Length: n}
}

func WarnAt(text string, off, n int, format string, a ...any) Diagnostic {
	return Diagnostic{Severity: "warning", Message: fmt.Sprintf(format, a...), Pos: posAt(text, off), Length: n}
}

// HasErrors reports whether any diagnostic is an error.
func HasErrors(ds []Diagnostic) bool {
	for _, d := range ds {
		if d.Severity == "error" {
			return true
		}
	}
	return false
}

func CheckSize(text string) []Diagnostic {
	if len(text) > MaxTextBytes {
		return []Diagnostic{ErrAt(text, MaxTextBytes, 0, "query text is longer than %d bytes", MaxTextBytes)}
	}
	return nil
}

func UniqSorted(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func FilterPrefix(items []Completion, prefix string) []Completion {
	if prefix == "" {
		return items
	}
	var out []Completion
	for _, c := range items {
		if len(c.Label) >= len(prefix) && equalFold(c.Label[:len(prefix)], prefix) {
			out = append(out, c)
		}
	}
	return out
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if 'A' <= x && x <= 'Z' {
			x += 32
		}
		if 'A' <= y && y <= 'Z' {
			y += 32
		}
		if x != y {
			return false
		}
	}
	return true
}

// WordBefore returns the identifier characters ending at pos (the partial word being typed) and its start.
func WordBefore(text string, pos int, isWord func(byte) bool) (string, int) {
	pos = max(0, min(pos, len(text)))
	i := pos
	for i > 0 && isWord(text[i-1]) {
		i--
	}
	return text[i:pos], i
}

// ValidationError carries the diagnostics that made a query unacceptable.
type ValidationError struct{ Diagnostics []Diagnostic }

func (e *ValidationError) Error() string {
	for _, d := range e.Diagnostics {
		if d.Severity == "error" {
			return fmt.Sprintf("line %d, column %d: %s", d.Pos.Line, d.Pos.Column, d.Message)
		}
	}
	return "invalid query"
}
