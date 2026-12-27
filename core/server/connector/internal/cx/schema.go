package cx

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"nebula.dev/nebula/core/schemasafe"
)

// Schema lazily compiles a JSON Schema and validates documents against it.
type Schema struct {
	Raw  json.RawMessage
	once sync.Once
	s    *jsonschema.Schema
	err  error
}

func NewSchema(raw string) *Schema { return &Schema{Raw: json.RawMessage(raw)} }

func (s *Schema) compile() (*jsonschema.Schema, error) {
	s.once.Do(func() {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(s.Raw))
		if err != nil {
			s.err = err
			return
		}
		c := schemasafe.NewCompiler()
		if s.err = c.AddResource("nebula://s.json", doc); s.err != nil {
			return
		}
		s.s, s.err = c.Compile("nebula://s.json")
	})
	return s.s, s.err
}

// Validate returns a KindBadRequest error naming the offending field when raw does not conform.
func (s *Schema) Validate(what string, raw []byte) error {
	sc, err := s.compile()
	if err != nil {
		return Errf(KindUpstream, "internal: %s schema does not compile: %v", what, err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return Errf(KindBadRequest, "%s is not valid JSON", what)
	}
	if err := sc.Validate(inst); err != nil {
		msg := strings.ReplaceAll(err.Error(), "\n", "; ")
		if len(msg) > 400 {
			msg = msg[:400]
		}
		return Errf(KindBadRequest, "%s invalid: %s", what, msg)
	}
	return nil
}

// Strict validates raw against s, then decodes into v rejecting unknown fields.
func (s *Schema) Strict(what string, raw []byte, v any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	if err := s.Validate(what, raw); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return Errf(KindBadRequest, "%s invalid: %v", what, err)
	}
	return nil
}
