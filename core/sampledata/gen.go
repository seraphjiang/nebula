// Package sampledata generates deterministic OpenTelemetry-style demo data (logs, traces, metrics for a small
// five-service shop) and writes it to datastores through the Sink interface. It is shared by the dev data seeder
// (cmd/nebula-devdata) and the sample data extension API (core/server/sampledata). See docs/SAMPLE-DATA.md.
package sampledata

import (
	"fmt"
	"math"
	"math/rand"
	"sort"
	"time"
)

// Span is one OTel-style span. Logs reference spans by TraceID/SpanID.
type Span struct {
	TraceID, SpanID, ParentID string
	Name, Service, Kind       string // Kind: SERVER, CLIENT, INTERNAL
	Start                     time.Time
	Dur                       time.Duration
	Error                     bool
	Method, Route             string
	HTTPStatus                int
}

// Log is one OTel-style log record.
type Log struct {
	Time             time.Time
	Service, Level   string
	Num              int
	Body             string
	TraceID, SpanID  string
	Host             string
	Route, UserAgent string
	HTTPStatus       int
}

// Metric is one logical metric series. Kind is gauge, counter or histogram.
type Metric struct {
	Name, Kind string
	Infra      bool // host, Kubernetes, runtime and database series (gen_infra.go): Prometheus stores them, ClickHouse does not
	Labels     map[string]string
	TS         []int64   // unix ms, ascending
	Vals       []float64 // gauge/counter value; histogram: unused
	Bounds     []float64 // histogram upper bounds (seconds), without +Inf
	Buckets    [][]float64
	Sum, Count []float64
}

// Dataset is everything the seeder writes.
type Dataset struct {
	Spans   []Span
	Logs    []Log
	Metrics []Metric
	From    time.Time
	To      time.Time
}

var services = []string{"frontend", "checkout", "payment", "inventory", "auth"}

const gridStep = 30 * time.Second

type node struct {
	service, name, kind string
	selfMs              float64
	children            []*node
	failP               float64 // probability that this node fails
}

type gen struct {
	r     *rand.Rand
	d     *Dataset
	trace int
}

func (g *gen) id(n int) string {
	const hex = "0123456789abcdef"
	b := make([]byte, n)
	for i := range b {
		b[i] = hex[g.r.Intn(16)]
	}
	return string(b)
}

// logNormal returns a positive duration in ms with the given median and spread.
func (g *gen) logNormal(median, sigma float64) float64 {
	return median * math.Exp(g.r.NormFloat64()*sigma)
}

func (g *gen) template(route string) (string, *node) {
	switch route {
	case "/products":
		return "GET", &node{service: "frontend", name: "GET /products", kind: "SERVER", selfMs: g.logNormal(4, .4), children: []*node{
			{service: "inventory", name: "inventory.list", kind: "SERVER", selfMs: g.logNormal(6, .5), children: []*node{
				{service: "inventory", name: "SELECT products", kind: "CLIENT", selfMs: g.logNormal(12, .8), failP: .004}}}}}
	case "/login":
		return "POST", &node{service: "frontend", name: "POST /login", kind: "SERVER", selfMs: g.logNormal(3, .4), children: []*node{
			{service: "auth", name: "auth.login", kind: "SERVER", selfMs: g.logNormal(18, .5), failP: .03}}}
	default: // /checkout
		return "POST", &node{service: "frontend", name: "POST /checkout", kind: "SERVER", selfMs: g.logNormal(5, .4), children: []*node{
			{service: "checkout", name: "checkout.place_order", kind: "SERVER", selfMs: g.logNormal(10, .5), children: []*node{
				{service: "auth", name: "auth.verify", kind: "SERVER", selfMs: g.logNormal(5, .4)},
				{service: "inventory", name: "inventory.reserve", kind: "SERVER", selfMs: g.logNormal(9, .6), failP: .01},
				{service: "payment", name: "payment.charge", kind: "SERVER", selfMs: g.logNormal(60, .7), failP: .07, children: []*node{
					{service: "payment", name: "POST payment-gateway", kind: "CLIENT", selfMs: g.logNormal(45, .8), failP: .05}}}}}}}
	}
}

// emit lays the tree out in time (children sequential inside the parent) and returns its duration in ms.
func (g *gen) emit(n *node, traceID, parent string, start time.Time, method, route string) (ms float64, failed bool, spanIdx int) {
	idx := len(g.d.Spans)
	g.d.Spans = append(g.d.Spans, Span{TraceID: traceID, SpanID: g.id(16), ParentID: parent, Name: n.name, Service: n.service, Kind: n.kind, Start: start, Method: method, Route: route})
	sid := g.d.Spans[idx].SpanID
	cursor := n.selfMs / 2
	for _, c := range n.children {
		cs := start.Add(time.Duration(cursor * float64(time.Millisecond)))
		cm, cf, _ := g.emit(c, traceID, sid, cs, method, route)
		cursor += cm
		failed = failed || cf
	}
	cursor += n.selfMs / 2
	own := g.r.Float64() < n.failP
	failed = failed || own
	sp := &g.d.Spans[idx]
	sp.Dur = time.Duration(cursor * float64(time.Millisecond))
	sp.Error = failed
	sp.HTTPStatus = 200
	if failed {
		sp.HTTPStatus = 500
	}
	return cursor, failed, idx
}

