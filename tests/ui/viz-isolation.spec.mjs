// H-9 regression (docs/SECURITY-DESIGN-REVIEW.md, ADR 0002 15.13): a visualization pack gets only its own drawing surface.
// An unsigned, viz:render-approved hostile pack (tests/e2e/fixtures/viz-hostile) tries root.host, getRootNode(), parentNode/parentElement walks,
// document.querySelector, window.parent/top and shadowRoot of every element it can reach, and reports what it could read.
// The page is opened WITHOUT captureRoots/forceOpen: roots stay closed, exactly as in production (a pack must not get a test back door).
// What this pins down:
//  - a sibling panel's drawn data (inside that panel's closed root) is never readable;
//  - KNOWN LIMITATION (closed by the sandboxed iframe runtime, X30.2): a same-realm pack can still climb to Dashboards' own chrome (titles, buttons).
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { root } from "../harness/env.mjs";
import { captureRoots } from "../e2e/lib.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b409\b/] } });

const frame = (name, fields, values) => [{ name, meta: { shape: "table" }, fields, values }];
const SECRET = "31337", SHOWN = /31[.,]?3/; // the stat pack may abbreviate the value

test("a hostile pack cannot read what another panel drew, and cannot walk to the page through its root", async ({ browser }) => {
  const srv = await startServer({ extensions: ["dashboards"], fixtures: [join(root, "tests/e2e/fixtures/viz-hostile")], env: { NEBULA_VIZ_ALLOW_IN_REALM_PACKS: "1" } }); // R44-01: the hostile pack only mounts with the dev key
  try {
    const { token, storageState } = await httpLogin(srv.url, "admin", "acme");
    await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
    await installCoreExtensions(srv.url, token);
    const call = async (method, path, body) => {
      const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
      const t = await r.text(); if (r.status >= 300) throw new Error(`${method} ${path}: ${r.status} ${t}`); return t ? JSON.parse(t) : null;
    };
    await call("POST", "/v1/extensions", { id: "acme.viz-hostile", allowUnsigned: true });
    await call("PATCH", "/v1/extensions/acme.viz-hostile", { policy: "default-on", grantPermissions: ["viz:render"] });
    const one = (await call("POST", "/v1/datasources", { name: "one", type: "static", config: { frames: frame("latency", [{ name: "p95", type: "number" }], [[Number(SECRET)]]) } })).id;
    const cats = (await call("POST", "/v1/datasources", { name: "cats", type: "static", config: { frames: frame("r", [{ name: "service", type: "string" }, { name: "count", type: "number" }], [["web", "db"], [120, 80]]) } })).id;
    const bars = (await call("POST", "/v1/datasources", { name: "bars", type: "static", config: { frames: frame("r", [{ name: "service", type: "string" }, { name: "count", type: "number" }], [["canary-qq", "canary-zz"], [120, 80]]) } })).id;
    const panels = [["hostile", "Hostile panel", "acme.viz.hostile", cats], ["stat", "Sibling panel title", "nebula.viz.stat", one], ["bar", "Bar panel", "nebula.viz.bar", bars]];
    await call("PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:iso", { value: { id: "iso", name: "Iso", timeRange: { from: "now-1h", to: "now" }, updatedAt: "2026-01-01T00:00:00Z", schemaVersion: 2, requires: [], variables: [],
      panels: panels.map(([id, title, type, ds], i) => ({ id, title, viz: { type, options: {} }, queries: [{ ref: "A", datasourceId: ds, query: { mode: "frames" } }], x: i * 4, y: 0, w: 4, h: 4 })) } });

    // a plain context: no captureRoots, no forceOpen
    const context = await browser.newContext({ baseURL: srv.url, storageState, viewport: { width: 1280, height: 800 } });
    await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, token);
    const page = await context.newPage();
    await page.goto(srv.url + "/dashboards/iso");
    await page.waitForSelector("html[data-ready]");
    await page.waitForFunction(() => globalThis.__hostile?.scans === 2, null, { timeout: 30000 });
    const r = await page.evaluate(() => ({ ...globalThis.__hostile, text: globalThis.__hostile.text }));
    expect(r.mounts, "the hostile pack ran").toBeGreaterThan(0);

    // the property that matters: nothing a sibling pack drew is readable (its root is closed and nothing hands it out)
    expect(r.text, "sibling panel data").not.toContain(SECRET);
    expect(r.text, "sibling panel data (formatted)").not.toMatch(SHOWN);
    expect(r.text, "the bar pack's drawing").not.toContain("canary-qq");
    expect(r.rootHasShadowRootProp, "host.shadowRoot of its own host").toBe(false);
    // the page itself is the top window and cannot be reached through window.parent/top as another frame
    expect(r.topIsSelf && r.parentIsSelf).toBe(true);

    // positive control and KNOWN LIMITATION: the probe does read Dashboards' own chrome through root.host.getRootNode(); the sandboxed frame (X30.2) removes this
    expect(r.text, "probe control: the chrome of Dashboards is reachable by a same-realm pack").toContain("Sibling panel title");

    await context.close();

    // control: with roots forced open (test only) the sibling panel's value IS on the page, so "not found" above means "closed", not "not drawn"
    const open = await browser.newContext({ baseURL: srv.url, storageState, viewport: { width: 1280, height: 800 } });
    await captureRoots(open, { forceOpen: true });
    await open.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, token);
    const p2 = await open.newPage();
    await p2.goto(srv.url + "/dashboards/iso"); await p2.waitForSelector("html[data-ready]");
    await expect(p2.locator('[data-panel="stat"]').getByText(SHOWN).first()).toBeVisible({ timeout: 20000 });
    await expect(p2.locator('[data-panel="bar"]').getByText("canary-qq").first()).toBeAttached({ timeout: 20000 });
    await open.close();
  } finally { await srv.stop(); }
});

test("by default the in-realm style hostile pack is listed as a frame pack: it can no longer mount in the realm (viz.allow_in_realm_packs is closed, X32.2)", async () => {
  const srv = await startServer({ extensions: ["dashboards"], fixtures: [join(root, "tests/e2e/fixtures/viz-hostile")] });
  try {
    const { token } = await httpLogin(srv.url, "admin", "acme");
    const call = (method, path, body) => fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) }).then((r) => r.json());
    await call("POST", "/v1/extensions", { id: "acme.viz-hostile", allowUnsigned: true });
    await call("PATCH", "/v1/extensions/acme.viz-hostile", { policy: "default-on", grantPermissions: ["viz:render"] });
    const list = await call("GET", "/v1/visualizations");
    expect(list.items.find((t) => t.id === "acme.viz.hostile")).toMatchObject({ state: "enabled", runtime: "frame" }); // runs in the sandbox frame: tests/ui/viz-sandbox.spec.mjs
    expect(list.packs.find((p) => p.extension === "acme.viz-hostile")?.state).toBe("enabled");
  } finally { await srv.stop(); }
});
