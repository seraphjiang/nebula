// A fake OpenSearch for the Trace extension UI tests (always on, no Docker): GET / and POST /_plugins/_ppl over a small deterministic set of traces
// and logs, answering exactly the PPL shapes the extension builds (docs/TRACE.md): where with and/or, eval err, stats by trace_id or service, rename,
// sort, head, fields. Anything else is a 400 so a changed query shape fails loudly. Loopback only (NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.1/32).
import { createServer } from "node:http";

export const T1 = "a1b2c3d4e5f60718293a4b5c6d7e8f90"; // checkout with a payment error, 400 ms
export const T2 = "0f1e2d3c4b5a69788796a5b4c3d2e1f0"; // quick product listing
export const T3 = "99aa88bb77cc66dd55ee44ff33001122"; // slow search, no error
const hex16 = (n) => n.toString(16).padStart(16, "0");

/** Spans relative to `now`; OpenSearch demo column names (see docs/DEVDATA.md). */
export function makeSpans(now = Date.now()) {
  const out = [];
  const add = (trace, id, parent, service, name, offset, dur, status, kind, attrs = {}) =>
    out.push({ "@timestamp": new Date(now - 20 * 60000 + offset).toISOString(), trace_id: trace, span_id: hex16(id), parent_span_id: parent ? hex16(parent) : "", service, name, duration_ms: dur, status_code: status, kind, attributes: attrs });
  add(T1, 1, 0, "frontend", "GET /checkout", 0, 400, "OK", "SERVER", { http_route: "/checkout" });
  add(T1, 2, 1, "auth", "verify", 5, 10, "OK", "SERVER", {});
  add(T1, 3, 1, "checkout", "POST /checkout", 20, 360, "OK", "SERVER", { http_route: "/checkout" });
  add(T1, 4, 3, "payment", "charge", 60, 240, "ERROR", "SERVER", { http_route: "/charge", events: [{ name: "exception", time: new Date(now - 20 * 60000 + 200).toISOString(), attributes: { message: "card declined" } }] });
  add(T1, 5, 3, "inventory", "reserve", 310, 50, "OK", "SERVER", {});
  add(T2, 16, 0, "frontend", "GET /products", 60000, 30, "OK", "SERVER", { http_route: "/products" });
  add(T2, 17, 16, "inventory", "list", 60005, 20, "OK", "SERVER", {});
  add(T3, 32, 0, "frontend", "GET /search", 120000, 900, "OK", "SERVER", { http_route: "/search" });
  add(T3, 33, 32, "search", "query", 120050, 800, "OK", "SERVER", {});
  return out;
}
export function makeLogs(now = Date.now()) {
  const l = (trace, span, offset, service, sev, body) => ({ "@timestamp": new Date(now - 20 * 60000 + offset).toISOString(), trace_id: trace, span_id: hex16(span), service, severity_text: sev, body });
  return [l(T1, 1, 1, "frontend", "INFO", "checkout started"), l(T1, 4, 200, "payment", "ERROR", "card declined by issuer"), l(T1, 3, 380, "checkout", "WARN", "order not created"), l(T2, 16, 60001, "frontend", "INFO", "products listed")];
}

const unq = (v) => (v.startsWith("'") ? v.slice(1, -1).replace(/''/g, "'").replace(/\\\\/g, "\\") : Number(v));
function splitTop(text, sep) { // split on `sep` outside single quotes and parentheses
  const parts = []; let cur = "", depth = 0, q = false;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (q) { cur += c; if (c === "'") { if (text[i + 1] === "'") { cur += "'"; i++; } else q = false; } continue; }
    if (c === "'") { q = true; cur += c; continue; }
    if (c === "(") depth++; if (c === ")") depth--;
    if (depth === 0 && text.startsWith(sep, i)) { parts.push(cur.trim()); cur = ""; i += sep.length - 1; continue; }
    cur += c;
  }
  parts.push(cur.trim()); return parts;
}
const get = (d, f) => (f.startsWith("attributes.") ? d.attributes?.[f.slice(11)] : d[f]);
function cond(c) {
  c = c.trim();
  if (/^\(/.test(c)) throw new Error("fake: PPL 2.x cannot parse a parenthesised group here: " + c); // the real engine rejects it (found on the live stack)
  const m = /^([\w.@]+)\s*(=|!=|>=|<=)\s*('(?:[^']|'')*'|-?[\d.]+)$/.exec(c);
  if (!m) throw new Error("fake: unsupported condition: " + c);
  const [, f, op, raw] = m, v = unq(raw);
  return (d) => { const x = get(d, f); return op === "=" ? String(x ?? "") === String(v) : op === "!=" ? String(x ?? "") !== String(v) : op === ">=" ? Number(x) >= v : Number(x) <= v; };
}
const result = (cols, rows) => ({ schema: cols.map(([name, type]) => ({ name, type })), datarows: rows, total: rows.length, size: rows.length });
const pct = (a, p) => { const s = [...a].sort((x, y) => x - y); return s.length ? s[Math.min(s.length - 1, Math.ceil((p / 100) * s.length) - 1)] : 0; };
const TRACE_COLS = [["duration_ms", "double"], ["parent_span_id", "keyword"], ["trace_id", "keyword"], ["@timestamp", "timestamp"], ["status_code", "keyword"], ["span_id", "keyword"], ["kind", "keyword"], ["service", "keyword"], ["name", "keyword"], ["attributes", "struct"]];
const LOG_COLS = [["@timestamp", "timestamp"], ["service", "keyword"], ["severity_text", "keyword"], ["body", "text"], ["trace_id", "keyword"], ["span_id", "keyword"]];

