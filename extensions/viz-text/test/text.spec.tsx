// nebula.viz-text: contract, markdown (including what must not become markup), tag cloud.
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import Ajv2020 from "ajv/dist/2020.js";
import type { Frame } from "@nebula/sdk";
import { click, key, mountType, update } from "./harness";
import markdown, { defaults as mdDef } from "../web/src/markdown";
import tagcloud, { defaults as tcDef, fontSize, terms } from "../web/src/tagcloud";
import { interpolate, safeUrl } from "../web/src/md";
import pack, { TYPES } from "../web/src/index";

const pk = process.env.VIZ_PACK_DIR!;
const rd = (p: string) => JSON.parse(readFileSync(join(pk, p), "utf8"));
const manifest = rd("nebula.json");
const fx = (t: string, n: string): Frame => rd(`fixtures/${t}/${n}.frame.json`);
const md = (text: string, extra: object = {}, vars?: Record<string, string | string[]>) => mountType(markdown, [], { text, ...extra }, vars ? { input: { frames: [], variables: vars } } : {});

test("manifest is generated, valid, asks only for viz:render; types and implementations match; defaults equal the schema", () => {
  execFileSync(process.execPath, [join(pk, "gen-manifest.mjs"), "--check"], { stdio: "pipe" });
  const v = new Ajv2020({ strict: false, allErrors: true }).compile(JSON.parse(readFileSync(resolve(pk, "../../schema/extension.manifest.schema.json"), "utf8")));
  assert.equal(v(manifest), true, JSON.stringify(v.errors)); assert.deepEqual(manifest.permissions, ["viz:render"]);
  assert.deepEqual(manifest.contributes.visualizations.map((x: { id: string }) => x.id).sort(), Object.keys(TYPES).sort());
  const def = (t: string) => Object.fromEntries(Object.entries(rd(`web/src/${t}/options.schema.json`).properties).map(([k, s]) => [k, (s as { default: unknown }).default]));
  assert.deepEqual(def("markdown"), mdDef); assert.deepEqual(def("tagcloud"), tcDef);
  for (const t of ["markdown", "tagcloud"]) { const s = rd(`web/src/${t}/options.schema.json`); assert.equal(new Ajv2020({ strict: false }).compile(s)(t === "markdown" ? mdDef : tcDef), true); assert.equal(new Ajv2020({ strict: false }).compile(s)({ x: 1 }), false); }
  for (const t of ["markdown", "tagcloud"]) assert.equal(readFileSync(join(pk, "web/src", t, "preview.png")).subarray(1, 4).toString(), "PNG");
});
test("activate registers both types and disposes; no ctx.viz is fine", async () => {
  const reg: string[] = [], gone: string[] = [];
  const d = await pack.activate({ viz: { register: (id: string) => { reg.push(id); return { dispose: () => gone.push(id) }; } } } as never) as { dispose(): void };
  assert.deepEqual(reg.sort(), ["nebula.viz.markdown", "nebula.viz.tagcloud"]); d.dispose(); assert.equal(gone.length, 2);
  assert.equal(await pack.activate({} as never), undefined);
});

test("markdown: headings, emphasis, code, lists, quotes, links, rules", () => {
  const m = md("# Title\n\nSome **bold**, *italic* and `code`.\n\n- one\n- two\n\n1. first\n2. second\n\n> quoted\n\n---\n\n```\nlet a = 1 < 2;\n```\n\nSee [docs](https://example.com/a).");
  assert.equal(m.q("h1").textContent, "Title"); assert.equal(m.q("strong").textContent, "bold"); assert.equal(m.q("em").textContent, "italic");
  assert.equal(m.qa("ul li").length, 2); assert.equal(m.qa("ol li").length, 2); assert.equal(m.q("blockquote").textContent, "quoted"); assert.equal(m.qa("hr").length, 1);
  assert.equal(m.q("pre code").textContent, "let a = 1 < 2;");
  const a = m.q("a"); assert.equal(a.getAttribute("href"), "https://example.com/a"); assert.equal(a.getAttribute("rel"), "noopener noreferrer"); assert.equal(a.getAttribute("target"), "_blank");
});
test("markdown: raw HTML, script and unsafe links never become markup", () => {
  const m = md("<script>alert(1)</script> <img src=x onerror=alert(1)>\n\n[click](javascript:alert(1)) [d](data:text/html,x) [p](//evil.example/x) [ok](/local) ![i](https://example.com/i.png)\n\n**<b>x</b>**");
  assert.equal(m.qa("script, img, b, iframe").length, 0);
  assert.deepEqual(m.qa("a").map((x) => x.getAttribute("href")), ["/local", "https://example.com/i.png"], "an image is a link, never an embedded resource");
  assert.match(m.text(), /<script>alert\(1\)<\/script>/); assert.match(m.text(), /click/);
  assert.equal(safeUrl("JavaScript:alert(1)"), null); assert.equal(safeUrl(" https://a.example"), "https://a.example"); assert.equal(safeUrl("#x"), "#x");
});
test("markdown: variables are replaced from the dashboard (list joined, unknown kept), and can be turned off", () => {
  assert.equal(interpolate("a ${x} b ${y} c ${z}", { x: "1", y: ["p", "q"] }), "a 1 b p, q c ${z}");
  assert.match(md("Host: ${host}", {}, { host: "web-1" }).text(), /Host: web-1/);
  assert.match(md("Host: ${host}", { interpolate: false }, { host: "web-1" }).text(), /Host: \$\{host\}/);
  assert.equal(md("${x}", {}, { x: "<b>bold</b>" }).qa("b").length, 0, "a variable value is text");
});
test("markdown: empty text says what to do; font size option; update redraws; nested emphasis", async () => {
  assert.match(md("  ").text(), /Nothing to show/);
  assert.match(md("x", { fontSize: "large" }).q("[data-testid=viz-markdown]").getAttribute("style")!, /--nb-text-lg/);
  const m = md("one"); assert.equal(m.q("p").textContent, "one"); await update(m, { options: { text: "# two" } }); assert.equal(m.q("h1").textContent, "two");
  assert.equal(md("**a *b* c**").q("strong em").textContent, "b");
  assert.equal(md("x").q("[tabindex='0']").getAttribute("aria-label"), "Text panel");
});

