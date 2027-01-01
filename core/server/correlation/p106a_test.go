package correlation

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/tenant"
)

// R175-01: the data a link carries comes from rows, which can hold anything a log line holds. Each credential shape and an address is refused,
// by whichever name reaches it ({{value}}, {{field}}, {{row.x}}), and the honest values still pass.
func TestExpandRefusesCredentialsAndAddressesInEveryName(t *testing.T) {
	probes := map[string]string{
		"aws key":       "AKIAIOSFODNN7EXAMPLE",
		"jwt":           "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abcdefghij",
		"password pair": "password=hunter2",
		"bearer":        "Authorization: Bearer abcdefghijklmnop",
		"dsn":           "postgres://user:secret@db/prod",
		"github":        "ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"private key":   "-----BEGIN PRIVATE KEY-----",
		"anthropic":     "sk-ant-api03-abcdefghijklmnopqrstuvwx",
		"email":         "user@example.com",
		"card":          "4111 1111 1111 1111",
	}
	in := Input{Title: "t", Source: Source{Field: "f", Match: Match{Type: "any"}}, Target: Target{Page: "/explorer", Params: map[string]string{
		"a": "{{value}}", "b": "{{field}}", "c": "{{row.x}}", "d": "pre {{row.x}} post"}}}
	for name, s := range probes {
		for _, where := range []string{"value", "field", "row.x"} {
			v := Values{Datasource: "ds", Field: "f", Value: "v", Row: map[string]string{"x": "ok"}, From: "now-1h", To: "now"}
			switch where {
			case "value":
				v.Value = s
			case "field":
				v.Field = s
				in.Source.Field = s // the record matches this field so that Expand reaches the substitution
			case "row.x":
				v.Row["x"] = s
			}
			if where == "field" {
				in.Source.Field = s
			} else {
				in.Source.Field = "f"
			}
			if _, err := in.Expand(v); err == nil {
				t.Errorf("%s through %s was put into a link", name, where)
			} else if !strings.Contains(err.Error(), "looks like a credential") {
				t.Errorf("%s through %s: %v", name, where, err)
			}
		}
	}
	in.Source.Field = "f"
	honest := []string{"normal text", "checkout-api", "GET /api/orders", "5xx", "10.0.0.12", "error: connection refused"}
	for _, s := range honest {
		v := Values{Datasource: "ds", Field: "f", Value: s, Row: map[string]string{"x": s}, From: "now-6h", To: "now"}
		if _, err := in.Expand(v); err != nil {
			t.Errorf("honest value %q refused: %v", s, err)
		}
	}
	// 31 and 33 hex characters are not an id shape: the allowance is exactly the ids (a key shaped value of another length is still refused)
	for _, s := range []string{strings.Repeat("a", 31), strings.Repeat("a", 33) + "b3"} {
		if idShape.MatchString(s) {
			t.Errorf("%q passed as an id", s)
		}
	}
}