export function runPPL(text, spans, logs) {
  const cmds = splitTop(text, " | ");
  const m0 = /^source=([\w.*-]+)$/.exec(cmds[0]);
  if (!m0) throw new Error("fake: PPL must start with source=<index>");
  const isLogs = m0[1] === "otel-logs-demo";
  if (!isLogs && m0[1] !== "otel-traces-demo") throw new Error("fake: unknown index " + m0[1]);
  let rows = isLogs ? logs : spans, cols = isLogs ? LOG_COLS : TRACE_COLS, errField = false;
  for (const c of cmds.slice(1)) {
    let m;
    if ((m = /^where (.*)$/.exec(c))) {
      if (/^`?@timestamp`?\s*(>=|<=|<|>)/.test(m[1])) continue; // the server's time filter: the fake serves its whole window
      const ors = splitTop(m[1], " or ");
      if (ors.length > 1) { const alts = ors.map(cond); rows = rows.filter((d) => alts.some((a) => a(d))); } else { const tests = splitTop(m[1], " and ").map(cond); rows = rows.filter((d) => tests.every((t) => t(d))); }
    } else if (/^eval err = if\(upper\(status_code\) = 'ERROR', 1, 0\)$/.test(c)) errField = true;
    else if ((m = /^stats (.*) by (trace_id|service)$/.exec(c))) {
      const key = m[2], groups = new Map();
      for (const d of rows) (groups.get(d[key]) ?? groups.set(d[key], []).get(d[key])).push(d);
      const aggs = splitTop(m[1], ", ").map((a) => /^(count\(\)|sum\(err\)|max\(duration_ms\)|min\(@timestamp\)|avg\(duration_ms\)|percentile\(duration_ms, (\d+)\)) as (\w+)$/.exec(a) ?? (() => { throw new Error("fake: unsupported aggregate " + a); })());
      if (!errField && aggs.some((a) => a[1] === "sum(err)")) throw new Error("fake: sum(err) without eval err");
      const out = [];
      for (const [k, ds] of groups) out.push([...aggs.map((a) => {
        const f = a[1], durs = ds.map((d) => d.duration_ms);
        if (f === "count()") return ds.length; if (f === "sum(err)") return ds.filter((d) => d.status_code === "ERROR").length;
        if (f.startsWith("max")) return Math.max(...durs); if (f.startsWith("avg")) return durs.reduce((x, y) => x + y, 0) / durs.length;
        if (f.startsWith("min")) return ds.map((d) => d["@timestamp"]).sort()[0]; return pct(durs, Number(a[2]));
      }), k]);
      cols = [...aggs.map((a) => [a[3], a[1] === "min(@timestamp)" ? "timestamp" : "double"]), [key, "keyword"]]; rows = out; rows.__array = true;
    } else if ((m = /^rename (\w+) as (\w+)$/.exec(c))) cols = cols.map(([n, t]) => [n === m[1] ? m[2] : n, t]);
    else if ((m = /^sort (-\s*)?([@\w.]+)$/.exec(c))) {
      const i = cols.findIndex(([n]) => n === m[2]);
      const val = (r) => (rows.__array ? r[i] : r[m[2]]); const sgn = m[1] ? -1 : 1;
      const keep = rows.__array; rows = [...rows].sort((a, b) => (val(a) > val(b) ? 1 : val(a) < val(b) ? -1 : 0) * sgn); if (keep) rows.__array = true;
    } else if ((m = /^head (\d+)$/.exec(c))) { const keep = rows.__array; rows = rows.slice(0, Number(m[1])); if (keep) rows.__array = true; }
    else if ((m = /^fields (.*)$/.exec(c))) { const names = m[1].split(",").map((s) => s.trim()); cols = names.map((n) => cols.find(([x]) => x === n) ?? (() => { throw new Error("fake: no field " + n); })()); }
    else throw new Error("fake: unsupported PPL command: " + c);
  }
  return result(cols, rows.__array ? rows : rows.map((d) => cols.map(([k]) => d[k] ?? null)));
}

/** Start the fake. Returns { url, requests, stop }: `requests` records { path, query } of every PPL call. */
export async function startFakeTraces({ now = Date.now() } = {}) {
  const spans = makeSpans(now), logs = makeLogs(now), requests = [];
  const srv = createServer((req, res) => {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", () => {
      const send = (code, j) => { res.writeHead(code, { "Content-Type": "application/json" }); res.end(JSON.stringify(j)); };
      const url = req.url.split("?")[0];
      let b = {}; try { b = body ? JSON.parse(body) : {}; } catch { /* not json */ }
      if (req.method === "GET" && url === "/") return send(200, { name: "fake", version: { number: "2.17.0", distribution: "opensearch" } });
      if (req.method === "POST" && url === "/_plugins/_ppl") {
        requests.push({ path: url, query: String(b.query) });
        try { return send(200, runPPL(String(b.query), spans, logs)); } catch (e) { return send(400, { error: { reason: String(e.message) }, status: 400 }); }
      }
      return send(404, { error: "fake: no route " + req.method + " " + url });
    });
  });
  await new Promise((r) => srv.listen(0, "127.0.0.1", r));
  return { url: `http://127.0.0.1:${srv.address().port}`, requests, spans, logs, stop: () => new Promise((r) => srv.close(r)) };
}
