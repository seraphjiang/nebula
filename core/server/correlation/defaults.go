package correlation

import (
	"fmt"
	"sort"
)

// G8.2: the links Explorer and Trace used to hard-code are now records. These are the defaults every workspace has: a trace id opens the trace, a
// service name opens the logs of that service over the time window the row carries. They are ordinary records (the same validation, the same
// Expand, so the same credential check); a workspace record with the same name replaces one, and the defaults are never stored, never listed by
// GET /v1/correlations and never counted against the workspace's limit.
var (
	defaultTraceFields   = []string{"trace_id", "traceId", "TraceId", "traceid", "trace.id"}
	defaultServiceFields = []string{"service", "service.name", "service_name", "ServiceName", "serviceName"}
)

// Defaults returns the default records, sorted by name.
func Defaults() []Record {
	var out []Record
	for i, f := range defaultTraceFields {
		out = append(out, Record{Name: fmt.Sprintf("default-trace-%d", i+1), Input: Input{
			Title:  "Open trace",
			Source: Source{Field: f, Match: Match{Type: "any"}},
			Target: Target{Page: "/traces", Params: map[string]string{"trace": "{{value}}", "ds": "{{datasource}}"}},
		}})
	}
	for i, f := range defaultServiceFields {
		out = append(out, Record{Name: fmt.Sprintf("default-logs-%d", i+1), Input: Input{
			Title:  "Logs for this service",
			Source: Source{Field: f, Match: Match{Type: "any"}},
			Target: Target{Page: "/explorer", Params: map[string]string{"q": `service:"{{value|q}}"`, "from": "{{from}}", "to": "{{to}}", "ds": "{{datasource}}"}},
		}})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// isDefault reports whether a name is one of the default records.
func isDefault(name string) bool {
	for _, d := range Defaults() {
		if d.Name == name {
			return true
		}
	}
	return false
}
