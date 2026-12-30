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

/** The flags each `nebula ...` command defines, read from the Go sources: the NewFlagSet name, then every fs.<Kind>("flag" ... up to the next function. */
function goFlags() {
  const dir = join(root, "cmd/nebula");
  const out = new Map(); // "ext pack" -> Set(flags)
  for (const f of readdirSync(dir).filter((x) => x.endsWith(".go") && !x.endsWith("_test.go"))) {
    const src = readFileSync(join(dir, f), "utf8");
    for (const m of src.matchAll(/flag\.NewFlagSet\(([^,]+),/g)) {
      const body = src.slice(m.index, (src.indexOf("\nfunc ", m.index) + 1 || src.length));
      const flags = new Set([...body.matchAll(/\bfs\.(?:String|Bool|Int|Int64|Uint|Float64|Duration|Var|StringVar|BoolVar|IntVar|DurationVar|Func|BoolFunc)\((?:&?\w+,\s*)?"([a-z][a-z-]*)"/g)].map((x) => x[1]));
      const lit = /^"([^"]+)"/.exec(m[1].trim())?.[1];
      const names = lit && !m[1].includes("+") ? [lit] : lit ? [] : ["ext scan", "scan repo", "scan rules"]; // dynamic names: the scan commands
      for (const n of names) out.set(n, new Set([...(out.get(n) ?? []), ...flags]));
    }
  }
  return out;
}
/** Subcommands from the switch statements of the code, not from a list kept here. */
function goSubcommands() {
  const main = read("cmd/nebula/main.go");
  const sw = (src, fn) => { const a = src.indexOf(fn); const body = src.slice(a, src.indexOf("\n}\n", a)); return [...body.matchAll(/case ((?:"[\w-]+"(?:, )?)+):/g)].flatMap((m) => [...m[1].matchAll(/"([\w-]+)"/g)].map((x) => x[1])); };
  const topFn = main.indexOf("switch os.Args[1]") >= 0 ? "switch os.Args[1]" : "switch";
  return { top: new Set(sw(main, topFn)), ext: new Set(sw(read("cmd/nebula/ext.go"), "func runExt")) };
}

