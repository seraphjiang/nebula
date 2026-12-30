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

// X25.60: on a phone Export and Share live in the 40 px "More" menu next to Edit
const more = async (page, vp) => { if (vp.width <= 480) await page.getByTestId("db-more").click(); };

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
      await checkA11y(page, info);
      await shot(page, `X25-48-after-menu-${scheme}-${vp.width}`);
      await page.getByTestId("viz-data-toggle").click();
      await expect(ts.getByTestId("viz-data").locator("tbody tr").first()).toBeVisible();
      await insideFrame(page, "ts", ts.getByTestId("viz-data"));
      await ts.getByTestId("viz-tools").click(); await page.getByTestId("viz-data-toggle").click(); // back to the chart
      await expect(ts.getByTestId("plot")).toBeVisible();
      await shot(page, `X25-48-after-${scheme}-${vp.width}`);
      await checkA11y(page, info);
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
      await more(page, vp);
      await expect(vp.width <= 480 ? page.getByRole("menuitem", { name: "Export" }) : page.getByRole("button", { name: "Export", exact: true })).toBeVisible();
      await expect(page.getByTestId("db-share")).toBeVisible();
      if (vp.width <= 480) await page.keyboard.press("Escape");
      await page.getByRole("button", { name: "Edit", exact: true }).click();
      await expect(page.getByRole("button", { name: "Done editing" })).toBeVisible();
      await expect(page.getByRole("button", { name: "Export", exact: true })).toHaveCount(0);
      await expect(page.getByTestId("db-more")).toHaveCount(0);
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
      await checkA11y(page, info);
      await shot(page, `X25-57-after-edit-${scheme}-${vp.width}`);
      await page.getByRole("button", { name: "Done editing" }).click();
      await more(page, vp);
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
      await page.getByLabel("Data source", { exact: true }).selectOption(b.promId);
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
      await checkA11y(page, info);
      await shot(page, `X25-52-after-editor-${scheme}-${vp.width}`);
      await context.close();
    } finally { await b.stop(); }
  });
}

// X25.56 (P6-05..07, P6-12): the Share dialog. Settled-opacity poll before axe, as in sharing.spec.mjs.
const settledDialog = (p) => expect.poll(() => p.evaluate(() => {
  const walk = (root) => { const d = root.querySelector("[data-testid=share-dialog]"); if (d) return d; for (const e of root.querySelectorAll("*")) { if (e.shadowRoot) { const x = walk(e.shadowRoot); if (x) return x; } } return null; };
  let n = walk(document), worst = 1;
  while (n) { if (n.nodeType === 1) worst = Math.min(worst, Number(getComputedStyle(n).opacity)); n = n.parentNode && (n.parentNode.host || n.parentNode); }
  return String(worst);
}), { message: "the dialog finished fading in" }).toBe("1");
const lum = (c) => { const [r, g, b] = c.match(/\d+(\.\d+)?/g).slice(0, 3).map((x) => { const v = Number(x) / 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; }); return 0.2126 * r + 0.7152 * g + 0.0722 * b; };
const contrast = (a, b) => { const [x, y] = [lum(a), lum(b)].sort((m, n) => n - m); return (x + 0.05) / (y + 0.05); };