func TestFromToAndDatasourceAreCheckedByShape(t *testing.T) {
	in := good()
	for _, ok := range []string{"now", "now-6h", "now-30d", "now/d", "now-1h/h", "2026-12-29T10:00:00Z", "2026-12-29T10:00:00.123+01:00", "1767175200", "1767175200000", ""} {
		v := row()
		v.From = ok
		if _, err := in.Expand(v); err != nil {
			t.Errorf("from %q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"AKIAIOSFODNN7EXAMPLE", "user@example.com", "password=hunter2", "yesterday", "now-6h; drop", "2026-12-29", "https://evil.example/"} {
		for _, name := range []string{"from", "to"} {
			v := row()
			if name == "from" {
				v.From = bad
			} else {
				v.To = bad
			}
			if _, err := in.Expand(v); err == nil {
				t.Errorf("%s %q accepted", name, bad)
			}
		}
	}
	for _, bad := range []string{"Evil DS", "ds;x", "user@example.com", "AKIAIOSFODNN7EXAMPLE x"} {
		v := row()
		v.Datasource = bad
		in2 := in
		in2.Source.Datasource = ""
		in2.Target.Params = map[string]string{"d": "{{datasource}}"}
		if _, err := in2.Expand(v); err == nil {
			t.Errorf("datasource %q accepted", bad)
		}
	}
}

func TestTheWholeLinkIsCapped(t *testing.T) {
	in := Input{Title: "t", Source: Source{Field: "f", Match: Match{Type: "any"}}, Target: Target{Page: "/explorer", Params: map[string]string{}}}
	for _, n := range []string{"a", "b", "c"} {
		in.Target.Params[n] = "{{row.x}}{{row.x}}{{row.x}}"
	}
	v := Values{Field: "f", Value: "v", Row: map[string]string{"x": strings.Repeat("ab cd ", 40)}} // 240 bytes each (MaxValue is 256), 9 of them
	if _, err := in.Expand(v); err == nil || !strings.Contains(err.Error(), "link would be") {
		t.Fatalf("a link over %d bytes was produced: %v", MaxLink, err)
	}
	v.Row["x"] = "short value"
	if _, err := in.Expand(v); err != nil {
		t.Fatal(err)
	}
}

// R175-02: a positive list of pages, no destination-like parameter names, no literal that starts with a URL.
func TestPagesAreAPositiveListAndParametersDoNotChooseDestinations(t *testing.T) {
	for _, page := range []string{"/authorize", "/token", "/jwks", "/module-route", "/mcp", "/session", "/metrics-x", "/readyz", "/debug/pprof", "/healthz", "/ext/x", "/v1/x", "/_shell/x", "/logout", "/oauth/x", "/auth/x", "/login", "/unknown", "/static/x", "/api/x", "/_sbx/x", "/integrations/x", "/mcp/sse", "/metricsx"} {
		in := good()
		in.Target.Page = page
		if problems(in) == "" {
			t.Errorf("page %s accepted", page)
		}
	}
	for _, page := range []string{"/explorer", "/traces", "/traces/open", "/metrics", "/dashboards", "/alerting/rules", "/search", "/settings/me", "/access/groups", "/admin/extensions"} {
		in := good()
		in.Target.Page = page
		if p := problems(in); p != "" {
			t.Errorf("page %s refused: %s", page, p)
		}
	}
	for _, name := range []string{"url", "next", "redirect", "redirect_uri", "redirectUri", "returnTo", "return_to", "returnUrl", "client_id", "clientId", "callback", "href", "target", "uri", "dest", "destination", "goto", "continue", "forward", "link", "traceUrl", "nextPage", "Redirect", "redirecturi", "redirectto", "returnpath", "returnto", "clientid", "my_client_id", "oauthClientId"} {
		in := good()
		in.Target.Params = map[string]string{name: "{{value}}"}
		if problems(in) == "" {
			t.Errorf("parameter name %q accepted", name)
		}
	}
	for _, name := range []string{"query", "from", "to", "trace", "service", "limit", "targets", "tag", "q"} {
		in := good()
		in.Target.Params = map[string]string{name: "{{value}}"}
		if p := problems(in); p != "" {
			t.Errorf("parameter name %q refused: %s", name, p)
		}
	}
	for _, lit := range []string{"https://evil.example/x", "//evil.example", "javascript:alert(1)", "JaVaScRiPt:x", "data:text/html,x", "\\\\evil", "/\\evil", "http://x {{value}}", "  https://x"} {
		in := good()
		in.Target.Params = map[string]string{"q": lit}
		if problems(in) == "" {
			t.Errorf("literal %q accepted", lit)
		}
	}
	for _, lit := range []string{"status: failed", "a:b", "trace_id:{{value}}", "service.name:checkout", "see https://x is not at the start"} {
		in := good()
		in.Target.Params = map[string]string{"q": lit}
		if p := problems(in); p != "" && !strings.Contains(p, "credential") {
			t.Errorf("literal %q refused: %s", lit, p)
		}
	}
}

// The list of pages is kept equal to the routes the shell and its first party extensions register, so a new page cannot be forgotten and a removed
// one cannot linger (the same scan as tests/unit/notice-links.test.mjs).
func TestKnownPagesAreTheRoutesOfTheShell(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	re := map[string]*regexp.Regexp{
		"shell/views": regexp.MustCompile(`\broute\("(/[^"]*)"`),
		"extensions":  regexp.MustCompile(`registerRoute\(\{ path: "(/[^"]*)"`),
	}
	found := map[string]bool{}
	for dir, rx := range re {
		_ = filepath.WalkDir(filepath.Join(root, dir), func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if n := d.Name(); n == "node_modules" || n == "dist" || n == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if ext := filepath.Ext(p); ext != ".ts" && ext != ".tsx" {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			for _, m := range rx.FindAllStringSubmatch(string(b), -1) {
				if seg := strings.SplitN(strings.TrimPrefix(m[1], "/"), "/", 2)[0]; seg != "" && !strings.HasPrefix(seg, ":") {
					found[seg] = true
				}
			}
			return nil
		})
	}
	if len(found) < 15 {
		t.Fatalf("the route scan found only %d first segments: %v", len(found), found)
	}
	var missing, extra []string
	for s := range found {
		if !knownPages[s] {
			missing = append(missing, s)
		}
	}
	for s := range knownPages {
		if !found[s] {
			extra = append(extra, s)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Errorf("knownPages and the registered routes differ: routes not in the list %v, list entries without a route %v", missing, extra)
	}
}

// R175-05: a refused name is audited as a fixed word and its length, never as the text.
func TestARefusedNameIsNotCopiedIntoTheAuditLog(t *testing.T) {
	e := newEnv(t, Options{})
	hostile := "AKIAIOSFODNN7EXAMPLE\n\u202e" + strings.Repeat("x", 5000)
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "adm", Scopes: []string{"admin"}})
	body, _ := json.Marshal(good())
	if _, err := e.svc.Put(ctx, hostile, body, false); err == nil {
		t.Fatal("a hostile name was accepted")
	}
	rows := e.aud.actions("correlation.put")
	if len(rows) != 1 || rows[0].Outcome != "denied" || rows[0].Target != "(invalid name)" {
		t.Fatalf("%+v", rows)
	}
	if b, _ := json.Marshal(rows[0]); len(b) > 400 || strings.Contains(string(b), "AKIA") {
		t.Fatalf("the name reached the audit row: %d bytes", len(b))
	}
	if rows[0].Detail["nameLength"] != len(hostile) {
		t.Errorf("the length is recorded: %v", rows[0].Detail)
	}
}

// R176-01: 32 and 16 hex digits are the shape of a trace and a span id but also of many real keys (an API key, a session id), so the shape is allowed
// only for a field that holds an id; a UUID keeps passing everywhere.
func TestHexIdShapeOnlyForIdFields(t *testing.T) {
	const h32, h16 = "0123456789abcdef0123456789abcdef", "0123456789abcdef"
	in := good()
	in.Target.Params = map[string]string{"q": "{{row.k}}"}
	try := func(field, val string) error {
		v := Values{Datasource: "tempo", Field: "trace_id", Value: "abc", Row: map[string]string{field: val}, From: "now-1h", To: "now"}
		in.Target.Params = map[string]string{"q": "{{row." + field + "}}"}
		_, err := in.Expand(v)
		return err
	}
	for _, f := range []string{"key", "api_key", "session", "sid", "k", "traceparent", "trace", "id"} {
		if err := try(f, h32); err == nil {
			t.Errorf("32 hex digits in the field %s were put into a link", f)
		}
	}
	// 16 hex digits are not taken for a key by the credential check, so an ordinary field keeps carrying them; the id fields carry them too
	if err := try("k", h16); err != nil {
		t.Errorf("16 hex digits in an ordinary field: %v", err)
	}
	for _, f := range []string{"trace_id", "traceId", "TraceID", "span_id", "spanId", "span.id", "trace-id", "parent_span_id"} {
		for _, val := range []string{h32, h16} {
			if err := try(f, val); err != nil {
				t.Errorf("%s in the id field %s refused: %v", val, f, err)
			}
		}
	}
	for _, f := range []string{"request_id", "correlationId", "trace_id", "key_id", "id", "user_id", "uuid", "guid", "order_uuid", "requestid", "traceid", "userId"} {
		if err := try(f, "123e4567-e89b-12d3-a456-4266141740ab"); err != nil {
			t.Errorf("a UUID must keep passing in the field %s: %v", f, err)
		}
	}
	// {{value}} takes its name from the source field of the row
	in.Target.Params = map[string]string{"q": "{{value}}"}
	for field, want := range map[string]bool{"trace_id": true, "api_key": false} {
		in.Source.Field = field
		_, err := in.Expand(Values{Datasource: "tempo", Field: field, Value: h32, From: "now-1h", To: "now"})
		if (err == nil) != want {
			t.Errorf("{{value}} of field %s: err %v, want ok %v", field, err, want)
		}
	}
}

// R177-07: a UUID is also the shape of many API keys, so it is refused in a field whose name says it holds a key, a token or another credential.
func TestUUIDInAKeyLikeFieldIsRefused(t *testing.T) {
	const u = "123e4567-e89b-12d3-a456-4266141740ab"
	in := good()
	try := func(field string) error {
		v := Values{Datasource: "tempo", Field: "trace_id", Value: "abc", Row: map[string]string{field: u}, From: "now-1h", To: "now"}
		in.Target.Params = map[string]string{"q": "{{row." + field + "}}"}
		_, err := in.Expand(v)
		return err
	}
	for _, f := range []string{"api_key", "x-api-key", "apiKey", "ApiKey", "apikey", "access_key", "accessToken", "access_token", "secret", "client_secret", "session_id", "sessionId", "key", "keys", "primaryKey", "auth", "authorization", "bearer", "cookie", "signature", "x.api.key", "passwd", "credential", "private_key", "aws_access_key", "apitoken", "refreshtoken", "x-apitoken", "licensekey", "authkey", "sessionid", "clientsecret", "apisecret", "dbpassword"} {
		// a name the template check already refuses as a credential name never gets as far as the value; both are a refusal
		if err := try(f); err == nil {
			t.Errorf("a UUID in the field %s was put into a link", f)
		}
	}
	for _, f := range []string{"id", "request_id", "requestId", "span_id", "user_id", "order_id", "correlation_id", "key_id", "keyId"} {
		if err := try(f); err != nil {
			t.Errorf("a UUID in the field %s was refused: %v", f, err)
		}
	}
	// the names the template check lets through are the ones the new rule decides: the answer is the credential refusal of the value
	for _, f := range []string{"x-api-key", "x.api.key", "accessToken", "keys", "primaryKey", "authorization", "cookie", "signature", "aws_access_key", "private_key", "Key", "apikey"} {
		if err := try(f); err != nil && strings.Contains(err.Error(), "template of q is not valid") {
			continue // refused earlier, by name
		} else if err == nil || !strings.Contains(err.Error(), "looks like a credential") {
			t.Errorf("field %s: %v", f, err)
		}
	}
	// {{value}} takes the name of the source field
	in.Target.Params = map[string]string{"q": "{{value}}"}
	for field, want := range map[string]bool{"api_key": false, "x-api-key": false, "x-key": false, "x.key": false, "my-token": false, "token": false, "session": false, "secret": false, "accesskey": false, "secretkey": false, "privatekey": false, "authtoken": false, "bearertoken": false, "sessiontoken": false, "accesstoken": false, "tokens": false, "secrets": false, "apiKey": false, "request_id": true, "trace_id": true, "key_id": true, "api_key_id": false} {
		in.Source.Field = field
		_, err := in.Expand(Values{Datasource: "tempo", Field: field, Value: u, From: "now-1h", To: "now"})
		if (err == nil) != want {
			t.Errorf("{{value}} of the field %s: err %v, want ok %v", field, err, want)
		}
	}
}

// R179-04: a UUID goes into a link only for a field that reads as an identifier; it is refused everywhere else, so no list of credential names has to be complete.
func TestAUUIDIsAllowedOnlyForFieldsThatReadAsIdentifiers(t *testing.T) {
	const u = "123e4567-e89b-12d3-a456-4266141740ab"
	in := good()
	try := func(field string) error {
		v := Values{Datasource: "tempo", Field: "trace_id", Value: "abc", Row: map[string]string{field: u}, From: "now-1h", To: "now"}
		in.Target.Params = map[string]string{"q": "{{row." + field + "}}"}
		_, err := in.Expand(v)
		return err
	}
	for _, f := range []string{"sid", "jti", "csrf", "xsrf", "nonce", "code", "oauthcode", "otp", "pin", "pat", "userpat", "xauth", "state", "ticket", "handle", "ref", "link", "order", "monkey", "turkey", "value", "k", "", "x", "rid", "cid", "aid", "tid", "lid", "xid", "order_ref", "user_handle", "trace_link"} {
		if err := try(f); err == nil {
			t.Errorf("a UUID in the field %q was put into a link", f)
		}
	}
	// these names pass the template check, so it is the value check that refuses them (a name ending in "id" is not an identifier by that alone)
	for _, f := range []string{"jti", "nonce", "code", "oauthcode", "pat", "userpat", "xauth", "state", "ticket", "handle", "ref", "link", "order", "monkey", "rid", "cid", "xid"} {
		if err := try(f); err == nil || !strings.Contains(err.Error(), "looks like a credential") {
			t.Errorf("%s: %v", f, err)
		}
	}
	for _, f := range []string{"id", "ID", "uuid", "guid", "request_id", "requestId", "trace_id", "traceid", "span_id", "user_id", "userid", "correlation_id", "instance_uuid", "orderGuid", "tenantid", "order_ids"} {
		if err := try(f); err != nil {
			t.Errorf("a UUID in the identifier field %q was refused: %v", f, err)
		}
	}
	// the word "id" alone at the end does not excuse a credential: these stay refused by name
	for _, f := range []string{"token_id", "secret_id", "password_id", "session_id", "cookie_id", "apikey_id"} {
		if err := try(f); err == nil {
			t.Errorf("a UUID in %s was put into a link", f)
		}
	}
}

// R180-04: a UUID is allowed in a field that names an identifier; a name that is a capability (an invitation, a reset or download link, a share, a
// verification) or whose first words are not identifier stems holds single use links and keys, and is refused.
func TestUUIDInACapabilityNamedFieldIsRefused(t *testing.T) {
	const u = "123e4567-e89b-12d3-a456-4266141740ab"
	in := good()
	try := func(field string) error {
		v := Values{Datasource: "tempo", Field: "trace_id", Value: "abc", Row: map[string]string{field: u}, From: "now-1h", To: "now"}
		in.Target.Params = map[string]string{"q": "{{row." + field + "}}"}
		_, err := in.Expand(v)
		return err
	}
	for _, f := range []string{"invite_id", "inviteId", "reset_id", "share_id", "magic_link_id", "download_id", "verification_id", "access_id", "api_key_id", "license_key_id", "confirm_id",
		"recovery_id", "activation_id", "verify_id", "password_reset_id", "reset_request_id", "invite_user_id", "share_order_id"} {
		if err := try(f); err == nil {
			t.Errorf("a UUID in the field %s was put into a link", f)
		}
	}
	for _, f := range []string{"request_id", "trace_id", "user_id", "order_id", "x-request-id", "userUuid", "id", "uuid", "key_id", "parent_span_id", "correlationId"} {
		if err := try(f); err != nil {
			t.Errorf("a UUID in the field %s was refused: %v", f, err)
		}
	}
}
