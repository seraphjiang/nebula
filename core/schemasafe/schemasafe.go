// Package schemasafe builds JSON Schema compilers that cannot read anything from outside the process.
//
// The library's default loader resolves file:, http: and https: references. A schema that comes from an extension, a
// connector or a tenant (optionsSchema, point schemas, settings schemas, connector config schemas, migration config)
// must never be able to make the server open a local file or call a network address through "$ref" or "$id", and
// the error text must never quote what was read (S-015, review R41-05). Every compiler in the repository comes from NewCompiler,
// and a test (core/schemasafe) fails when a new jsonschema.NewCompiler() call appears anywhere else.
package schemasafe

import (
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

type denyLoader struct{}

// Load refuses every resource the compiler would fetch: only schemas added with AddResource resolve. The message names the
// scheme only, never the path (no existence or content oracle).
func (denyLoader) Load(url string) (any, error) {
	scheme, _, _ := strings.Cut(url, ":")
	return nil, fmt.Errorf("external schema reference (%s:) is not allowed; use a local #/$defs reference", scheme)
}

// NewCompiler returns a compiler with the deny-all loader installed.
func NewCompiler() *jsonschema.Compiler {
	c := jsonschema.NewCompiler()
	c.UseLoader(denyLoader{})
	return c
}
