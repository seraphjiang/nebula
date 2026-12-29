package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/spec"
)

// The api suite (X38.2): every read endpoint of api/openapi.yaml and the main write endpoints, measured at several fixed
// client counts against the real binary with synthetic data. An endpoint that cannot be exercised with the seeded data
// (it needs a resource this driver does not create, or the server answers something else than success) is listed as
// skipped with the reason, never silently left out.

// ApiEndpoint is one measured operation.
type ApiEndpoint struct {
	Method  string          `json:"method"`
	Path    string          `json:"path"`
	Kind    string          `json:"kind"` // read | write
	Scope   string          `json:"scope"`
	Skipped string          `json:"skipped,omitempty"`
	Runs    map[string]Stat `json:"runs,omitempty"` // by client count
}

type ApiResult struct {
	Clients   []int                  `json:"clients"`
	DurationS float64                `json:"durationPerRunS"`
	Endpoints map[string]ApiEndpoint `json:"endpoints"`
	Measured  int                    `json:"measured"`
	Skipped   int                    `json:"skipped"`
	Server    ServerStats            `json:"server"`
}

// writeBodies are the operations measured as "main write endpoints" with the body they send. A function gives a fresh body per call.
var writeOps = map[string]func(seq *atomic.Uint64, p map[string]string) (path string, body []byte){
	"extStoragePut": func(seq *atomic.Uint64, p map[string]string) (string, []byte) {
		return fmt.Sprintf("/v1/ext-storage/bench.sample/user/k%d", seq.Add(1)%64), []byte(`{"value":{"n":1,"text":"synthetic document"}}`)
	},
	"upsertFlag": func(seq *atomic.Uint64, p map[string]string) (string, []byte) {
		return "/v1/flags/bench-flag", []byte(`{"kind":"boolean","description":"synthetic","default":"on"}`)
	},
	"updateDatasource": func(seq *atomic.Uint64, p map[string]string) (string, []byte) {
		return "/v1/datasources/" + p["ds"], []byte(fmt.Sprintf(`{"name":"bench-static-%d"}`, seq.Add(1)%8))
	},
	"createAgentSession": func(seq *atomic.Uint64, p map[string]string) (string, []byte) {
		return "/v1/agent/sessions", []byte(`{}`)
	},
	"createDatasource": func(seq *atomic.Uint64, p map[string]string) (string, []byte) {
		return "/v1/datasources", []byte(fmt.Sprintf(`{"name":"bench-created-%d","type":"static","config":{}}`, seq.Add(1)))
	},
	"setMyExtensionEnabled": func(seq *atomic.Uint64, p map[string]string) (string, []byte) {
		return "/v1/me/extensions/bench.sample", []byte(`{"enabled":true}`)
	},
}

var writeMethod = map[string]string{"extStoragePut": "PUT", "upsertFlag": "PUT", "updateDatasource": "PATCH", "createAgentSession": "POST", "createDatasource": "POST", "setMyExtensionEnabled": "PUT"}

var tmplParam = regexp.MustCompile(`\{([^}]+)\}`)

