package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Synthetic, well-known development tokens (the server's --dev mode). Loopback only.
const adminToken = "dev-admin"

// serverProc is the real nebula binary on an ephemeral loopback port with an in-memory store.
type serverProc struct {
	cmd  *exec.Cmd
	Addr string
	Base string
	log  bytes.Buffer
}

func freeAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return l.Addr().String(), nil
}

func startServer(bin, home string, extra ...string) (*serverProc, error) {
	addr, err := freeAddr()
	if err != nil {
		return nil, err
	}
	s := &serverProc{Addr: addr, Base: "http://" + addr}
	// The query cost guard (120 queries per token per minute, 8 concurrent) would turn a load test into a rate-limit test.
	// Lift it for the measurement; the guard itself is covered by its own unit tests.
	cfg := filepath.Join(home, "bench-config.json")
	guard := `{"query":{"guard":{"tenant_per_minute":10000000,"token_per_minute":10000000,"max_concurrent":10000,"tenant_cost_per_minute":10000000,"max_query_cost":10000}}}`
	if err := os.WriteFile(cfg, []byte(guard), 0o600); err != nil {
		return nil, err
	}
	// No --db: the store is in memory, so a run never leaves state behind and never touches a real database.
	s.cmd = exec.Command(bin, "serve", "--dev", "--dev-local-only", "--agent-provider", "fake", "--config", cfg, "--addr", addr, "--home", home, "--extensions", filepath.Join(home, "extensions"))
	s.cmd.Args = append(s.cmd.Args, extra...)
	s.cmd.Stderr = &s.log
	// the fake connector backend listens on loopback; connectors may reach it only when the operator allows it
	s.cmd.Env = append(os.Environ(), "NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.1/32")
	if err := s.cmd.Start(); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		resp, err := http.Get(s.Base + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return s, nil
			}
		}
		if time.Now().After(deadline) {
			s.Stop()
			return nil, fmt.Errorf("server did not become healthy: %s", s.log.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Stop ends only the process this driver started.
func (s *serverProc) Stop() {
	if s.cmd.Process == nil {
		return
	}
	_ = s.cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() { _ = s.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = s.cmd.Process.Kill()
		<-done
	}
}

func (s *serverProc) pid() int { return s.cmd.Process.Pid }

// rssKB reads the resident set size of a process (Linux only; 0 elsewhere).
func rssKB(pid int) int {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "VmRSS:") {
			f := strings.Fields(l)
			if len(f) >= 2 {
				n, _ := strconv.Atoi(f[1])
				return n
			}
		}
	}
	return 0
}

// cpuSeconds is user plus system CPU time of a process (Linux only; 0 elsewhere).
func cpuSeconds(pid int) float64 {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 13 {
		return 0
	}
	u, _ := strconv.ParseFloat(f[11], 64)
	k, _ := strconv.ParseFloat(f[12], 64)
	return (u + k) / 100 // USER_HZ is 100 on every mainstream Linux
}

// Scenario is one measured request shape. Do performs one request and returns an error for a failed one.
type Scenario struct {
	Name string
	Do   func(ctx context.Context, c *http.Client) error
}

func call(ctx context.Context, c *http.Client, method, url, token string, body []byte, wantStatus int) error {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return err
	}
	if resp.StatusCode != wantStatus {
		return fmt.Errorf("%s %s: status %d", method, url, resp.StatusCode)
	}
	return nil
}

func jsonCall(c *http.Client, method, url, token string, in, out any) (int, error) {
	var rd io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, rd)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", fmt.Sprintf("bench-%d", time.Now().UnixNano()))
	resp, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode < 300 {
		_ = json.Unmarshal(b, out)
	}
	return resp.StatusCode, nil
}

// fakePrometheus answers the two query endpoints with a fixed 60-point series, so /v1/query can be measured end to end
// (language layer, datasource lookup, credential read, connector call, frame shaping) without a real data source.
func fakePrometheus() *httptest.Server {
	var pts strings.Builder
	for i := 0; i < 60; i++ {
		if i > 0 {
			pts.WriteByte(',')
		}
		fmt.Fprintf(&pts, "[%d,\"%d\"]", 1735689600+i*15, i%7)
	}
	matrix := `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"job":"api"},"values":[` + pts.String() + `]},{"metric":{"job":"web"},"values":[` + pts.String() + `]}]}}`
	vector := `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"job":"api"},"value":[1735689600,"1"]}]}}`
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/query_range") {
			_, _ = io.WriteString(w, matrix)
			return
		}
		_, _ = io.WriteString(w, vector)
	}))
}

