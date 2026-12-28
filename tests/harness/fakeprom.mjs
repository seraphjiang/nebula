// A tiny fake Prometheus HTTP API for UI tests that must always run (no Docker): /api/v1/query, /query_range, /labels, /label/<name>/values.
// It understands only what the tests send: an expression naming one known metric, optionally wrapped in rate(...) / sum(...) / sum by (label) (...).
// Values are deterministic functions of (series, time), so a test can predict them. Loopback only; the nebula server under test needs
// NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.1/32 to reach it (operator policy). Special expressions: containing "boom" gives a 400, "nothing_here" an empty result.
import { createServer } from "node:http";

const SERVICES = ["frontend", "checkout", "payment"];
export const METRICS = {
  http_requests_total: { labels: (i) => ({ job: "demo", service: SERVICES[i], method: "GET" }), n: 3, value: (i, t) => 5 + i * 10 + 3 * Math.sin(t / 600000) },
  process_cpu_usage: { labels: (i) => ({ job: "demo", service: SERVICES[i] }), n: 3, value: (i, t) => 0.2 + i * 0.1 + 0.05 * Math.sin(t / 900000) },
  up: { labels: () => ({ job: "demo", instance: "demo:9100" }), n: 1, value: () => 1 },
};
// The sample data metrics (docs/SAMPLE-DATA.md, prefix sample_): the same names and labels the sample sink writes, so the dashboards templates run against this fake.
const SHOP = ["frontend", "checkout", "payment", "inventory", "auth"], ROUTES = ["/cart", "/pay"], STATUS = ["200", "500"];
const REQ_SERIES = SHOP.flatMap((service, i) => ROUTES.flatMap((route, j) => STATUS.map((status) => ({ service, route, status, method: "GET", i, j }))));
Object.assign(METRICS, {
  sample_http_server_requests_total: { labels: (k) => { const s = REQ_SERIES[k]; return { job: "nebula-sample", service: s.service, route: s.route, method: s.method, status: s.status }; }, n: REQ_SERIES.length,
    value: (k, t) => { const s = REQ_SERIES[k]; return (s.status === "500" ? 0.2 : 4) * (1 + s.i * 0.3 + s.j * 0.2) * (1 + 0.2 * Math.sin(t / 700000 + s.i)); } },
  sample_process_cpu_usage: { labels: (i) => ({ job: "nebula-sample", service: SHOP[i] }), n: SHOP.length, value: (i, t) => 0.15 + i * 0.08 + 0.05 * Math.sin(t / 900000 + i) },
  sample_process_resident_memory_bytes: { labels: (i) => ({ job: "nebula-sample", service: SHOP[i] }), n: SHOP.length, value: (i, t) => (180 + i * 30 + 20 * Math.sin(t / 1200000 + i)) * 1048576 },
  sample_http_server_active_requests: { labels: (i) => ({ job: "nebula-sample", service: SHOP[i] }), n: SHOP.length, value: (i, t) => (0.5 + i * 0.3) * (1 + 0.3 * Math.sin(t / 500000 + i)) },
  sample_up: { labels: (i) => ({ job: "nebula-sample", service: SHOP[i] }), n: SHOP.length, value: () => 1 },
});
const LABELS = ["__name__", "instance", "job", "method", "route", "service", "status"];
/** `{a="x", b=~"5..", c!="y"}` matchers of the first selector in an expression. */
function matchers(expr) {
  const m = /\{([^}]*)\}/.exec(expr);
  if (!m) return [];
  return [...m[1].matchAll(/(\w+)\s*(=~|!~|!=|=)\s*"([^"]*)"/g)].map(([, k, op, v]) => ({ k, op, re: op.endsWith("~") ? new RegExp("^(?:" + v + ")$") : null, v }));
}
const passes = (labels, ms) => ms.every(({ k, op, re, v }) => (op === "=" ? labels[k] === v : op === "!=" ? labels[k] !== v : op === "=~" ? re.test(labels[k] ?? "") : !re.test(labels[k] ?? "")));

