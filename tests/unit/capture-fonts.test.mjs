// R39-02: font inlining in shell/capture.ts fetches only /_shell/ and /ext/ files of this origin and XML-escapes what it pastes into the SVG style.
import test from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";

const outfile = join(mkdtempSync(join(tmpdir(), "capfont-")), "capture.mjs");
await build({ entryPoints: ["shell/capture.ts"], bundle: true, format: "esm", outfile, platform: "neutral", logLevel: "silent" });

class FontRule { constructor(o) { this.style = { getPropertyValue: (k) => o[k] ?? "" }; } }
const fetched = [];
globalThis.CSSFontFaceRule = FontRule;
globalThis.location = { origin: "http://h" };
globalThis.window = { __NEBULA__: { base: "" } };
globalThis.btoa = (s) => Buffer.from(s, "binary").toString("base64");
globalThis.fetch = async (u) => { fetched.push(u); return { ok: true, headers: { get: () => "font/woff2" }, arrayBuffer: async () => new Uint8Array([1, 2, 3]).buffer }; };
const sheet = (rules) => { globalThis.document = { baseURI: "http://h/page", styleSheets: [{ href: null, cssRules: rules.map((r) => new FontRule(r)) }] }; };
const { inlineFontFaces, fontUrlAllowed } = await import(pathToFileURL(outfile).href);

test("only same-origin /_shell/ and /ext/ files are fetched for inlining", async () => {
  fetched.length = 0;
  sheet([
    { "font-family": "A", src: 'url("/_shell/fonts/a.woff2") format("woff2")' },
    { "font-family": "B", src: 'url("/ext/x/1/b.woff2") format("woff2")' },
    { "font-family": "C", src: 'url("/v1/admin/secret") format("woff2")' },
    { "font-family": "D", src: 'url("http://evil/_shell/d.woff2") format("woff2")' },
    { "font-family": "E", src: 'url("/_shell/../v1/x") format("woff2")' },
  ]);
  const css = await inlineFontFaces();
  assert.deepEqual(fetched, ["http://h/_shell/fonts/a.woff2", "http://h/ext/x/1/b.woff2"]);
  assert.match(css, /font-family:A;/); assert.match(css, /font-family:B;/); assert.doesNotMatch(css, /font-family:[CDE];/);
});

test("font-family and the other values are XML-escaped in the SVG style", async () => {
  sheet([{ "font-family": '"</style><text>fake</text>"', "font-weight": "4&0", src: 'url("/_shell/f.woff2")' }]);
  const css = await inlineFontFaces();
  assert.ok(!css.includes("</style>") && !css.includes("<text>"), css);
  assert.match(css, /&lt;\/style&gt;&lt;text&gt;fake&lt;\/text&gt;/);
  assert.match(css, /font-weight:4&amp;0/);
});

test("fontUrlAllowed honours a base path", () => {
  assert.equal(fontUrlAllowed(new URL("http://h/app/_shell/a.woff2"), "http://h", "/app"), true);
  assert.equal(fontUrlAllowed(new URL("http://h/_shell/a.woff2"), "http://h", "/app"), false);
});
