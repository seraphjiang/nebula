// README architecture diagrams (docs/diagrams): typed JSON sources follow the subset of the Archify JSON IR we use,
// every image the README embeds exists, and no diagram text carries internal details (public repo).
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync, existsSync, statSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { buildSite } from "../../scripts/ci/site.mjs";
import { makeLive, isLive } from "../../scripts/lib/diagrams-live.mjs";

const root = join(dirname(fileURLToPath(import.meta.url)), "..", "..");
const dir = join(root, "docs", "diagrams");
const srcDir = join(dir, "src");
const sources = readdirSync(srcDir).filter((f) => f.endsWith(".json")).sort();
const COMPONENT_TYPES = ["frontend", "backend", "database", "cloud", "security", "messagebus", "external"];
const VARIANTS = ["default", "emphasis", "security", "dashed", "return"];
const ID = /^[a-zA-Z][a-zA-Z0-9_-]*$/;
const DOTS = ["cyan", "emerald", "violet", "amber", "rose", "orange", "slate"];
const load = (f) => JSON.parse(readFileSync(join(srcDir, f), "utf8"));

/** Structural check of one source. Returns a list of problems (empty = valid). */
export function validate(d, stem) {
  const bad = [];
  const need = (c, m) => { if (!c) bad.push(m); };
  need(["architecture", "sequence", "workflow"].includes(d.diagram_type), "diagram_type must be architecture, sequence or workflow");
  need(d.schema_version === (d.diagram_type === "workflow" ? 2 : 1), "schema_version");
  need(typeof d.meta?.title === "string" && d.meta.title.length > 0 && d.meta.title.length <= 92, "meta.title (1..92)");
  need(d.meta?.output === `${stem}.html`, `meta.output must be ${stem}.html (portable relative path)`);
  need(d.meta?.quality_profile === "showcase" || d.meta?.quality_profile === "standard", "meta.quality_profile");
  const ids = new Set();
  const uniq = (arr, what) => { for (const x of arr || []) { need(ID.test(x.id || ""), `${what} id ${x.id}`); need(!ids.has(`${what}:${x.id}`), `duplicate ${what} ${x.id}`); ids.add(`${what}:${x.id}`); } };
  let nodes, links;
  if (d.diagram_type === "architecture") {
    nodes = d.components; links = d.connections;
    need(d.layout?.mode === "grid", "layout.mode grid");
    uniq(nodes, "node");
    const cells = new Set();
    for (const c of nodes || []) {
      need(COMPONENT_TYPES.includes(c.type), `type of ${c.id}`);
      need(Number.isInteger(c.row) && c.row >= 0 && Number.isInteger(c.col) && c.col >= 0 && c.col <= 11, `row/col of ${c.id}`);
      need(!cells.has(`${c.row},${c.col}`), `two components in cell ${c.row},${c.col}`); cells.add(`${c.row},${c.col}`);
      need((c.sublabel || "").length <= 48, `sublabel too long: ${c.id}`);
    }
    for (const b of d.boundaries || []) {
      need(["region", "security-group"].includes(b.kind), "boundary kind");
      need(b.wraps?.length > 0 && b.wraps.every((w) => (nodes || []).some((n) => n.id === w)), `boundary ${b.label} wraps unknown ids`);
    }
  } else if (d.diagram_type === "sequence") {
    nodes = d.participants; links = d.messages;
    need((nodes || []).length >= 2, "two participants at least");
    uniq(nodes, "node");
    for (const c of nodes || []) need(COMPONENT_TYPES.includes(c.type), `type of ${c.id}`);
    for (const m of links || []) need(Number.isFinite(m.y) && m.y >= 160, `message ${m.id} y`);
  } else {
    nodes = d.nodes; links = d.edges;
    const lanes = new Set((d.lanes || []).map((l) => l.id));
    need(lanes.size > 0, "lanes");
    uniq(nodes, "node");
    for (const c of nodes || []) { need(COMPONENT_TYPES.includes(c.type), `type of ${c.id}`); need(lanes.has(c.lane), `lane of ${c.id}`); need(Number.isInteger(c.col) && c.col >= 0 && c.col <= 5, `col of ${c.id}`); }
    for (const id of d.mainPath || []) need((nodes || []).some((n) => n.id === id), `mainPath id ${id}`);
  }
  need((nodes || []).length >= 2 && (links || []).length >= 1, "nodes and links");
  for (const l of links || []) {
    const known = (id) => (nodes || []).some((n) => n.id === id);
    need(known(l.from) && known(l.to), `link ${l.id} references an unknown id`);
    need(l.variant === undefined || VARIANTS.includes(l.variant), `variant of ${l.id}`);
    need((l.label || "").length <= 36, `label too long: ${l.id}`);
  }
  for (const c of d.cards || []) need(DOTS.includes(c.dot) && c.title && Array.isArray(c.items), "card shape");
  return bad;
}

