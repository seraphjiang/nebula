package sampledata

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

// Preset is a size of the generated data set.
type Preset struct {
	ID          string        `json:"id"`
	Label       string        `json:"label"`
	Window      time.Duration `json:"-"`
	WindowHours int           `json:"windowHours"`
	Traces      int           `json:"traces"`
}

// Presets are the selectable sizes. The generator is deterministic for a preset and a start time.
var Presets = []Preset{
	{ID: "small", Label: "Small (3 hours, about 300 traces)", Window: 3 * time.Hour, WindowHours: 3, Traces: 300},
	{ID: "medium", Label: "Medium (24 hours, about 3000 traces)", Window: 24 * time.Hour, WindowHours: 24, Traces: 3000},
}

// SampleSeed is the seed of deterministic installs (the dev seeder uses the same).
const SampleSeed = 42

// Modes of the generator.
const (
	Deterministic = "deterministic" // fixed seed: the same documents, ids and values on every run
	Random        = "random"        // a new random seed per install or refresh, reported so it can be replayed
)

// anchor is the fixed end of the window the generator builds before the data is shifted to now. Generating at a
// fixed anchor and shifting is what makes two runs identical apart from the time base.
var anchor = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// PresetByID finds a preset.
func PresetByID(id string) (Preset, bool) {
	for _, p := range Presets {
		if p.ID == id {
			return p, true
		}
	}
	return Preset{}, false
}

// Spec says what to install.
type Spec struct {
	Signals []Signal
	Options map[string]string
	Preset  string
	// Mode is Deterministic (default) or Random. Seed pins the seed: in deterministic mode it replaces the fixed
	// default, in random mode it replays an earlier run. Zero means: default seed (deterministic) or a fresh one
	// (random).
	Mode string
	Seed int64
	// Now is the end of the time window; the data is relative to it. Refresh with a later Now moves the window.
	Now time.Time
}

// Resolved fills in the mode and the seed, drawing a fresh seed in random mode. Call it once and keep the result,
// so the seed that is reported is the seed that was used.
func (sp Spec) Resolved() (Spec, error) {
	switch sp.Mode {
	case "":
		sp.Mode = Deterministic
	case Deterministic, Random:
	default:
		return sp, fmt.Errorf("unknown mode %q (use deterministic or random)", sp.Mode)
	}
	if sp.Seed < 0 {
		return sp, errors.New("seed must not be negative")
	}
	if sp.Seed == 0 {
		if sp.Mode == Random {
			var b [8]byte
			if _, err := rand.Read(b[:]); err != nil {
				return sp, err
			}
			sp.Seed = int64(binary.BigEndian.Uint64(b[:]) >> 11) // 53 bits: exact as a JSON number in a browser
			if sp.Seed == 0 {
				sp.Seed = 1
			}
		} else {
			sp.Seed = SampleSeed
		}
	}
	if sp.Now.IsZero() {
		sp.Now = time.Now()
	}
	return sp, nil
}

// Build generates the dataset of a spec: at the fixed anchor with the resolved seed, then shifted so that the
// window ends at Now (rounded down to the 30 second grid). The same preset and seed always give the same records.
func (sp Spec) Build() (*Dataset, Preset, error) {
	p, ok := PresetByID(sp.Preset)
	if !ok {
		return nil, p, fmt.Errorf("unknown size preset %q (use small or medium)", sp.Preset)
	}
	r, err := sp.Resolved()
	if err != nil {
		return nil, p, err
	}
	d := Generate(anchor, p.Window, p.Traces, r.Seed)
	d.Shift(r.Now.UTC().Truncate(gridStep).Sub(anchor))
	return d, p, nil
}

// PlannedTarget is one target of a plan.
type PlannedTarget struct {
	Target
	State  State  `json:"state"`  // absent, ours, foreign
	Action string `json:"action"` // create, replace, refuse
	Rows   int64  `json:"rows"`   // rows the install writes (series for series targets)
	Note   string `json:"note,omitempty"`
}

