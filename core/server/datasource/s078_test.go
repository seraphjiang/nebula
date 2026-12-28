package datasource_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/datasource"
)

// S-078: connector error text is redacted on every path where Service returns or logs it: query (language and native), test
// connection, health probe, the audit rows and the log. The table holds real world driver error shapes.

type errConn struct {
	langFake
	msg   atomic.Pointer[string]
	asAPI atomic.Bool // R63-01: the built in clickhouse and cloudwatch connectors build an apierr from upstream text
}

func (c *errConn) err() error {
	if c.asAPI.Load() {
		m := *c.msg.Load()
		e := apierr.New(502, "datasource_error", m, "upstream said: "+m)
		e.Details = []apierr.Detail{{Path: "upstream", Issue: m}}
		return e
	}
	return errors.New(*c.msg.Load())
}
func (c *errConn) Query(context.Context, connector.Instance, connector.Request) ([]connector.Frame, error) {
	return nil, c.err()
}
func (c *errConn) Test(context.Context, connector.Instance) error { return c.err() }

var driverErrors = []struct {
	name, msg string
	secrets   []string // must not appear anywhere
	keep      string   // useful text that must survive
}{
	{"postgres url", `pq: password authentication failed for user "app" (postgres://app:hunter2hunter2@db.internal:5432/prod?sslmode=disable)`, []string{"hunter2hunter2"}, "password authentication failed"},
	{"postgres dsn key value", `failed to connect: host=db.internal port=5432 user=app password=hunter2hunter2 dbname=prod sslmode=disable`, []string{"hunter2hunter2"}, "failed to connect"},
	{"clickhouse url", `Code: 516. DB::Exception: app: Authentication failed: password is incorrect (clickhouse://app:s3cr3tpassw@ch.internal:9000/default)`, []string{"s3cr3tpassw"}, "DB::Exception"},
	{"clickhouse http password parameter", `Code: 516. DB::Exception: Authentication failed. GET http://ch.internal:8123/?user=app&password=s3cr3tpassw&query=select`, []string{"s3cr3tpassw"}, "Authentication failed"},
	{"mysql dsn", `Error 1045: Access denied; dsn app:s3cr3tpassw@tcp(db.internal:3306)/prod`, []string{"s3cr3tpassw"}, "Access denied"},
	{"http url with userinfo", `Get "https://user:p4ssw0rd-long@search.example:9200/_plugins/_ppl": EOF`, []string{"p4ssw0rd-long"}, "EOF"},
	{"authorization echoed by a proxy", `proxy error 407: request headers: Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijklmnop`, []string{"eyJhbGciOiJIUzI1NiJ9", "abcdefghijklmnop"}, "proxy error 407"},
	{"basic authorization echoed", `upstream rejected Authorization: Basic dXNlcjpwYXNzd29yZDEyMw== for the request`, []string{"dXNlcjpwYXNzd29yZDEyMw"}, "upstream rejected"},
	{"aws signature error", `SignatureDoesNotMatch: The request signature we calculated does not match. AWSAccessKeyId=AKIAIOSFODNN7EXAMPLE Signature=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY`, []string{"AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}, "SignatureDoesNotMatch"},
	{"aws presigned url", `403 for https://search.example.test/x?X-Amz-Credential=AKIAIOSFODNN7EXAMPLE%2F20260101%2Fus-east-1%2Fes%2Faws4_request&X-Amz-Signature=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef`, []string{"AKIAIOSFODNN7EXAMPLE", "0123456789abcdef0123456789abcdef"}, "403 for"},
	{"api key in query string", `request to http://x.internal/api?api_key=abcd1234efgh5678&q=1 failed: connection reset`, []string{"abcd1234efgh5678"}, "connection reset"},
	{"vendor token", `datadog: 403 Forbidden, key ghp_abcdefghijklmnopqrstuvwxyz0123456789 is not valid`, []string{"ghp_abcdefghijklmnopqrstuvwxyz0123456789"}, "403 Forbidden"},
}

func TestBackendErrorTextIsRedactedOnEveryServicePath(t *testing.T) {
	for _, asAPI := range []bool{false, true} {
		name := "plain error"
		if asAPI {
			name = "apierr built from upstream text"
		}
		t.Run(name, func(t *testing.T) { backendErrorTable(t, asAPI) })
	}
}

func backendErrorTable(t *testing.T, asAPI bool) {
	var ec *errConn
	e := newEnv(t, func(c *datasource.Config) {
		ec = &errConn{langFake: langFake{typ: "errtype", langs: []string{"sql"}, caps: []string{"logs"}}}
		c.Registry.Register(ec)
		c.Health = func() datasource.HealthSettings { return datasource.HealthSettings{} }
	})
	ec.asAPI.Store(asAPI)
	r := mk(e, "admin-a", "errtype", "bad", nil)
	e.want(r, 201, "")
	id := r.JSON["id"].(string)
	for _, c := range driverErrors {
		t.Run(c.name, func(t *testing.T) {
			msg := c.msg
			ec.msg.Store(&msg)
			e.logs.Reset()
			outputs := map[string]resp{
				"language query": e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "sql", "text": "select 1"}),
				"native query":   e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{}}),
				"test":           e.do("POST", "/v1/datasources/"+id+"/test", "admin-a", nil),
			}
			for path, resp := range outputs {
				for _, s := range c.secrets {
					if strings.Contains(string(resp.Raw), s) {
						t.Fatalf("%s returns %q: %s", path, s, resp.Raw)
					}
				}
			}
			for path, resp := range outputs {
				if path == "test" {
					if resp.Status != 200 || resp.JSON["ok"] != false {
						t.Fatalf("test: %d %s", resp.Status, resp.Raw)
					}
				} else if resp.Status != 502 || resp.JSON["code"] != "datasource_error" {
					t.Fatalf("%s: the status or code changed: %d %s", path, resp.Status, resp.Raw)
				}
				if !strings.Contains(string(resp.Raw), c.keep) {
					t.Fatalf("%s: the useful text %q is gone: %s", path, c.keep, resp.Raw)
				}
			}
			// the log and the audit rows
			e.aud.mu.Lock()
			var auditText strings.Builder
			for _, ev := range e.aud.ev {
				auditText.WriteString(ev.Error + "|" + ev.Query + "|")
			}
			e.aud.mu.Unlock()
			for _, s := range c.secrets {
				if strings.Contains(e.logs.String(), s) {
					t.Fatalf("the server log holds %q: %s", s, e.logs.String())
				}
				if strings.Contains(auditText.String(), s) {
					t.Fatalf("an audit row holds %q: %s", s, auditText.String())
				}
			}
		})
	}
}

