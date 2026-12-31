package manifest

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func kindDecl(extra string) string {
	return `[{"id":"acme.q.query","version":1,"title":"Saved query","schema":{"type":"object","properties":{"name":{"type":"string","maxLength":40}}` + extra + `}}]`
}

func TestObjectKindDeclarationIsAClosedSubset(t *testing.T) {
	ok := func(raw string) {
		t.Helper()
		if _, err := ParseObjects(json.RawMessage(raw), "acme.q"); err != nil {
			t.Errorf("refused %s: %v", raw, err)
		}
	}
	bad := func(name, raw, why string) {
		t.Helper()
		_, err := ParseObjects(json.RawMessage(raw), "acme.q")
		if err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: want %q, got %v", name, why, err)
		}
	}
	ok(kindDecl(``))
	ok(``)
	ok(`null`)
	ok(`[]`)
	ok(strings.Replace(kindDecl(`,"required":["name"]`), `"version":1`, `"version":7,"maxBytes":2048,"maxObjects":50`, 1))
	bad("not an array", `{"id":"x"}`, "must be an array")
	bad("id of another extension", strings.Replace(kindDecl(``), "acme.q.query", "acme.z.query", 1), "id must be the extension id")
	bad("id without a name", strings.Replace(kindDecl(``), "acme.q.query", "acme.q", 1), "id must be the extension id")
	bad("id with upper case", strings.Replace(kindDecl(``), "acme.q.query", "acme.q.Query", 1), "id must be the extension id")
	bad("id with a dot in the name", strings.Replace(kindDecl(``), "acme.q.query", "acme.q.a.b", 1), "id must be the extension id")
	bad("no version", strings.Replace(kindDecl(``), `"version":1,`, ``, 1), "version is required")
	bad("version 0", strings.Replace(kindDecl(``), `"version":1`, `"version":0`, 1), "version must be")
	bad("no title", strings.Replace(kindDecl(``), `"title":"Saved query",`, ``, 1), "title")
	bad("title that claims authority", strings.Replace(kindDecl(``), "Saved query", "Official security setting", 1), "title")
	bad("maxBytes over the cap", strings.Replace(kindDecl(``), `"version":1`, `"version":1,"maxBytes":999999`, 1), "maxBytes must be")
	bad("maxObjects over the cap", strings.Replace(kindDecl(``), `"version":1`, `"version":1,"maxObjects":1000000`, 1), "maxObjects must be")
	bad("unknown key", strings.Replace(kindDecl(``), `"version":1`, `"version":1,"owner":"x"`, 1), `"owner" is not supported`)
	bad("a reference", strings.Replace(kindDecl(``), `"version":1`, `"version":1,"$ref":"x"`, 1), "no references")
	bad("schema reference", kindDecl(`,"$ref":"#/x"`), "no references")
	bad("additionalProperties", kindDecl(`,"additionalProperties":true`), "closed")
	bad("schema keyword", kindDecl(`,"oneOf":[]`), "schema.oneOf is not supported")
	bad("schema not an object", strings.Replace(kindDecl(``), `"type":"object","properties"`, `"type":"array","properties"`, 1), `schema.type must be "object"`)
	bad("no properties", `[{"id":"acme.q.query","version":1,"title":"T","schema":{"type":"object","properties":{}}}]`, "at least one property")
	bad("a nested object property", `[{"id":"acme.q.query","version":1,"title":"T","schema":{"type":"object","properties":{"o":{"type":"object"}}}}]`, "type must be")
	bad("a scope on a property", `[{"id":"acme.q.query","version":1,"title":"T","schema":{"type":"object","properties":{"a":{"type":"string","maxLength":4,"scope":"user"}}}}]`, `"scope" is not supported`)
	bad("a default on a property", `[{"id":"acme.q.query","version":1,"title":"T","schema":{"type":"object","properties":{"a":{"type":"string","maxLength":4,"default":"x"}}}}]`, `"default" is not supported`)
	bad("an unbounded pattern", `[{"id":"acme.q.query","version":1,"title":"T","schema":{"type":"object","properties":{"a":{"type":"string","pattern":"(a*)*b"}}}}]`, "pattern")
	bad("a credential-looking property", `[{"id":"acme.q.query","version":1,"title":"T","schema":{"type":"object","properties":{"password":{"type":"string"}}}}]`, "credential")
	bad("a reserved property name", `[{"id":"acme.q.query","version":1,"title":"T","schema":{"type":"object","properties":{"constructor":{"type":"string"}}}}]`, "camelCase")
	bad("required names an unknown property", kindDecl(`,"required":["nope"]`), "not a declared property")
	bad("required twice", kindDecl(`,"required":["name","name"]`), "twice")
	bad("duplicate kind", `[`+kindDecl(``)[1:len(kindDecl(``))-1]+`,`+kindDecl(``)[1:len(kindDecl(``))-1]+`]`, "declared twice")
	bad("the same title twice", `[`+kindDecl(``)[1:len(kindDecl(``))-1]+`,`+strings.Replace(kindDecl(``)[1:len(kindDecl(``))-1], "acme.q.query", "acme.q.other", 1)+`]`, "titles must be unique")
	bad("duplicate key in a declaration", `[{"id":"acme.q.query","id":"acme.q.x","version":1,"title":"T","schema":{"type":"object","properties":{"a":{"type":"string","maxLength":4}}}}]`, "must be an object")
	var props []string
	for i := 0; i <= MaxSettingProps; i++ {
		props = append(props, fmt.Sprintf(`"f%c%c":{"type":"boolean"}`, 'a'+i/26, 'a'+i%26))
	}
	bad("too many properties", `[{"id":"acme.q.query","version":1,"title":"T","schema":{"type":"object","properties":{`+strings.Join(props, ",")+`}}}]`, "limit is 32")
	ok(`[{"id":"acme.q.query","version":1,"title":"T","schema":{"type":"object","properties":{` + strings.Join(props[:MaxSettingProps], ",") + `}}}]`)
	var many []string
	for i := 0; i < MaxObjectKinds+1; i++ {
		many = append(many, fmt.Sprintf(`{"id":"acme.q.k%d","version":1,"title":"Kind number %c","schema":{"type":"object","properties":{"a":{"type":"string","maxLength":4}}}}`, i, 'a'+i))
	}
	bad("too many kinds", "["+strings.Join(many, ",")+"]", "limit is 16")
	bad("declaration over the size limit", kindDecl(`,"required":[`+strings.Repeat(`"name",`, 12000)+`"name"]`), "byte limit")
}

