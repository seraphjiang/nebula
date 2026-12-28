// X25.48/52/55/56/57 (lane A of the pass 6 UX work): the panel frame, the panel editor, the Share dialog and edit mode on a phone.
// Every path runs in light, dark and at 390 px with the axe check. Animations and transitions settle before axe (poll computed opacity);
// reads of geometry are polled, never one-shot. LANE_A_SHOTS=<dir> keeps screenshots for the backlog after-shots.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";
import { startFakeProm } from "../harness/fakeprom.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b50[1234]\b/, /\b42[02]\b/, /Failed to load resource/] } });
const T = "2026-01-01T00:00:00Z";
const shot = async (page, name) => { if (process.env.LANE_A_SHOTS) { await page.waitForTimeout(400); await page.screenshot({ path: `${process.env.LANE_A_SHOTS}/${name}.png` }); } };
const VIEWS = [["light", { width: 1280, height: 900 }], ["dark", { width: 1280, height: 900 }], ["dark", { width: 390, height: 844 }]];

async function boot({ prom = false } = {}) {
  const fp = prom ? await startFakeProm() : null;
  const srv = await startServer({ extensions: ["dashboards"], ...(prom ? { env: ALLOW_LOOPBACK } : {}) });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
  await installCoreExtensions(srv.url, token);
  const call = async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
    const t = await r.text();
    if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
    return t ? JSON.parse(t) : null;
  };
  const now = Date.now(), times = [], svcs = [], vals = [];
  for (const s of ["frontend", "checkout", "payment", "cart", "search"]) for (let i = 0; i < 8; i++) { times.push(now - (8 - i) * 300000); svcs.push(s); vals.push(10 + ((i * 7 + s.length * 3) % 17)); }
  const ds = (await call("POST", "/v1/datasources", { name: "rate", type: "static", config: { frames: [{ name: "rate", meta: { shape: "table" }, fields: [{ name: "time", type: "time" }, { name: "service", type: "string" }, { name: "rate", type: "number" }], values: [times, svcs, vals] }] } })).id;
  const put = (id, value) => call("PUT", `/v1/ext-storage/nebula.dashboards/user/dashboards:${id}`, { value });
  const dash = (id, panels) => put(id, { id, name: "Checkout health", timeRange: { from: "now-1h", to: "now" }, updatedAt: T, schemaVersion: 2, requires: [], variables: [], panels });
  const panel = (id, title, type, x, y, w = 6, h = 3) => ({ id, title, viz: { type, options: {} }, queries: [{ ref: "A", datasourceId: ds, query: { mode: "frames" } }], x, y, w, h });
  const promId = fp ? (await call("POST", "/v1/datasources", { name: "prom", type: "prometheus", config: { baseUrl: fp.url } })).id : null;
  const stop = async () => { await srv.stop(); await fp?.stop(); };
  return { srv, call, put, dash, panel, ds, promId, stop };
}

/** Everything a panel draws sits inside its body: the frame is the box, nothing is cut. Polled: charts size in a frame or two. */
async function insideFrame(page, id, what) {
  const body = page.locator(`[data-panel="${id}"] .gp-body`);
  await expect.poll(async () => {
    const b = await body.boundingBox(); if (!b) return "no body";
    for (const el of await what.all()) { const r = await el.boundingBox(); if (!r) return "hidden element"; if (r.y + r.height > b.y + b.height + 1 || r.x + r.width > b.x + b.width + 1 || r.y < b.y - 1) return `outside: ${Math.round(r.y + r.height)} > ${Math.round(b.y + b.height)}`; }
    return "ok";
  }, { timeout: 20000, message: "the content is inside the panel body" }).toBe("ok");
}