// scenarios prepares synthetic data (a static datasource and one Prometheus datasource backed by the fake) and returns what to measure.
func scenarios(base, fakeURL string) ([]Scenario, error) {
	c := &http.Client{Timeout: 10 * time.Second}
	var ds struct {
		ID string `json:"id"`
	}
	st, err := jsonCall(c, "POST", base+"/v1/datasources", adminToken, map[string]any{"name": "bench-static", "type": "static", "config": map[string]any{}}, &ds)
	if err != nil || st != 201 || ds.ID == "" {
		return nil, fmt.Errorf("create static datasource: status %d err %v", st, err)
	}
	var pds struct {
		ID string `json:"id"`
	}
	// bearer auth on purpose: every query reads the credential from the vault (the data key cache is on that path)
	st, err = jsonCall(c, "POST", base+"/v1/datasources", adminToken, map[string]any{"name": "bench-prom", "type": "prometheus",
		"config": map[string]any{"baseUrl": fakeURL, "authType": "bearer"}, "secrets": map[string]string{"bearerToken": "synthetic-token-0123456789"}}, &pds)
	if err != nil || st != 201 || pds.ID == "" {
		return nil, fmt.Errorf("create prometheus datasource: status %d err %v", st, err)
	}
	queryBody := []byte(`{"query":{"mode":"generate","rows":100}}`)
	rangeBody := []byte(`{"datasource":"` + pds.ID + `","language":"promql","text":"sum(rate(http_requests_total[5m])) by (job)","timeRange":{"from":"2025-01-01T00:00:00Z","to":"2025-01-01T00:15:00Z"},"step":"15s"}`)
	instantBody := []byte(`{"datasource":"` + pds.ID + `","language":"promql","text":"up"}`)
	analyzeBody := []byte(`{"language":"promql","text":"sum(rate(http_requests_total[5m])) by (job)"}`)
	mcpBody := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	out := []Scenario{
		{"healthz", func(ctx context.Context, c *http.Client) error {
			return call(ctx, c, "GET", base+"/healthz", "", nil, 200)
		}},
		{"listExtensions", func(ctx context.Context, c *http.Client) error {
			return call(ctx, c, "GET", base+"/v1/extensions", adminToken, nil, 200)
		}},
		{"queryStatic100Rows", func(ctx context.Context, c *http.Client) error {
			return call(ctx, c, "POST", base+"/v1/datasources/"+ds.ID+"/query", adminToken, queryBody, 200)
		}},
		{"listDatasources", func(ctx context.Context, c *http.Client) error {
			return call(ctx, c, "GET", base+"/v1/datasources", adminToken, nil, 200)
		}},
		{"listDatasourceTypes", func(ctx context.Context, c *http.Client) error {
			return call(ctx, c, "GET", base+"/v1/datasource-types", adminToken, nil, 200)
		}},
		{"queryLangPromQLRange", func(ctx context.Context, c *http.Client) error {
			return call(ctx, c, "POST", base+"/v1/query", adminToken, rangeBody, 200)
		}},
		{"queryLangPromQLInstant", func(ctx context.Context, c *http.Client) error {
			return call(ctx, c, "POST", base+"/v1/query", adminToken, instantBody, 200)
		}},
		{"analyzeQuery", func(ctx context.Context, c *http.Client) error {
			return call(ctx, c, "POST", base+"/v1/query/analyze", adminToken, analyzeBody, 200)
		}},
		{"mcpToolsList", func(ctx context.Context, c *http.Client) error {
			return call(ctx, c, "POST", base+"/mcp", adminToken, mcpBody, 200)
		}},
	}
	// SSE agent stream against the built-in fake model. A session has a token budget, so requests rotate over a large pool (a busy session answers 409).
	var ids []string
	for i := 0; i < 512; i++ {
		var sess struct {
			ID string `json:"id"`
		}
		st, err = jsonCall(c, "POST", base+"/v1/agent/sessions", adminToken, map[string]any{}, &sess)
		if err != nil || st != 201 || sess.ID == "" {
			ids = nil
			break
		}
		ids = append(ids, sess.ID)
	}
	if len(ids) > 0 {
		msg := []byte(`{"text":"benchmark ping"}`)
		var n atomic.Uint64
		out = append(out, Scenario{"agentStream", func(ctx context.Context, c *http.Client) error {
			id := ids[n.Add(1)%uint64(len(ids))]
			return call(ctx, c, "POST", base+"/v1/agent/sessions/"+id+"/messages", adminToken, msg, 200) // body is read to EOF
		}})
	} else {
		out = append(out, Scenario{Name: "agentStream", Do: nil})
	}
	return out, nil
}