for (const [scheme, vp] of VIEWS) {
  test(`X25.56 Share dialog: error beside the field with a hint, suggestions, intro follows the mode, rows wrap, Add readable (${scheme} ${vp.width})`, async ({ browser }, info) => {
    const b = await boot();
    try {
      await b.dash("sh", []);
      const { page: p, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/sh");
      await p.setViewportSize(vp); await p.emulateMedia({ colorScheme: scheme });
      await more(p, vp);
      await p.getByTestId("db-share").click({ timeout: 40000 });
      const dlg = p.getByTestId("share-dialog");
      await expect(dlg).toBeVisible();
      // the intro sentence follows the selected mode
      const intro = p.locator("[role=dialog] .nb-dialog-desc, [role=dialog] p").first();
      await expect(p.getByRole("dialog")).toContainText("Only you and the people listed below can open it.");
      await p.getByTestId("share-general").selectOption("write");
      await expect(p.getByRole("dialog")).toContainText("Everyone in this workspace can view and edit it");
      await expect(p.getByRole("dialog")).not.toContainText("Only you and the people");
      await p.getByTestId("share-general").selectOption("read");
      await expect(p.getByRole("dialog")).toContainText("Everyone in this workspace can open it");
      await p.getByTestId("share-general").selectOption("none");
      await expect(p.getByRole("dialog")).toContainText("Only you and the people listed below can open it.");
      void intro;
      // Add is readable while disabled (text against its own background at least 3:1)
      const add = p.getByTestId("share-add");
      await expect(add).toBeDisabled();
      await expect(add).toHaveText("Add person");
      const colors = await add.evaluate((e) => { const cs = getComputedStyle(e); return { fg: cs.color, bg: cs.backgroundColor, op: cs.opacity }; });
      expect(colors.op).toBe("1");
      expect(contrast(colors.fg, colors.bg), `disabled Add ${colors.fg} on ${colors.bg}`).toBeGreaterThanOrEqual(3);
      // suggestions: groups offer the person's own groups (the people directory, listUsers, is not implemented yet: no list, no error)
      await p.getByTestId("share-add-kind").selectOption("group");
      await expect(add).toHaveText("Add group");
      await expect.poll(() => p.locator("#sh-names option").evaluateAll((o) => o.map((x) => x.value))).toContain("admin");
      await expect(p.getByTestId("share-add-name")).toHaveAttribute("placeholder", "Group name");
      // the refusal: beside the field, sentence case, with the hint, and nothing above it moves
      await p.getByTestId("share-add-kind").selectOption("user");
      const name = p.getByTestId("share-add-name");
      await name.fill("viewer"); // a group typed while Person is selected
      // the dialog is centred, so it grows both ways: measure the field against the heading above it, not the page
      const head = p.getByRole("heading", { name: "Add a person or a group" });
      const top = async () => Math.round((await name.boundingBox()).y - (await head.boundingBox()).y);
      // under load the dialog can still be settling after the fill: take the reference once two reads agree
      let y0 = await top();
      await expect.poll(async () => { const y = await top(); const same = y === y0; y0 = y; return same; }, { intervals: [100, 100, 200, 400] }).toBe(true);
      await p.getByTestId("share-add").click();
      const err = p.getByTestId("share-error");
      await expect(err).toBeVisible();
      await expect(err).toHaveText(/^That person or group cannot be added\. Check the spelling, and that Person is the right kind/);
      // the centred dialog re-centres when the error adds a line, and a half pixel can snap either way: one pixel of rounding is not a move, a line of text (about 20 px) is
      await expect.poll(async () => Math.abs((await top()) - y0), { message: "the field stays under its heading when the error appears" }).toBeLessThanOrEqual(1);
      const eb = await err.boundingBox(), nb = await name.boundingBox();
      expect(eb.y).toBeGreaterThanOrEqual(nb.y + nb.height - 1); // under the field it is about
      await expect(name).toHaveAttribute("aria-invalid", "true");
      // typing clears it; a real group is added and its row keeps the whole name, wrapping on a phone
      await p.getByTestId("share-add-kind").selectOption("group");
      await expect(err).toHaveCount(0);
      await name.fill("viewer");
      await p.getByTestId("share-add").click();
      const row = p.getByTestId("share-row-group-viewer");
      await expect(row).toBeVisible();
      await expect.poll(() => row.locator(".sh-who").evaluate((e) => e.scrollWidth <= e.clientWidth + 1 && getComputedStyle(e).textOverflow !== "" )).toBe(true);
      await expect(row.locator(".sh-who")).toHaveText("Group viewer");
      await expect.poll(() => p.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true);
      await settledDialog(p);
      await p.waitForTimeout(600); // colour transitions of the theme switch end
      await checkA11y(p, info);
      await shot(p, `X25-56-after-share-${scheme}-${vp.width}`);
      await name.fill("nobody-here"); await p.getByTestId("share-add-kind").selectOption("user"); await name.fill("nobody-here");
      await p.getByTestId("share-add").click();
      await expect(p.getByTestId("share-error")).toBeVisible();
      await shot(p, `X25-56-after-share-error-${scheme}-${vp.width}`);
      await p.getByTestId("share-done").click();
      await expect(dlg).toHaveCount(0);
      await context.close();
    } finally { await b.srv.stop(); }
  });
}

// X25.p20-3: the Share dialog when loading who has access fails: a 429 gives Try again with a countdown, a 500 a plain sentence (no "details" that do not exist).
for (const [status, headers, want, notWant] of [[429, { "Retry-After": "6" }, "Too many requests. Wait a few seconds and try again.", /details/i], [500, {}, "Nebula had a problem answering. Try again in a moment.", /open the details/i]]) {
  test(`X25.p20-3 Share dialog: a ${status} while opening says what to do`, async ({ browser }) => {
    const b = await boot();
    try {
      await b.dash("sh", []);
      const { page: p, context } = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards/sh");
      await p.route(/\/v1\/resources\/[^/]+\/[^/]+\/access$/, (r) => (r.request().method() === "GET" ? r.fulfill({ status, contentType: "application/json", headers, body: JSON.stringify({ code: status === 429 ? "rate_limited" : "internal", message: "Request failed", hint: "Retry after the time in the Retry-After header." }) }) : r.continue()));
      await p.getByTestId("db-share").click({ timeout: 40000 });
      const err = p.getByTestId("share-error-general");
      await expect(err).toContainText(want);
      await expect(p.getByRole("dialog")).not.toContainText(notWant);
      await expect(p.getByRole("dialog")).not.toContainText("Retry after the time in the Retry-After header");
      if (status === 429) await expect(p.getByTestId("retry-wait")).toContainText(/Available in [1-6]s/);
      await p.getByRole("button", { name: /^Try again/ }).click({ timeout: 10000 });
      await context.close();
    } finally { await b.srv.stop(); }
  });
}