func TestHealthProbeRedactsBackendErrors(t *testing.T) {
	for _, asAPI := range []bool{false, true} {
		var ec *errConn
		e := newEnv(t, func(c *datasource.Config) {
			ec = &errConn{langFake: langFake{typ: "errtype", langs: []string{"sql"}, caps: []string{"logs"}}}
			c.Registry.Register(ec)
			c.HealthTick = 5 * time.Millisecond
			c.Health = func() datasource.HealthSettings {
				return datasource.HealthSettings{Interval: time.Hour, Concurrency: 2, PerTenant: 2}
			}
		})
		ec.asAPI.Store(asAPI)
		msg := `pq: password authentication failed (postgres://app:hunter2hunter2@db.internal:5432/prod) host=db.internal password=hunter2hunter2`
		ec.msg.Store(&msg)
		e.want(mk(e, "admin-a", "errtype", "bad", nil), 201, "")
		var message string
		eventually(t, "the failed probe shows up", func() bool {
			h := e.do("GET", "/v1/datasources/health", "admin-a", nil)
			if strings.Contains(string(h.Raw), "hunter2hunter2") {
				t.Fatalf("apierr=%v: health returns the password: %s", asAPI, h.Raw)
			}
			for _, it := range h.JSON["items"].([]any) {
				if m, _ := it.(map[string]any)["message"].(string); m != "" && it.(map[string]any)["status"] == "error" {
					message = m
					return true
				}
			}
			return false
		})
		// the administrator still gets the useful text, with the credentials removed
		if !strings.Contains(message, "password authentication failed") || strings.Contains(message, "hunter2") {
			t.Fatalf("apierr=%v: admin message %q", asAPI, message)
		}
		if strings.Contains(e.logs.String(), "hunter2hunter2") {
			t.Fatalf("log: %s", e.logs.String())
		}
	}
}
