// Package builtin registers the three query languages that ship in the binary: PPL, PromQL and SQL (G2.1). The router, the query engine
// and the datasource service import no grammar: they work on the query.Language interface and the registry they are given, as an
// extension's declarative language does. Only cmd/nebula (and tests) import this package, which a hygiene test enforces.
package builtin

import (
	"sync"

	"nebula.dev/nebula/core/server/query"
)

// Languages returns a fresh instance of each built in language, in id order.
func Languages() []query.Language { return []query.Language{ppl{}, promql{}, sqlLang{}} }

// Register adds the built in languages to r. It fails if one of the ids is already taken (and then adds none).
func Register(r *query.Registry) error {
	for _, l := range Languages() {
		if _, dup := r.Get(l.ID()); dup {
			return &query.ValidationError{Diagnostics: []query.Diagnostic{{Severity: "error", Message: "query language " + l.ID() + " is already registered"}}}
		}
	}
	for _, l := range Languages() {
		r.Register(l)
	}
	return nil
}

var once sync.Once

// RegisterDefault registers the built in languages into query.Default, once per process (later calls do nothing). The server calls it at
// start, tests that run the router over query.Default call it from an init.
func RegisterDefault() {
	once.Do(func() {
		if err := Register(query.Default); err != nil {
			panic(err)
		}
	})
}
