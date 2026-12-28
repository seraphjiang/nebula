package sampledata

import (
	"math"
	"math/rand"
	"sort"
	"strconv"
	"time"
)

// Infrastructure metrics (X40): the standard monitoring sets the dashboard templates query. Names are the Prometheus
// forms of the OpenTelemetry names (kubeletstats, k8s_cluster, hostmetrics, JVM and database client semantic
// conventions) next to the node_exporter, kube-state-metrics, cAdvisor and Go client names. docs/METRICS.md lists both.
// Labels are stable: k8s_namespace_name, k8s_pod_name, k8s_node_name, service_name on the OpenTelemetry names; namespace,
// pod, container, node on the kube-state-metrics and cAdvisor names; instance is the node or pod that exposed the series.
//
// The incident story sits at the end of the window: the payment deployment wants 3 replicas, one pod cannot be scheduled
// (Pending) and one is killed for memory again and again (restarts climb), so available stays at 2 of 3. Go goroutines of
// payment leak, and the checkout database inserts slow down. Everything else follows the same daily curve as the traces.

const infraNS = "shop"

var (
	nodeNames   = []string{"worker-1", "worker-2", "worker-3"}
	gcBounds    = []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1}
	dbBounds    = []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1}
	replicas    = map[string]int{"frontend": 3, "checkout": 2, "payment": 3, "inventory": 2, "auth": 2}
	podCPU      = map[string]float64{"frontend": .25, "checkout": .2, "payment": .15, "inventory": .12, "auth": .08}
	podMemMiB   = map[string]float64{"frontend": 140, "checkout": 380, "payment": 120, "inventory": 420, "auth": 90}
	podSuffix   = []string{"x2k9p", "m7vqd", "h4tzw"}
	podHash     = map[string]string{"frontend": "6c8f7d9b5", "checkout": "5b7d6c4f8", "payment": "7d9c5b8f4", "inventory": "68b9d5c7f", "auth": "84c6f5d7b"}
	jvmServices = []string{"checkout", "inventory"}
	goServices  = []string{"frontend", "payment", "auth"}
)

const (
	mib         = 1024.0 * 1024
	gib         = 1024 * mib
	nodeCores   = 2
	nodeMemory  = 16 * gib
	payMemLimit = 512 * mib
)

type infraPod struct {
	svc, name, node         string
	cpu, mem, phase, restar []float64
}

type infraGen struct {
	r   *rand.Rand
	ts  []int64
	i0  int // first step of the incident
	out []Metric
}

func diurnal(ms int64) float64 {
	t := time.UnixMilli(ms).UTC()
	h := float64(t.Hour()) + float64(t.Minute())/60
	return 0.55 + 0.45*math.Sin((h-9)/24*2*math.Pi)
}

func lbl(kv ...string) map[string]string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

func (g *infraGen) series(f func(i int) float64) []float64 {
	v := make([]float64, len(g.ts))
	for i := range v {
		v[i] = f(i)
	}
	return v
}

func (g *infraGen) gauge(name string, l map[string]string, v []float64) {
	g.out = append(g.out, Metric{Name: name, Kind: "gauge", Labels: l, TS: g.ts, Vals: v})
}

// counter accumulates a per-second rate over the 30 second grid; a negative rate counts as zero.
func (g *infraGen) counter(name string, l map[string]string, rate []float64) {
	v := make([]float64, len(rate))
	var t float64
	for i, r := range rate {
		t += math.Max(0, r) * gridStep.Seconds()
		v[i] = t
	}
	g.out = append(g.out, Metric{Name: name, Kind: "counter", Labels: l, TS: g.ts, Vals: v})
}

// intCounter is a counter of whole events (restarts).
func (g *infraGen) intCounter(name string, l map[string]string, v []float64) {
	g.out = append(g.out, Metric{Name: name, Kind: "counter", Labels: l, TS: g.ts, Vals: v})
}