test("there are seven diagram sources and each has its generated files", () => {
  assert.equal(sources.length, 7);
  for (const f of sources) {
    const stem = f.replace(/\.json$/, "");
    for (const p of [`${stem}.html`, `img/${stem}-light.svg`, `img/${stem}-dark.svg`, `img/${stem}-light.png`, `img/${stem}-light.webp`, `img/${stem}-dark.webp`]) {
      assert.ok(existsSync(join(dir, p)), `docs/diagrams/${p} is missing`);
    }
    assert.match(readFileSync(join(dir, `img/${stem}-light.svg`), "utf8").trimStart(), /^(<\?xml[^>]*\?>\s*)?<svg\b/);
    assert.ok(statSync(join(dir, `img/${stem}-light.png`)).size < 400_000, "PNG fallback stays small");
    for (const t of ["light", "dark"]) {
      const b = readFileSync(join(dir, `img/${stem}-${t}.webp`));
      assert.ok(b.length < 1.5 * 1024 * 1024, `${stem}-${t}.webp over 1.5 MB`);
      assert.equal(b.subarray(0, 4).toString(), "RIFF"); assert.equal(b.subarray(8, 12).toString(), "WEBP");
      assert.ok(b.includes("ANIM") && b.includes("ANMF"), `${stem}-${t}.webp is not animated`);
      assert.ok(!/\/(?:home|Users|tmp|opt)\/[\w.-]|ubuntu/.test(b.toString("latin1")), `${stem}-${t}.webp embeds a path or user name`);
    }
    assert.ok(isLive(readFileSync(join(dir, `${stem}.html`), "utf8")), `${stem}.html does not start in Live motion (node scripts/diagrams-live.mjs)`);
  }
});

for (const f of sources) {
  test(`${f} is a valid source`, () => assert.deepEqual(validate(load(f), f.replace(/\.json$/, "")), []));
}

test("the validator rejects broken sources (negative)", () => {
  const d = structuredClone(load(sources[0]));
  d.connections[0].to = "nope";
  assert.ok(validate(d, sources[0].replace(/\.json$/, "")).some((m) => m.includes("unknown id")));
  const e = structuredClone(load(sources[0]));
  e.components[1].row = e.components[0].row; e.components[1].col = e.components[0].col;
  assert.ok(validate(e, sources[0].replace(/\.json$/, "")).some((m) => m.includes("two components")));
  assert.ok(validate({}, "x").length > 3);
});

