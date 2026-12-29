// R115-02 / R116-01: which agent actions of the first-party extensions run without the person's click is pinned here, exactly. An action that writes
// shared or persistent state, sends or deletes is never safe. Adding or removing a safe action fails this test; the change has to be made in the
// extension, in its manifest (contributes.agent.safeActions, which the host checks) and here, in one reviewed commit.
import { test, after } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync } from "node:fs";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { Window } from "happy-dom";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const win = new Window({ url: "http://localhost/" });
for (const k of ["document", "Node", "Element", "HTMLElement", "Event", "CSSStyleSheet", "MutationObserver"]) { try { globalThis[k] = win[k]; } catch { /* read-only */ } }
globalThis.window = win; globalThis.location = win.location;
// inside the repo (dist/ is ignored) so the bundles can resolve the external `preact`
mkdirSync(join(root, "dist"), { recursive: true });
const tmp = mkdtempSync(join(root, "dist/safe-actions-"));

// The pinned truth: id -> safe, per extension. Everything not listed as true needs a click.
const SAFE = (...ids) => Object.fromEntries(ids.map((i) => [i, true]));
const CONFIRM = (...ids) => Object.fromEntries(ids.map((i) => [i, false]));
const PINNED = {
  explorer: { ...SAFE("set-query", "set-mode", "set-view", "set-range-link", "add-column", "set-range", "set-time-field", "run", "get-state", "toggle-row", "add-filter", "share-link", "open-saved"), ...CONFIRM("save-query", "delete-saved") },
  datasources: { ...SAFE("test"), ...CONFIRM("create", "update", "set-default", "delete") },
  "sample-data": { ...SAFE("get-state", "select-datasource", "configure", "preview", "status"), ...CONFIRM("install", "remove") },
  feedback: { ...SAFE("open", "get-draft", "capture", "remove-screenshot", "hide-area", "attach-page-details", "my-feedback", "inbox-state", "inbox-filter", "inbox-open"), ...CONFIRM("close", "set-draft", "send", "set-status", "add-note", "delete", "export") },
  metrics: { ...SAFE("set-query", "add-query", "remove-query", "set-datasource", "set-builder", "set-mode", "set-range", "set-step", "set-unit", "run", "zoom", "reset-zoom", "get-state", "copy-promql", "share-link", "open-saved"), ...CONFIRM("save-query", "delete-saved") },
  trace: SAFE("set-datasource", "set-range-link", "set-range", "search", "open-trace", "select-span", "toggle-span", "expand-all", "collapse-all", "load-logs", "load-services", "load-dependencies", "get-state"),
  help: SAFE("open", "topics", "search"),
  migrate: { ...SAFE("get-state", "define", "open", "plan", "verify", "status", "report", "translate-query"), ...CONFIRM("create", "run", "pause", "cancel") },
  search: SAFE("search"),
};

const manifest = (e) => JSON.parse(readFileSync(join(root, "extensions", e, "nebula.json"), "utf8"));

async function registered(e) {
  const outfile = join(tmp, e + ".mjs");
  await build({ entryPoints: [join(root, "extensions", e, "web/src/index.ts")], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent",
    jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text", ".md": "text" }, external: ["preact", "preact/*", "happy-dom"],
    alias: { "@nebula/sdk": join(root, "packages/sdk/src/index.ts"), "@nebula/ui/palette": join(root, "packages/ui/src/palette.ts"), "@nebula/ui/charts": join(root, "packages/ui/src/charts.ts"),
      "@nebula/ui/viz": join(root, "packages/ui/src/viz.ts"), "@nebula/ui/data": join(root, "packages/ui/src/data.ts"), "@nebula/ui": join(root, "packages/ui/src/index.ts") } });
  const mod = (await import(pathToFileURL(outfile).href)).default;
  const got = {};
  // any ctx: every property is a function that returns another such value, except agent.registerAction, which records what it is given
  const deep = (path = []) => new Proxy(function () {}, {
    get: (_, k) => k === "then" ? undefined : (path.length === 1 && path[0] === "agent" && k === "registerAction") ? (d) => { got[d.id ?? d.name] = d.safe === true; return { dispose() {} }; } : deep([...path, k]),
    apply: () => deep([...path, "()"]),
  });
  const r = await mod.activate(deep());
  try { await r?.dispose?.(); } catch { /* the stub context has nothing to undo */ }
  return got;
}

for (const e of Object.keys(PINNED)) {
  test(`${e}: the safe agent actions are exactly the pinned set, and the manifest lists exactly those`, async () => {
    const got = await registered(e);
    assert.deepEqual(got, PINNED[e], `${e}: registered actions and their safe flag changed; review it (a write, send or delete is never safe)`);
    const listed = manifest(e).contributes?.agent?.safeActions ?? [];
    assert.deepEqual([...listed].sort(), Object.keys(PINNED[e]).filter((k) => PINNED[e][k]).sort(), `${e}: contributes.agent.safeActions must be exactly the safe set`);
    assert.ok(manifest(e).permissions.includes("agent:contribute"), `${e} needs agent:contribute for safe actions`);
  });
}

test("devtools: all nine actions are read only panels and listed; the helper is the only place that sets safe", () => {
  const src = readFileSync(join(root, "extensions/devtools/web/src/index.ts"), "utf8");
  const ids = [...src.matchAll(/act(?:<[^(]*?>)?\("([a-z-]+)"/g)].map((m) => m[1]).sort();
  assert.deepEqual(ids, ["commands", "config", "extensions", "open-panel", "page-context", "performance", "requests", "run-history", "theme"]);
  assert.equal((src.match(/safe: true/g) ?? []).length, 1, "one helper registers every devtools action; nothing else may claim safe");
  assert.deepEqual([...manifest("devtools").contributes.agent.safeActions].sort(), ids);
  assert.ok(manifest("devtools").permissions.includes("agent:contribute"));
});

test("the first-party extensions that register actions are all pinned", () => {
  const withActions = ["explorer", "datasources", "sample-data", "feedback", "devtools", "metrics", "trace", "help", "migrate", "search"];
  for (const e of withActions) assert.ok(e === "devtools" || PINNED[e], e);
  // a new first-party extension with registerAction has to be added to this test
  const found = readdirSync(join(root, "extensions")).filter((d) => { try { return /registerAction/.test(readFileSync(join(root, "extensions", d, "web/src/index.ts"), "utf8")); } catch { return false; } });
  assert.deepEqual(found.sort(), withActions.sort());
});
after(() => { rmSync(tmp, { recursive: true, force: true }); win.happyDOM?.close?.(); });