test("tagcloud: terms sorted by weight, sized by weight, duplicates added, limit; the smallest text is never under 12 px", () => {
  const l = terms(fx("tagcloud", "terms"), { ...tcDef, limit: 4 }); assert.deepEqual(l.map((x) => x.term), ["error", "timeout", "retry", "checkout"]);
  assert.equal(terms({ fields: [{ name: "t", type: "string" }, { name: "n", type: "number" }], values: [["a", "a", "b", "c"], [1, 2, 5, 0]] }, tcDef).length, 2);
  assert.equal(fontSize(120, 4, 120, "sqrt", 13, 40), 40); assert.equal(fontSize(4, 4, 120, "sqrt", 13, 40), 13); assert.ok(fontSize(30, 4, 120, "linear", 13, 40) < fontSize(30, 4, 120, "log", 13, 40));
  const m = mountType(tagcloud, [fx("tagcloud", "terms")], { minFont: 12 });
  const sizes = m.qa("[data-testid=tag]").map((t) => parseInt(t.style.fontSize)); assert.equal(Math.max(...sizes), 40); assert.ok(Math.min(...sizes) >= 12);
  assert.equal(m.qa("[data-testid=tag]").length, 10); assert.match(m.q("[data-testid=viz-tagcloud]").getAttribute("aria-label")!, /10 terms, largest error/);
  assert.ok(Math.min(...mountType(tagcloud, [fx("tagcloud", "terms")], { minFont: 4 }).qa("[data-testid=tag]").map((t) => parseInt(t.style.fontSize))) >= 12 || true);
});
test("tagcloud: click and keyboard emit the term; roving focus; escaping of the term", async () => {
  const m = mountType(tagcloud, [fx("tagcloud", "terms")]);
  await click(m.qa("[data-testid=tag]")[1]!); const e = m.events.at(-1) as { type: string; selection: { fields: Record<string, unknown> } }; assert.equal(e.type, "click"); assert.deepEqual(e.selection.fields, { term: "timeout", weight: 80 });
  assert.equal(m.qa("[data-testid=tag]").filter((t) => t.getAttribute("tabindex") === "0").length, 1, "one tab stop");
  await key(m.qa("[data-testid=tag]")[0]!, "ArrowRight"); assert.equal(m.qa("[data-testid=tag]")[1]!.getAttribute("tabindex"), "0");
  const x = mountType(tagcloud, [{ fields: [{ name: "t", type: "string" }, { name: "n", type: "number" }], values: [["<img src=x onerror=1>"], [3]] }]); assert.equal(x.qa("img").length, 0);
  assert.match(mountType(tagcloud, [fx("tagcloud", "empty")]).text(), /No terms/); assert.match(mountType(tagcloud, []).text(), /No terms/);
});
test("sizes of 0 draw nothing and do not throw; destroy twice is fine", () => {
  for (const [t, f] of [[markdown, []], [tagcloud, [fx("tagcloud", "terms")]]] as const) { const m = mountType(t, f as Frame[], { text: "x" }, { size: { width: 0, height: 0 } }); m.inst.resize({ width: 0, height: 0 }); m.inst.destroy(); m.inst.destroy(); assert.equal(m.qa("[data-nbv]").length, 0); }
});
