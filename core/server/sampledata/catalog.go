package sampledata

import (
	"bytes"
	"net/http"
	"strconv"
	"time"

	"nebula.dev/nebula/core/sampledata"
	"nebula.dev/nebula/core/server/apierr"
)

type datasetInfo struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

type sinkInfo struct {
	Type    string                 `json:"type"`
	Signals []string               `json:"datasets"`
	Options []sampledata.OptionDef `json:"options"`
}

// catalog describes what can be installed: datasets, sizes, modes and the datasource types with their options.
func catalog() map[string]any {
	ds := []datasetInfo{
		{"logs", "Logs", "OpenTelemetry log records of five services, some linked to traces by trace_id and span_id."},
		{"traces", "Traces", "Spans with parent and child relations, errors and slow requests."},
		{"metrics", "Metrics", "Request counters, a duration histogram and CPU and memory gauges derived from the same requests."},
	}
	var sinks []sinkInfo
	for _, k := range sampledata.Kinds() {
		s, err := sampledata.NewSink(k, sampledata.Conn{})
		if err != nil {
			continue
		}
		si := sinkInfo{Type: k, Options: s.Options(), Signals: []string{}}
		for _, g := range s.Signals() {
			si.Signals = append(si.Signals, string(g))
		}
		sinks = append(sinks, si)
	}
	return map[string]any{
		"datasets": ds,
		"presets":  sampledata.Presets,
		"modes": []map[string]string{
			{"id": sampledata.Deterministic, "label": "Deterministic", "description": "A fixed seed: the same documents, ids and values on every install and refresh. Only the timestamps move to now. Use it for demos and tests."},
			{"id": sampledata.Random, "label": "Random", "description": "A new random seed on every install and refresh. The seed is reported, so a run can be replayed."},
		},
		"defaultSeed": sampledata.SampleSeed,
		"sinks":       sinks,
	}
}

type exportResult struct {
	Filename  string `json:"filename"`
	MediaType string `json:"mediaType"`
	Content   string `json:"content"`
	Series    int    `json:"series"`
	Samples   int    `json:"samples"`
	Seed      int64  `json:"seed"`
	Mode      string `json:"mode"`
	Note      string `json:"note"`
}

// exportFile renders the metrics as an OpenMetrics file for a Prometheus without a remote write receiver. Only the
// small preset: the file travels in a JSON answer.
func exportFile(preset, mode, seed string, now time.Time) (any, error) {
	if preset == "" {
		preset = "small"
	}
	if preset != "small" {
		return nil, apierr.New(http.StatusUnprocessableEntity, "export_too_large", "the export is limited to the small preset", "Use preset=small, or enable the remote write receiver and install into the datasource.")
	}
	var sd int64
	if seed != "" {
		v, err := strconv.ParseInt(seed, 10, 64)
		if err != nil || v < 0 {
			return nil, apierr.Validation("seed must be a non negative integer", "")
		}
		sd = v
	}
	sp := sampledata.Spec{Signals: []sampledata.Signal{sampledata.Metrics}, Preset: preset, Mode: mode, Seed: sd, Now: now}
	sp, err := sp.Resolved()
	if err != nil {
		return nil, apierr.Validation(err.Error(), "")
	}
	d, _, err := sp.Build()
	if err != nil {
		return nil, apierr.Validation(err.Error(), "")
	}
	var b bytes.Buffer
	if err := sampledata.WriteOpenMetrics(&b, d.Metrics, "sample_"); err != nil {
		return nil, err
	}
	series := sampledata.PromSeriesOf(d.Metrics, sampledata.PromJob, "sample_")
	n := 0
	for _, s := range series {
		n += len(s.Samples)
	}
	return exportResult{Filename: "nebula-sample-metrics.om", MediaType: "application/openmetrics-text", Content: b.String(), Series: len(series), Samples: n, Seed: sp.Seed, Mode: sp.Mode,
		Note: "Backfill with: promtool tsdb create-blocks-from openmetrics nebula-sample-metrics.om <data dir>, then restart or reload Prometheus."}, nil
}
