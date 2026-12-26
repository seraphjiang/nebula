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
const LABELS = ["__name__", "instance", "job", "method", "service"];

function evalExpr(expr) {
  if (/boom/.test(expr)) return { error: `1:1: parse error: unexpected "boom"` };
  if (/nothing_here/.test(expr)) return { series: [] };
  const name = Object.keys(METRICS).find((m) => new RegExp(`\\b${m}\\b`).test(expr));
  if (!name) return { error: `unknown metric in expression: ${expr}` };
  const m = METRICS[name];
  let series = Array.from({ length: m.n }, (_, i) => ({ metric: { __name__: name, ...m.labels(i) }, f: (t) => m.value(i, t) }));
  const filter = /\{\s*service\s*=\s*"([^"]*)"/.exec(expr);
  if (filter) series = series.filter((s) => s.metric.service === filter[1]);
  const by = /\bsum\s+by\s*\(\s*([\w, ]+)\)/.exec(expr);
  if (by) {
    const keys = by[1].split(",").map((k) => k.trim());
    const groups = new Map();
    for (const s of series) { const k = keys.map((x) => s.metric[x]).join("|"); (groups.get(k) ?? groups.set(k, []).get(k)).push(s); }
    series = [...groups.values()].map((g) => ({ metric: Object.fromEntries(keys.map((k) => [k, g[0].metric[k]])), f: (t) => g.reduce((a, s) => a + s.f(t), 0) }));
  } else if (/^\s*sum\s*\(/.test(expr)) { const src = series; series = [{ metric: {}, f: (t) => src.reduce((a, s) => a + s.f(t), 0) }]; }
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
