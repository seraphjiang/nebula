// A tiny fake OpenSearch for UI tests that must always run (no Docker): GET / (test connection) and the PPL and SQL endpoints,
// over a deterministic set of log documents. It understands only what the tests send: `source=<index>`, `where f = 'v'` (also !=, like(f, '%x%') and (f = 'a' or f = 'b')), `head N`,
// `stats count() by span(@timestamp, 5m|1h|...)`, `stats count() by <field>`, `sort`, `fields`, and a couple of SQL shapes.
// Loopback only; the nebula server under test needs NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.1/32 to reach it (operator policy).
import { createServer } from "node:http";

const SERVICES = ["frontend", "checkout", "payment", "inventory", "auth"];
const LEVELS = ["INFO", "INFO", "INFO", "WARN", "ERROR", "DEBUG"];

/** 60 docs, one every 50 seconds, so all fall in the last hour ending at `end`; every ERROR carries a trace_id, other rows sometimes. */
export function makeDocs(end = Date.now(), n = 60) {
  const docs = [];
  for (let i = 0; i < n; i++) {
    const level = LEVELS[i % LEVELS.length], service = SERVICES[i % SERVICES.length];
    const t = new Date(end - (n - i) * 50000);
    docs.push({
      "@timestamp": t.toISOString().replace("T", " ").replace("Z", ""), service, severity_text: level, severity_number: { DEBUG: 5, INFO: 9, WARN: 13, ERROR: 17 }[level],
      body: `${service} handled request ${1000 + i} ${level === "ERROR" ? "failed with status 500" : "ok"}`,
      trace_id: level === "ERROR" || i % 3 === 0 ? (0xabc000 + i).toString(16).padStart(32, "0") : null, span_id: (0x1000 + i).toString(16).padStart(16, "0"),
      host: `${service}-${i % 3 + 1}`, attributes: { http_route: "/" + service, http_status: level === "ERROR" ? 500 : 200 },
    });
  }
  return docs;
}
const COLS = [["@timestamp", "timestamp"], ["service", "keyword"], ["severity_text", "keyword"], ["severity_number", "integer"], ["body", "text"], ["trace_id", "keyword"], ["span_id", "keyword"], ["host", "keyword"], ["attributes", "struct"]];
const asResult = (cols, rows) => ({ schema: cols.map(([name, type]) => ({ name, type })), datarows: rows, total: rows.length, size: rows.length });
const SPAN_MS = { s: 1000, m: 60000, h: 3600000, d: 86400000 };
const iso = (ms) => new Date(ms).toISOString().replace("T", " ").replace("Z", "");

export function runPPL(text, docs) {
  const cmds = text.split("|").map((s) => s.trim());
  if (!/^source\s*=/.test(cmds[0])) throw new Error("fake: PPL must start with source=");
  let rows = docs;
  for (const c of cmds.slice(1)) {
    let m;
    if ((m = /^where\s+`?([\w@.]+)`?\s*=\s*'([^']*)'$/i.exec(c))) rows = rows.filter((d) => String(d[m[1]]) === m[2]);
    else if ((m = /^where\s+`?([\w@.]+)`?\s*!=\s*'([^']*)'$/i.exec(c))) rows = rows.filter((d) => String(d[m[1]]) !== m[2]);
    else if (/^where\s+like\(`?[\w@.]+`?,\s*'%[^']*%'\)(\s+or\s+like\(`?[\w@.]+`?,\s*'%[^']*%'\))*$/i.test(c)) { // like(f, '%a%') or like(f, '%b%'): any word, any case (OpenSearch's like ignores case)
      const alts = c.replace(/^where\s+/i, "").split(/\s+or\s+/i).map((x) => /^like\(`?([\w@.]+)`?,\s*'%([^']*)%'\)$/i.exec(x));
      rows = rows.filter((d) => alts.some((a) => String(d[a[1]] ?? "").toLowerCase().includes(a[2].toLowerCase())));
    }
    else if ((m = /^where\s+like\(`?([\w@.]+)`?,\s*'%([^']*)%'\)$/i.exec(c))) rows = rows.filter((d) => String(d[m[1]] ?? "").toLowerCase().includes(m[2].toLowerCase()));
    else if ((m = /^where\s+\((.+)\)$/i.exec(c)) && /^[\w@.]+ = '[^']*'( or [\w@.]+ = '[^']*')*$/i.test(m[1])) { const alts = m[1].split(/ or /i).map((x) => /^([\w@.]+) = '([^']*)'$/.exec(x)); rows = rows.filter((d) => alts.some((a) => String(d[a[1]]) === a[2])); }
    else if (/^where\s+`?@timestamp`?\s*(>=|<|>|<=)/i.test(c)) continue; // the server's time filter: the fake serves its whole window
    else if ((m = /^head\s+(\d+)$/i.exec(c))) rows = rows.slice(0, Number(m[1]));
    else if ((m = /^stats\s+count\(\)(?:\s+as\s+`?(\w+)`?)?(?:\s+by\s+(.+))?$/i.exec(c))) {
      // count() with an optional alias, grouped by any mix of span(@timestamp, 5m) and plain fields (the shapes the dashboards templates use)
      const name = m[1] ?? "count()";
      const groups = (m[2] ? m[2].split(/,(?![^(]*\))/) : []).map((g) => g.trim()).map((g) => {
        const sp = /^span\(@timestamp,\s*(\d+)([smhd])\)(?:\s+as\s+`?([\w@]+)`?)?$/i.exec(g);
        if (sp) { const ms = Number(sp[1]) * SPAN_MS[sp[2]]; return { name: sp[3] ?? `span(@timestamp,${sp[1]}${sp[2]})`, type: "timestamp", key: (d) => Math.floor(Date.parse(d["@timestamp"].replace(" ", "T") + "Z") / ms) * ms, show: iso }; }
        const f = /^`?([\w.]+)`?$/.exec(g);
        if (!f) throw new Error("fake: unsupported PPL group: " + g);
        return { name: f[1], type: "keyword", key: (d) => String(d[f[1]]), show: (v) => v };
      });
      const by = new Map();
      for (const d of rows) { const ks = groups.map((g) => g.key(d)); const k = JSON.stringify(ks); const e = by.get(k) ?? { ks, n: 0 }; e.n++; by.set(k, e); }
      if (!groups.length) return asResult([[name, "integer"]], [[rows.length]]);
      const out = [...by.values()].sort((x, y) => (x.ks[0] < y.ks[0] ? -1 : x.ks[0] > y.ks[0] ? 1 : 0));
      return asResult([[name, "integer"], ...groups.map((g) => [g.name, g.type])], out.map((e) => [e.n, ...e.ks.map((k, i) => groups[i].show(k))]));
    } else if (/^sort\b/i.test(c) || /^fields\b/i.test(c)) { /* order and projection are not needed by the tests */ }
    else throw new Error("fake: unsupported PPL command: " + c);
  }
  return asResult(COLS, rows.map((d) => COLS.map(([k]) => d[k] ?? null)));
}
function runSQL(text, docs) {
  let m;
  if ((m = /select\s+(\w+)\s*,\s*count\(\*\)\s+(?:as\s+)?(\w+)\s+from\s+\S+\s+group\s+by\s+\1/i.exec(text))) {
    const by = new Map();
    for (const d of docs) by.set(String(d[m[1]]), (by.get(String(d[m[1]])) ?? 0) + 1);
    return asResult([[m[1], "keyword"], [m[2], "integer"]], [...by]);
  }
  if (/^select\s+\*\s+from\s+\S+/i.test(text)) { const l = /limit\s+(\d+)/i.exec(text); return asResult(COLS, docs.slice(0, l ? Number(l[1]) : docs.length).map((d) => COLS.map(([k]) => d[k] ?? null))); }
  throw new Error("fake: unsupported SQL: " + text);
}

