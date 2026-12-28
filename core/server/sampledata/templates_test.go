package sampledata

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/sampledata"
	"nebula.dev/nebula/core/server/query"
)

// X40: the metric dashboard templates of nebula.sample-data are data, but they are only worth shipping when their PromQL
// parses and every metric they query exists in the demo Prometheus data the generator produces (with the install prefix).
type tplFile struct {
	ID, Name, Description string
	Panels                []struct {
		ID, Description string
		Viz             struct{ Type string }
		Queries         []struct {
			DatasourceID string
			Query        struct{ Type, Expr string }
		}
	}
}

func TestMetricTemplatesParseAndQueryOnlyGeneratedSeries(t *testing.T) {
	lang, ok := query.Default.Get("promql")
	if !ok {
		t.Fatal("promql language missing")
	}
	d := sampledata.Generate(time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC), 3*time.Hour, 100, 1)
	names := map[string]bool{}
	for _, s := range sampledata.PromSeriesOf(d.Metrics, sampledata.PromJob, "sample_") {
		for _, l := range s.Labels {
			if l[0] == "__name__" {
				names[l[1]] = true
			}
		}
	}
	metricRe := regexp.MustCompile(`\bsample_[a-zA-Z0-9_]+`)
	// template id -> the OTel and Prometheus names its description must list, and the metric names it must query
	cases := map[string]struct{ otel, queried []string }{
		"otel-red":         {[]string{"http.server.request.duration", "http.server.active_requests"}, []string{"sample_http_server_active_requests", "sample_http_server_request_duration_seconds_bucket"}},
		"otel-host-use":    {[]string{"system.cpu.utilization", "system.memory.usage", "system.filesystem.utilization", "system.network.io", "system.network.errors", "system.disk.io"}, []string{"sample_node_cpu_seconds_total", "sample_node_memory_MemAvailable_bytes", "sample_node_filesystem_avail_bytes", "sample_node_network_receive_bytes_total", "sample_node_disk_read_bytes_total", "sample_system_cpu_utilization_ratio"}},
		"otel-k8s-cluster": {[]string{"k8s.pod.cpu.usage", "k8s.pod.memory.working_set", "k8s.node.cpu.usage", "k8s.node.memory.working_set", "k8s.deployment.available", "k8s.pod.phase", "k8s.container.restarts"}, []string{"sample_kube_pod_status_phase", "sample_kube_deployment_status_replicas_available", "sample_container_memory_working_set_bytes", "sample_kube_pod_container_status_restarts_total", "sample_k8s_pod_cpu_usage", "sample_k8s_node_memory_working_set_bytes"}},
		"otel-runtime":     {[]string{"jvm.memory.used", "jvm.gc.duration", "jvm.thread.count"}, []string{"sample_jvm_memory_used_bytes", "sample_jvm_gc_duration_seconds_bucket", "sample_jvm_thread_count", "sample_go_goroutines", "sample_go_memstats_alloc_bytes"}},
		"otel-db-client":   {[]string{"db.client.operation.duration"}, []string{"sample_db_client_operation_duration_seconds_bucket", "sample_db_client_operation_duration_seconds_count"}},
	}
	for id, c := range cases {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "extensions", "sample-data", "templates", id+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var f tplFile
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if f.ID != id {
			t.Errorf("%s: id %q", id, f.ID)
		}
		for _, o := range c.otel {
			if !strings.Contains(f.Description, o) {
				t.Errorf("%s: description does not list the OTel name %s", id, o)
			}
		}
		if !strings.Contains(f.Description, "Alert on") {
			t.Errorf("%s: description lacks what to alert on", id)
		}
		used := map[string]bool{}
		n := 0
		for _, p := range f.Panels {
			if p.Viz.Type != "nebula.viz.markdown" && p.Description == "" {
				t.Errorf("%s/%s: panel has no description naming its metric", id, p.ID)
			}
			for _, q := range p.Queries {
				n++
				if q.DatasourceID != "@metrics" || q.Query.Type != "range" {
					t.Errorf("%s/%s: query source %q type %q", id, p.ID, q.DatasourceID, q.Query.Type)
				}
				expr := strings.ReplaceAll(q.Query.Expr, "{{prefix}}", "sample_")
				if strings.Contains(expr, "{{") {
					t.Errorf("%s/%s: unknown token in %s", id, p.ID, expr)
				}
				for _, dg := range lang.Validate(expr) {
					if dg.Severity == "error" || strings.Contains(dg.Message, "unknown function") {
						t.Errorf("%s/%s: %s: %s", id, p.ID, expr, dg.Message)
					}
				}
				for _, m := range metricRe.FindAllString(expr, -1) {
					used[m] = true
					if !names[m] {
						t.Errorf("%s/%s queries %s, which the sample generator does not produce", id, p.ID, m)
					}
				}
			}
		}
		if n < 8 {
			t.Errorf("%s: only %d queries", id, n)
		}
		for _, m := range c.queried {
			if !used[m] {
				t.Errorf("%s does not query %s", id, m)
			}
		}
	}
}