// seed creates the synthetic data and returns the values of the path parameters by seed name.
func seed(base string) (map[string]string, error) {
	c := &http.Client{Timeout: 15 * time.Second}
	p := map[string]string{"ext": "bench.sample", "type": "static", "key": "k1"}
	mk := func(method, path string, in any, key string) error {
		var out map[string]any
		st, err := jsonCall(c, method, base+path, adminToken, in, &out)
		if err != nil || st >= 300 {
			return fmt.Errorf("seed %s %s: status %d err %v", method, path, st, err)
		}
		if key != "" {
			p[key], _ = out["id"].(string)
		}
		return nil
	}
	steps := []struct {
		m, path string
		in      any
		key     string
	}{
		{"POST", "/v1/datasources", map[string]any{"name": "bench-static", "type": "static", "config": map[string]any{}}, "ds"},
		{"POST", "/v1/extensions", map[string]any{"id": "bench.sample", "allowUnsigned": true}, ""},
		{"PATCH", "/v1/extensions/bench.sample", map[string]any{"policy": "default-on", "grantPermissions": []string{"kv"}}, ""},
		{"POST", "/v1/agent/sessions", map[string]any{}, "session"},
		{"POST", "/v1/feedback", map[string]any{"category": "idea", "text": "synthetic feedback", "route": "/bench"}, "feedback"},
		{"POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}, "ttlSeconds": 3600, "label": "bench"}, "token"},
		{"PUT", "/v1/ext-storage/bench.sample/user/k1", map[string]any{"value": map[string]any{"n": 1}}, ""},
		{"PUT", "/v1/ext-storage/bench.sample/tenant/k1", map[string]any{"value": map[string]any{"n": 1}}, ""},
		{"PUT", "/v1/flags/bench-flag", map[string]any{"kind": "boolean", "default": "on"}, ""},
	}
	for _, s := range steps {
		if err := mk(s.m, s.path, s.in, s.key); err != nil {
			if s.key == "feedback" || s.key == "token" { // optional features: their endpoints are then listed as skipped
				logf("seed: %v", err)
				continue
			}
			return nil, err
		}
	}
	var vis struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if _, err := jsonCall(c, "GET", base+"/v1/visualizations", adminToken, nil, &vis); err == nil && len(vis.Items) > 0 {
		p["viz"] = vis.Items[0].ID
	}
	return p, nil
}

// paramFor maps (operationId, parameter name) to a seeded value, or "" when the data is not seeded.
func paramFor(opID, name string, p map[string]string) string {
	switch name {
	case "extId":
		return p["ext"]
	case "scope":
		return "user"
	case "key":
		return "k1"
	case "type":
		return p["type"]
	}
	if name == "id" {
		switch {
		case strings.Contains(opID, "Datasource"):
			return p["ds"]
		case strings.Contains(opID, "Extension") || strings.Contains(opID, "extension"):
			return p["ext"]
		case strings.Contains(opID, "AgentSession") || strings.Contains(opID, "AgentRun"):
			return p["session"]
		case strings.HasPrefix(opID, "feedback"):
			return p["feedback"]
		case strings.Contains(opID, "Visualization"):
			return p["viz"]
		}
	}
	return ""
}

func runAPI(bin string, clients []int, d time.Duration) (*ApiResult, error) {
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		return nil, err
	}
	home, err := os.MkdirTemp("", "nebula-bench-api-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(home)
	extDir := filepath.Join(home, "extensions", "sample")
	_ = os.MkdirAll(filepath.Join(extDir, "web"), 0o755)
	_ = os.WriteFile(filepath.Join(extDir, "nebula.json"), []byte(`{"id":"bench.sample","name":"Bench sample","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"permissions":["kv"]}`), 0o644)
	_ = os.WriteFile(filepath.Join(extDir, "web", "index.js"), []byte("export default {activate(){}}"), 0o644)
	s, err := startServer(bin, home, "--auth", "--auth-tenant", "local", "--auth-insecure-cookies", "--allow-unsigned")
	if err != nil {
		return nil, err
	}
	defer s.Stop()
	seeds, err := seed(s.Base)
	if err != nil {
		return nil, err
	}
	res := &ApiResult{Clients: clients, DurationS: d.Seconds(), Endpoints: map[string]ApiEndpoint{}}
	c := &http.Client{Timeout: 15 * time.Second}
	var seq atomic.Uint64
	pidRSS := func() int { return rssKB(s.pid()) }
	res.Server.RSSStartKB = pidRSS()
	cpu0 := cpuSeconds(s.pid())
	for _, op := range sp.Ops {
		_, isWrite := writeOps[op.ID]
		if op.Method != "GET" && !isWrite {
			continue
		}
		ep := ApiEndpoint{Method: op.Method, Path: op.Path, Kind: "read", Scope: op.Scope}
		if isWrite {
			ep.Kind = "write"
		}
		var path string
		var do func() (string, []byte)
		switch {
		case op.Raw:
			ep.Skipped = "file download (not a JSON answer)"
		case op.SSE:
			ep.Skipped = "streaming response (measured by load.agentStream)"
		case op.Public:
			do = func() (string, []byte) { return op.Path, nil }
		case isWrite:
			do = func() (string, []byte) { return writeOps[op.ID](&seq, seeds) }
		default:
			missing := ""
			path = tmplParam.ReplaceAllStringFunc(op.Path, func(m string) string {
				v := paramFor(op.ID, m[1:len(m)-1], seeds)
				if v == "" {
					missing = m
				}
				return v
			})
			if missing != "" {
				ep.Skipped = "needs seeded data for " + missing
			}
			do = func() (string, []byte) { return path, nil }
		}
		if ep.Skipped == "" {
			// probe once; only a success is measured (the status becomes the expectation of the run)
			pth, b := do()
			want, perr := probe(c, op.Method, s.Base+pth, b)
			if perr != nil || want < 200 || want >= 300 {
				ep.Skipped = fmt.Sprintf("probe answered %d %v", want, perr)
			} else {
				ep.Runs = map[string]Stat{}
				method := op.Method
				sc := Scenario{Name: op.ID, Do: func(ctx context.Context, cl *http.Client) error {
					pth, b := do()
					return call(ctx, cl, method, s.Base+pth, adminToken, b, want)
				}}
				for _, n := range clients {
					ep.Runs[itoa(n)] = runScenario(sc, n, d)
				}
			}
		}
		if ep.Skipped != "" {
			res.Skipped++
		} else {
			res.Measured++
		}
		res.Endpoints[op.ID] = ep
	}
	res.Server.RSSEndKB = pidRSS()
	res.Server.RSSPeakKB = res.Server.RSSEndKB
	res.Server.CPUSeconds = float64(int((cpuSeconds(s.pid())-cpu0)*100)) / 100
	return res, nil
}

func probe(c *http.Client, method, url string, body []byte) (int, error) {
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+adminToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}
