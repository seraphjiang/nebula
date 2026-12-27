package datasource

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"nebula.dev/nebula/core/schemasafe"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/query"
)

// BackendResolver finds the implementation behind a datasource type an extension declared. It returns nil when
// there is none (the type is then listed and validated but answers datasource_type_backend_unavailable on test and
// query). Today an implementation is in process Go code registered by the embedding binary; a resolver that calls
// the extension's sandboxed WASM component through core/server/wasmhost plugs in here without changing anything
// else (docs/INTERFACES.md, "Datasource types").
type BackendResolver func(extensionID, typeID string) connector.Backend

// RegisterManifestTypes registers the query languages (contributes.queryLanguages, into langs; nil means query.Default) and
// then every datasource type declared in the manifests of entries (contributes.datasourceTypes)
// in reg. A type whose id is taken by a built-in type or another extension, whose schemas do not compile, or that
// names an unknown query language is skipped and reported in the returned errors; the others are registered.
// Calling it again for the same extension replaces its types, so it is safe on reload.
func RegisterManifestTypes(reg *connector.Registry, langs *query.Registry, entries []*manifest.Entry, resolve BackendResolver) []error {
	if langs == nil {
		langs = query.Default
	}
	var errs []error
	// Languages first: a datasource type may name a language another extension (or the same one) declares.
	for _, e := range entries {
		for _, l := range e.Manifest.Contributes.QueryLanguages {
			if err := registerLanguage(langs, e.Manifest.ID, l); err != nil {
				errs = append(errs, fmt.Errorf("extension %s, query language %q: %w", e.Manifest.ID, l.ID, err))
			}
		}
	}
	for _, e := range entries {
		m := e.Manifest
		for _, t := range m.Contributes.DatasourceTypes {
			if err := registerOne(reg, langs, m.ID, t, resolve); err != nil {
				errs = append(errs, fmt.Errorf("extension %s, datasource type %q: %w", m.ID, t.ID, err))
			}
		}
	}
	return errs
}

func registerOne(reg *connector.Registry, langs *query.Registry, extID string, t manifest.DatasourceType, resolve BackendResolver) error {
	d := connector.Descriptor{ID: t.ID, Label: t.Label, Source: extID, ConfigSchema: t.ConfigSchema, CredentialSchema: t.CredentialSchema,
		QuerySchema: t.QuerySchema, Capabilities: []string{connector.CapQuery, connector.CapTest}, QueryLanguages: []string{}, TestConnection: true}
	for _, c := range t.Capabilities {
		if c != connector.CapQuery && c != connector.CapTest {
			d.Capabilities = append(d.Capabilities, c)
		}
	}
	for _, l := range t.QueryLanguages {
		if _, ok := langs.Get(l); !ok {
			return fmt.Errorf("unknown query language %q (available: %v)", l, langs.IDs())
		}
		d.QueryLanguages = append(d.QueryLanguages, l)
	}
	if t.TestConnection != nil {
		d.TestConnection = *t.TestConnection
	}
	if err := d.Validate(); err != nil {
		return err
	}
	for name, raw := range map[string]json.RawMessage{"configSchema": d.ConfigSchema, "credentialSchema": d.CredentialSchema, "querySchema": d.QuerySchema} {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		if err := compileSchema(raw); err != nil {
			return fmt.Errorf("%s does not compile: %w", name, err)
		}
	}
	if len(bytes.TrimSpace(d.CredentialSchema)) == 0 {
		d.CredentialSchema = json.RawMessage(`{"type":"object","additionalProperties":false}`)
	}
	var b connector.Backend
	if resolve != nil {
		b = resolve(extID, t.ID)
	}
	c, err := connector.FromDescriptor(d, b)
	if err != nil {
		return err
	}
	return reg.Replace(c)
}

func compileSchema(raw json.RawMessage) error {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	comp := schemasafe.NewCompiler()
	if err := comp.AddResource("ext://type", doc); err != nil {
		return err
	}
	_, err = comp.Compile("ext://type")
	return err
}

func registerLanguage(langs *query.Registry, extID string, l manifest.QueryLanguage) error {
	lang, err := query.NewDeclarative(query.Spec{ID: l.ID, Label: l.Label, Keywords: l.Keywords, Functions: l.Functions,
		StartsWith: l.StartsWith, Forbidden: l.Forbidden, LineComments: l.LineComments})
	if err != nil {
		return err
	}
	return langs.Replace(lang, extID)
}
