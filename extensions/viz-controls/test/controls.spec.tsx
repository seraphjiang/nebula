// nebula.viz-controls: contract, option lists, ranges, text, events.
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import Ajv2020 from "ajv/dist/2020.js";
import type { Frame } from "@nebula/sdk";
import { act, fire, mountType, update } from "./harness";
import controls, { choices, defaults, extent } from "../web/src/controls";
import pack, { TYPES } from "../web/src/index";

const pk = process.env.VIZ_PACK_DIR!;
const rd = (p: string) => JSON.parse(readFileSync(join(pk, p), "utf8"));
const fr = (): Frame => rd("fixtures/controls/choices.frame.json");
const OPT = { id: "service", kind: "options", label: "Service", field: "service", multiple: false };
const set = (el: Element, v: string) => act(() => { (el as HTMLInputElement).value = v; el.dispatchEvent(new (el.ownerDocument.defaultView as unknown as { Event: typeof Event }).Event("change", { bubbles: true })); });
const last = (m: { events: unknown[] }) => m.events.at(-1) as { type: string; patch: { values: Record<string, unknown> } };

test("manifest is generated, valid, asks only for viz:render; the type is registered and disposed; defaults equal the schema", async () => {
  execFileSync(process.execPath, [join(pk, "gen-manifest.mjs"), "--check"], { stdio: "pipe" });
  const s = JSON.parse(readFileSync(resolve(pk, "../../schema/extension.manifest.schema.json"), "utf8")), m = rd("nebula.json");
  const v = new Ajv2020({ strict: false, allErrors: true }).compile(s); assert.equal(v(m), true, JSON.stringify(v.errors)); assert.deepEqual(m.permissions, ["viz:render"]);
  assert.deepEqual(m.contributes.visualizations.map((x: { id: string; interactions: string[] }) => [x.id, x.interactions]), [["nebula.viz.controls", ["options"]]]);
  const so = rd("web/src/controls/options.schema.json"); assert.deepEqual(Object.fromEntries(Object.entries(so.properties).map(([k, p]) => [k, (p as { default: unknown }).default])), defaults);
  const val = new Ajv2020({ strict: false }).compile(so); assert.equal(val(defaults), true); assert.equal(val({ controls: [{ id: "bad id", kind: "options" }] }), false); assert.equal(val({ controls: [{ id: "a", kind: "script" }] }), false);
  const reg: string[] = []; const d = await pack.activate({ viz: { register: (id: string) => { reg.push(id); return { dispose() {} }; } } } as never) as { dispose(): void };
  assert.deepEqual(reg, Object.keys(TYPES)); d.dispose(); assert.equal(await pack.activate({} as never), undefined);
});
test("choices are the distinct values of a column, extent the numeric min and max", () => {
  assert.deepEqual(choices([fr()], "service"), ["api", "web", "db"]); assert.deepEqual(choices([fr()], "nope"), []);
  assert.deepEqual(extent([fr()], "latency"), { min: 7, max: 48 }); assert.equal(extent([fr()], "service"), null);
  assert.equal(choices([{ fields: [{ name: "x", type: "number" }], values: [Array.from({ length: 900 }, (_, i) => i)] }], "x").length, 500, "capped");
});
test("an option list offers All plus the data's values and emits the choice as an options event", async () => {
  const m = mountType(controls, [fr()], { controls: [OPT] });
  const sel = m.q("[data-testid=ctl-service]"); assert.deepEqual(m.qa("option").map((o) => o.textContent), ["All", "api", "web", "db"]);
  await set(sel, "web"); assert.deepEqual(last(m), { type: "options", patch: { values: { service: "web" } } });
  await set(m.q("[data-testid=ctl-service]"), ""); assert.deepEqual(last(m).patch.values, {}, "All clears the variable");
});
test("a multi select list emits every checked value", async () => {
  const m = mountType(controls, [fr()], { controls: [{ ...OPT, multiple: true }] });
  const boxes = m.qa("input[type=checkbox]"); assert.equal(boxes.length, 3);
  await fire(boxes[0]!, "click"); await fire(m.qa("input[type=checkbox]")[2]!, "click");
  assert.deepEqual(last(m).patch.values.service, ["api", "db"]);
  await fire(m.qa("input[type=checkbox]")[0]!, "click"); assert.deepEqual(last(m).patch.values.service, ["db"]);
});
test("range emits min and max as numbers (empty or text means none); text input emits its value; controls keep each other's values", async () => {
  const m = mountType(controls, [fr()], { controls: [OPT, { id: "lat", kind: "range", label: "Latency", field: "latency", multiple: false }, { id: "q", kind: "text", label: "Search", field: "", multiple: false }] });
  assert.equal(m.q("[data-testid=ctl-lat-min]").getAttribute("placeholder"), "7"); assert.equal(m.q("[data-testid=ctl-lat-max]").getAttribute("placeholder"), "48");
  await set(m.q("[data-testid=ctl-lat-min]"), "10"); assert.deepEqual(last(m).patch.values.lat, { min: 10, max: null });
  await set(m.q("[data-testid=ctl-lat-max]"), "abc"); assert.deepEqual(last(m).patch.values.lat, { min: 10, max: null }, "not a number is no bound");
  await set(m.q("[data-testid=ctl-lat-max]"), "40"); assert.deepEqual(last(m).patch.values.lat, { min: 10, max: 40 });
  await set(m.q("[data-testid=ctl-q]"), "err"); await set(m.q("[data-testid=ctl-service]"), "db");
  assert.deepEqual(last(m).patch.values, { lat: { min: 10, max: 40 }, q: "err", service: "db" });
});
test("saved values show in the inputs and follow an update from the host", async () => {
  const m = mountType(controls, [fr()], { controls: [OPT], values: { service: "db" } }); assert.equal((m.q("[data-testid=ctl-service]") as HTMLSelectElement).value, "db");
  await update(m, { options: { controls: [OPT], values: { service: "api" } } }); assert.equal((m.q("[data-testid=ctl-service]") as HTMLSelectElement).value, "api");
});
test("no controls and invalid ids: a message, no throw; every input has a label; text values are not markup", () => {
  assert.match(mountType(controls, [fr()], {}).text(), /No controls yet/);
  assert.match(mountType(controls, [fr()], { controls: [{ id: "bad id", kind: "options" }, null] }).text(), /No controls yet/);
  const m = mountType(controls, [{ fields: [{ name: "service", type: "string" }], values: [["<img src=x onerror=1>"]] }], { controls: [OPT, { id: "q", kind: "text", label: "", field: "", multiple: false }] });
  assert.equal(m.qa("img").length, 0); for (const i of m.qa("select, input")) assert.ok(i.closest("label, fieldset"), "inside a label");
  assert.equal(m.q("[data-testid=viz-controls]").getAttribute("aria-label"), "Controls");
  for (const sz of [{ width: 0, height: 0 }, { width: 300, height: 100 }]) { const z = mountType(controls, [fr()], { controls: [OPT] }, { size: sz }); z.inst.resize(sz); z.inst.destroy(); z.inst.destroy(); }
  assert.equal(mountType(controls, [], { controls: [OPT] }).qa("option").length, 1, "no data: only All");
});
