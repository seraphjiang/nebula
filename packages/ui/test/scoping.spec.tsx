import { test } from "node:test";
import assert from "node:assert/strict";
import { cssText, adoptStyles, Button } from "../src/index.js";
import { Window } from "happy-dom";
import { doc, mountShadow, win } from "./harness.js";

test("kit CSS never targets global elements: every rule is :host, .nb-root or .nb-*", () => {
  const body = cssText.replace(/\/\*[\s\S]*?\*\//g, "");
  // strip @media / @keyframes wrappers by flattening braces: collect selector preludes
  const preludes = [...body.matchAll(/([^{}]+)\{/g)].map((m) => m[1].trim()).filter((s) => !s.startsWith("@") && !/^(\d+%|from|to)$/.test(s));
  assert.ok(preludes.length > 50);
  for (const sel of preludes.flatMap((s) => s.split(","))) {
    const s = sel.trim();
    // :root and [data-density] appear only in the token block: they set custom properties, never styles on real elements.
    assert.match(s, /^(:host|:root|\[data-density=|\.nb-)/, `unscoped selector: ${s}`);
  }
});

test("styles live in the shadow root and do not leak to the document", async () => {
  const before = doc.styleSheets?.length ?? 0;
  const headBefore = doc.head.querySelectorAll("style").length;
  const m = await mountShadow(<Button>Go</Button>);
  const inShadow = m.shadow.adoptedStyleSheets?.length || m.shadow.querySelectorAll("style[data-nebula-ui]").length;
  assert.equal(inShadow, 1, "stylesheet installed in the shadow root");
  assert.equal(doc.head.querySelectorAll("style").length, headBefore, "no <style> added to document head");
  assert.equal((doc.adoptedStyleSheets ?? []).length, 0, "no sheet adopted by the document");
  assert.equal(doc.styleSheets?.length ?? 0, before);
  assert.ok(m.q(".nb-btn"));
  m.unmount();
});

test("adoptStyles is idempotent per root and removable", () => {
  const host = doc.createElement("div"); doc.body.appendChild(host);
  const sr = host.attachShadow({ mode: "open" });
  const off = adoptStyles(sr); adoptStyles(sr);
  const count = () => sr.adoptedStyleSheets.length + sr.querySelectorAll("style").length;
  assert.equal(count(), 1);
  off();
  assert.equal(count(), 0);
});

test("fallback path: <style> element when constructable sheets are unavailable", () => {
  const w = new Window({ url: "http://localhost/" }) as unknown as typeof win;
  const host = w.document.createElement("div"); w.document.body.appendChild(host);
  const sr = host.attachShadow({ mode: "open" });
  Object.defineProperty(sr, "adoptedStyleSheets", { value: undefined, configurable: true });
  delete (sr as unknown as Record<string, unknown>).adoptedStyleSheets;
  // Simulate engine without replaceSync
  const proto = (w as unknown as { CSSStyleSheet: { prototype: Record<string, unknown> } }).CSSStyleSheet.prototype;
  const orig = proto.replaceSync; proto.replaceSync = undefined;
  try {
    adoptStyles(sr as unknown as ShadowRoot);
    const style = sr.querySelector("style[data-nebula-ui]");
    assert.ok(style, "fallback <style> installed in the shadow root");
    assert.ok(style!.textContent!.includes(".nb-btn"));
  } finally { proto.replaceSync = orig; }
});

test("tokens: light by default, dark via data-theme on the Root", async () => {
  assert.match(cssText, /--nb-card: #ffffff/);
  assert.match(cssText, /\[data-theme="dark"\][^{]*\{[^}]*--nb-bg: #09090b/);
  const m = await mountShadow(<span>x</span>, "dark");
  assert.equal(m.q(".nb-root").getAttribute("data-theme"), "dark");
  m.unmount();
});
