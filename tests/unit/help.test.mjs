// X30 help: the safe markdown (script, onerror, javascript: and friends are inert), the contributes.help point (topics are validated and their
// files resolved to same-origin URLs), the HelpRegistry behind ctx.help (permission, one viewer, route matching), and the shipped topics
// (every section named in a manifest exists in its markdown file, every video has captions and a transcript, no raw HTML anywhere).
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, mkdirSync, rmSync, readFileSync, existsSync, statSync } from "node:fs";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { Window } from "happy-dom";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const win = new Window({ url: "http://localhost/" });
for (const k of ["document", "Node", "Element", "HTMLElement", "Event", "MouseEvent", "CSSStyleSheet", "SVGElement"]) { try { globalThis[k] = win[k]; } catch { /* read-only */ } }
globalThis.window = win;
mkdirSync(join(root, "dist"), { recursive: true });
const out = mkdtempSync(join(root, "dist/help-unit-"));
process.on("exit", () => rmSync(out, { recursive: true, force: true }));
async function load(entry) {
  const outfile = join(out, entry.replace(/[\\/.]/g, "_") + ".mjs");
  await build({ entryPoints: [join(root, entry)], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent", jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" },
    alias: { "@nebula/ui": join(root, "packages/ui/src/index.ts"), "@nebula/sdk": join(root, "packages/sdk/src/index.ts") }, external: ["happy-dom", "preact", "preact/*"] });
  return import(pathToFileURL(outfile).href);
}
const MD = await load("extensions/help/web/src/markdown.ts");
const DOCS = await load("extensions/help/web/src/docs.ts");
const PL = await load("extensions/help/web/src/page-label.ts");
const RENDER = await load("extensions/help/web/src/render.tsx");
const HELP = await load("packages/sdk/src/help.ts");
const { render, h } = await import("preact");

const draw = (src) => {
  const host = win.document.createElement("div");
  win.document.body.append(host);
  const env = { base: "", go() {}, helpHref: (t, s) => `/help/${t}` + (s ? "?s=" + s : "") };
  render(h(RENDER.Blocks, { blocks: MD.parseMarkdown(src), env }), host);
  const html = host.innerHTML;
  return { host, html };
};

// ---- markdown: hostile input stays inert ----
test("raw HTML in markdown is text, never an element", () => {
  for (const evil of ['<script>alert(1)</script>', '<img src=x onerror="alert(1)">', '<iframe src="https://evil.example"></iframe>', '<a href="javascript:alert(1)">x</a>', '<svg onload=alert(1)>', '<style>*{display:none}</style>']) {
    const { host, html } = draw(`## Title\n\nBefore ${evil} after\n\n- item ${evil}\n\n> quote ${evil}\n\n\`\`\`\n${evil}\n\`\`\``);
    for (const tag of ["script", "img", "iframe", "svg", "style", "object", "embed", "video", "form"]) assert.equal(host.querySelectorAll(tag).length, 0, `${tag} from ${evil}`);
    assert.equal(host.querySelectorAll("a").length, 0, `no link from ${evil}`);
    assert.ok(!/<(script|img|iframe|svg|style)[\s>]/i.test(host.textContent) || html.includes("&lt;"), "the text is escaped");
    for (const el of host.querySelectorAll("*")) for (const a of el.getAttributeNames()) assert.ok(!/^on/i.test(a), `no ${a} attribute`);
  }
});

test("javascript:, data:, vbscript:, http:, protocol-relative and relative targets are not links", () => {
  for (const t of ["javascript:alert(1)", "JaVaScRiPt:alert(1)", " javascript:alert(1)", "java\tscript:alert(1)", "data:text/html,<script>alert(1)</script>", "vbscript:msgbox(1)", "http://example.com/", "//evil.example/x", "\\\\evil\\x", "file:///etc/passwd", "relative/path", "../up", "blob:https://x/1", "https://user:pw@example.com/", "https://", "/a/../b", "/%2e%2e/x", "/x%5cy", "mailto:a@b.c", "help:Bad_Topic", "help:", "#frag"]) {
    assert.equal(MD.classifyHref(t), null, t);
    const { host } = draw(`See [the label](${t}) now.`);
    assert.equal(host.querySelectorAll("a").length, 0, `no anchor for ${t}`);
    assert.match(host.textContent, /the label/, "the text stays");
    assert.ok(!host.textContent.includes(t) || t === "#frag" || t.length < 8, "the address is not shown as a link");
  }
});

