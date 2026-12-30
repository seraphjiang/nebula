// X4 drift guard for docs/GETTING-STARTED.md, docs/EXTENSION-GUIDE.md and docs/API-GUIDE.md. The guides were written from real runs; this test keeps them true:
//  - code blocks marked `file=<path>` are the files themselves (the worked example),
//  - the example builds and its manifest validates against the schema,
//  - every `npm run`, `make`, `nebula` subcommand and flag, route, manifest key and UI label the guides name still exists,
//  - the generated route table of the API guide is the one the spec produces (UPDATE_DOCS=1 rewrites it),
//  - every relative link resolves and the README links the three guides.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, writeFileSync, existsSync, readdirSync, mkdtempSync, mkdirSync, copyFileSync, rmSync } from "node:fs";
import { resolve, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { tmpdir } from "node:os";
import YAML from "yaml";
import { buildExt } from "../../scripts/build.mjs";
import { checkManifest } from "../../packages/testkit/src/conformance.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const GUIDES = ["GETTING-STARTED", "EXTENSION-GUIDE", "API-GUIDE"];
const text = Object.fromEntries(GUIDES.map((g) => [g, readFileSync(join(root, "docs", g + ".md"), "utf8")]));
const all = Object.values(text).join("\n");
const read = (p) => readFileSync(join(root, p), "utf8");

/** Fenced blocks: { lang, info, body }. */
function blocks(md) {
  return [...md.matchAll(/^```([^\n]*)\n([\s\S]*?)^```$/gm)].map((m) => ({ info: m[1].trim(), lang: m[1].trim().split(/\s+/)[0], body: m[2] }));
}

test("code blocks marked file= are the files of the worked example", () => {
  let n = 0;
  for (const g of GUIDES) for (const b of blocks(text[g])) {
    const f = /\bfile=(\S+)/.exec(b.info)?.[1];
    if (!f) continue;
    n++;
    assert.equal(b.body.trimEnd(), read(f).trimEnd(), `${g}.md shows ${f}, but the file differs: update the guide or the file`);
  }
  assert.ok(n >= 5, "the guide shows the example files (found " + n + ")");
});

test("the worked example builds and its manifest validates", async () => {
  const tmp = mkdtempSync(join(tmpdir(), "docs-ex-"));
  try {
    mkdirSync(join(tmp, "web"), { recursive: true });
    await buildExt("docs/examples/hello-extension", root, { outDir: join(tmp, "web") });
    copyFileSync(join(root, "docs/examples/hello-extension/nebula.json"), join(tmp, "nebula.json"));
    const r = checkManifest(tmp);
    assert.deepEqual(r.errors, [], "manifest: " + r.errors.join("; "));
    const js = readFileSync(join(tmp, "web/index.js"), "utf8");
    assert.ok(/from\s*"@nebula\/sdk"/.test(js) && !js.includes("debounceRendering"), "the build uses the shared SDK and carries no preact of its own");
  } finally { rmSync(tmp, { recursive: true, force: true }); }
});

test("every npm script and make target the guides name exists", () => {
  const scripts = JSON.parse(read("package.json")).scripts;
  const targets = new Set([...read("Makefile").matchAll(/^([a-z-]+):/gm)].map((m) => m[1]));
  const used = [...all.matchAll(/\bnpm run ([\w:.-]+)/g)].map((m) => m[1]);
  assert.ok(used.length > 0);
  for (const s of used) assert.ok(scripts[s], `npm run ${s} is not a script of package.json`);
  const made = [...all.matchAll(/^make ([a-z-]+)|`make ([a-z-]+)/gm)].map((m) => m[1] ?? m[2]);
  assert.ok(made.length > 0);
  for (const t of made) assert.ok(targets.has(t), `make ${t} is not a Makefile target`);
});

test("every nebula subcommand and flag in the command blocks exists", () => {
  const src = readdirSync(join(root, "cmd/nebula")).filter((f) => f.endsWith(".go") && !f.endsWith("_test.go")).map((f) => read("cmd/nebula/" + f)).join("\n");
  const config = read("docs/CONFIG.md");
  const top = new Set([...src.matchAll(/nebula (serve|dev|config|keys|access|identity|provision|migrate|center|ext|scan|healthcheck|version)\b/g)].map((m) => m[1]));
  const lines = blocks(all).filter((b) => /^(bash|sh|)$/.test(b.lang)).flatMap((b) => b.body.split("\n")).map((l) => l.trim());
  let seen = 0;
  for (const l of lines) {
    const m = /^(?:[A-Z_]+=\S+ )*(?:bin\/)?nebula (\w+)(?: (\w[\w-]*))?(.*)$/.exec(l);
    if (!m) continue;
    seen++;
    assert.ok(top.has(m[1]), `nebula ${m[1]} is not a subcommand`);
    if (m[1] === "ext") assert.ok(new RegExp(`nebula ext ${m[2]}\\b`).test(src), `nebula ext ${m[2]} is not a subcommand`);
    for (const f of m[3].matchAll(/\s--([a-z][a-z-]*)/g)) {
      assert.ok(new RegExp(`"${f[1]}"`).test(src) || config.includes("`--" + f[1] + "`"), `flag --${f[1]} of "${l.slice(0, 60)}" is not defined`);
    }
  }
  assert.ok(seen >= 6, "found the command lines (" + seen + ")");
});

test("every route the guides name is in the OpenAPI spec (or is one of the few documented outside it)", () => {
  const spec = YAML.parse(read("api/openapi.yaml"));
  const templates = Object.keys(spec.paths).map((p) => ({ p, re: new RegExp("^" + p.replace(/\{[^}]+\}/g, "[^/]+") + "$") }));
  const outside = new Set(["/healthz", "/openapi.json", "/auth/setup", "/auth/login"]);
  const goSrc = (d) => readdirSync(join(root, d)).filter((f) => f.endsWith(".go") && !f.endsWith("_test.go")).map((f) => read(d + "/" + f)).join("\n");
  const served = goSrc("core/server/auth") + goSrc("core/server/httpapi") + goSrc("cmd/nebula");
  for (const o of ["/healthz", "/auth/setup", "/auth/login"]) assert.ok(served.includes(o), `${o} is served by the server code`);
  const found = [];
  for (const m of all.matchAll(/\b(GET|POST|PUT|PATCH|DELETE) (\/[A-Za-z0-9_./{}:-]+)/g)) found.push([m[1], m[2]]);
  for (const m of all.matchAll(/-X (GET|POST|PUT|PATCH|DELETE) https?:\/\/[^/\s]+(\/[A-Za-z0-9_./{}:-]+)/g)) found.push([m[1], m[2]]);
  for (const m of all.matchAll(/curl -s(?: -i)? (?:-H "[^"]*" )?'?https?:\/\/[^/\s']+(\/[A-Za-z0-9_./{}:-]+)/g)) found.push(["GET", m[1]]);
  assert.ok(found.length >= 15, "found the routes (" + found.length + ")");
  for (const [method, p] of found) {
    if (outside.has(p)) continue;
    const hit = templates.find((t) => t.re.test(p));
    assert.ok(hit, `${method} ${p} is not in api/openapi.yaml`);
    assert.ok(spec.paths[hit.p][method.toLowerCase()], `${method} ${hit.p} is not an operation of the spec`);
  }
});

test("every manifest key the guides name is in the schema", () => {
  const schema = JSON.parse(read("schema/extension.manifest.schema.json"));
  const props = schema.properties;
  const used = [...new Set([...text["EXTENSION-GUIDE"].matchAll(/`((?:contributes|web|server|engines)\.[A-Za-z]+)`/g)].map((m) => m[1]))];
  assert.ok(used.length >= 12, "found manifest keys (" + used.length + ")");
  for (const k of used) {
    const [top, sub] = k.split(".");
    assert.ok(props[top]?.properties?.[sub], `${k} is not in schema/extension.manifest.schema.json`);
  }
  for (const k of ["id", "name", "version", "publisher", "engines", "web", "server", "contributes", "permissions", "dependencies", "provides"]) assert.ok(props[k], k);
});

test("the UI labels and permission names the guides use are in the code", () => {
  const files = [];
  const walk = (d) => { for (const e of readdirSync(d, { withFileTypes: true })) { if (["node_modules", "dist", ".git"].includes(e.name)) continue; const p = join(d, e.name); if (e.isDirectory()) walk(p); else if (/\.(tsx?|json)$/.test(e.name)) files.push(p); } };
  for (const d of ["shell", "extensions"]) walk(join(root, d));
  const code = files.map((f) => readFileSync(f, "utf8")).join("\n");
  for (const label of ["Setup token", "Add a data source", "New dashboard", "Add panel", "Run", "Data sources", "Explorer", "Dashboards", "Store"]) assert.ok(code.includes(label), `the UI label "${label}" is not in the shell or an extension`);
  const schema = read("schema/extension.manifest.schema.json");
  for (const p of ["kv", "datasource:", "http:", "agent:invoke", "agent:contribute", "page:capture", "page:context", "events:", "secret:", "mcp:", "notify:send", "alerts:read", "alerts:write", "alerts:silence", "access:share", "journey:emit"]) assert.ok(schema.includes(p), `permission ${p} is not in the manifest schema`);
});

// ---- the generated route table of the API guide ----
function apiTable() {
  const spec = YAML.parse(read("api/openapi.yaml"));
  const rows = [];
  for (const [path, item] of Object.entries(spec.paths)) for (const [method, op] of Object.entries(item)) {
    if (!["get", "post", "put", "patch", "delete"].includes(method)) continue;
    if (!(op.tags ?? []).some((t) => ["auth", "datasources", "query"].includes(t))) continue;
    const authz = op["x-nebula-authz"]?.check ?? "";
    rows.push(`| ${method.toUpperCase()} | \`${path}\` | ${op["x-nebula-scope"] ?? "none"} | ${authz || "none"} | ${(op.summary ?? op.operationId ?? "").replace(/\|/g, "/").replace(/\.$/, "")} |`);
  }
  return ["| Method | Path | Scope | Check | What it does |", "|---|---|---|---|---|", ...rows].join("\n");
}

test("the route table of docs/API-GUIDE.md is the one generated from api/openapi.yaml", () => {
  const f = join(root, "docs/API-GUIDE.md");
  const md = readFileSync(f, "utf8");
  const re = /<!-- api-table:start -->\n([\s\S]*?)<!-- api-table:end -->/;
  assert.ok(re.test(md), "the table markers are in the guide");
  const want = apiTable() + "\n";
  if (process.env.UPDATE_DOCS === "1") { writeFileSync(f, md.replace(re, `<!-- api-table:start -->\n${want}<!-- api-table:end -->`)); return; }
  assert.equal(md.match(re)[1], want, "the table is out of date: run UPDATE_DOCS=1 node --test tests/unit/docs-guides.test.mjs");
});

test("relative links in the guides resolve, and the README links all three", () => {
  for (const g of GUIDES) {
    for (const m of text[g].matchAll(/\]\(([^)#\s]+)(#[^)]*)?\)/g)) {
      if (/^(https?:|mailto:)/.test(m[1])) continue;
      assert.ok(existsSync(resolve(root, "docs", m[1])), `${g}.md links ${m[1]}, which does not exist`);
    }
    // in page anchors
    for (const m of text[g].matchAll(/\]\(#([^)]+)\)/g)) {
      const heads = [...text[g].matchAll(/^#{1,3} (.+)$/gm)].map((h) => h[1].toLowerCase().replace(/[^\w\s-]/g, "").trim().replace(/\s+/g, "-"));
      assert.ok(heads.includes(m[1]), `${g}.md links #${m[1]}, which is not a heading`);
    }
  }
  const readme = read("README.md");
  for (const g of GUIDES) assert.ok(readme.includes(`docs/${g}.md`), `README.md does not link docs/${g}.md`);
});