// histogram samples n(i) lognormal observations per step (median in seconds, sigma) into cumulative buckets.
func (g *infraGen) histogram(name string, l map[string]string, bounds []float64, n func(i int) float64, median func(i int) float64, sigma float64) {
	steps := len(g.ts)
	m := Metric{Name: name, Kind: "histogram", Labels: l, TS: g.ts, Bounds: bounds, Sum: make([]float64, steps), Count: make([]float64, steps), Buckets: make([][]float64, steps)}
	run := make([]float64, len(bounds)+1)
	var sum, cnt float64
	for i := 0; i < steps; i++ {
		k := int(math.Round(n(i)))
		med := median(i)
		for j := 0; j < k; j++ {
			sec := med * math.Exp(sigma*g.r.NormFloat64())
			sum += sec
			cnt++
			bi := len(bounds)
			for b, ub := range bounds {
				if sec <= ub {
					bi = b
					break
				}
			}
			run[bi]++
		}
		m.Sum[i], m.Count[i] = sum, cnt
		m.Buckets[i] = make([]float64, len(run))
		var acc float64
		for j := range run {
			acc += run[j]
			m.Buckets[i][j] = acc
		}
	}
	g.out = append(g.out, m)
}

// buildInfraMetrics returns the host, Kubernetes, runtime and database client series for the dataset window.
func buildInfraMetrics(d *Dataset, r *rand.Rand) []Metric {
	steps := int(d.To.Sub(d.From)/gridStep) + 1
	ts := make([]int64, steps)
	for i := range ts {
		ts[i] = d.From.Add(time.Duration(i) * gridStep).UnixMilli()
	}
	g := &infraGen{r: r, ts: ts}
	inc := 45 * time.Minute
	if w := d.To.Sub(d.From) / 3; w < inc {
		inc = w
	}
	g.i0 = steps - 1 - int(inc/gridStep)
	pods := g.k8s()
	g.hosts(pods)
	g.runtimes(pods)
	g.database()
	return g.out
}

func (g *infraGen) incident(i int) bool { return i >= g.i0 }

