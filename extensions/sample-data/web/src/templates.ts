// X28.7: the dashboards this extension contributes to the `dashboards.template` point. A template is data (JSON under
// extensions/sample-data/templates/): v2 dashboard documents that use only wave 1 visualization type ids and name their data
// source symbolically (`@metrics`, `@logs`) and their sample names with tokens (`{{prefix}}`, `{{logsIndex}}`). Nothing here runs
// template content: `bindTemplate` validates the shape (a closed set of keys, no extra fields), checks every token value
// against the same patterns the sample data sinks enforce, and fills the tokens from what the installs report.
import type { Install, Catalog } from "./store";
import red from "../../templates/otel-red.json";
import logs from "../../templates/otel-logs-overview.json";
import host from "../../templates/otel-host-process.json";
import hostUse from "../../templates/otel-host-use.json";
import k8s from "../../templates/otel-k8s-cluster.json";
import runtime from "../../templates/otel-runtime.json";
import dbClient from "../../templates/otel-db-client.json";

export const TEMPLATE_POINT = "dashboards.template";

export interface TemplateDef { id: string; title: string; description: string; datasetKinds: string[]; file: unknown }
export const TEMPLATES: TemplateDef[] = [
  { id: "otel-red", title: "Service RED metrics", description: "Request rate, error ratio, p95 latency and in-flight requests of every service (http.server.request.duration, http.server.active_requests).", datasetKinds: ["otel-metrics"], file: red },
  { id: "otel-logs-overview", title: "Logs overview", description: "Log volume by severity and service, and the latest errors.", datasetKinds: ["otel-logs"], file: logs },
  { id: "otel-host-process", title: "Host and process", description: "CPU, memory, uptime and request rate of the services.", datasetKinds: ["otel-metrics"], file: host },
  { id: "otel-host-use", title: "Host USE (system metrics)", description: "Utilisation, saturation and errors of the hosts (CPU, memory, filesystem, network, disk), with the OTel hostmetrics and node_exporter names.", datasetKinds: ["otel-metrics"], file: hostUse },
  { id: "otel-k8s-cluster", title: "Kubernetes cluster and workloads", description: "Nodes, pods and deployments: available against desired replicas, pod phase, restarts, pod and node CPU and memory (kubeletstats, k8s_cluster, kube-state-metrics, cAdvisor).", datasetKinds: ["otel-metrics"], file: k8s },
  { id: "otel-runtime", title: "Runtime: JVM and Go", description: "JVM heap, GC and threads, Go heap and goroutines of the services.", datasetKinds: ["otel-metrics"], file: runtime },
  { id: "otel-db-client", title: "Database client", description: "Rate and latency of database client operations (db.client.operation.duration).", datasetKinds: ["otel-metrics"], file: dbClient },
];

/** The Prometheus prefix and OpenSearch namespace the sample sinks accept (core/sampledata): a template token never carries anything else. */
export const PREFIX_RE = /^[a-z0-9_]*sample[a-z0-9_]*_$/;
export const NAMESPACE_RE = /^[a-z0-9][a-z0-9_-]{0,40}$/;

const PANEL_KEYS = new Set(["id", "title", "description", "viz", "queries", "x", "y", "w", "h", "timeRange"]);
const DASH_KEYS = new Set(["id", "name", "description", "tags", "timeRange", "panels", "variables", "requires", "schemaVersion"]);
const TYPE_ID = /^nebula\.viz\.[a-z0-9-]+$/;
const isObj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === "object" && !Array.isArray(v);