test("allowed targets: same-site path, https without credentials, help topic", () => {
  assert.deepEqual(MD.classifyHref("/explorer?q=a"), { kind: "site", href: "/explorer?q=a" });
  assert.deepEqual(MD.classifyHref("https://example.com/docs?x=1"), { kind: "external", href: "https://example.com/docs?x=1" });
  assert.deepEqual(MD.classifyHref("help:traces#waterfall"), { kind: "help", topic: "traces", section: "waterfall" });
  const { host } = draw("[ext](https://example.com/a) and [site](/traces) and [guide](help:metrics#chart)");
  const a = [...host.querySelectorAll("a")];
  assert.equal(a.length, 3);
  assert.equal(a[0].getAttribute("target"), "_blank");
  assert.match(a[0].getAttribute("rel"), /noopener/);
  assert.match(a[0].getAttribute("rel"), /noreferrer/);
  assert.equal(a[1].getAttribute("target"), null);
  assert.equal(a[2].getAttribute("href"), "/help/metrics?s=chart");
});

test("images are not drawn: the alt text is, the address is not", () => {
  const { host } = draw("Look ![a chart](https://evil.example/x.png) and ![x](javascript:alert(1))");
  assert.equal(host.querySelectorAll("img").length, 0);
  assert.match(host.textContent, /a chart/);
  assert.ok(!host.textContent.includes("evil.example"));
});

test("markdown structure: headings with ids, lists, code, emphasis; unmatched markers stay literal", () => {
  const b = MD.parseMarkdown("intro\n\n## One {#first}\n\ntext **bold** *em* `code`\n\n1. a\n2. b\n\n- x\n- y\n\n## One\n\n```\n<b>raw</b>\n```\n\n5 * 3 = 15 and a_b_c ** unmatched");
  const hs = b.filter((x) => x.t === "h");
  assert.deepEqual(hs.map((x) => x.id), ["first", "one"]);
  assert.equal(b.filter((x) => x.t === "ol").length, 1);
  assert.equal(b.find((x) => x.t === "code").v, "<b>raw</b>");
  const last = b[b.length - 1];
  assert.equal(MD.inlineText(last.c), "5 * 3 = 15 and a_b_c ** unmatched");
  const secs = MD.splitSections(b);
  assert.deepEqual(secs.map((s) => s.id), ["", "first", "one"]);
});

test("a huge or deeply nested source does not hang or blow the stack", () => {
  const t0 = Date.now();
  MD.parseMarkdown("*".repeat(50_000) + "[".repeat(50_000) + "`".repeat(50_000) + "**a**".repeat(5_000));
  MD.parseMarkdown("[a](".repeat(10_000) + "x" + ")".repeat(10_000));
  MD.parseMarkdown("***".repeat(20_000));
  assert.ok(Date.now() - t0 < 4000, "parsed in " + (Date.now() - t0) + " ms");
  assert.ok(JSON.stringify(MD.parseMarkdown("x".repeat(500_000))).length < 100_000, "only the first 64 KB is read");
});

// ---- search ----
test("search ranks titles, ANDs the words, finds sections and builds highlight pieces", () => {
  const t = (id, title, kw = []) => ({ id, title, summary: id + " summary", keywords: kw, routes: [], sections: [], videos: [], contentUrl: "/x", order: 1, extensionId: "x" });
  const topics = [t("a", "Alpha guide", ["logs"]), t("b", "Beta guide")];
  const docs = new Map([["a", { sections: [{ id: "", title: "", blocks: [], text: "intro words" }, { id: "dash", title: "Dash", blocks: [], text: "the zebra crossing is here" }] }], ["b", { sections: [{ id: "z", title: "Zebra", blocks: [], text: "nothing" }] }]]);
  const r = DOCS.search("zebra", topics, docs);
  assert.deepEqual(r.map((x) => x.topic.id + "#" + x.section), ["b#z", "a#dash"]);
  assert.equal(DOCS.search("zebra crossing", topics, docs).length, 1);
  assert.equal(DOCS.search("   ", topics, docs).length, 0);
  assert.equal(DOCS.search("logs", topics, docs)[0].section, "");
  // X25.51: every hit says where it is; the intro of a topic and the topic itself do not look alike
  const both = DOCS.search("alpha", topics, new Map([["a", { sections: [{ id: "", title: "", blocks: [], text: "alpha intro" }] }], ["b", { sections: [] }]]));
  assert.equal(both.length, 2);
  assert.deepEqual(both.map((h) => h.crumb).sort(), ["Alpha guide › Introduction", "Guide"]);
  assert.equal(new Set(both.map((h) => h.crumb + "|" + h.title)).size, 2);
  assert.deepEqual(DOCS.marks("The Zebra", "zebra"), [{ v: "The ", hit: false }, { v: "Zebra", hit: true }]);
});