func (g *infraGen) k8s() []*infraPod {
	var pods []*infraPod
	n := 0
	for _, svc := range services {
		for k := 0; k < replicas[svc]; k++ {
			p := &infraPod{svc: svc, name: svc + "-" + podHash[svc] + "-" + podSuffix[k], node: nodeNames[n%len(nodeNames)]}
			n++
			pods = append(pods, p)
		}
	}
	for _, p := range pods {
		oom := p.svc == "payment" && p.name[len(p.name)-5:] == podSuffix[1]
		pending := p.svc == "payment" && p.name[len(p.name)-5:] == podSuffix[2]
		base := podCPU[p.svc]
		mem0 := podMemMiB[p.svc] * mib
		drift := g.r.Float64() * 6
		p.cpu = g.series(func(i int) float64 {
			if pending && g.incident(i) {
				return 0
			}
			return math.Max(0.005, base*(0.4+0.6*diurnal(g.ts[i]))*(1+0.08*g.r.NormFloat64()))
		})
		p.mem = g.series(func(i int) float64 {
			switch {
			case pending && g.incident(i):
				return 0
			case oom && g.incident(i):
				return 150*mib + (payMemLimit-150*mib)*float64((i-g.i0)%20)/20
			}
			return mem0 + 0.06*mem0*math.Sin(float64(i)/200+drift) + 0.02*mem0*g.r.NormFloat64()
		})
		p.phase = g.series(func(i int) float64 {
			if pending && g.incident(i) {
				return 1 // Pending
			}
			return 2 // Running
		})
		old := 0.0
		if p.svc == "inventory" && p.name[len(p.name)-5:] == podSuffix[0] {
			old = 1 // restarted once, long ago
		}
		if oom {
			old = 2
		}
		p.restar = g.series(func(i int) float64 {
			if oom && g.incident(i) {
				return old + float64((i-g.i0)/20)
			}
			return old
		})
	}
	nsLabels := func(p *infraPod) map[string]string {
		return lbl("k8s_namespace_name", infraNS, "k8s_pod_name", p.name, "k8s_node_name", p.node, "service_name", p.svc, "instance", p.node)
	}
	for _, p := range pods {
		g.gauge("k8s_pod_cpu_usage", nsLabels(p), p.cpu)
		g.gauge("k8s_pod_memory_working_set_bytes", nsLabels(p), p.mem)
		g.gauge("k8s_pod_phase", lbl("k8s_namespace_name", infraNS, "k8s_pod_name", p.name, "k8s_node_name", p.node, "service_name", p.svc, "instance", "otel-collector"), p.phase)
		cl := nsLabels(p)
		cl["k8s_container_name"] = "app"
		cl["instance"] = "otel-collector"
		g.gauge("k8s_container_restarts", cl, p.restar)
		// kube-state-metrics and cAdvisor (native label names)
		kl := lbl("namespace", infraNS, "pod", p.name, "container", "app", "instance", "kube-state-metrics")
		g.intCounter("kube_pod_container_status_restarts_total", kl, p.restar)
		g.gauge("kube_pod_container_resource_limits", lbl("namespace", infraNS, "pod", p.name, "container", "app", "resource", "memory", "unit", "byte", "instance", "kube-state-metrics"),
			g.series(func(int) float64 { return payMemLimit }))
		g.gauge("kube_pod_info", lbl("namespace", infraNS, "pod", p.name, "node", p.node, "instance", "kube-state-metrics"), g.series(func(int) float64 { return 1 }))
		for _, pc := range []struct {
			ph   string
			code float64
		}{{"Pending", 1}, {"Running", 2}, {"Succeeded", 3}, {"Failed", 4}, {"Unknown", 5}} {
			ph, code := pc.ph, pc.code
			g.gauge("kube_pod_status_phase", lbl("namespace", infraNS, "pod", p.name, "phase", ph, "instance", "kube-state-metrics"),
				g.series(func(i int) float64 {
					if p.phase[i] == code {
						return 1
					}
					return 0
				}))
		}
		cadv := lbl("namespace", infraNS, "pod", p.name, "container", "app", "instance", p.node)
		g.counter("container_cpu_usage_seconds_total", cadv, p.cpu)
		g.gauge("container_memory_working_set_bytes", cadv, p.mem)
	}
	for _, svc := range services {
		want := float64(replicas[svc])
		avail := g.series(func(i int) float64 {
			var a float64
			for _, p := range pods {
				if p.svc == svc && p.phase[i] == 2 {
					a++
				}
			}
			return a
		})
		g.gauge("k8s_deployment_desired", lbl("k8s_namespace_name", infraNS, "k8s_deployment_name", svc, "service_name", svc, "instance", "otel-collector"), g.series(func(int) float64 { return want }))
		g.gauge("k8s_deployment_available", lbl("k8s_namespace_name", infraNS, "k8s_deployment_name", svc, "service_name", svc, "instance", "otel-collector"), avail)
		g.gauge("kube_deployment_spec_replicas", lbl("namespace", infraNS, "deployment", svc, "instance", "kube-state-metrics"), g.series(func(int) float64 { return want }))
		g.gauge("kube_deployment_status_replicas_available", lbl("namespace", infraNS, "deployment", svc, "instance", "kube-state-metrics"), avail)
	}
	return pods
}

