package sampledata

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func infraOf(d *Dataset) map[string][]Metric {
	m := map[string][]Metric{}
	for _, x := range d.Metrics {
		m[x.Name] = append(m[x.Name], x)
	}
	return m
}

func TestInfraMetricsNamesCountsAndLabels(t *testing.T) {
	d := Generate(t0, 3*time.Hour, 100, 9)
	by := infraOf(d)
	// name -> series count (the stable demo shape: 3 nodes, 12 pods in 5 deployments)
	want := map[string]int{
		"node_cpu_seconds_total": 3 * 2 * 4, "system_cpu_utilization_ratio": 12, "system_cpu_time_seconds_total": 12, "node_load1": 3,
		"node_memory_MemTotal_bytes": 3, "node_memory_MemAvailable_bytes": 3, "system_memory_usage_bytes": 9, "system_memory_utilization_ratio": 3,
		"node_filesystem_size_bytes": 6, "node_filesystem_avail_bytes": 6, "system_filesystem_utilization_ratio": 6,
		"node_network_receive_bytes_total": 3, "node_network_transmit_bytes_total": 3, "node_network_receive_errs_total": 3, "node_network_transmit_errs_total": 3,
		"system_network_io_bytes_total": 6, "system_network_errors_total": 6, "node_disk_read_bytes_total": 3, "node_disk_written_bytes_total": 3,
		"system_disk_io_bytes_total": 6, "node_disk_io_time_seconds_total": 3, "system_disk_io_time_seconds_total": 3,
		"k8s_pod_cpu_usage": 12, "k8s_pod_memory_working_set_bytes": 12, "k8s_pod_phase": 12, "k8s_container_restarts": 12,
		"k8s_node_cpu_usage": 3, "k8s_node_memory_working_set_bytes": 3, "k8s_deployment_desired": 5, "k8s_deployment_available": 5,
		"kube_pod_status_phase": 60, "kube_pod_info": 12, "kube_pod_container_status_restarts_total": 12, "kube_pod_container_resource_limits": 12,
		"kube_deployment_spec_replicas": 5, "kube_deployment_status_replicas_available": 5,
		"container_cpu_usage_seconds_total": 12, "container_memory_working_set_bytes": 12,
		"jvm_memory_used_bytes": 8, "jvm_memory_limit_bytes": 2, "jvm_gc_duration_seconds": 4, "jvm_thread_count": 4,
		"go_memstats_alloc_bytes": 3, "go_memstats_heap_inuse_bytes": 3, "go_memstats_alloc_bytes_total": 3, "go_goroutines": 3, "go_threads": 3,
		"db_client_operation_duration_seconds": 5, "http_server_active_requests": 5,
	}
	for name, n := range want {
		if len(by[name]) != n {
			t.Errorf("%s: %d series, want %d", name, len(by[name]), n)
		}
		for _, m := range by[name] {
			if name != "http_server_active_requests" && !m.Infra {
				t.Errorf("%s must be marked Infra", name)
			}
		}
	}
	// the OpenTelemetry labels of the Kubernetes names
	for _, name := range []string{"k8s_pod_cpu_usage", "k8s_pod_memory_working_set_bytes"} {
		for _, m := range by[name] {
			for _, k := range []string{"k8s_namespace_name", "k8s_pod_name", "k8s_node_name", "service_name"} {
				if m.Labels[k] == "" {
					t.Errorf("%s lacks %s: %v", name, k, m.Labels)
				}
			}
		}
	}
	for _, m := range by["kube_deployment_status_replicas_available"] {
		if m.Labels["namespace"] != "shop" || m.Labels["deployment"] == "" {
			t.Errorf("labels %v", m.Labels)
		}
	}
	// pod names are stable across seeds and every series of one metric has a unique label set
	d2 := Generate(t0, 3*time.Hour, 100, 77)
	if !reflect.DeepEqual(infraOf(d2)["kube_pod_info"][0].Labels, by["kube_pod_info"][0].Labels) {
		t.Error("pod and node names must not depend on the seed")
	}
	seen := map[string]bool{}
	for _, m := range d.Metrics {
		k := m.Name + "{" + strings.Join(sortedKV(m.Labels), ",") + "}"
		if seen[k] {
			t.Errorf("duplicate series %s", k)
		}
		seen[k] = true
	}
}

func sortedKV(m map[string]string) []string {
	var s []string
	for k, v := range m {
		s = append(s, k+"="+v)
	}
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
	return s
}