// Plan is what an install would do.
type Plan struct {
	Kind     string          `json:"kind"`
	Mode     string          `json:"mode"`
	Seed     int64           `json:"seed"`
	Preset   string          `json:"preset"`
	From     time.Time       `json:"from"`
	To       time.Time       `json:"to"`
	Targets  []PlannedTarget `json:"targets"`
	Warnings []string        `json:"warnings,omitempty"`
	// Blocked is true when any target would be refused or the store cannot take the data.
	Blocked bool `json:"blocked"`
}

// Prober is implemented by sinks that can tell in advance whether the store accepts writes at all.
type Prober interface {
	Probe(ctx context.Context) error
}

// Effective drops the signals the sink cannot store and reports them.
func Effective(s Sink, want []Signal) (use []Signal, skipped []Signal) {
	can := map[Signal]bool{}
	for _, g := range s.Signals() {
		can[g] = true
	}
	for _, g := range AllSignals { // keep install order
		for _, w := range want {
			if w == g {
				if can[g] {
					use = append(use, g)
				} else {
					skipped = append(skipped, g)
				}
			}
		}
	}
	return
}

// BuildPlan inspects the store and says what Install would do. It writes nothing.
func BuildPlan(ctx context.Context, s Sink, sp Spec) (*Plan, error) {
	sp, err := sp.Resolved()
	if err != nil {
		return nil, err
	}
	d, p, err := sp.Build()
	if err != nil {
		return nil, err
	}
	use, skipped := Effective(s, sp.Signals)
	if len(use) == 0 {
		return nil, fmt.Errorf("none of the selected datasets can be stored in %s (it stores: %v)", s.Kind(), s.Signals())
	}
	ts, err := s.Targets(use, sp.Options)
	if err != nil {
		return nil, err
	}
	pl := &Plan{Kind: s.Kind(), Mode: sp.Mode, Seed: sp.Seed, Preset: p.ID, From: d.From, To: d.To}
	for _, g := range skipped {
		pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s cannot be stored in %s and is skipped", g, s.Kind()))
	}
	for _, t := range ts {
		pt := PlannedTarget{Target: t, Rows: RowsFor(d, s.Kind(), t)}
		st, err := s.Inspect(ctx, t)
		if err != nil {
			return nil, fmt.Errorf("inspect %s: %w", t.Name, err)
		}
		pt.State = st
		switch st {
		case Absent:
			pt.Action = "create"
		case Ours:
			pt.Action, pt.Note = "replace", "existing sample data is replaced and its timestamps move to now"
		default:
			pt.Action, pt.Note = "refuse", "exists and is not sample data; Nebula will not touch it"
			pl.Blocked = true
		}
		pl.Targets = append(pl.Targets, pt)
	}
	if pr, ok := s.(Prober); ok {
		if err := pr.Probe(ctx); err != nil {
			pl.Blocked = true
			pl.Warnings = append(pl.Warnings, err.Error())
		}
	}
	return pl, nil
}

// RowsFor counts what an install writes into t.
func RowsFor(d *Dataset, kind string, t Target) int64 {
	switch t.Signal {
	case Logs:
		return int64(len(d.Logs))
	case Traces:
		return int64(len(d.Spans))
	}
	if kind == "prometheus" {
		return int64(len(PromSeriesOf(d.Metrics, PromJob, "")))
	}
	var n int64
	for _, m := range d.Metrics {
		if m.Infra {
			continue // only Prometheus stores the infrastructure sets
		}
		pts := int64((len(m.TS) + MetricStep - 1) / MetricStep)
		if kind == "clickhouse" {
			tb, _ := CHMetricRows(Metric{Kind: m.Kind})
			if "otel_metrics_"+t.Part != tb {
				continue
			}
		}
		n += pts
	}
	return n
}

// Progress is reported while Run works.
type Progress struct {
	Stage  string `json:"stage"` // prepare, write, done
	Target string `json:"target,omitempty"`
	Done   int64  `json:"done"`
	Total  int64  `json:"total"`
}