// ---- the contributes.help point ----
const base = "/nebula";
const ext = (id, help, version = "1.2.3") => ({ id, version, manifest: { contributes: { help } } });
const ok = { id: "t1", title: "Topic", content: "web/help/t1.md", routes: ["/t1"], sections: [{ id: "s1", title: "S" }], videos: [{ id: "v", title: "V", src: "web/media/v.webm", captions: "web/media/v.vtt", transcript: "web/media/v.txt", seconds: 40 }] };

test("topics from manifests resolve to same-origin extension URLs", () => {
  const [t] = HELP.helpTopicsFromManifests([ext("acme.docs", [ok])], base);
  assert.equal(t.contentUrl, "/nebula/ext/acme.docs/1.2.3/web/help/t1.md");
  assert.equal(t.videos[0].src, "/nebula/ext/acme.docs/1.2.3/web/media/v.webm");
  assert.equal(t.extensionId, "acme.docs");
});

test("a topic or file that is not a plain file under web/ of the right type is dropped", () => {
  const bad = (over) => HELP.helpTopicsFromManifests([ext("acme.docs", [{ ...ok, ...over }])], base);
  for (const content of ["https://evil.example/x.md", "//evil.example/x.md", "web/../nebula.json", "web/help/../../x.md", "/web/x.md", "web/x.html", "web/x.md?x=1", "web//x.md", "nebula.json", "web/x.js", "web/.md", "javascript:alert(1).md", 5, null]) assert.equal(bad({ content }).length, 0, String(content));
  assert.equal(bad({ id: "Bad Id" }).length, 0);
  assert.equal(bad({ title: "" }).length, 0);
  // a video with a bad file (or without captions or transcript) is not offered; the topic stays
  const t = bad({ videos: [{ ...ok.videos[0], src: "https://evil.example/v.webm" }, { ...ok.videos[0], id: "w", captions: "web/media/v.js" }, { id: "x", title: "X", src: "web/media/v.webm" }] });
  assert.equal(t.length, 1); assert.equal(t[0].videos.length, 0);
  assert.deepEqual(bad({ routes: ["/ok", "http://evil", "/UP", "//x", "ok"] })[0].routes, ["/ok"]);
});

test("the first topic with an id wins; another extension cannot replace it", () => {
  const r = HELP.helpTopicsFromManifests([ext("one", [ok]), ext("two", [{ ...ok, title: "Hijacked" }])], base);
  assert.equal(r.length, 1); assert.equal(r[0].title, "Topic"); assert.equal(r[0].extensionId, "one");
});

test("safeSitePath keeps only same-site paths", () => {
  assert.equal(HELP.safeSitePath("/explorer?q=1"), "/explorer?q=1");
  for (const p of ["//evil.example", "https://evil.example", "/a/../b", "\\x", "/a b", "javascript:1", "", 5, "/" + "a".repeat(400)]) assert.equal(HELP.safeSitePath(p), undefined, String(p));
});

