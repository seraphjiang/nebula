// A fake OpenSearch that accepts sample data writes (X18): index create with mappings, bulk, mapping lookup, count and delete, all in
// memory. It keeps the documents so tests can compare two runs. Loopback only; the server under test needs ALLOW_LOOPBACK (fakedata.mjs).
import { createServer } from "node:http";
import { runPPL } from "./fakedata.mjs";

export async function startFakeSink() {
  const indices = new Map(); // name -> { marker, mapping, docs: Map(id -> doc) }
  const requests = [];
  const srv = createServer((req, res) => {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", () => {
      const send = (code, j) => { res.writeHead(code, { "Content-Type": "application/json" }); res.end(JSON.stringify(j)); };
      const url = req.url.split("?")[0], parts = url.split("/").filter(Boolean);
      requests.push({ method: req.method, path: url, auth: req.headers.authorization });
      if (req.method === "GET" && url === "/") return send(200, { name: "fake", version: { number: "2.17.0", distribution: "opensearch" } });
      if (req.method === "POST" && url === "/_plugins/_ppl") {
        // The sample documents can be read back with PPL (the dashboards templates query them): the fake answers the PPL subset of fakedata.mjs over the stored index.
        try {
          const q = String(JSON.parse(body).query), name = /^source\s*=\s*([\w.*-]+)/.exec(q)?.[1] ?? "";
          const ix = indices.get(name);
          if (!ix) return send(404, { error: { reason: "no such index " + name }, status: 404 });
          const docs = [...ix.docs.values()].map((d) => ({ ...d, "@timestamp": String(d["@timestamp"]).replace("T", " ").replace("Z", "") }));
          return send(200, runPPL(q, docs));
        } catch (e) { return send(400, { error: { reason: String(e.message) }, status: 400 }); }
      }
      if (req.method === "POST" && url === "/_bulk") {
        const lines = body.trim().split("\n");
        for (let i = 0; i < lines.length; i += 2) {
          const { index } = JSON.parse(lines[i]);
          indices.get(index._index)?.docs.set(index._id, JSON.parse(lines[i + 1]));
        }
        return send(200, { errors: false });
      }
      if (parts.length === 2 && parts[1] === "_mapping" && req.method === "GET") {
        const ix = indices.get(parts[0]);
        if (!ix) return send(404, { error: "index_not_found_exception" });
        return send(200, { [parts[0]]: { mappings: { _meta: ix.marker ? { "nebula-sample": ix.marker } : {} } } });
      }
      if (parts.length === 2 && parts[1] === "_count" && req.method === "GET") {
        const ix = indices.get(parts[0]);
        return ix ? send(200, { count: ix.docs.size }) : send(404, { error: "index_not_found_exception" });
      }
      if (parts.length === 1 && req.method === "PUT") {
        const b = JSON.parse(body || "{}");
        indices.set(parts[0], { marker: b.mappings?._meta?.["nebula-sample"] ?? null, mapping: b.mappings, docs: new Map() });
        return send(200, { acknowledged: true });
      }
      if (parts.length === 1 && req.method === "DELETE") { indices.delete(parts[0]); return send(200, { acknowledged: true }); }
      return send(404, { error: "fake: no route " + req.method + " " + url });
    });
  });
  await new Promise((r) => srv.listen(0, "127.0.0.1", r));
  return { url: `http://127.0.0.1:${srv.address().port}`, indices, requests, stop: () => new Promise((r) => srv.close(r)) };
}