var errBodies = map[string]string{
	"payment":   "card authorization failed: gateway timeout",
	"inventory": "stock reservation conflict, retrying",
	"auth":      "invalid credentials for user",
	"checkout":  "order placement failed",
	"frontend":  "upstream request failed",
}

// Generate builds a deterministic dataset covering [now-window, now]. now is truncated to the grid.
func Generate(now time.Time, window time.Duration, traces int, seed int64) *Dataset {
	now = now.UTC().Truncate(gridStep)
	d := &Dataset{From: now.Add(-window), To: now}
	g := &gen{r: rand.New(rand.NewSource(seed)), d: d}
	routes := []string{"/products", "/products", "/products", "/login", "/checkout", "/checkout"}
	for i := 0; i < traces; i++ {
		// Load follows a daily curve: rejection-sample a start time.
		var start time.Time
		for {
			f := g.r.Float64()
			start = d.From.Add(time.Duration(f * float64(window)))
			hour := float64(start.Hour()) + float64(start.Minute())/60
			if g.r.Float64() < 0.55+0.45*math.Sin((hour-9)/24*2*math.Pi) {
				break
			}
		}
		route := routes[g.r.Intn(len(routes))]
		method, tpl := g.template(route)
		first := len(d.Spans)
		tid := g.id(32)
		g.emit(tpl, tid, "", start, method, route)
		g.logsForTrace(first)
	}
	g.backgroundLogs()
	sort.Slice(d.Logs, func(i, j int) bool { return d.Logs[i].Time.Before(d.Logs[j].Time) })
	sort.Slice(d.Spans, func(i, j int) bool { return d.Spans[i].Start.Before(d.Spans[j].Start) })
	d.Metrics = buildMetrics(d, g.r)
	for _, m := range buildInfraMetrics(d, g.r) {
		m.Infra = true
		d.Metrics = append(d.Metrics, m)
	}
	return d
}

func (g *gen) logsForTrace(first int) {
	for i := first; i < len(g.d.Spans); i++ {
		s := g.d.Spans[i]
		if s.Kind == "CLIENT" && !s.Error {
			continue
		}
		host := s.Service + "-" + fmt.Sprint(1+g.r.Intn(3))
		l := Log{Time: s.Start.Add(s.Dur / 2), Service: s.Service, Level: "INFO", Num: 9, TraceID: s.TraceID, SpanID: s.SpanID, Host: host, Route: s.Route, HTTPStatus: s.HTTPStatus}
		switch {
		case s.Error && s.Kind != "SERVER":
			l.Level, l.Num, l.Body = "ERROR", 17, errBodies[s.Service]+" ("+s.Name+")"
		case s.Error:
			l.Level, l.Num, l.Body = "ERROR", 17, errBodies[s.Service]
		case s.Dur > 120*time.Millisecond:
			l.Level, l.Num, l.Body = "WARN", 13, fmt.Sprintf("slow operation %s took %dms", s.Name, s.Dur.Milliseconds())
		case g.r.Float64() < .6:
			l.Body = fmt.Sprintf("handled %s %s in %dms", s.Method, s.Route, s.Dur.Milliseconds())
		default:
			continue
		}
		g.d.Logs = append(g.d.Logs, l)
		if l.Level == "ERROR" && g.r.Float64() < .5 {
			l2 := l
			l2.Time = l.Time.Add(2 * time.Millisecond)
			l2.Level, l2.Num, l2.Body = "DEBUG", 5, "retry budget exhausted for "+s.Name
			g.d.Logs = append(g.d.Logs, l2)
		}
	}
}

func (g *gen) backgroundLogs() {
	msgs := []struct {
		lvl  string
		num  int
		body string
	}{{"INFO", 9, "cache hit ratio 0.93"}, {"INFO", 9, "connection pool: 12 active, 38 idle"}, {"DEBUG", 5, "gc pause 4ms"}, {"WARN", 13, "memory usage above 80% of limit"}, {"INFO", 9, "config reloaded"}}
	for _, svc := range services {
		for t := g.d.From; t.Before(g.d.To); t = t.Add(2 * time.Minute) {
			m := msgs[g.r.Intn(len(msgs))]
			if m.lvl == "WARN" && g.r.Float64() > .3 {
				m = msgs[0]
			}
			g.d.Logs = append(g.d.Logs, Log{Time: t.Add(time.Duration(g.r.Intn(120000)) * time.Millisecond), Service: svc, Level: m.lvl, Num: m.num, Body: m.body, Host: svc + "-" + fmt.Sprint(1+g.r.Intn(3))})
		}
	}
}

var bounds = []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5}