for (const [scheme, vp] of VIEWS) {
  test(`X25.48 panel frame: tools in a menu, body fills the frame, every series in the legend, the fallback shows its action (${scheme} ${vp.width})`, async ({ browser }, info) => {
    const b = await boot();
    try {
      await b.dash("frame", [b.panel("ts", "Rate by service", "nebula.viz.timeseries", 0, 0), b.panel("bar", "By service", "nebula.viz.bar", 6, 0), b.panel("fb", "Flows", "sankey", 0, 3, 12, 3)]);
      const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/frame");
      await page.setViewportSize(vp); await page.emulateMedia({ colorScheme: scheme });
      await expect(page.getByTestId("dashboard")).toBeVisible();
      const ts = page.locator('[data-panel="ts"]');
      await expect(ts.getByTestId("plot")).toBeVisible({ timeout: 20000 });
      // the two toolbar buttons are gone from the row: one tools button, overlaid, opens the menu
      await expect(ts.getByRole("button", { name: "Show data table", exact: true })).toHaveCount(0);
      await expect(ts.getByTestId("viz-tools")).toBeVisible();
      // legend: one entry for every series (five), inside the body
      await expect(ts.getByTestId("legend").locator("button")).toHaveCount(5);
      await insideFrame(page, "ts", ts.getByTestId("legend"));
      await insideFrame(page, "ts", ts.getByTestId("plot"));
      await insideFrame(page, "ts", ts.getByTestId("viz-host"));
      await insideFrame(page, "bar", page.locator('[data-panel="bar"]').getByTestId("viz-host"));
      // the fallback: the headline, the sentence and the Install button are all visible without scrolling
      const fb = page.locator('[data-panel="fb"]').getByTestId("viz-fallback");
      await expect(fb).toContainText("not installed");
      await insideFrame(page, "fb", fb.getByTestId("viz-fallback-install"));
      await insideFrame(page, "fb", fb.locator(".nb-empty-desc"));
      // the menu: data table switch and downloads, over the panel and not cut by it
      await ts.getByTestId("viz-tools").click();
      await expect(page.getByTestId("viz-data-toggle")).toBeVisible();
      const m = await page.locator("[data-export=csv]").boundingBox(), vw = page.viewportSize();
      expect(m.x + m.width).toBeLessThanOrEqual(vw.width); expect(m.y + m.height).toBeLessThanOrEqual(vw.height);
      await expect.poll(() => page.getByTestId("viz-data-toggle").evaluate((e) => { let n = e, o = 1; while (n) { if (n.nodeType === 1) o = Math.min(o, Number(getComputedStyle(n).opacity)); n = n.parentNode && (n.parentNode.host || n.parentNode); } return o; })).toBe(1);
      await checkA11y(page, info, { disable: ["label-content-name-mismatch"] });
      await shot(page, `X25-48-after-menu-${scheme}-${vp.width}`);
      await page.getByTestId("viz-data-toggle").click();
      await expect(ts.getByTestId("viz-data").locator("tbody tr").first()).toBeVisible();
      await insideFrame(page, "ts", ts.getByTestId("viz-data"));
      await ts.getByTestId("viz-tools").click(); await page.getByTestId("viz-data-toggle").click(); // back to the chart
      await expect(ts.getByTestId("plot")).toBeVisible();
      await shot(page, `X25-48-after-${scheme}-${vp.width}`);
      await checkA11y(page, info, { disable: ["label-content-name-mismatch"] });
      await context.close();
    } finally { await b.srv.stop(); }
  });
}

