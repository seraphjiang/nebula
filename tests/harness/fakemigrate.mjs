// A fake OpenSearch for the migration UI tests (M9.6). It plays both roles of the migrate OpenSearch adapters:
//   source: _cat/indices, _mapping, min/max aggregation, _count, scroll search in a time window (documents are given at start)
//   target: index create, _bulk (index and create ops, keyed by _id), _count, search by ids, _refresh
// `delayMs` slows every scroll page so a test can pause a run midway. Loopback only (the server under test needs ALLOW_LOOPBACK from fakedata.mjs).
import { createServer } from "node:http";

/** n log documents of index `name`, one per minute, the last one `endAgo` ms before now. */
export function shopDocs(n = 120, endAgo = 5 * 60000, now = Date.now()) {
  const docs = [];
  for (let i = 0; i < n; i++) {
    const t = new Date(now - endAgo - (n - 1 - i) * 60000).toISOString();
    docs.push({ id: "doc-" + i, src: { "@timestamp": t, body: `order ${i} ${i % 10 === 0 ? "failed" : "ok"}`, severity_text: i % 10 === 0 ? "ERROR" : "INFO", service: "checkout", host: "web-1" } });
  }
  return docs;
}

export async function startFakeMigrate({ index = "shop-logs", docs = [] } = {}) {
  const store = new Map(); // index -> Map(id -> source)
  if (docs.length) store.set(index, new Map(docs.map((d) => [d.id, d.src])));
  const state = { delayMs: 0, requests: [], auth: [] };
  const inWindow = (src, q) => {
    const r = q?.bool?.filter?.find((f) => f.range)?.range?.["@timestamp"];
    if (!r) return true;
    const t = Date.parse(src["@timestamp"]);
    return (!r.gte || t >= Date.parse(r.gte)) && (!r.lt || t < Date.parse(r.lt));
  };
  const srv = createServer((req, res) => {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", async () => {
      const send = (code, j) => { res.writeHead(code, { "Content-Type": "application/json" }); res.end(JSON.stringify(j)); };
      const url = new URL(req.url, "http://x"), path = url.pathname, parts = path.split("/").filter(Boolean);
      state.requests.push(req.method + " " + path);
      state.auth.push(req.headers.authorization ?? "");
      const j = () => { try { return JSON.parse(body || "{}"); } catch { return {}; } };
      if (req.method === "GET" && path === "/") return send(200, { name: "fake", version: { number: "2.17.0", distribution: "opensearch" } });
      if (req.method === "GET" && path.startsWith("/_cat/indices")) return send(200, [...store].map(([name, m]) => ({ index: name, "docs.count": String(m.size) })));
      if (req.method === "POST" && path === "/_bulk") {
        const lines = body.trim().split("\n");
        for (let i = 0; i < lines.length; i += 2) {
          const meta = JSON.parse(lines[i]), op = meta.index ?? meta.create;
          if (!store.has(op._index)) store.set(op._index, new Map());
          store.get(op._index).set(op._id, JSON.parse(lines[i + 1]));
        }
        return send(200, { errors: false, items: [] });
      }
      if (req.method === "POST" && path === "/_search/scroll") return send(200, { _scroll_id: "s1", hits: { hits: [] } });
      if (req.method === "DELETE" && path === "/_search/scroll") return send(200, {});
      const idx = decodeURIComponent(parts[0] ?? "");
      if (parts.length === 1 && req.method === "PUT") { if (!store.has(idx)) store.set(idx, new Map()); return send(200, { acknowledged: true }); }
      if (parts[1] === "_refresh") return send(200, {});
      if (parts[1] === "_mapping" && req.method === "GET") {
        if (!store.has(idx)) return send(404, { error: "index_not_found_exception" });
        return send(200, { [idx]: { mappings: { properties: { "@timestamp": { type: "date" }, body: { type: "text" }, severity_text: { type: "keyword" }, service: { type: "keyword" }, host: { type: "keyword" } } } } });
      }
      const m = store.get(idx);
      if (parts[1] === "_count" && req.method === "POST") return send(200, { count: m ? [...m.values()].filter((s) => inWindow(s, j().query)).length : 0 });
      if (parts[1] === "_search" && req.method === "POST") {
        const b = j();
        if (!m) return send(404, { error: "index_not_found_exception" });
        if (b.aggs) {
          const ts = [...m.values()].map((s) => Date.parse(s["@timestamp"]));
          return send(200, { aggregations: { lo: { value: Math.min(...ts) }, hi: { value: Math.max(...ts) } } });
        }
        if (b.query?.ids) return send(200, { hits: { hits: b.query.ids.values.filter((id) => m.has(id)).map((id) => ({ _id: id, _source: m.get(id) })) } });
        if (state.delayMs) await new Promise((r) => setTimeout(r, state.delayMs));
        const hits = [...m].filter(([, s]) => inWindow(s, b.query)).map(([id, s]) => ({ _id: id, _source: s }));
        return send(200, { _scroll_id: "s1", hits: { hits } });
      }
      return send(404, { error: "fake: no route " + req.method + " " + path });
    });
  });
  await new Promise((r) => srv.listen(0, "127.0.0.1", r));
  return { url: `http://127.0.0.1:${srv.address().port}`, store, state, count: (i) => store.get(i)?.size ?? 0, stop: () => new Promise((r) => srv.close(r)) };
}
