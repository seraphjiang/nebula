import { test } from "node:test";
import assert from "node:assert/strict";
import { SplitPane, attachSeparator, clampSize } from "../src/index.js";
import { mountShadow, key, fire, click, win, act } from "./harness.js";

const ls = new Map<string, string>();
(globalThis as Record<string, unknown>).localStorage = { getItem: (k: string) => ls.get(k) ?? null, setItem: (k: string, v: string) => void ls.set(k, v), removeItem: (k: string) => void ls.delete(k) };

test("clampSize keeps a size between min and max", () => {
  assert.equal(clampSize(10, 100, 200), 100);
  assert.equal(clampSize(500, 100, 200), 200);
  assert.equal(clampSize(150.4, 100, 200), 150);
});

test("SplitPane: separator ARIA, keyboard resize, Home/End, Enter hides, double-click resets, persisted per user", async () => {
  document.documentElement.dataset.nebulaScope = "acme:u1";
  const seen: number[] = [];
  const m = await mountShadow(<SplitPane id="t.main" firstLabel="query" first={<p>left</p>} second={<p>right</p>} defaultSize={300} min={100} max={500} onChange={(s) => seen.push(s.size)} />);
  const bar = m.q(".nb-split-bar");
  assert.equal(bar.getAttribute("role"), "separator");
  assert.equal(bar.getAttribute("aria-orientation"), "vertical");
  assert.equal(bar.getAttribute("aria-label"), "Resize query");
  assert.equal(bar.getAttribute("aria-valuenow"), "300");
  assert.equal(bar.getAttribute("tabindex"), "0");
  await key(bar, "ArrowRight");
  assert.equal(bar.getAttribute("aria-valuenow"), "316");
  await key(bar, "ArrowLeft", { shiftKey: true });
  assert.equal(bar.getAttribute("aria-valuenow"), "252");
  await key(bar, "End"); assert.equal(bar.getAttribute("aria-valuenow"), "500");
  await key(bar, "ArrowRight"); assert.equal(bar.getAttribute("aria-valuenow"), "500", "clamped to max");
  await key(bar, "Home"); assert.equal(bar.getAttribute("aria-valuenow"), "100");
  assert.equal(m.q(".nb-split-sized").style.width, "100px");
  assert.ok(ls.get("nebula.layout.acme:u1.split.t.main")?.includes('"size":100'));
  await key(bar, "Enter");
  assert.equal(bar.getAttribute("aria-valuenow"), "0");
  assert.equal(bar.getAttribute("aria-expanded"), "false");
  assert.equal(m.q(".nb-split-sized").hasAttribute("hidden"), true);
  await key(bar, "Enter");
  assert.equal(bar.getAttribute("aria-expanded"), "true");
  await fire(bar, "dblclick");
  assert.equal(bar.getAttribute("aria-valuenow"), "300");
  assert.ok(seen.length >= 5);
  m.unmount();
  // a new mount restores the stored size for this user ...
  ls.set("nebula.layout.acme:u1.split.t.main", JSON.stringify({ size: 222, collapsed: false }));
  const m2 = await mountShadow(<SplitPane id="t.main" first="a" second="b" min={100} max={500} />);
  assert.equal(m2.q(".nb-split-bar").getAttribute("aria-valuenow"), "222");
  m2.unmount();
  // ... and ignores another user's
  document.documentElement.dataset.nebulaScope = "acme:u2";
  const m3 = await mountShadow(<SplitPane id="t.main" first="a" second="b" min={100} max={500} defaultSize={280} />);
  assert.equal(m3.q(".nb-split-bar").getAttribute("aria-valuenow"), "280");
  m3.unmount();
});

test("SplitPane: the second pane can be the sized one and the arrow direction follows", async () => {
  const m = await mountShadow(<SplitPane id="t.right" sized="second" first="main" second="detail" defaultSize={300} min={100} max={500} persist={false} />);
  const bar = m.q(".nb-split-bar");
  await key(bar, "ArrowLeft"); // the bar moves left, so the right pane grows
  assert.equal(bar.getAttribute("aria-valuenow"), "316");
  m.unmount();
});

test("attachSeparator: pointer drag reports non-final then final sizes; a collapsed pane is not dragged", async () => {
  const el = win.document.createElement("div") as unknown as HTMLElement;
  let size = 200; const calls: [number, boolean][] = [];
  attachSeparator(el, { edge: 1, get: () => ({ size, min: 100, max: 400 }), set: (n, f) => { size = n; calls.push([n, f]); } });
  const ev = (type: string, x: number) => act(() => { const e = new win.Event(type, { bubbles: true }) as unknown as Record<string, unknown>; Object.assign(e, { clientX: x, pointerId: 1, button: 0 }); el.dispatchEvent(e as never); });
  await ev("pointerdown", 500); await ev("pointermove", 540); await ev("pointermove", 900); await ev("pointerup", 900);
  assert.deepEqual(calls, [[240, false], [400, false], [400, true]]);
  size = 0; calls.length = 0;
  await ev("pointerdown", 0); await ev("pointermove", 50);
  assert.equal(calls.length, 0);
});
