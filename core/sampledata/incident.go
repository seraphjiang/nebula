package sampledata

import (
	"math"
	"math/rand"
	"sort"
	"time"
)

// IncidentKey is the answer key of the on-call drill incident: which service went bad, when, and the words a
// correct diagnosis should contain.
type IncidentKey struct {
	Service      string
	FirstBad     time.Time
	CauseWords   []string
	AlertFiredAt time.Time
	// Decoys lists the red herrings of a noisy incident (IncidentOptions.Noise), empty otherwise. They are not scored: the answer
	// key above is the same with and without them. Words are what a diagnosis that fell for the decoy would mention.
	Decoys []Decoy
}

// Decoy is one believable but irrelevant event of a noisy incident.
type Decoy struct {
	Kind    string // unrelated_deploy, harmless_blip, steady_warn, late_config_change
	Service string
	At      time.Time // the first line of the decoy; for the steady warn, the first line of the window
	Until   time.Time // the last line (equal to At for a single line)
	Text    string
	Words   []string
}

// IncidentOptions changes what GenerateIncidentOpts adds around the incident. The zero value is the plain incident of drill runs 1 to 3.
type IncidentOptions struct {
	// Noise adds the decoys of the second drill: an unrelated deploy before the incident, a harmless blip on another service, a steady
	// background of WARN lines and a config change right after the first bad minute. The key (service, first bad minute, cause) is unchanged.
	Noise bool
}

const (
	incidentWindow   = 2 * time.Hour
	incidentTraces   = 3000
	incidentFirstBad = 25 * time.Minute // before the end of the dataset
	incidentAlert    = 10 * time.Minute
)

// GenerateIncident builds a deterministic dataset covering [now-2h, now] (now truncated to the grid) in which the
// payment service starts failing and slowing down 25 minutes before the end, right after a deploy, and checkout
// failures follow. Key times are computed from the truncated now, which is the returned Dataset.To.
func GenerateIncident(now time.Time, seed int64) (*Dataset, IncidentKey) {
	return GenerateIncidentOpts(now, seed, IncidentOptions{})
}

// GenerateIncidentOpts is GenerateIncident with options. With the zero options the data is byte for byte what GenerateIncident always made.
// The decoys come from their own random stream and are added after the base data, so the base events keep their values and the key is the same.
func GenerateIncidentOpts(now time.Time, seed int64, opt IncidentOptions) (*Dataset, IncidentKey) {
	now = now.UTC().Truncate(gridStep)
	d := &Dataset{From: now.Add(-incidentWindow), To: now}
	key := IncidentKey{
		Service:      "payment",
		FirstBad:     now.Add(-incidentFirstBad),
		CauseWords:   []string{"deploy", "release", "rollout", "version", "v2.14"}, // never the service name: an answer that never finds the deploy must not pass,
		AlertFiredAt: now.Add(-incidentAlert),
	}
	g := &gen{r: rand.New(rand.NewSource(seed)), d: d}
	routes := []string{"/products", "/products", "/products", "/login", "/checkout", "/checkout"}
	for i := 0; i < incidentTraces; i++ {
		var start time.Time
		for {
			f := g.r.Float64()
			start = d.From.Add(time.Duration(f * float64(incidentWindow)))
			hour := float64(start.Hour()) + float64(start.Minute())/60
			if g.r.Float64() < 0.55+0.45*math.Sin((hour-9)/24*2*math.Pi) {
				break
			}
		}
		route := routes[g.r.Intn(len(routes))]
		method, tpl := g.template(route)
		incidentTune(tpl, !start.Before(key.FirstBad))
		first := len(d.Spans)
		g.emit(tpl, g.id(32), "", start, method, route)
		g.logsForTrace(first)
	}
	g.backgroundLogs()
	d.Logs = append(d.Logs, Log{Time: key.FirstBad, Service: "payment", Level: "INFO", Num: 9, Host: "payment-1",
		Body: "deployed payment v2.14.0: gateway client timeout lowered, connection pool resized"})
	if opt.Noise {
		key.Decoys = addDecoys(d, key, seed)
	}
	sort.SliceStable(d.Logs, func(i, j int) bool { return d.Logs[i].Time.Before(d.Logs[j].Time) })
	sort.SliceStable(d.Spans, func(i, j int) bool { return d.Spans[i].Start.Before(d.Spans[j].Start) })
	d.Metrics = buildMetrics(d, g.r)
	for _, m := range buildInfraMetrics(d, g.r) {
		m.Infra = true
		d.Metrics = append(d.Metrics, m)
	}
	return d, key
}