func (g *infraGen) hosts(pods []*infraPod) {
	cpuFactor := []float64{0.9, 1.1}
	for ni, node := range nodeNames {
		n := lbl("instance", node, "k8s_node_name", node)
		with := func(kv ...string) map[string]string {
			m := lbl("instance", node, "k8s_node_name", node)
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i]] = kv[i+1]
			}
			return m
		}
		var podsOn []*infraPod
		for _, p := range pods {
			if p.node == node {
				podsOn = append(podsOn, p)
			}
		}
		sumCPU := g.series(func(i int) float64 {
			s := 0.25 // kubelet, runtime, system daemons
			for _, p := range podsOn {
				s += p.cpu[i]
			}
			return s
		})
		util := g.series(func(i int) float64 { return math.Min(0.97, sumCPU[i]/nodeCores) })
		user := g.series(func(i int) float64 { return util[i] * 0.70 })
		sys := g.series(func(i int) float64 { return util[i] * 0.25 })
		wait := g.series(func(i int) float64 { return util[i]*0.05 + 0.002*math.Abs(g.r.NormFloat64()) })
		idle := g.series(func(i int) float64 { return math.Max(0, 1-user[i]-sys[i]-wait[i]) })
		g.gauge("k8s_node_cpu_usage", n, sumCPU)
		for ci := 0; ci < nodeCores; ci++ {
			f := cpuFactor[ci]
			cpu := strconv.Itoa(ci)
			for _, m := range []struct {
				mode string
				v    []float64
			}{{"idle", idle}, {"user", user}, {"system", sys}, {"iowait", wait}} {
				v := m.v
				g.counter("node_cpu_seconds_total", with("cpu", cpu, "mode", m.mode), g.series(func(i int) float64 {
					if m.mode == "idle" {
						return math.Max(0, 1-(user[i]+sys[i]+wait[i])*f)
					}
					return v[i] * f
				}))
			}
		}
		for _, m := range []struct {
			state string
			v     []float64
		}{{"idle", idle}, {"user", user}, {"system", sys}, {"iowait", wait}} {
			g.gauge("system_cpu_utilization_ratio", with("state", m.state), m.v)
			rate := make([]float64, len(m.v))
			for i := range rate {
				rate[i] = m.v[i] * nodeCores
			}
			g.counter("system_cpu_time_seconds_total", with("state", m.state), rate)
		}
		g.gauge("node_load1", n, g.series(func(i int) float64 { return math.Max(0.01, sumCPU[i]*1.1+0.05*g.r.NormFloat64()) }))
		// memory: working set of the pods plus the node's own use and a page cache
		used := g.series(func(i int) float64 {
			s := 3.2*gib + 0.05*gib*math.Sin(float64(i)/300+float64(ni))
			for _, p := range podsOn {
				s += p.mem[i]
			}
			return s
		})
		cached := 2.5 * gib
		g.gauge("k8s_node_memory_working_set_bytes", n, used)
		g.gauge("node_memory_MemTotal_bytes", n, g.series(func(int) float64 { return nodeMemory }))
		g.gauge("node_memory_MemAvailable_bytes", n, g.series(func(i int) float64 { return nodeMemory - used[i] }))
		for _, st := range []string{"used", "free", "cached"} {
			g.gauge("system_memory_usage_bytes", with("state", st), g.series(func(i int) float64 {
				switch st {
				case "used":
					return used[i]
				case "cached":
					return cached
				}
				return nodeMemory - used[i] - cached
			}))
		}
		g.gauge("system_memory_utilization_ratio", with("state", "used"), g.series(func(i int) float64 { return used[i] / nodeMemory }))
		// filesystems: root slowly fills; worker-3's data volume climbs to the alert range
		for _, fs := range []struct {
			mount, dev string
			size       float64
			startFrac  float64
			growth     float64
		}{{"/", "/dev/nvme0n1p1", 100 * gib, 0.42 + 0.03*float64(ni), 0.01}, {"/data", "/dev/nvme1n1", 200 * gib, 0.35 + 0.02*float64(ni), 0.002}} {
			growth := fs.growth
			if node == "worker-3" && fs.mount == "/data" {
				fs.startFrac, growth = 0.70, 0.18
			}
			frac := g.series(func(i int) float64 { return fs.startFrac + growth*float64(i)/float64(len(g.ts)) })
			fl := with("mountpoint", fs.mount, "device", fs.dev, "fstype", "ext4")
			g.gauge("node_filesystem_size_bytes", fl, g.series(func(int) float64 { return fs.size }))
			g.gauge("node_filesystem_avail_bytes", fl, g.series(func(i int) float64 { return fs.size * (1 - frac[i]) }))
			g.gauge("system_filesystem_utilization_ratio", fl, frac)
		}
		// network and disk
		for _, dir := range []string{"receive", "transmit"} {
			k := 1.0
			if dir == "transmit" {
				k = 0.7
			}
			rate := g.series(func(i int) float64 { return k * (2e6 + 8e6*diurnal(g.ts[i])) * (1 + 0.1*g.r.NormFloat64()) })
			errs := g.series(func(int) float64 {
				if ni == 1 && g.r.Float64() < 0.06 {
					return float64(1+g.r.Intn(3)) / gridStep.Seconds()
				}
				return 0
			})
			dev := "eth0"
			g.counter("node_network_"+dir+"_bytes_total", with("device", dev), rate)
			g.counter("node_network_"+dir+"_errs_total", with("device", dev), errs)
			g.counter("system_network_io_bytes_total", with("device", dev, "direction", dir), rate)
			g.counter("system_network_errors_total", with("device", dev, "direction", dir), errs)
		}
		for _, dir := range []struct {
			otel, node string
			k          float64
		}{{"read", "read", 1}, {"write", "written", 3.5}} {
			rate := g.series(func(i int) float64 { return dir.k * (3e5 + 1.2e6*diurnal(g.ts[i])) * (1 + 0.15*g.r.NormFloat64()) })
			g.counter("node_disk_"+dir.node+"_bytes_total", with("device", "nvme0n1"), rate)
			g.counter("system_disk_io_bytes_total", with("device", "nvme0n1", "direction", dir.otel), rate)
		}
		busy := g.series(func(i int) float64 { return math.Min(1, 0.04+0.25*diurnal(g.ts[i])*(1+0.1*g.r.NormFloat64())) })
		g.counter("node_disk_io_time_seconds_total", with("device", "nvme0n1"), busy)
		g.counter("system_disk_io_time_seconds_total", with("device", "nvme0n1"), busy)
	}
}