/** Start the fake. Returns { url, requests, docs, stop }. `requests` records { method, path, body } for assertions. */
/** `known`: names a PPL or SQL `source=` may use (plain indices, aliases, data streams). When given, any other source answers 404 index_not_found like a real cluster, and `_cat/indices/<pattern>` lists `indices` (the concrete names behind them: an alias and a data stream never appear by their own name). */
export async function startFakeOpenSearch({ docs = makeDocs(), known = null, indices = [] } = {}) {
  const requests = [];
  const srv = createServer((req, res) => {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", () => {
      const send = (code, j) => { res.writeHead(code, { "Content-Type": "application/json" }); res.end(JSON.stringify(j)); };
      const url = req.url.split("?")[0];
      let b = {};
      try { b = body ? JSON.parse(body) : {}; } catch { /* not json */ }
      requests.push({ method: req.method, path: url, body: b });
      try {
        if (req.method === "GET" && url === "/") return send(200, { name: "fake", version: { number: "2.17.0", distribution: "opensearch" } });
        if (known && req.method === "GET" && url.startsWith("/_cat/indices")) { const pat = decodeURIComponent(url.slice("/_cat/indices/".length) || "*"); const re = new RegExp("^" + pat.split(",").map((x) => x.replace(/[.+?^${}()|[\]\\]/g, "\\$&").replace(/\*/g, ".*")).join("|") + "$"); return send(200, indices.filter((n) => re.test(n)).map((n) => ({ index: n, health: "green", status: "open", pri: "1", rep: "0", "docs.count": "10", "store.size": "1000" }))); }
        if (known && req.method === "POST" && url === "/_plugins/_ppl") { const m = /^\s*source\s*=\s*([^\s|]+)/.exec(String(b.query)); if (!m || !known.includes(m[1])) return send(404, { error: { type: "index_not_found_exception", reason: "no such index [" + (m?.[1] ?? "") + "]" }, status: 404 }); }
        if (req.method === "POST" && url === "/_plugins/_ppl") return send(200, runPPL(String(b.query), docs));
        if (req.method === "POST" && url === "/_plugins/_sql") return send(200, runSQL(String(b.query), docs));
        return send(404, { error: "fake: no route " + req.method + " " + url });
      } catch (e) { return send(400, { error: { reason: String(e.message) }, status: 400 }); }
    });
  });
  await new Promise((r) => srv.listen(0, "127.0.0.1", r));
  return { url: `http://127.0.0.1:${srv.address().port}`, requests, docs, stop: () => new Promise((r) => srv.close(r)) };
}
export const ALLOW_LOOPBACK = { NEBULA_CONNECTORS_ALLOWED_RANGES: "127.0.0.1/32" };