/** Problems with a template file; empty means it is acceptable. Pure, used by the unit tests and before every create. */
export function validateTemplate(file: unknown): string[] {
  const errs: string[] = [];
  if (!isObj(file)) return ["The template is not an object."];
  for (const k of Object.keys(file)) if (!DASH_KEYS.has(k)) errs.push(`Unknown dashboard key "${k}".`);
  if (file.schemaVersion !== 2) errs.push("schemaVersion must be 2.");
  if (typeof file.name !== "string" || !file.name.trim()) errs.push("name is required.");
  if (!Array.isArray(file.panels) || file.panels.length === 0) return [...errs, "panels must be a non-empty array."];
  const ids = new Set<string>();
  file.panels.forEach((p, i) => {
    if (!isObj(p)) { errs.push(`panels[${i}] is not an object.`); return; }
    for (const k of Object.keys(p)) if (!PANEL_KEYS.has(k)) errs.push(`panels[${i}]: unknown key "${k}".`);
    if (typeof p.id !== "string" || ids.has(p.id)) errs.push(`panels[${i}]: id missing or duplicate.`); else ids.add(p.id);
    if (!isObj(p.viz) || typeof p.viz.type !== "string" || !TYPE_ID.test(p.viz.type)) errs.push(`panels[${i}]: viz.type must be a registered nebula.viz.* id.`);
    else {
      for (const k of Object.keys(p.viz)) if (k !== "type" && k !== "version" && k !== "options") errs.push(`panels[${i}]: unknown viz key "${k}".`);
      if (!isObj(p.viz.options)) errs.push(`panels[${i}]: viz.options must be an object.`);
      else if (p.viz.type === "nebula.viz.markdown" && /<[a-z!/][^>]*>/i.test(String(p.viz.options.text ?? ""))) errs.push(`panels[${i}]: markdown must not contain raw HTML.`);
    }
    if (!Array.isArray(p.queries)) errs.push(`panels[${i}]: queries must be an array.`);
    else p.queries.forEach((q, j) => {
      if (!isObj(q) || typeof q.ref !== "string" || !isObj(q.query)) { errs.push(`panels[${i}].queries[${j}] is malformed.`); return; }
      for (const k of Object.keys(q)) if (!["ref", "datasourceId", "query", "maxRows"].includes(k)) errs.push(`panels[${i}].queries[${j}]: unknown key "${k}".`);
      if (q.datasourceId !== "@metrics" && q.datasourceId !== "@logs") errs.push(`panels[${i}].queries[${j}]: datasourceId must be @metrics or @logs.`);
    });
    for (const k of ["x", "y", "w", "h"]) if (!Number.isFinite(p[k])) errs.push(`panels[${i}]: ${k} must be a number.`);
  });
  return errs;
}

export interface Binding { id: string; prefix?: string; index?: string }
export interface Binds { metrics?: Binding; logs?: Binding }

/** Which installs can serve a template: Prometheus metrics (prefix) and OpenSearch logs (index otel-logs-<namespace>). */
export function bindsFrom(installs: readonly Install[], catalog: Catalog | null): Binds {
  const out: Binds = {};
  const dflt = (type: string, name: string) => catalog?.sinks.find((k) => k.type === type)?.options.find((o) => o.name === name)?.default;
  for (const i of installs) {
    if (i.state !== "installed") continue;
    if (!out.metrics && i.type === "prometheus" && i.datasets.includes("metrics")) {
      const prefix = i.options.prefix ?? dflt("prometheus", "prefix") ?? "sample_";
      if (PREFIX_RE.test(prefix)) out.metrics = { id: i.datasourceId, prefix };
    }
    if (!out.logs && i.type === "opensearch" && i.datasets.includes("logs")) {
      const ns = i.options.namespace ?? dflt("opensearch", "namespace") ?? "nebula-sample";
      if (NAMESPACE_RE.test(ns)) out.logs = { id: i.datasourceId, index: "otel-logs-" + ns };
    }
  }
  return out;
}

/** What the template needs, as a sentence for the Dashboards page when an install is missing. */
export const needsOf = (t: TemplateDef): string => (t.datasetKinds.includes("otel-logs") ? "OpenSearch with the sample logs" : "Prometheus with the sample metrics");

/** The template with its tokens filled in. Without a matching install the symbolic names stay (that is the preview). */
export function bindTemplate(file: unknown, b: Binds): { dashboard: unknown; ready: boolean } {
  const text = JSON.stringify(file);
  const need = { metrics: text.includes("@metrics"), logs: text.includes("@logs") };
  const ready = (!need.metrics || !!b.metrics) && (!need.logs || !!b.logs);
  const sub = (s: string) => s.split("{{prefix}}").join(b.metrics?.prefix ?? "{{prefix}}").split("{{logsIndex}}").join(b.logs?.index ?? "{{logsIndex}}");
  const walk = (v: unknown): unknown => {
    if (typeof v === "string") return v === "@metrics" ? b.metrics?.id ?? v : v === "@logs" ? b.logs?.id ?? v : sub(v);
    if (Array.isArray(v)) return v.map(walk);
    if (isObj(v)) return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, walk(x)]));
    return v;
  };
  return { dashboard: walk(file), ready };
}