test("README embeds every diagram and every referenced image or page exists", () => {
  const readme = readFileSync(join(root, "README.md"), "utf8");
  assert.match(readme, /^## Architecture$/m);
  const refs = [...readme.matchAll(/(?:src|srcset|href)="(docs\/diagrams\/[^"]+)"|\]\((docs\/diagrams\/[^)]+)\)/g)].map((m) => m[1] || m[2]);
  assert.ok(refs.length >= 7 * 5, `expected many diagram references, got ${refs.length}`);
  for (const r of refs) assert.ok(existsSync(join(root, r)), `README references missing file ${r}`);
  for (const f of sources) {
    const stem = f.replace(/\.json$/, "");
    for (const p of [`docs/diagrams/${stem}.html`, `docs/diagrams/img/${stem}-light.svg`, `docs/diagrams/img/${stem}-dark.svg`, `docs/diagrams/img/${stem}-light.webp`, `docs/diagrams/img/${stem}-dark.webp`]) assert.ok(refs.includes(p), `README does not reference ${p}`);
    // The live page comes first under each animation, the raw HTML second.
    const cap = readme.split("\n").find((l) => l.includes(`docs/diagrams/${stem}.html)`) && l.includes("Open the live diagram"));
    assert.ok(cap, `no caption for ${stem}`);
    assert.ok(cap.indexOf("https://seraphjiang.github.io/nebula/diagrams/") >= 0 && cap.indexOf("Open the live diagram") < cap.indexOf("interactive HTML"), `live link must come first for ${stem}`);
  }
});

// Internal details that must not appear in a public diagram.
const FORBIDDEN = [
  [/\/(?:home|Users|root|tmp|opt|var)\/[\w.-]/, "absolute path"],
  [/[A-Za-z]:\\\\?(?:Users|Windows)/, "windows path"],
  [/\b(?:\d{1,3}\.){3}\d{1,3}\b/, "ip address"],
  [/(?<![\w.])[a-z0-9-]+(?:\.[a-z0-9-]+)*\.(?:com|net|org|io|dev|ai|cloud|internal|local|lan|corp|amazonaws\.com)\b/i, "hostname"],
  [/(?<!\d)\d{12}(?!\d)/, "12 digit account id"],
  [/\bAKIA[A-Z0-9]{12,}\b|\bsk-[A-Za-z0-9]{16,}|\bgh[pousr]_\w{20,}|-----BEGIN/, "secret shape"],
  [/[\w.+-]+@[\w-]+\.[\w.-]+/, "email address"],
];
const strings = (v, out = []) => { if (typeof v === "string") out.push(v); else if (v && typeof v === "object") for (const x of Object.values(v)) strings(x, out); return out; };

for (const f of sources) {
  test(`${f} text has no hostnames, paths, account ids or names`, () => {
    for (const s of strings(load(f))) for (const [re, what] of FORBIDDEN) assert.ok(!re.test(s), `${what} in diagram text: ${s}`);
  });
}

test("generated html and svg carry no absolute paths or hostnames of the build machine", () => {
  const files = [...readdirSync(dir).filter((f) => f.endsWith(".html")).map((f) => join(dir, f)), ...readdirSync(join(dir, "img")).filter((f) => f.endsWith(".svg")).map((f) => join(dir, "img", f))];
  for (const p of files) {
    const text = readFileSync(p, "utf8").replace(/data:[a-z/+-]+;base64,[A-Za-z0-9+/=]+/g, "data:");
    for (const re of [/\/(?:home|Users|tmp)\/[\w.-]+/, /\bubuntu\b/, /\/opt\/[\w.-]+\//]) assert.ok(!re.test(text), `${p}: ${re}`);
  }
});

test("the forbidden-text scan catches each kind (negative)", () => {
  for (const s of ["/ho" + "me/alice/x", "host.example.com", "10.0.0.1", "123456789012", "a@b.co", "AKIAABCDEFGHIJKLMNOP"]) {
    assert.ok(FORBIDDEN.some(([re]) => re.test(s)), s);
  }
  for (const s of ["api/openapi.yaml", "nebula.json", "@nebula/sdk", "/v1/query", "ctx.api.fetch", "OpenAPI 3.1 under /v1"]) {
    assert.ok(!FORBIDDEN.some(([re]) => re.test(s)), `false positive: ${s}`);
  }
});

test("Pages assembly contains the diagrams page and every iframe target exists", () => {
  const files = buildSite({ prev: {}, maxHistory: 5, diagramsDir: dir });
  const page = files["diagrams/index.html"];
  assert.ok(page, "diagrams/index.html missing from the site");
  const frames = [...page.matchAll(/<iframe\b[^>]*>/g)].map((m) => m[0]);
  assert.equal(frames.length, sources.length);
  for (const tag of frames) {
    const src = /src="([^"]+)"/.exec(tag)?.[1];
    assert.ok(src && !/^[a-z]+:|^\//.test(src), `iframe src must be relative: ${tag}`);
    assert.ok(`diagrams/${src}` in files, `iframe target ${src} not in the site`);
    assert.match(tag, /\btitle="[^"]+"/, "iframe needs a title");
    assert.ok(page.includes(`<a href="${src}">Open`), `no full screen link for ${src}`);
  }
  assert.match(page, /<meta name="viewport"/); assert.match(page, /prefers-color-scheme:dark/); assert.match(page, /<html lang="en"/);
  assert.ok(files["index.html"].includes("diagrams/index.html"), "results page links the diagrams page");
  assert.ok(Object.keys(buildSite({ prev: {}, maxHistory: 5 })).every((f) => !f.startsWith("diagrams/")), "no diagrams without a directory");
});

test("makeLive patches once, is idempotent and refuses unknown viewer code (negative)", () => {
  const html = "x readerPaused=readStored()!=='live'; y if(readerPaused)localStorage.removeItem(STORAGE_KEY);\nelse localStorage.setItem(STORAGE_KEY,'live'); z";
  const live = makeLive(html);
  assert.ok(isLive(live) && !isLive(html));
  assert.equal(makeLive(live), live);
  assert.throws(() => makeLive("<html></html>"), /Archify changed/);
});
