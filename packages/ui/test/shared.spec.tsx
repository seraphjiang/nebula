// X23: the kit is loaded once and shared by every extension (import map), so it must hold no state that one extension could use on another.
import { test } from "node:test";
import assert from "node:assert/strict";
import * as ui from "../src/index.js";
import * as data from "../src/data.js";
import * as charts from "../src/charts.js";
import * as palette from "../src/palette.js";
import * as viz from "../src/viz.js";
import { adoptVizStyles } from "../src/viz/styles.js";
import { adoptDataStyles } from "../src/data/styles.js";
import { adoptChartStyles } from "../src/charts/styles.js";
import { doc } from "./harness.js";

const shadowRoot = () => { const h = doc.createElement("div"); doc.body.appendChild(h); return h.attachShadow({ mode: "open" }); };

test("every root gets its own stylesheet object (no sheet is shared between roots)", () => {
  const a = shadowRoot(), b = shadowRoot();
  ui.adoptStyles(a); ui.adoptStyles(b);
  assert.ok(a.adoptedStyleSheets.length >= 1 && b.adoptedStyleSheets.length >= 1);
  assert.notEqual(a.adoptedStyleSheets[0], b.adoptedStyleSheets[0], "kit sheet");
  for (const [adopt, name] of [[adoptDataStyles, "data"], [adoptChartStyles, "charts"], [adoptVizStyles, "viz"]] as const) {
    const x = shadowRoot(), y = shadowRoot();
    const px = doc.createElement("i"), py = doc.createElement("i");
    x.appendChild(px); y.appendChild(py);
    adopt(px); adopt(py);
    assert.equal(x.adoptedStyleSheets.length, 1, name);
    assert.notEqual(x.adoptedStyleSheets[0], y.adoptedStyleSheets[0], name + " sheet");
  }
});

test("restyling one root's sheet does not touch another root", () => {
  const a = shadowRoot(), b = shadowRoot();
  ui.adoptStyles(a); ui.adoptStyles(b);
  (a.adoptedStyleSheets[0] as CSSStyleSheet).replaceSync(".nb-btn{display:none}");
  assert.ok((b.adoptedStyleSheets[0] as CSSStyleSheet).cssRules.length > 5);
});

test("kit entries export only functions, classes and immutable values (nothing an extension could mutate to influence another)", () => {
  const bad: string[] = [];
  const isPrimitive = (v: unknown) => v === null || ["string", "number", "boolean", "undefined", "bigint", "symbol"].includes(typeof v);
  for (const [entry, mod] of Object.entries({ ui, data, charts, palette, viz })) {
    for (const [k, v] of Object.entries(mod as Record<string, unknown>)) {
      if (typeof v === "function" || isPrimitive(v)) continue;
      if (typeof v === "object" && Object.isFrozen(v)) continue;
      bad.push(`${entry}.${k}`);
    }
  }
  // These are exported constant tables; freezing them is part of X23 (see below) so the list must stay empty.
  assert.deepEqual(bad, []);
});