func TestInfraIncidentStory(t *testing.T) {
	d := Generate(t0, 3*time.Hour, 100, 9)
	by := infraOf(d)
	last := func(m Metric) float64 { return m.Vals[len(m.Vals)-1] }
	for _, m := range by["k8s_deployment_available"] {
		want := map[string]float64{"payment": 2}[m.Labels["k8s_deployment_name"]]
		if want == 0 {
			want = map[string]float64{"frontend": 3, "checkout": 2, "inventory": 2, "auth": 2}[m.Labels["k8s_deployment_name"]]
		}
		if last(m) != want || m.Vals[0] != float64(map[string]int{"frontend": 3, "checkout": 2, "payment": 3, "inventory": 2, "auth": 2}[m.Labels["k8s_deployment_name"]]) {
			t.Errorf("%v: start %v end %v", m.Labels, m.Vals[0], last(m))
		}
	}
	// the OOM-killed pod restarts more than once in the incident; a Pending pod exists at the end
	maxRestarts, pending := 0.0, 0
	for _, m := range by["k8s_container_restarts"] {
		if m.Labels["service_name"] == "payment" && last(m) > maxRestarts {
			maxRestarts = last(m)
		}
	}
	for _, m := range by["k8s_pod_phase"] {
		if last(m) == 1 {
			pending++
		}
	}
	if maxRestarts < 4 || pending != 1 {
		t.Errorf("restarts %v pending %d", maxRestarts, pending)
	}
	// worker-3's data volume ends in the alert range, the others stay clear
	for _, m := range by["system_filesystem_utilization_ratio"] {
		hi := last(m) > 0.85
		if hi != (m.Labels["k8s_node_name"] == "worker-3" && m.Labels["mountpoint"] == "/data") {
			t.Errorf("%v ends at %v", m.Labels, last(m))
		}
	}
	// utilisation stays a ratio and memory stays inside the node
	for _, name := range []string{"system_cpu_utilization_ratio", "system_memory_utilization_ratio"} {
		for _, m := range by[name] {
			for _, v := range m.Vals {
				if v < 0 || v > 1 {
					t.Fatalf("%s %v out of range: %v", name, m.Labels, v)
				}
			}
		}
	}
}

func TestInfraMetricsAreDeterministicAndCarryNoSecrets(t *testing.T) {
	a := Generate(t0, 3*time.Hour, 100, 5)
	b := Generate(t0, 3*time.Hour, 100, 5)
	if !reflect.DeepEqual(a.Metrics, b.Metrics) {
		t.Fatal("same seed and time must give the same metrics")
	}
	secret := regexp.MustCompile(`(?i)password|passwd|secret|token|api[_-]?key|bearer|authorization`)
	for _, m := range a.Metrics {
		if secret.MatchString(m.Name) {
			t.Errorf("metric name %s", m.Name)
		}
		for k, v := range m.Labels {
			if secret.MatchString(k) || secret.MatchString(v) {
				t.Errorf("%s label %s=%s", m.Name, k, v)
			}
		}
	}
	// the prom form gives each infrastructure series the instance that exposed it, once
	for _, s := range PromSeriesOf(a.Metrics, PromJob, "sample_") {
		n := 0
		for _, l := range s.Labels {
			if l[0] == "instance" {
				n++
				if l[1] == "-1" || l[1] == "" {
					t.Fatalf("empty instance on %v", s.Labels)
				}
			}
		}
		if n != 1 {
			t.Fatalf("%d instance labels on %v", n, s.Labels)
		}
	}
	// ClickHouse and OpenSearch rows exclude the infrastructure sets
	for _, m := range a.Metrics {
		if m.Infra && strings.HasPrefix(m.Name, "http_") {
			t.Errorf("%s must not be Infra", m.Name)
		}
	}
}

func TestActiveRequestsFollowsLoad(t *testing.T) {
	d := Generate(t0, 3*time.Hour, 200, 7)
	n := 0
	for _, m := range d.Metrics {
		if m.Name == "http_server_active_requests" {
			n++
			var mx float64
			for _, v := range m.Vals {
				if v < 0 {
					t.Fatal("negative active requests")
				}
				mx = max(mx, v)
			}
			if mx == 0 {
				t.Errorf("%v never above zero", m.Labels)
			}
		}
	}
	if n != len(services) {
		t.Fatalf("series %d", n)
	}
}