test("every nebula subcommand and flag in the command blocks is one the code defines for that command", () => {
  const { top, ext } = goSubcommands();
  for (const c of ["serve", "dev", "ext", "config", "healthcheck", "version"]) assert.ok(top.has(c), `the parser found the ${c} command in cmd/nebula/main.go`);
  for (const c of ["new", "validate", "build", "dev", "keygen", "pack", "sign", "verify", "publish", "scan", "install"]) assert.ok(ext.has(c), `the parser found nebula ext ${c} in cmd/nebula/ext.go`);
  const flags = goFlags();
  const config = read("docs/CONFIG.md");
  const lines = blocks(all).filter((b) => /^(bash|sh|)$/.test(b.lang)).flatMap((b) => b.body.split("\n")).map((l) => l.trim());
  let seen = 0, flagged = 0;
  for (const l of lines) {
    const m = /^(?:[A-Z_]+=\S+ )*(?:bin\/)?nebula (\S+)(?: ([a-z][\w-]*))?(.*)$/.exec(l);
    if (!m) continue;
    seen++;
    assert.ok(top.has(m[1]), `nebula ${m[1]} is not a subcommand in cmd/nebula/main.go`);
    if (m[1] === "ext") assert.ok(ext.has(m[2]), `nebula ext ${m[2]} is not a subcommand in cmd/nebula/ext.go`);
    const key = m[1] === "ext" ? `ext ${m[2]}` : m[1];
    for (const f of l.matchAll(/\s--([a-z][a-z-]*)/g)) {
      flagged++;
      const own = flags.get(key) ?? new Set();
      // serve takes its settings as flags generated from the config keys (docs/CONFIG.md lists each as `--name`)
      const ok = own.has(f[1]) || (key === "serve" && config.includes("`--" + f[1] + "`"));
      assert.ok(ok, `--${f[1]} is not a flag of "nebula ${key}" (it defines: ${[...own].join(", ") || "none"})`);
    }
  }
  // X5: the author commands the guide teaches are real subcommands and each is shown in it
  for (const c of ["new", "validate", "build", "dev", "pack", "sign", "publish"]) assert.ok(text["EXTENSION-GUIDE"].includes("nebula ext " + c), `the extension guide shows nebula ext ${c}`);
  assert.ok(seen >= 6 && flagged >= 8, `found the command lines (${seen}) and flags (${flagged})`);
  // the parser itself: a flag of another command is not accepted (mutation guard)
  assert.ok(!(flags.get("ext pack") ?? new Set()).has("server"), "--server belongs to ext install and upload, not to ext pack");
  assert.ok((flags.get("ext install") ?? new Set()).has("server"));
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

test("the UI labels the guides use are in the label source of the screen they name, and the permission names are in the schema", () => {
  const walkText = (d, re) => { const out = []; const w = (x) => { for (const e of readdirSync(x, { withFileTypes: true })) { if (["node_modules", "dist", ".git", "fonts"].includes(e.name)) continue; const p = join(x, e.name); if (e.isDirectory()) w(p); else if (re.test(e.name)) out.push(readFileSync(p, "utf8")); } }; w(join(root, d)); return out.join("\n"); };
  // a label counts when it is a whole string literal or the whole text of a JSX element, not a substring of other text
  const literal = (code, l) => new RegExp("([\"'`])" + l.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + "\\1|>\\s*" + l.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + "\\s*<").test(code);
  const where = {
    "Setup token": walkText("shell/views", /^login\.tsx$/),
    "Store": walkText("shell/views", /^admin\.tsx$/),
    "Add a data source": walkText("extensions/datasources/web/src", /\.tsx$/),
    "New dashboard": walkText("extensions/dashboards/web/src", /\.tsx$/),
    "Add panel": walkText("extensions/dashboards/web/src", /\.tsx$/),
    "Run": walkText("extensions/explorer/web/src", /\.tsx$/),
  };
  for (const [label, code] of Object.entries(where)) assert.ok(literal(code, label), `the UI label "${label}" is not a whole label in the source of the screen the guide names`);
  // the navigation entries are the manifests' nav titles
  for (const [id, title] of [["datasources", "Data sources"], ["explorer", "Explorer"], ["dashboards", "Dashboards"]]) {
    const nav = JSON.parse(read(`extensions/${id}/nebula.json`)).contributes.nav;
    assert.ok(nav.some((n) => n.title === title), `extensions/${id} has no nav entry titled "${title}"`);
  }
  // every bold UI label of the getting started page is one of the checked ones: a new or renamed label cannot slip in unchecked
  const checked = new Set([...Object.keys(where), "Data sources", "Explorer", "Dashboards"]);
  for (const m of text["GETTING-STARTED"].matchAll(/\*\*([A-Z][^*]*)\*\*/g)) assert.ok(checked.has(m[1]), `the label "${m[1]}" in GETTING-STARTED.md is not checked against the UI source: add it to this test`);
  assert.ok(!literal("Run the search", "Run") && literal("<b>Run</b>", "Run"), "the label matcher takes whole labels only");
  const schema = read("schema/extension.manifest.schema.json");
  for (const p of ["kv", "datasource:", "http:", "agent:invoke", "agent:contribute", "page:capture", "page:context", "events:", "secret:", "mcp:", "notify:send", "alerts:read", "alerts:write", "alerts:silence", "access:share", "journey:emit"]) assert.ok(schema.includes(p), `permission ${p} is not in the manifest schema`);
});

test("no real looking secret in the guides: placeholders only", () => {
  const docsDir = join(root, "docs");
  const files = [];
  const w = (d) => { for (const e of readdirSync(d, { withFileTypes: true })) { const p = join(d, e.name); if (e.isDirectory()) w(p); else if (/\.md$/.test(e.name)) files.push(p); } };
  w(docsDir);
  const files2 = [...files, join(root, "README.md")];
  // The shapes of the secrets this product hands out, as one rule set for every doc: the API token, a mixed case base64url
  // run (setup token), a lower case base32 run (service identity credential) and a long hex run (key material).
  const hits = (t, own = true) => [
    ...[...t.matchAll(/nbl_[A-Za-z0-9_-]{20,}/g)].map((m) => "API token " + m[0].slice(0, 12) + "..."),
    // the mixed case rule is for the three guides: other docs hold ids and test names of that length
    ...(own ? [...t.matchAll(/[A-Za-z0-9_-]{32,}/g)] : []).map((m) => m[0]).filter((v) => !/^[0-9a-f]+$/.test(v) && /[a-z]/.test(v) && /[A-Z]/.test(v) && /\d/.test(v) && !v.startsWith("RW") && !v.startsWith("nbl_")).map((v) => "token shaped " + v.slice(0, 12) + "..."),
    ...[...t.matchAll(/(?<![A-Za-z0-9_-])[a-z2-7]{26,}(?![A-Za-z0-9_-])/g)].map((m) => m[0]).filter((v) => /[a-z]/.test(v) && /[2-7]/.test(v)).map((v) => "base32 secret " + v.slice(0, 8) + "..."),
    // a digest printed after the word sha256 and a trace id in a sample payload are public values, anything else hex is a key
    ...[...t.matchAll(/(?<!sha256\s+|traceId"\s*:\s*")(?<![A-Za-z0-9_-])[0-9a-f]{32,}(?![A-Za-z0-9_-])/g)].map((m) => m[0]).filter((v) => /[a-f]/.test(v) && /\d/.test(v)).map((v) => "hex secret " + v.slice(0, 8) + "..."),
  ];
  // The fixtures are built here, so this file holds no token shaped literal itself.
  const api = ["nbl_gZfKBd40McgS6XgV", "MC5_VtP6XyuR_58KRTKD6ZiHnPc"].join("");
  const setup = ["-Wq-5zK1-hvWWLDEL", "5FLshoKMSrOSRb9"].join("");
  const b32 = ["mfrggzdf", "mzthi3tpnr", "uwy3dp", "nzsxg4a"].join("");
  const hex = ["9f86d081884c7d65", "9a2feaa0c55ad015", "a3bf4f1b2b0b822c"].join("");
  assert.deepEqual(hits("a " + api + " b"), ["API token nbl_gZfKBd40..."], "the check sees an API token");
  assert.ok(hits(`{"token":"${setup}"}`).length > 0, "the check sees a setup token");
  assert.ok(hits(`identity key ${b32}`).length > 0, "the check sees a base32 secret");
  assert.ok(hits(`key: ${hex}`).length > 0, "the check sees a hex secret");
  assert.deepEqual(hits(`sha256 ${hex}${hex}`), [], "a digest after sha256 is public");
  assert.deepEqual(hits("nbl_<43 characters, shown once> <setup-token-printed-at-start>"), []);
  for (const f of files2) {
    const t = readFileSync(f, "utf8");
    assert.deepEqual(hits(t, /GETTING-STARTED|EXTENSION-GUIDE|API-GUIDE/.test(f)), [], `${f.slice(root.length + 1)} shows a secret: use a placeholder such as nbl_<your-token>`);
  }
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
    // anchors: in this page, and in the other pages a link points at
    const slugs = (md) => [...md.matchAll(/^#{1,6} (.+)$/gm)].map((h) => h[1].toLowerCase().replace(/[^\w\s-]/g, "").trim().replace(/\s+/g, "-"));
    for (const m of text[g].matchAll(/\]\(([^)#\s]*)#([^)]+)\)/g)) {
      if (/^https?:/.test(m[1])) continue;
      const target = m[1] ? readFileSync(resolve(root, "docs", m[1]), "utf8") : text[g];
      assert.ok(slugs(target).includes(m[2]), `${g}.md links ${m[1]}#${m[2]}, which is not a heading of the target`);
    }
  }
  const readme = read("README.md");
  for (const g of GUIDES) assert.ok(readme.includes(`docs/${g}.md`), `README.md does not link docs/${g}.md`);
});