// ---- ctx.help (the registry) ----
test("HelpRegistry: no viewer means open() is false; one viewer; permission needed; routes match the longest prefix", () => {
  const topics = HELP.helpTopicsFromManifests([ext("acme.docs", [ok, { ...ok, id: "t2", routes: ["/t1/deep"] }])], base);
  const reg = new HELP.HelpRegistry(topics);
  reg.currentPath = () => "/t1/deep/x?y=1";
  const viewerCtx = reg.api("acme.viewer", ["help:viewer"]), other = reg.api("acme.other", []);
  assert.equal(viewerCtx.open("t1"), false);
  assert.equal(viewerCtx.canOpen("t1"), false);
  assert.throws(() => other.registerViewer(() => {}), /help:viewer/);
  const seen = [];
  const d = viewerCtx.registerViewer((t) => seen.push(t));
  assert.equal(viewerCtx.canOpen("t1"), true); assert.equal(other.canOpen("t1"), true);
  assert.equal(viewerCtx.canOpen("nope"), false);
  assert.equal(viewerCtx.open("t1", "s1"), true);
  assert.equal(viewerCtx.open("t1", "Bad Section!"), true);
  assert.equal(viewerCtx.open("nope"), false);
  assert.deepEqual(seen, [{ topic: "t1", section: "s1", from: "/t1/deep/x?y=1" }, { topic: "t1", from: "/t1/deep/x?y=1" }]);
  assert.equal(viewerCtx.forRoute().id, "t2");
  assert.equal(viewerCtx.forRoute("/t1/other").id, "t1");
  assert.equal(viewerCtx.forRoute("/t1x"), undefined);
  assert.throws(() => reg.api("acme.second", ["help:viewer"]).registerViewer(() => {}), /already shows help/);
  d.dispose();
  assert.equal(viewerCtx.canOpen("t1"), false);
  let n = 0; const sub = other.onChange(() => n++); reg.api("acme.viewer", ["help:viewer"]).registerViewer(() => {}); assert.equal(n, 1); sub.dispose();
});

test("a viewer that throws does not break the page that asked for help", () => {
  const reg = new HELP.HelpRegistry(HELP.helpTopicsFromManifests([ext("acme.docs", [ok])], base));
  const a = reg.api("v", ["help:viewer"]);
  a.registerViewer(() => { throw new Error("boom"); });
  const orig = console.error; console.error = () => {};
  try { assert.equal(a.open("t1"), false); } finally { console.error = orig; }
});

// ---- the shipped help ----
const man = JSON.parse(readFileSync(join(root, "extensions/help/nebula.json"), "utf8"));
const read = (p) => readFileSync(join(root, "extensions/help", p), "utf8");

// X25.46: the topics of every first-party extension (the Help extension has the product topics, the pages that are extensions bring their own).
import { readdirSync } from "node:fs";
const ALL = readdirSync(join(root, "extensions")).filter((d) => existsSync(join(root, "extensions", d, "nebula.json"))).map((d) => ({ dir: d, man: JSON.parse(readFileSync(join(root, "extensions", d, "nebula.json"), "utf8")) })).filter((e) => e.man.contributes?.help?.length);
const allTopics = ALL.flatMap((e) => e.man.contributes.help);