// Result of a run.
type Result struct {
	Mode    string          `json:"mode"`
	Seed    int64           `json:"seed"`
	Targets []PlannedTarget `json:"targets"`
	From    time.Time       `json:"from"`
	To      time.Time       `json:"to"`
	Rows    int64           `json:"rows"`
}

const chunk = 2000

// Run prepares and fills every target of the spec. A target that exists and is not sample data aborts the run
// before anything is written. It is idempotent: sample targets that already exist are reset and refilled.
func Run(ctx context.Context, s Sink, sp Spec, on func(Progress)) (*Result, error) {
	if on == nil {
		on = func(Progress) {}
	}
	sp, err := sp.Resolved()
	if err != nil {
		return nil, err
	}
	d, _, err := sp.Build()
	if err != nil {
		return nil, err
	}
	use, _ := Effective(s, sp.Signals)
	if len(use) == 0 {
		return nil, errors.New("nothing to install: no selected dataset can be stored in this datastore")
	}
	ts, err := s.Targets(use, sp.Options)
	if err != nil {
		return nil, err
	}
	// Refuse first, create nothing when any target collides.
	for _, t := range ts {
		st, err := s.Inspect(ctx, t)
		if err != nil {
			return nil, fmt.Errorf("inspect %s: %w", t.Name, err)
		}
		if st == Foreign {
			return nil, fmt.Errorf("%w: %s", ErrCollision, t.Name)
		}
	}
	res := &Result{From: d.From, To: d.To, Mode: sp.Mode, Seed: sp.Seed}
	var total int64
	for _, t := range ts {
		pt := PlannedTarget{Target: t, Rows: RowsFor(d, s.Kind(), t)}
		res.Targets = append(res.Targets, pt)
		total += pt.Rows
	}
	var done int64
	for i, t := range ts {
		on(Progress{Stage: "prepare", Target: t.Name, Done: done, Total: total})
		if err := s.Prepare(ctx, t); err != nil {
			return res, fmt.Errorf("prepare %s: %w", t.Name, err)
		}
		write := func(b Batch, n int64) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := s.Write(ctx, t, b); err != nil {
				return fmt.Errorf("write %s: %w", t.Name, err)
			}
			done += n
			on(Progress{Stage: "write", Target: t.Name, Done: done, Total: total})
			return nil
		}
		switch t.Signal {
		case Logs:
			for off := 0; off < len(d.Logs); off += chunk {
				e := min(off+chunk, len(d.Logs))
				if err := write(Batch{Logs: d.Logs[off:e], LogOffset: off}, int64(e-off)); err != nil {
					return res, err
				}
			}
		case Traces:
			for off := 0; off < len(d.Spans); off += chunk {
				e := min(off+chunk, len(d.Spans))
				if err := write(Batch{Spans: d.Spans[off:e]}, int64(e-off)); err != nil {
					return res, err
				}
			}
		case Metrics:
			per := res.Targets[i].Rows
			const series = 8
			for off := 0; off < len(d.Metrics); off += series {
				e := min(off+series, len(d.Metrics))
				// the progress share of a slice is its share of the series
				share := per * int64(e-off) / int64(len(d.Metrics))
				if err := write(Batch{Metrics: d.Metrics[off:e], MetricOffset: off}, share); err != nil {
					return res, err
				}
			}
		}
		res.Rows += res.Targets[i].Rows
		done = sumRows(res.Targets[:i+1])
	}
	on(Progress{Stage: "done", Done: total, Total: total})
	return res, nil
}

func sumRows(ts []PlannedTarget) (n int64) {
	for _, t := range ts {
		n += t.Rows
	}
	return
}

// RemoveTargets deletes exactly ts, each only when it still carries the marker. It continues after a failure and
// returns every error joined, so one problem does not strand the rest.
func RemoveTargets(ctx context.Context, s Sink, ts []Target) error {
	var errs []error
	for _, t := range ts {
		if err := s.Remove(ctx, t); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", t.Name, err))
		}
	}
	return errors.Join(errs...)
}