func (g *infraGen) runtimes(pods []*infraPod) {
	podOf := map[string]string{}
	for _, p := range pods {
		if _, ok := podOf[p.svc]; !ok {
			podOf[p.svc] = p.name
		}
	}
	for si, svc := range jvmServices {
		l := func(kv ...string) map[string]string {
			m := lbl("service_name", svc, "k8s_pod_name", podOf[svc], "instance", podOf[svc])
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i]] = kv[i+1]
			}
			return m
		}
		phase := float64(si)
		old := g.series(func(i int) float64 {
			return (160+60*float64(i)/float64(len(g.ts)))*mib + 20*mib*math.Sin(float64(i)/150+phase) + 3*mib*g.r.NormFloat64()
		})
		for _, pool := range []struct{ name, typ string }{{"G1 Eden Space", "heap"}, {"G1 Old Gen", "heap"}, {"G1 Survivor Space", "heap"}, {"Metaspace", "non_heap"}} {
			v := g.series(func(i int) float64 {
				switch pool.name {
				case "G1 Old Gen":
					return old[i]
				case "G1 Eden Space":
					return (60 + 50*diurnal(g.ts[i]) + 40*math.Abs(math.Sin(float64(i)/15))) * mib
				case "G1 Survivor Space":
					return (8 + 4*math.Abs(math.Sin(float64(i)/15))) * mib
				}
				return 72 * mib * (1 + 0.002*float64(i)/float64(len(g.ts)))
			})
			g.gauge("jvm_memory_used_bytes", l("jvm_memory_pool_name", pool.name, "jvm_memory_type", pool.typ), v)
		}
		g.gauge("jvm_memory_limit_bytes", l("jvm_memory_pool_name", "G1 Old Gen", "jvm_memory_type", "heap"), g.series(func(int) float64 { return 384 * mib }))
		for _, gc := range []struct {
			name, action string
			rate, med    float64
		}{{"G1 Young Generation", "end of minor GC", 0.05, 0.008}, {"G1 Old Generation", "end of major GC", 0.002, 0.12}} {
			g.histogram("jvm_gc_duration_seconds", l("jvm_gc_name", gc.name, "jvm_gc_action", gc.action), gcBounds,
				func(i int) float64 {
					return gc.rate * gridStep.Seconds() * (0.5 + diurnal(g.ts[i])) * (1 + 0.3*g.r.NormFloat64())
				},
				func(int) float64 { return gc.med }, 0.5)
		}
		for _, daemon := range []string{"true", "false"} {
			base := 24.0
			if daemon == "false" {
				base = 12
			}
			g.gauge("jvm_thread_count", l("jvm_thread_daemon", daemon), g.series(func(i int) float64 { return math.Round(base + 6*diurnal(g.ts[i]) + math.Abs(g.r.NormFloat64())) }))
		}
	}
	for _, svc := range goServices {
		l := lbl("service_name", svc, "k8s_pod_name", podOf[svc], "instance", podOf[svc])
		leak := svc == "payment"
		alloc := g.series(func(i int) float64 {
			return (20+25*diurnal(g.ts[i])+15*math.Abs(math.Sin(float64(i)/25)))*mib + 0.5*mib*g.r.NormFloat64()
		})
		g.gauge("go_memstats_alloc_bytes", l, alloc)
		g.gauge("go_memstats_heap_inuse_bytes", l, g.series(func(i int) float64 { return alloc[i]*1.35 + 4*mib }))
		g.counter("go_memstats_alloc_bytes_total", l, g.series(func(i int) float64 { return (2 + 6*diurnal(g.ts[i])) * mib * (1 + 0.1*g.r.NormFloat64()) }))
		g.gauge("go_goroutines", l, g.series(func(i int) float64 {
			v := 55 + 40*diurnal(g.ts[i]) + 3*g.r.NormFloat64()
			if leak && g.incident(i) {
				v += 18 * float64(i-g.i0)
			}
			return math.Round(v)
		}))
		g.gauge("go_threads", l, g.series(func(i int) float64 { return math.Round(10 + 6*diurnal(g.ts[i])) }))
	}
}