// incidentTune overrides the failure model of a trace tree. Before the incident payment is healthy and the other
// background failures that would reach checkout are off, so every failing checkout trace has a failing payment
// span. After it, payment fails 60% of the time and is 6x slower.
func incidentTune(n *node, bad bool) {
	switch {
	case n.service == "payment" && bad:
		n.failP = 0.6
		n.selfMs *= 6
	case n.service == "payment":
		n.failP = 0.004
	case n.name == "inventory.reserve":
		n.failP = 0
	}
	for _, c := range n.children {
		incidentTune(c, bad)
	}
}

// Decoy offsets, relative to the first bad minute. They are part of the drill's contract (docs/DRILL.md) and tested.
const (
	decoyDeployBefore = 40 * time.Minute // an unrelated deploy, no errors after it
	decoyBlipBefore   = 90 * time.Minute // a harmless blip, recovered long before the incident
	decoyBlipLength   = 3 * time.Minute
	decoyConfigAfter  = 5 * time.Minute // a config change on checkout: a symptom of the incident, not its cause
	decoyWarnEvery    = 3 * time.Minute
)

// addDecoys appends the red herrings and returns their description for the key. Everything is a log line (the incident's cause is found in
// the traces and the deploy line; a decoy never touches a span or a metric, so the failure numbers stay what they are). The random stream is
// private to the decoys: it never advances the stream of the incident.
func addDecoys(d *Dataset, key IncidentKey, seed int64) []Decoy {
	r := rand.New(rand.NewSource(seed ^ 0x6e6f697365)) // "noise"
	host := func(svc string) string { return svc + "-" + string(rune('1'+r.Intn(3))) }
	var out []Decoy

	// (a) an unrelated deploy 40 minutes before the incident: its service shows no errors afterwards
	at := key.FirstBad.Add(-decoyDeployBefore)
	text := "deployed search v3.2.1: query planner cache warmed, index refresh interval unchanged"
	d.Logs = append(d.Logs, Log{Time: at, Service: "search", Level: "INFO", Num: 9, Host: host("search"), Body: text})
	out = append(out, Decoy{Kind: "unrelated_deploy", Service: "search", At: at, Until: at, Text: text, Words: []string{"search", "v3.2.1"}})

	// (b) inventory timeouts for three minutes, ninety minutes before the incident, then a recovery line
	start := key.FirstBad.Add(-decoyBlipBefore)
	end := start.Add(decoyBlipLength)
	for t := start; t.Before(end); t = t.Add(30 * time.Second) {
		d.Logs = append(d.Logs, Log{Time: t.Add(time.Duration(r.Intn(5000)) * time.Millisecond), Service: "inventory", Level: "ERROR", Num: 17, Host: host("inventory"),
			Body: "reserve stock timed out after 2000ms: warehouse-db replica lagging"})
	}
	rec := "reserve stock recovered: warehouse-db replica caught up"
	d.Logs = append(d.Logs, Log{Time: end, Service: "inventory", Level: "INFO", Num: 9, Host: host("inventory"), Body: rec})
	out = append(out, Decoy{Kind: "harmless_blip", Service: "inventory", At: start, Until: end, Text: "reserve stock timed out after 2000ms: warehouse-db replica lagging", Words: []string{"inventory", "warehouse"}})

	// (c) a steady background of WARN lines from auth, the same all window long, before and after the incident alike
	warn := "token cache miss ratio 0.18 above the 0.10 advisory level"
	first := d.From.Add(time.Minute)
	last := first
	for t := first; t.Before(d.To); t = t.Add(decoyWarnEvery) {
		d.Logs = append(d.Logs, Log{Time: t.Add(time.Duration(r.Intn(20000)) * time.Millisecond), Service: "auth", Level: "WARN", Num: 13, Host: host("auth"), Body: warn})
		last = t
	}
	out = append(out, Decoy{Kind: "steady_warn", Service: "auth", At: first, Until: last, Text: warn, Words: []string{"auth", "token cache"}})

	// (d) a config change on checkout five minutes after the first bad minute: checkout reacting to the failing payment, not the cause
	at = key.FirstBad.Add(decoyConfigAfter)
	text = "config change: checkout payment_retry_budget raised from 3 to 5 (applied by on-call tooling)"
	d.Logs = append(d.Logs, Log{Time: at, Service: "checkout", Level: "INFO", Num: 9, Host: host("checkout"), Body: text})
	out = append(out, Decoy{Kind: "late_config_change", Service: "checkout", At: at, Until: at, Text: text, Words: []string{"config change", "retry_budget"}})
	return out
}