for (const [scheme, vp] of VIEWS) {
  test(`X25.57 edit mode: one title, one action row, Share and Export stay out of it, panel titles readable (${scheme} ${vp.width})`, async ({ browser }, info) => {
    const b = await boot();
    try {
      await b.dash("edit", [b.panel("a", "Request rate by service", "nebula.viz.timeseries", 0, 0), b.panel("b", "CPU saturation", "nebula.viz.bar", 6, 0)]);
      const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/edit");
      await page.setViewportSize(vp); await page.emulateMedia({ colorScheme: scheme });
      await expect(page.getByTestId("dashboard")).toBeVisible();
      // view mode: the name once (the heading), the way back is the parent link, Export and Share are there
      await expect(page.getByRole("heading", { level: 1, name: "Checkout health" })).toBeVisible();
      await expect(page.getByText("Checkout health", { exact: true })).toHaveCount(1);
      await expect(page.getByRole("button", { name: "Export", exact: true })).toBeVisible();
      await expect(page.getByTestId("db-share")).toBeVisible();
      await page.getByRole("button", { name: "Edit", exact: true }).click();
      await expect(page.getByRole("button", { name: "Done editing" })).toBeVisible();
      await expect(page.getByRole("button", { name: "Export", exact: true })).toHaveCount(0);
      await expect(page.getByTestId("db-share")).toHaveCount(0);
      await expect(page.getByText("Checkout health", { exact: true })).toHaveCount(1);
      // one action row: Done editing and Save sit on the same line
      const ys = await Promise.all([page.getByRole("button", { name: "Done editing" }), page.getByRole("button", { name: "Save", exact: true })].map((l) => l.boundingBox().then((r) => Math.round(r.y))));
      expect(ys[0]).toBe(ys[1]);
      // titles are whole words, not "Re..."
      for (const id of ["a", "b"]) {
        const t = page.locator(`[data-panel="${id}"] .gp-title`);
        await expect.poll(() => t.evaluate((e) => e.scrollHeight <= e.clientHeight + 1 && e.scrollWidth <= e.clientWidth + 1)).toBe(true);
      }
      await expect(page.locator('[data-panel="a"] .gp-title')).toHaveText("Request rate by service");
      await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true);
      await checkA11y(page, info, { disable: ["label-content-name-mismatch"] });
      await shot(page, `X25-57-after-edit-${scheme}-${vp.width}`);
      await page.getByRole("button", { name: "Done editing" }).click();
      await expect(page.getByTestId("db-share")).toBeVisible();
      await context.close();
    } finally { await b.srv.stop(); }
  });
}

for (const [scheme, vp] of VIEWS) {
  test(`X25.52 panel editor: raw settings behind Advanced, Controls not under Charts, readable at 390 (${scheme} ${vp.width})`, async ({ browser }, info) => {
    const b = await boot({ prom: true });
    try {
      await b.dash("ed", []);
      const { page, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/ed?edit=1");
      await page.setViewportSize(vp); await page.emulateMedia({ colorScheme: scheme });
      await page.getByTestId("db-add-panel").click();
      await page.getByLabel("Datasource").selectOption(b.promId);
      await expect(page.getByTestId("pd-query")).toBeVisible();
      // the second raw JSON box is gone from the first view: it sits behind "Advanced", closed
      const adv = page.getByTestId("query-advanced");
      await expect(adv).toBeVisible();
      await expect(adv.locator("summary")).toHaveText("Advanced");
      await expect(adv).not.toHaveAttribute("open", /.*/);
      await expect(page.getByTestId("query-field").locator("textarea:visible")).toHaveCount(1);
      // Controls is listed with the text and input types, not with the charts
      const groups = await page.getByTestId("pd-type").evaluate((sel) => [...sel.querySelectorAll("optgroup")].map((g) => [g.label, [...g.querySelectorAll("option")].map((o) => o.textContent)]));
      const chartsGroup = groups.find(([l]) => l === "Charts");
      expect(chartsGroup, "a Charts group").toBeTruthy();
      expect(chartsGroup[1]).not.toContain("Controls");
      expect(groups.find(([l]) => /controls/i.test(l))?.[1]).toContain("Controls");
      // Advanced opens on request and shows the settings
      await adv.locator("summary").click();
      await expect(adv).toHaveAttribute("open", /.*/);
      await expect(adv.locator("textarea, input").first()).toBeVisible();
      await expect.poll(() => page.getByTestId("pd-preview").evaluate((e) => { let n = e, o = 1; while (n) { if (n.nodeType === 1) o = Math.min(o, Number(getComputedStyle(n).opacity)); n = n.parentNode && (n.parentNode.host || n.parentNode); } return o; })).toBe(1);
      await expect.poll(() => page.waitForTimeout(500).then(() => true)).toBe(true); // the dialog's colour transitions end
      await checkA11y(page, info, { disable: ["label-content-name-mismatch"] });
      await shot(page, `X25-52-after-editor-${scheme}-${vp.width}`);
      await context.close();
    } finally { await b.stop(); }
  });
}