// database: db.client.operation.duration of the services that talk to PostgreSQL. Checkout inserts slow down in the incident.
func (g *infraGen) database() {
	for _, op := range []struct {
		svc, op, table string
		perSec, med    float64
	}{
		{"checkout", "INSERT", "orders", 1.2, 0.006}, {"checkout", "SELECT", "orders", 2.5, 0.003},
		{"inventory", "SELECT", "stock", 6, 0.002}, {"inventory", "UPDATE", "stock", 1.5, 0.005}, {"auth", "SELECT", "users", 4, 0.0015},
	} {
		slow := op.svc == "checkout" && op.op == "INSERT"
		g.histogram("db_client_operation_duration_seconds", lbl("service_name", op.svc, "db_system_name", "postgresql", "db_namespace", op.svc, "db_operation_name", op.op, "db_collection_name", op.table, "instance", op.svc+"-1"), dbBounds,
			func(i int) float64 { return op.perSec * gridStep.Seconds() * (0.3 + diurnal(g.ts[i])) },
			func(i int) float64 {
				if slow && g.incident(i) {
					return op.med * 12
				}
				return op.med
			}, 0.6)
	}
}

// activeRequests derives http.server.active_requests from the per-step request count and summed duration by Little's law
// (arrival rate x mean duration).
func activeRequests(ts []int64, svc string, cnt, sum []float64) Metric {
	v := make([]float64, len(ts))
	for i := range v {
		if cnt[i] > 0 {
			v[i] = sum[i] / gridStep.Seconds()
		}
	}
	return Metric{Name: "http_server_active_requests", Kind: "gauge", Labels: map[string]string{"service": svc}, TS: ts, Vals: v}
}

// InfraSeriesNames lists the distinct metric names of the infrastructure sets, sorted (used by tests and docs).
func InfraSeriesNames(ms []Metric) []string {
	seen := map[string]bool{}
	for _, m := range ms {
		seen[m.Name] = true
	}
	var out []string
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
