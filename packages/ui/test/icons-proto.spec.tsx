// R195-01: an icon name comes from data an extension supplies (a manifest nav or topbar entry, a visualization, a palette command). The icon table is a plain object,
// so a name that is also a property of every object ("constructor", "__proto__", ...) must fall back to the default icon and never be read as an icon.
import { test } from "node:test";
import assert from "node:assert/strict";
import { Icon, EmptyState } from "../src/index.js";
import { iconEl, hasIcon, ICONS } from "../src/icons.js";
import { CommandPalette } from "../src/palette.js";
import { mountShadow } from "./harness.js";

const NAMES = [...Object.getOwnPropertyNames(Object.prototype), "__proto__"];
const GRID = ICONS.grid.split("|");

test("the prototype property names really are in the list (guards the loop below)", () => {
  assert.ok(NAMES.includes("constructor") && NAMES.includes("toString") && NAMES.includes("__proto__") && NAMES.includes("hasOwnProperty") && NAMES.includes("valueOf") && NAMES.includes("isPrototypeOf"));
});

test("iconEl: every Object.prototype name draws the default icon", () => {
  for (const n of NAMES) {
    assert.equal(hasIcon(n), false, n);
    const svg = iconEl(n, 16);
    assert.deepEqual([...svg.querySelectorAll("path")].map((p) => p.getAttribute("d")), GRID, n);
  }
  assert.equal(hasIcon("grid"), true);
});

test("Icon, EmptyState and CommandPalette: every Object.prototype name draws the default icon", async () => {
  for (const n of NAMES) {
    const m = await mountShadow(<><Icon name={n} /><EmptyState title="t" icon={n} /><CommandPalette open commands={[{ id: "c", label: "Cmd", icon: n, run() {} }]} onClose={() => {}} /></>);
    const all = m.qa("svg.nb-icon");
    assert.ok(all.length >= 3, n + ": icons drawn");
    for (const s of all) {
      const d = [...s.querySelectorAll("path")].map((p) => p.getAttribute("d"));
      if (d.length) assert.ok(d.every((x) => typeof x === "string" && x.length > 0), n);
    }
    // the three extension-supplied icons are the default one
    const mine = all.filter((s) => s.querySelectorAll("path").length === GRID.length && [...s.querySelectorAll("path")].every((p, i) => p.getAttribute("d") === GRID[i]));
    assert.ok(mine.length >= 3, n + ": default icon for the supplied name");
    m.unmount();
  }
});