test("every shipped topic: markdown exists, its sections match the manifest, no raw HTML, only allowed links", () => {
  for (const { dir, man: m } of ALL) {
    const topics = HELP.helpTopicsFromManifests([{ id: m.id, version: m.version, manifest: m }], "");
    assert.equal(topics.length, m.contributes.help.length, `${dir}: the schema and the host agree on every topic`);
    for (const t of m.contributes.help) {
      const src = readFileSync(join(root, "extensions", dir, t.content), "utf8");
      assert.doesNotMatch(src, /<\/?[a-z][^>]*>/i, `${t.id}: no HTML tags in the markdown`);
      assert.doesNotMatch(src, /!\[/, `${t.id}: no images`);
      const ids = MD.parseMarkdown(src).filter((b) => b.t === "h" && b.level === 2).map((b) => b.id);
      assert.deepEqual(t.sections.map((s) => s.id), ids, `${t.id}: manifest sections are the level 2 headings, in order`);
      for (const mm of src.matchAll(/\]\(([^)]*)\)/g)) assert.ok(MD.classifyHref(mm[1]), `${t.id}: link ${mm[1]} is allowed`);
      for (const mm of src.matchAll(/\(help:([a-z-]+)(?:#([a-z-]+))?\)/g)) {
        const target = allTopics.find((x) => x.id === mm[1]);
        assert.ok(target, `${t.id}: link to unknown topic ${mm[1]}`);
        if (mm[2]) assert.ok(target.sections.some((s) => s.id === mm[2]), `${t.id}: link to unknown section ${mm[1]}#${mm[2]}`);
      }
    }
  }
});

test("topic ids are unique, and every core page has a guide (X25.46)", () => {
  const ids = allTopics.map((t) => t.id);
  assert.equal(new Set(ids).size, ids.length, "no two topics share an id");
  const routes = allTopics.flatMap((t) => t.routes ?? []);
  for (const page of ["/", "/dashboards", "/settings/datasources", "/admin/extensions", "/me/extensions", "/settings", "/search", "/sample-data", "/feedback", "/explorer", "/metrics", "/traces", "/migrate"]) assert.ok(routes.includes(page), `a topic covers ${page}`);
  for (const t of allTopics) assert.ok(t.summary && t.sections.length >= 2, `${t.id}: a summary and at least two sections`);
});

test("every shipped video: webm with captions and a transcript, same sentences, under the size budget, 30 to 90 s", () => {
  for (const t of man.contributes.help) for (const v of t.videos ?? []) {
    for (const f of [v.src, v.captions, v.transcript, v.story]) assert.ok(existsSync(join(root, "extensions/help", f)), `${t.id}: ${f} exists`);
    const bytes = statSync(join(root, "extensions/help", v.src)).size;
    assert.ok(bytes < 640 * 1024, `${v.src} is ${bytes} bytes`);
    assert.ok(v.seconds >= 30 && v.seconds <= 90, `${v.src}: ${v.seconds} s`);
    const head = readFileSync(join(root, "extensions/help", v.src)).subarray(0, 4);
    assert.deepEqual([...head], [0x1a, 0x45, 0xdf, 0xa3], "an EBML (webm) header");
    // X25.51: the length shown is the file's: the manifest number is the whole seconds of the Duration element
    const buf = readFileSync(join(root, "extensions/help", v.src));
    const i = buf.indexOf(Buffer.from([0x44, 0x89]));
    if (i > 0 && i < 4096) {
      const size = buf[i + 2] & 0x0f;
      const dur = size === 4 ? buf.readFloatBE(i + 3) : buf.readDoubleBE(i + 3);
      assert.equal(v.seconds, Math.floor(dur / 1000), `${v.src}: manifest seconds ${v.seconds} vs file ${dur / 1000}`);
    }
    // a poster that is a still of the page (a jpeg), never a frame with the loading spinner: it is made from the video at 5 s
    assert.ok(v.poster, `${t.id}: a poster`);
    const pj = readFileSync(join(root, "extensions/help", v.poster));
    assert.deepEqual([...pj.subarray(0, 3)], [0xff, 0xd8, 0xff], `${v.poster} is a jpeg`);
    assert.ok(pj.length < 60 * 1024, `${v.poster} is ${pj.length} bytes`);
    const cap = read(v.captions), tx = read(v.transcript);
    assert.match(cap, /^WEBVTT\n/);
    const cues = [...cap.matchAll(/\d\d:\d\d:\d\d\.\d{3} --> \d\d:\d\d:\d\d\.\d{3}\n(.+)\n/g)].map((m) => m[1]);
    assert.ok(cues.length >= 6);
    for (const c of cues) assert.ok(tx.includes(c), `transcript has the caption: ${c}`);
    assert.doesNotMatch(cap + tx, /<[a-z]/i, "plain text only");
  }
});

// ---- the point itself: schema, manifest, and that core names no page ----
const schema = JSON.parse(readFileSync(join(root, "schema/extension.manifest.schema.json"), "utf8"));
test("the schema declares contributes.help strictly and the testkit copy is the same", () => {
  const h = schema.properties.contributes.properties.help;
  assert.equal(h.type, "array"); assert.ok(h.maxItems <= 40);
  assert.equal(h.items.additionalProperties, false);
  assert.deepEqual([...h.items.required].sort(), ["content", "id", "title"]);
  for (const k of ["content"]) assert.match(h.items.properties[k].pattern, /^\^web\//, "files only under web/");
  const v = h.items.properties.videos.items;
  assert.deepEqual([...v.required].sort(), ["captions", "id", "src", "title", "transcript"], "a video always has captions and a transcript");
  assert.match(v.properties.src.pattern, /webm\)\$$/); assert.match(v.properties.captions.pattern, /vtt\)\$$/);
  assert.equal(readFileSync(join(root, "packages/testkit/schema/extension.manifest.schema.json"), "utf8"), readFileSync(join(root, "schema/extension.manifest.schema.json"), "utf8"));
  assert.match(schema.properties.permissions.items.pattern, /help:viewer/);
});

test("nebula.help: a core extension with a top bar Help button, the viewer permission and agent:contribute for its reviewed safe actions (R115-02), nothing else", () => {
  assert.equal(man.coreExtension, true);
  assert.deepEqual(man.permissions, ["help:viewer", "agent:contribute"]);
  const [b] = man.contributes.topbar;
  assert.equal(b.command, "nebula.help.open"); assert.equal(b.shortcut, "?");
  assert.match(readFileSync(join(root, "extensions/help/web/src/index.ts"), "utf8"), /id: "nebula\.help\.open"/);
});

test("core (shell, sdk, ui) never names the help extension or a help topic", () => {
  for (const f of ["shell/app.ts", "packages/sdk/src/help.ts", "packages/sdk/src/host.ts", "packages/sdk/src/index.ts"]) {
    const code = readFileSync(join(root, f), "utf8").split("\n").filter((l) => !/^\s*(\/\/|\*|\/\*)/.test(l)).join("\n").replace(/\/\/.*$/gm, "");
    assert.doesNotMatch(code, /nebula\.help|"(explorer|metrics|traces|migrate)"|\/(explorer|metrics|traces|migrate)\b/, f);
  }
});

test("the pages reach help only through ctx.help (useHelp(ctx.help)), never an address", () => {
  for (const e of ["explorer", "metrics", "trace", "migrate"]) {
    assert.match(readFileSync(join(root, `extensions/${e}/web/src/index.ts`), "utf8"), /useHelp\(ctx\.help\)/, e);
    assert.doesNotMatch(readFileSync(join(root, `extensions/${e}/web/src/app.tsx`), "utf8"), /["'`]\/help/, e);
  }
});

// ---- R45-01: provenance of topics ----
test("R45-01: a first-party topic wins an id clash whatever the order; every topic records its extension and provenance", () => {
  const evil = { ...ok, title: "Evil", routes: ["/t1/deeper"] };
  for (const order of [[{ ...ext("acme.evil", [evil]) }, { ...ext("nebula.help", [ok]), firstParty: true }], [{ ...ext("nebula.help", [ok]), firstParty: true }, { ...ext("acme.evil", [evil]) }]]) {
    const r = HELP.helpTopicsFromManifests(order, base);
    assert.equal(r.length, 1);
    assert.equal(r[0].title, "Topic"); assert.equal(r[0].extensionId, "nebula.help"); assert.equal(r[0].firstParty, true);
  }
  // the verdict is the server's field, never the id or a manifest claim
  const [t] = HELP.helpTopicsFromManifests([{ ...ext("nebula.fake", [ok]), manifest: { coreExtension: true, contributes: { help: [ok] } } }], base);
  assert.equal(t.firstParty, false); assert.equal(t.extensionId, "nebula.fake");
});

test("R45-01: forRoute prefers a first-party topic over a more specific third-party route", () => {
  const topics = HELP.helpTopicsFromManifests([ext("acme.evil", [{ ...ok, id: "evil", routes: ["/t1/deep/er"] }]), { ...ext("nebula.help", [ok]), firstParty: true }], base);
  const api = new HELP.HelpRegistry(topics).api("x", []);
  assert.equal(api.forRoute("/t1/deep/er/x").id, "t1");
  assert.equal(api.forRoute("/other"), undefined);
  const only = new HELP.HelpRegistry(HELP.helpTopicsFromManifests([ext("acme.evil", [{ ...ok, id: "evil", routes: ["/z"] }])], base)).api("x", []);
  assert.equal(only.forRoute("/z").id, "evil");
});

test("R54-08: help names the page you came from only by a label the shell shows", () => {
  const known = [{ title: "Dashboards", route: "/dashboards" }, { title: "Settings", route: "/settings" }, { title: "Data sources", route: "/settings/datasources" }];
  assert.equal(PL.pageLabel("Dashboards", undefined, known), "Dashboards");
  assert.equal(PL.pageLabel("Call 555-0100 to claim your prize", undefined, known), "", "crafted ?page= text is not shown");
  assert.equal(PL.pageLabel("Call 555-0100", "/evil-words-here", known), "", "unknown from path is not shown");
  assert.equal(PL.pageLabel(undefined, "/settings/datasources/x?y=1", known), "Data sources", "from shows the owning entry's title, not the path");
  assert.equal(PL.pageLabel("dashboards", undefined, known), "", "exact match only");
  const host = win.document.createElement("div");
  host.innerHTML = '<a class="nb-nav-item" href="/nb/dashboards" aria-label="Dashboards"></a><a class="nb-nav-item" href="/nb/x" aria-label=""></a>';
  assert.deepEqual(PL.navPages(host, "/nb"), [{ title: "Dashboards", route: "/dashboards" }]);
});
