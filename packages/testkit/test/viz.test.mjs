// Tests of conformViz (@nebula/testkit/viz): a good fake type passes every check, and each deliberately broken variant
// fails exactly the check named for it (the guards are real: break one, watch it fail).
import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync, mkdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { conformViz, loadVizFixtures, schemaDefaults, fixtureSatisfies, formatResults } from "../src/viz.mjs";

const here = dirname(fileURLToPath(import.meta.url));
const fixtures = loadVizFixtures(resolve(here, "fixtures"), "nebula.viz.demo");
const decl = {
  id: "nebula.viz.demo", version: "1.0.0", title: "Demo", category: "basic", engines: { viz: "^1.0.0" }, preview: "preview.svg",
  accepts: [{ shape: "table", min: { string: 1, number: 1 }, max: { frames: 1 } }, { shape: "timeseries", min: { time: 1, number: 1 } }],
  optionsSchema: { type: "object", properties: { unit: { type: "string", default: "req/s" }, legend: { type: "boolean", default: true } } },
  capabilities: ["export-csv"], interactions: ["filter"],
};

/** A well behaved type: svg with role and name, tokens only, a focusable bar per row, a click that emits `click`. */
function good(over = {}) {
  return {
    mount(root, p) {
      let props = p, timer = 0;
      const draw = () => {
        const f = props.input.frames[0];
        const rows = f ? f.values[0].length : 0;
        const bars = f ? f.values[0].slice(0, 500).map((_, i) => `<rect tabindex="0" role="button" aria-label="row ${i}" x="${i}" y="0" width="1" height="${Math.min(100, +f.values[f.values.length - 1][i] || 0)}" fill="var(--nb-accent)"/>`).join("") : "";
        root.innerHTML = `<style>text{font-size:12px}:focus-visible{outline:2px solid var(--nb-accent)}</style><svg role="img" aria-label="Demo chart, ${rows} rows" viewBox="0 0 100 100">${bars}<text x="1" y="12">${props.options.unit ?? ""}</text></svg>`;
        for (const r of root.querySelectorAll("rect")) r.addEventListener("click", () => props.emit({ type: "click", selection: { frame: 0, fields: {} } }));
      };
      draw();
      if (over.leakTimer) timer = setInterval(() => {}, 1000);
      if (over.leakListener) window.addEventListener("resize", () => {});
      if (over.fetch) fetch("https://example.com/x").catch(() => {});
      if (over.mutate) over.mutate(root, p);
      return {
        update(n) { props = { ...props, ...n }; draw(); },
        resize() {}, focus() { root.querySelector("rect")?.focus(); },
        async export(kind) { if (kind === "csv") return new Blob(["a,b\n1,2\n"]); throw new Error("not supported"); },
        destroy() { if (!over.keepTimer) clearInterval(timer); root.replaceChildren(); },
        ...over.inst,
      };
    },
  };
}
const run = (impl, o = {}) => conformViz("nebula.viz.demo", { declaration: decl, impl, fixtures, ...o });
const failed = async (impl, o) => (await run(impl, o)).failed;

test("fixtures: loaded, shapes match accepts", () => {
  assert.deepEqual(fixtures.map((f) => f.name), ["series", "table"]);
  assert.equal(fixtureSatisfies(fixtures[1], decl.accepts[0]), true);
  assert.equal(fixtureSatisfies(fixtures[1], decl.accepts[1]), false);
  assert.throws(() => loadVizFixtures(join(here, "fixtures", "none")), /no fixtures/);
  const d = mkdtempSync(join(tmpdir(), "vizfx-")); mkdirSync(join(d, "t")); writeFileSync(join(d, "t", "x.frame.json"), '{"fields":[{"name":"a","type":"number"}],"values":[]}');
  assert.throws(() => loadVizFixtures(d, "t"), /not a frame/);
});

test("schemaDefaults reads nested defaults", () => {
  assert.deepEqual(schemaDefaults({ type: "object", properties: { a: { default: 1 }, o: { type: "object", properties: { b: { default: "x" } } }, n: { type: "number" } } }), { a: 1, o: { b: "x" } });
});

test("a good type passes every check that can run here", async () => {
  const r = await run(good(), { bundle: { bytes: 4000 } });
  assert.deepEqual(r.failed, [], formatResults(r.results.filter((x) => !x.ok)));
  assert.equal(r.results.length, 16);
  const ran = r.results.filter((x) => !x.skipped).map((x) => x.check);
  for (const c of ["defaults-mount", "accepts-render", "destroy-clean", "no-network", "perf-200k", "bundle-size", "events-match-interactions"]) assert.ok(ran.includes(c), c + " did not run");
});