// buildMetrics derives request counters and a duration histogram from the SERVER spans (so metrics, traces and
// logs tell one story) and adds deterministic CPU/memory gauges.
func buildMetrics(d *Dataset, r *rand.Rand) []Metric {
	steps := int(d.To.Sub(d.From)/gridStep) + 1
	ts := make([]int64, steps)
	for i := range ts {
		ts[i] = d.From.Add(time.Duration(i) * gridStep).UnixMilli()
	}
	type ckey struct{ svc, route, method, status string }
	counts := map[ckey][]float64{}
	type hist struct {
		b        [][]float64
		sum, cnt []float64
	}
	hists := map[string]*hist{}
	for _, svc := range services {
		h := &hist{b: make([][]float64, steps), sum: make([]float64, steps), cnt: make([]float64, steps)}
		for i := range h.b {
			h.b[i] = make([]float64, len(bounds)+1)
		}
		hists[svc] = h
	}
	for _, s := range d.Spans {
		if s.Kind != "SERVER" {
			continue
		}
		i := int(s.Start.Sub(d.From)/gridStep) + 1 // the sample after the request carries it
		if i >= steps {
			i = steps - 1
		}
		k := ckey{s.Service, s.Route, s.Method, fmt.Sprint(s.HTTPStatus)}
		if counts[k] == nil {
			counts[k] = make([]float64, steps)
		}
		counts[k][i]++
		h := hists[s.Service]
		sec := s.Dur.Seconds()
		h.sum[i] += sec
		h.cnt[i]++
		bi := len(bounds)
		for j, b := range bounds {
			if sec <= b {
				bi = j
				break
			}
		}
		h.b[i][bi]++ // non-cumulative for now
	}
	cum := func(in []float64) []float64 {
		out := make([]float64, len(in))
		var t float64
		for i, v := range in {
			t += v
			out[i] = t
		}
		return out
	}
	var out []Metric
	keys := make([]ckey, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return fmt.Sprint(keys[i]) < fmt.Sprint(keys[j]) })
	for _, k := range keys {
		out = append(out, Metric{Name: "http_server_requests_total", Kind: "counter", TS: ts, Vals: cum(counts[k]),
			Labels: map[string]string{"service": k.svc, "route": k.route, "method": k.method, "status": k.status}})
	}
	for _, svc := range services {
		h := hists[svc]
		m := Metric{Name: "http_server_request_duration_seconds", Kind: "histogram", Labels: map[string]string{"service": svc}, TS: ts, Bounds: bounds,
			Sum: cum(h.sum), Count: cum(h.cnt), Buckets: make([][]float64, steps)}
		run := make([]float64, len(bounds)+1)
		for i := range ts {
			for j := range run {
				run[j] += h.b[i][j]
			}
			m.Buckets[i] = make([]float64, len(run))
			// cumulative across bounds (le semantics) of the running per-bucket counts
			var acc float64
			for j := range run {
				acc += run[j]
				m.Buckets[i][j] = acc
			}
		}
		out = append(out, m)
		cpu := make([]float64, steps)
		mem := make([]float64, steps)
		phase := r.Float64() * 6
		base := 0.15 + r.Float64()*0.2
		for i := range ts {
			x := float64(i) / float64(steps) * 2 * math.Pi * (d.To.Sub(d.From).Hours() / 24)
			cpu[i] = math.Max(0.01, base+0.12*math.Sin(x+phase)+0.03*r.NormFloat64())
			mem[i] = (180 + 40*math.Sin(x/2+phase) + float64(i)/float64(steps)*30 + 2*r.NormFloat64()) * 1024 * 1024
		}
		out = append(out,
			Metric{Name: "process_cpu_usage", Kind: "gauge", Labels: map[string]string{"service": svc}, TS: ts, Vals: cpu},
			Metric{Name: "process_resident_memory_bytes", Kind: "gauge", Labels: map[string]string{"service": svc}, TS: ts, Vals: mem},
			activeRequests(ts, svc, h.cnt, h.sum),
			Metric{Name: "up", Kind: "gauge", Labels: map[string]string{"service": svc}, TS: ts, Vals: ones(steps)})
	}
	return out
}

func ones(n int) []float64 {
	v := make([]float64, n)
	for i := range v {
		v[i] = 1
	}
	return v
}

// Shift moves every timestamp of the dataset by delta. Keep delta a multiple of the 30 second grid so metric
// samples stay on it. Nothing else changes: ids, values and relations are identical.
func (d *Dataset) Shift(delta time.Duration) {
	d.From, d.To = d.From.Add(delta), d.To.Add(delta)
	for i := range d.Spans {
		d.Spans[i].Start = d.Spans[i].Start.Add(delta)
	}
	for i := range d.Logs {
		d.Logs[i].Time = d.Logs[i].Time.Add(delta)
	}
	for i := range d.Metrics {
		ts := make([]int64, len(d.Metrics[i].TS))
		for j, t := range d.Metrics[i].TS {
			ts[j] = t + delta.Milliseconds()
		}
		d.Metrics[i].TS = ts
	}
}