func TestAnExtensionThatDeclaresObjectsNeedsTheKvPermission(t *testing.T) {
	m := `{"id":"acme.q","version":"1.0.0","engines":{"nebula":"^0.1.0"},"permissions":[PERMS],"contributes":{"objects":` + kindDecl(``) + `}}`
	_, err := Parse([]byte(strings.Replace(m, "PERMS", ``, 1)))
	if err == nil || !strings.Contains(err.Error(), `needs the "kv" permission`) {
		t.Fatalf("without kv: %v", err)
	}
	mf, err := Parse([]byte(strings.Replace(m, "PERMS", `"kv"`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	if len(mf.Objects) != 1 || mf.Objects[0].ID != "acme.q.query" || mf.Objects[0].MaxBytes != DefaultObjectBytes || mf.Objects[0].MaxObjects != DefaultObjectCount {
		t.Fatalf("%+v", mf.Objects)
	}
	if _, err := Parse([]byte(strings.Replace(strings.Replace(m, "PERMS", `"kv"`, 1), "acme.q.query", "acme.z.query", 1))); err == nil {
		t.Fatal("a kind id of another extension was accepted in a manifest")
	}
}

func TestObjectValidationNamesFieldsAndRulesNeverValues(t *testing.T) {
	ks, err := ParseObjects(json.RawMessage(`[{"id":"acme.q.query","version":1,"title":"Q","maxBytes":300,"schema":{"type":"object","properties":{"name":{"type":"string","maxLength":10,"pattern":"^[a-z]+$"},"n":{"type":"integer","minimum":0,"maximum":9},"on":{"type":"boolean"},"kind":{"type":"string","enum":["a","b"]},"tags":{"type":"array","maxItems":2,"items":{"type":"string"},"uniqueItems":true}},"required":["name"]}}]`), "acme.q")
	if err != nil {
		t.Fatal(err)
	}
	k := ks[0]
	good := []string{`{"name":"abc"}`, `{"name":"abc","n":3,"on":true,"kind":"a","tags":["x","y"]}`, `{"name":"abc","n":3.0}`}
	for _, g := range good {
		if p := k.Validate([]byte(g)); p != nil {
			t.Errorf("%s: %v", g, p)
		}
	}
	cases := map[string]string{
		`{}`:                                          "name: is required",
		`{"name":"ABC"}`:                              "name: does not match the required pattern",
		`{"name":"abcdefghijkl"}`:                     "name: is longer than 10 characters",
		`{"name":"abc","n":10}`:                       "n: is above 9",
		`{"name":"abc","n":1.5}`:                      "n: must be a whole number",
		`{"name":"abc","n":"1"}`:                      "n: must be a number",
		`{"name":"abc","on":"yes"}`:                   "on: must be true or false",
		`{"name":"abc","kind":"c"}`:                   "kind: is not one of the allowed values",
		`{"name":"abc","tags":["x","x"]}`:             "tags: items must be unique",
		`{"name":"abc","tags":["x","y","z"]}`:         "tags: has 3 items, the limit is 2",
		`{"name":"abc","tags":[1]}`:                   "tags: must be a string",
		`{"name":"abc","tags":[["x"]]}`:               "tags: array items must be",
		`{"name":"abc","tags":"x"}`:                   "tags: must be an array",
		`{"name":"abc","n":null}`:                     "n: null is not a value",
		`{"name":"abc","o":{"a":1}}`:                  "field(s) are not declared",
		`{"name":"abc","n":{"a":1}}`:                  "n: an object is not allowed here",
		`{"name":"abc","name":"abd"}`:                 "repeats a field name or",
		`[1]`:                                         "must be a JSON object",
		`"s"`:                                         "must be a JSON object",
		`{"name":"abc"} {"x":1}`:                      "not a single JSON value",
		`{"name":"abc"`:                               "not a single JSON value",
		`{"name":"abc","tags":[[["x"]]]}`:             "nested",
		`{"name":"abc","n":1e999}`:                    "out of range",
		`{"name":"` + strings.Repeat("a", 400) + `"}`: "limit for this kind is 300",
	}
	for in, want := range cases {
		ps := k.Validate([]byte(in))
		if len(ps) == 0 || !strings.Contains(strings.Join(ps, "|"), want) {
			t.Errorf("%.60s: want %q, got %v", in, want, ps)
		}
	}
	// a secret-looking value is never echoed, in any rule
	for _, in := range []string{`{"name":"Hunter2Secret"}`, `{"name":"abc","kind":"Hunter2Secret"}`, `{"name":"abc","n":"Hunter2Secret"}`, `{"name":"abc","Hunter2Secret":1}`, `{"name":"abc","tags":["Hunter2Secret","Hunter2Secret"]}`} {
		if ps := k.Validate([]byte(in)); len(ps) == 0 || strings.Contains(strings.Join(ps, "|"), "Hunter2Secret") {
			t.Errorf("%s: %v", in, ps)
		}
	}
	// the number of problems is bounded
	var b strings.Builder
	b.WriteString(`{"name":"abc"`)
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&b, `,"x%d":1`, i)
	}
	b.WriteString(`}`)
	if ps := k.Validate([]byte(b.String())); len(ps) > maxObjectProblems {
		t.Errorf("%d problems", len(ps))
	}
}