// runScenario drives n concurrent clients in a closed loop for d.
func runScenario(sc Scenario, n int, d time.Duration) Stat {
	if sc.Do == nil {
		return Stat{Skipped: "agent gateway is not available in this build"}
	}
	tr := &http.Transport{MaxIdleConnsPerHost: n, MaxConnsPerHost: n, DisableCompression: true}
	defer tr.CloseIdleConnections()
	c := &http.Client{Transport: tr, Timeout: 15 * time.Second}
	// warm up connections and caches so the first requests are not the p99
	for i := 0; i < n; i++ {
		_ = sc.Do(context.Background(), c)
	}
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	var mu sync.Mutex
	var lat []time.Duration
	errs := 0
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var mine []time.Duration
			e := 0
			for ctx.Err() == nil {
				t0 := time.Now()
				err := sc.Do(ctx, c)
				if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
					break // the run ended mid request: not a server error
				}
				mine = append(mine, time.Since(t0))
				if err != nil {
					e++
				}
			}
			mu.Lock()
			lat = append(lat, mine...)
			errs += e
			mu.Unlock()
		}()
	}
	wg.Wait()
	return summarize(lat, errs, time.Since(start))
}

// ServerStats is what the driver can observe about the server process from outside.
type ServerStats struct {
	RSSStartKB int     `json:"rssStartKB"`
	RSSPeakKB  int     `json:"rssPeakKB"`
	RSSEndKB   int     `json:"rssEndKB"`
	CPUSeconds float64 `json:"cpuSeconds"`
	BootMs     float64 `json:"bootMs"`
}

type LoadResult struct {
	Clients   int             `json:"clients"`
	DurationS float64         `json:"durationPerEndpointS"`
	Endpoints map[string]Stat `json:"endpoints"`
	Server    ServerStats     `json:"server"`
}

func runLoad(bin string, clients int, d time.Duration) (*LoadResult, error) {
	home, err := os.MkdirTemp("", "nebula-bench-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(home)
	t0 := time.Now()
	s, err := startServer(bin, home)
	if err != nil {
		return nil, err
	}
	defer s.Stop()
	res := &LoadResult{Clients: clients, DurationS: d.Seconds(), Endpoints: map[string]Stat{}}
	res.Server.BootMs = ms(time.Since(t0))
	res.Server.RSSStartKB = rssKB(s.pid())
	fake := fakePrometheus()
	defer fake.Close()
	scs, err := scenarios(s.Base, fake.URL)
	if err != nil {
		return nil, err
	}
	stop := make(chan struct{})
	peakc := make(chan int, 1)
	go func() {
		peak := 0
		for {
			select {
			case <-stop:
				peakc <- peak
				return
			case <-time.After(50 * time.Millisecond):
				if r := rssKB(s.pid()); r > peak {
					peak = r
				}
			}
		}
	}()
	cpu0 := cpuSeconds(s.pid())
	for _, sc := range scs {
		res.Endpoints[sc.Name] = runScenario(sc, clients, d)
	}
	close(stop)
	res.Server.RSSPeakKB = <-peakc
	res.Server.RSSEndKB = rssKB(s.pid())
	res.Server.CPUSeconds = float64(int((cpuSeconds(s.pid())-cpu0)*100)) / 100
	if res.Server.RSSEndKB > res.Server.RSSPeakKB {
		res.Server.RSSPeakKB = res.Server.RSSEndKB
	}
	return res, nil
}