function evalExpr(expr) {
  if (/boom/.test(expr)) return { error: `1:1: parse error: unexpected "boom"` };
  if (/nothing_here/.test(expr)) return { series: [] };
  // a ratio of two aggregations: A / B (top level)
  const div = /\)\s+\/\s+(?=\w+\()/.exec(expr);
  if (div) {
    const a = evalExpr(expr.slice(0, div.index + 1)), b = evalExpr(expr.slice(div.index + div[0].length));
    if (a.error || b.error) return a.error ? a : b;
    return { series: [{ metric: {}, f: (t) => (b.series[0].f(t) === 0 ? 0 : a.series[0].f(t) / b.series[0].f(t)) }] };
  }
  const hq = /^\s*histogram_quantile\(\s*([\d.]+)\s*,\s*sum\s+by\s*\(([\w, ]+)\)/.exec(expr);
  if (hq) {
    // latency quantile of the duration histogram: one series per service when grouped by service, else one overall
    const per = /\bservice\b/.test(hq[2]), q = Number(hq[1]);
    return { series: per ? SHOP.map((service, i) => ({ metric: { service }, f: (t) => (0.05 + i * 0.02) * (q > 0.9 ? 2 : 1) * (1 + 0.15 * Math.sin(t / 600000 + i)) })) : [{ metric: {}, f: (t) => 0.12 * (1 + 0.1 * Math.sin(t / 600000)) }] };
  }
  const name = Object.keys(METRICS).find((m) => new RegExp(`\\b${m}\\b`).test(expr));
  if (!name) return { error: `unknown metric in expression: ${expr}` };
  const m = METRICS[name];
  let series = Array.from({ length: m.n }, (_, i) => ({ metric: { __name__: name, ...m.labels(i) }, f: (t) => m.value(i, t) }));
  const ms = matchers(expr);
  if (ms.length) series = series.filter((s) => passes(s.metric, ms));
  const agg = /\b(sum|avg)\s+by\s*\(\s*([\w, ]+)\)/.exec(expr);
  const fold = (g, kind) => (t) => g.reduce((a, s) => a + s.f(t), 0) / (kind === "avg" ? g.length : 1);
  if (agg) {
    const keys = agg[2].split(",").map((k) => k.trim());
    const groups = new Map();
    for (const s of series) { const k = keys.map((x) => s.metric[x]).join("|"); (groups.get(k) ?? groups.set(k, []).get(k)).push(s); }
    series = [...groups.values()].map((g) => ({ metric: Object.fromEntries(keys.map((k) => [k, g[0].metric[k]])), f: fold(g, agg[1]) }));
  } else if (/^\s*(sum|avg)\s*\(/.test(expr)) { const src = series, kind = /^\s*avg/.test(expr) ? "avg" : "sum"; series = [{ metric: {}, f: fold(src, kind) }]; }
  return { series };
}

/** Start the fake. Returns { url, requests, stop }. `requests` records { method, path, form } for assertions. */
export async function startFakeProm() {
  const requests = [];
  const srv = createServer((req, res) => {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", () => {
      const u = new URL(req.url, "http://x");
      const form = new URLSearchParams(req.method === "POST" ? body : u.search);
      const path = u.pathname;
      requests.push({ method: req.method, path, form: Object.fromEntries(form), match: form.getAll("match[]") });
      const send = (code, j) => { res.writeHead(code, { "Content-Type": "application/json" }); res.end(JSON.stringify(j)); };
      const ok = (data) => send(200, { status: "success", data });
      if (path === "/api/v1/labels") return ok(LABELS);
      // what the sample data sink asks of a Prometheus before and after a write: no series yet, remote write accepted (the fake keeps nothing), nothing stored to look up
      if (path === "/api/v1/series") return ok([]);
      if (path === "/api/v1/write") { res.writeHead(204); return res.end(); }
      if (path === "/api/v1/query" && /^max_over_time\(max\(timestamp\(/.test(form.get("query") ?? "")) return ok({ resultType: "vector", result: [] });
      let m = /^\/api\/v1\/label\/([^/]+)\/values$/.exec(path);
      if (m) {
        const l = decodeURIComponent(m[1]);
        let names = Object.keys(METRICS);
        const sel = form.getAll("match[]")[0];
        if (l === "__name__") return ok(names);
        if (sel) names = names.filter((n) => new RegExp(`\\b${n}\\b`).test(sel));
        const vals = new Set();
        for (const n of names) for (let i = 0; i < METRICS[n].n; i++) { const v = METRICS[n].labels(i)[l]; if (v) vals.add(v); }
        return ok([...vals].sort());
      }
      if (path === "/api/v1/query" || path === "/api/v1/query_range") {
        const expr = form.get("query") ?? "";
        if (expr === "vector(1)") return ok({ resultType: "vector", result: [{ metric: {}, value: [Date.now() / 1000, "1"] }] });
        const r = evalExpr(expr);
        if (r.error) return send(400, { status: "error", errorType: "bad_data", error: r.error });
        if (path === "/api/v1/query") {
          const at = Number(form.get("time") ?? Date.now() / 1000);
          return ok({ resultType: "vector", result: r.series.map((s) => ({ metric: s.metric, value: [at, String(s.f(at * 1000))] })) });
        }
        const start = Number(form.get("start")), end = Number(form.get("end")), step = Number(form.get("step"));
        const vals = (f) => { const out = []; for (let t = start; t <= end; t += step) out.push([t, String(f(t * 1000))]); return out; };
        return ok({ resultType: "matrix", result: r.series.map((s) => ({ metric: s.metric, values: vals(s.f) })) });
      }
      return send(404, { status: "error", errorType: "not_found", error: "fake: no route " + path });
    });
  });
  await new Promise((r) => srv.listen(0, "127.0.0.1", r));
  return { url: `http://127.0.0.1:${srv.address().port}`, requests, stop: () => new Promise((r) => srv.close(r)) };
}
