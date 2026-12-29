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
