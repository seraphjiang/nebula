package main

import (
	"math"
	"sort"
	"time"
)

// Stat summarises one scenario. Latencies are milliseconds.
type Stat struct {
	Requests  int     `json:"requests"`
	Errors    int     `json:"errors"`
	ErrorRate float64 `json:"errorRate"`
	RPS       float64 `json:"rps"`
	P50Ms     float64 `json:"p50Ms"`
	P95Ms     float64 `json:"p95Ms"`
	P99Ms     float64 `json:"p99Ms"`
	MaxMs     float64 `json:"maxMs"`
	Skipped   string  `json:"skipped,omitempty"`
}

// percentile uses the nearest-rank method on a sorted slice. p is in (0,100].
func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p / 100 * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

func ms(d time.Duration) float64 { return math.Round(float64(d)/float64(time.Millisecond)*1000) / 1000 }

// summarize turns raw latencies (successes and failures both count as requests) into a Stat.
func summarize(lat []time.Duration, errs int, elapsed time.Duration) Stat {
	s := append([]time.Duration(nil), lat...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	st := Stat{Requests: len(lat), Errors: errs}
	if len(lat) > 0 {
		st.ErrorRate = math.Round(float64(errs)/float64(len(lat))*1e6) / 1e6
		st.P50Ms, st.P95Ms, st.P99Ms, st.MaxMs = ms(percentile(s, 50)), ms(percentile(s, 95)), ms(percentile(s, 99)), ms(s[len(s)-1])
	}
	if elapsed > 0 {
		st.RPS = math.Round(float64(len(lat))/elapsed.Seconds()*10) / 10
	}
	return st
}