const bad = [
  ["literal colour", good({ mutate: (root) => root.querySelector("svg").insertAdjacentHTML("beforeend", '<circle r="1" fill="#ff0000"/>') }), "no-literal-colours"],
  ["svg without name", good({ mutate: (root) => { root.querySelector("svg").removeAttribute("aria-label"); } }), "a11y-structure"],
  ["font under 12px", good({ mutate: (root) => root.insertAdjacentHTML("beforeend", "<style>text{font-size:9px}</style>") }), "a11y-structure"],
  ["leaked interval", good({ leakTimer: true, keepTimer: true }), "destroy-clean"],
  ["leaked window listener", good({ leakListener: true }), "destroy-clean"],
  ["network call", good({ fetch: true }), "no-network"],
  ["external image", good({ mutate: (root) => root.querySelector("svg").insertAdjacentHTML("beforeend", '<image href="https://example.com/a.png"/>') }), "no-network"],
  ["export not declared", good({ inst: { async export() { return new Blob(["x"]); } } }), "export-matches-capabilities"],
  ["declared export fails", good({ inst: { async export() { throw new Error("nope"); } } }), "export-matches-capabilities"],
  ["undeclared event", good({ mutate: (root, p) => root.addEventListener("click", () => p.emit({ type: "hover", selection: null })) }), "events-match-interactions"],
  ["resize throws", good({ inst: { resize() { throw new Error("boom"); } } }), "resize"],
  ["empty frame throws", { mount(root, p) { if (!p.input.frames.length || !p.input.frames[0].values[0].length) throw new Error("no data"); return good().mount(root, p); } }, "empty-and-bad-data"],
  ["no focus target", good({ inst: { focus() {} } , mutate: (root) => root.querySelectorAll("rect").forEach((r) => r.removeAttribute("tabindex")) }), "keyboard"],
];
for (const [name, impl, check] of bad) {
  test("fails for the right reason: " + name, async () => {
    const r = await run(impl);
    assert.ok(r.failed.includes(check), `expected ${check} to fail, failed: ${r.failed.join(",") || "none"}`);
    assert.ok(r.failed.every((c) => c === check || ["font under 12px", "svg without name", "resize throws"].includes(name)), "unrelated checks failed: " + r.failed.join(","));
  });
}

test("declaration problems are named", async () => {
  const r = await conformViz("nebula.viz.demo", { declaration: { ...decl, version: "x", accepts: [], engines: {} }, impl: good(), fixtures });
  const d = r.results.find((x) => x.check === "declaration");
  assert.equal(d.ok, false);
  assert.match(d.errors.join("\n"), /version is not semver/); assert.match(d.errors.join("\n"), /engines\.viz/); assert.match(d.errors.join("\n"), /accepts is empty/);
});

test("a type with no fixture for a declared shape fails declaration", async () => {
  const r = await run(good(), { fixtures: [fixtures[1]] });
  assert.match(r.results[0].errors.join(), /no fixture satisfies accepts/);
});

test("bundle size over budget fails, under passes, absent is skipped", async () => {
  assert.ok((await failed(good(), { bundle: { bytes: 30000 } })).includes("bundle-size"));
  assert.deepEqual(await failed(good(), { bundle: { bytes: 100 }, skip: ["perf-200k"] }), []);
  assert.ok((await run(good())).results.find((x) => x.check === "bundle-size").skipped);
});

test("a slow type fails the 200k budget", async () => {
  const slow = good({ mutate: () => {} });
  const orig = slow.mount;
  slow.mount = (root, p) => { const i = orig(root, p); const u = i.update; i.update = (n) => { if ((n.input?.frames[0]?.values[0].length ?? 0) > 100000) { const t = Date.now(); while (Date.now() - t < 120); } u(n); }; return i; };
  assert.ok((await failed(slow, { perfBudgetMs: 50 })).includes("perf-200k"));
});

test("the harness restores globals and timers", async () => {
  const before = [globalThis.setTimeout, globalThis.fetch, globalThis.document];
  await run(good({ leakTimer: true }));
  assert.deepEqual([globalThis.setTimeout, globalThis.fetch, globalThis.document], before);
});

test("axe runs for real (not skipped) and catches an unnamed aria role", async () => {
  const ok = await run(good());
  assert.equal(ok.results.find((x) => x.check === "a11y-axe").skipped, undefined);
  const r = await run(good({ mutate: (root) => root.insertAdjacentHTML("beforeend", '<div role="progressbar"></div>') }));
  assert.ok(r.results.find((x) => x.check === "a11y-axe").errors.length > 0, "axe found nothing");
});
