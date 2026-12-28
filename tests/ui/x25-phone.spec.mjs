// X25.27, X25.28, X25.29 (docs/UX-REVIEW-3.md 12.4, P3-01 to P3-03): on a 390 px phone every control on the correlation path is a 40 px target, the data source name is not cut,
// Traces is a list of compact rows with the row menu inside its row, and the trace waterfall fits its panel with readable names.
import { test, expect } from "../harness/fixtures.mjs";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { root } from "../harness/env.mjs";
import { openOn } from "../harness/agent.mjs";
import { startFakeProm } from "../harness/fakeprom.mjs";
import { startFakeTraces } from "../harness/faketrace.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { httpLogin } from "../harness/auth.mjs";

// these pages load an extension and a fake data source; on a busy machine that takes longer than the default 5 s assertion timeout
test.use({ actionTimeout: 30_000 });
expect.configure({ timeout: 30_000 });

test.use({ allowedErrors: { any: [/\b404\b/, /\b403\b/, /\b40[04]\b/, /\b50[1234]\b/] } });

const manifest = (id) => JSON.parse(readFileSync(join(root, "extensions", id, "nebula.json"), "utf8"));

async function boot() {
  const fakeT = await startFakeTraces(), fakeP = await startFakeProm();
  const ids = ["explorer", "metrics", "trace", "dashboards"];
  const srv = await startServer({ env: ALLOW_LOOPBACK, extensions: ids });
  const token = (await httpLogin(srv.url, "admin", "acme")).token;
  for (const id of ids) await installExtension(srv.url, token, manifest(id).id ?? "nebula." + id, manifest(id).permissions ?? []);
  await installCoreExtensions(srv.url, token);
  for (const [name, type, baseUrl] of [["otel-logs", "opensearch", fakeT.url], ["prometheus", "prometheus", fakeP.url]]) {
    const r = await fetch(srv.url + "/v1/datasources", { method: "POST", headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: JSON.stringify({ name, type, config: { baseUrl } }) });
    expect(r.ok).toBe(true);
  }
  return { srv, stop: async () => { await srv.stop(); await fakeT.stop(); await fakeP.stop(); } };
}

/** Every visible interactive control on the page (through open shadow roots) smaller than 40 x 40 px; the closed drawer and zero size boxes do not count, a checkbox counts through its label. */
const smallTargets = (page) => page.evaluate(() => {
  const out = [];
  const sel = "a[href], button, select, input:not([type=hidden]), textarea, summary, [role=button], [role=tab], [role=treeitem]";
  const walk = (rootNode) => {
    for (const el of rootNode.querySelectorAll("*")) {
      if (el.shadowRoot) walk(el.shadowRoot);
      if (!el.matches?.(sel)) continue;
      let box = el;
      if (el.matches("input[type=checkbox], input[type=radio]")) box = el.closest("label") ?? el;
      const b = box.getBoundingClientRect();
      if (!b.width || !b.height || b.right <= 0 || b.left >= window.innerWidth || b.bottom <= 0) continue; // the closed navigation drawer is off screen
      if (b.width < 39.5 || b.height < 39.5) out.push(`${el.tagName.toLowerCase()}${el.dataset?.testid ? "#" + el.dataset.testid : ""} "${(el.textContent || el.getAttribute("aria-label") || "").trim().slice(0, 20)}" ${Math.round(b.width)}x${Math.round(b.height)}`);
    }
  };
  walk(document);
  return out;
});

test("X25.27: at 390 px every control in Explorer, Metrics, Traces, trace detail and Dashboards is a 40 px target", async ({ browser }) => {
  const { srv, stop } = await boot();
  try {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/explorer");
    await page.setViewportSize({ width: 390, height: 844 }); await page.waitForTimeout(600); // the drawer and the toolbar settle after the resize
    await expect(page.getByTestId("row-related-trace-0")).toBeVisible();
    expect(await smallTargets(page), "explorer").toEqual([]);
    // the per row links are 40 px high and sit inside their row
    for (const t of ["row-related-trace-0", "row-related-metrics-0"]) {
      const b = await page.getByTestId(t).boundingBox();
      expect(b.height).toBeGreaterThanOrEqual(40); expect(b.width).toBeGreaterThanOrEqual(40);
    }
    for (const path of ["/metrics", "/traces", "/dashboards"]) {
      await page.goto(srv.url + path); await page.waitForSelector("html[data-ready]");
      await page.waitForTimeout(1200);
      if (path === "/traces") await expect(page.getByTestId("trace-results")).toBeVisible();
      expect(await smallTargets(page), path).toEqual([]);
    }
    await page.goto(srv.url + "/traces"); await page.waitForSelector("html[data-ready]");
    await page.getByTestId("trace-open-0").click();
    await expect(page.getByTestId("waterfall")).toBeVisible();
    expect(await smallTargets(page), "trace detail").toEqual([]);
    await context.close();
  } finally { await stop(); }
});

test("X25.27: the data source select shows the whole name at 390 px, with the Filters button on the next row", async ({ browser }) => {
  const { srv, stop } = await boot();
  try {
    for (const path of ["/explorer", "/metrics", "/traces"]) {
      const { page, context } = await openOn(browser, srv.url, "admin", "acme", path);
      await page.setViewportSize({ width: 390, height: 844 }); await page.waitForTimeout(600); // the drawer and the toolbar settle after the resize
      const sel = page.getByTestId("ds-select");
      await expect(sel).toBeVisible();
      const need = await sel.evaluate((el) => {
        const o = el.selectedOptions[0], cs = getComputedStyle(el), c = document.createElement("canvas").getContext("2d");
        c.font = `${cs.fontWeight} ${cs.fontSize} ${cs.fontFamily}`;
        return Math.ceil(c.measureText(o.textContent).width + parseFloat(cs.paddingLeft) + parseFloat(cs.paddingRight) + 28); // 28: the arrow
      });
      const b = await sel.boundingBox();
      expect(b.width, `${path}: select ${Math.round(b.width)} px for a name of ${need} px`).toBeGreaterThanOrEqual(need);
      await context.close();
    }
  } finally { await stop(); }
});

test("X25.28: Traces at 390 px: compact rows, the row menu inside its row, the summary on one line", async ({ browser }) => {
  const { srv, stop } = await boot();
  try {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/traces");
    await page.setViewportSize({ width: 390, height: 844 }); await page.waitForTimeout(600); // the drawer and the toolbar settle after the resize
    const rows = page.locator('[data-testid^="trace-row-"]');
    await expect(rows.first()).toBeVisible();
    const n = await rows.count();
    expect(n).toBeGreaterThanOrEqual(3);
    for (let i = 0; i < n; i++) {
      const r = await rows.nth(i).boundingBox(), m = await page.getByTestId(`trace-menu-${i}`).boundingBox();
      expect(r.height, `row ${i} height`).toBeLessThanOrEqual(110); // it was 190
      // the menu button lies inside its row (it was drawn at the left edge, outside any card)
      expect(m.x).toBeGreaterThanOrEqual(r.x + r.width / 2); expect(m.x + m.width).toBeLessThanOrEqual(r.x + r.width + 0.5);
      expect(m.y).toBeGreaterThanOrEqual(r.y - 0.5); expect(m.y + m.height).toBeLessThanOrEqual(r.y + r.height + 0.5);
    }
    const stats = await page.getByTestId("trace-summary").boundingBox();
    expect(stats.height).toBeLessThanOrEqual(80); // one line of four figures, not a 2 x 2 grid
    // the first screen holds the first rows with their numbers
    const last = await rows.nth(Math.min(2, n - 1)).boundingBox();
    expect(last.y + last.height).toBeLessThanOrEqual(844);
    // a row is still complete: name, start, spans, errors and duration are all there
    const text = await rows.first().innerText();
    for (const w of ["frontend", "GET /search", "900 ms"]) expect(text).toContain(w);
    expect(await rows.first().locator("td[data-label]:visible").count()).toBeGreaterThanOrEqual(6); // start, name, trace id, spans, errors, duration
    // opening a trace and the menu still work
    await page.getByTestId("trace-menu-0").click();
    await expect(page.getByRole("menuitem", { name: "Open trace" })).toBeVisible();
    await context.close();
  } finally { await stop(); }
});

test("X25.29: trace detail at 390 px: the waterfall fits its panel, names are readable, no sideways scroll, '1 error'", async ({ browser }) => {
  const { srv, stop } = await boot();
  try {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/traces");
    await page.setViewportSize({ width: 390, height: 844 }); await page.waitForTimeout(600); // the drawer and the toolbar settle after the resize
    await expect(page.getByTestId("trace-open-2")).toBeVisible({ timeout: 45_000 }); // the extension can take longer than the action timeout to load under a busy machine
    await page.getByTestId("trace-open-2").click();
    const wf = page.getByTestId("waterfall");
    await expect(wf).toBeVisible();
    await page.waitForTimeout(300);
    const m = await wf.evaluate((fig) => { const s = fig.querySelector("svg").getBoundingClientRect(), f = fig.getBoundingClientRect(); return { svg: s.width, fig: f.width, scroll: fig.scrollWidth, client: fig.clientWidth, right: s.right, figRight: f.right }; });
    expect(m.svg).toBeLessThanOrEqual(m.fig + 1);
    expect(m.scroll).toBeLessThanOrEqual(m.client + 1); // nothing to scroll sideways
    expect(m.right).toBeLessThanOrEqual(m.figRight + 1);
    // every span row is a 40 px target and its name is whole (short names are never cut)
    const items = wf.getByRole("treeitem");
    const count = await items.count();
    expect(count).toBeGreaterThanOrEqual(5);
    for (let i = 0; i < count; i++) expect((await items.nth(i).boundingBox()).height).toBeGreaterThanOrEqual(40);
    const first = await items.first().locator("text.wf-label").innerHTML();
    expect(first).toContain("frontend"); expect(first).toContain("GET /checkout"); expect(first).not.toContain("\u2026");
    // the names are readable: 12 px text or more on screen
    expect(await items.first().locator("text.wf-label").evaluate((t) => t.getBoundingClientRect().height)).toBeGreaterThanOrEqual(11);
    // the bars of every row lie inside the panel
    const bars = await wf.locator("rect.wf-bar").evaluateAll((els, edge) => els.map((e) => e.getBoundingClientRect().right <= edge + 1), m.figRight);
    expect(bars.every(Boolean)).toBe(true);
    // the plural: one error reads "1 error"
    await expect(page.getByTestId("trace-meta")).toContainText("1 error");
    await expect(page.getByTestId("trace-meta")).not.toContainText("1 errors");
    // selecting a span still shows its details
    await items.nth(1).click();
    await expect(page.getByText("Span id").first()).toBeVisible();
    await context.close();
  } finally { await stop(); }
});

test("X25.29: at 1440 px the waterfall keeps the wide layout (names left, bars right)", async ({ browser }) => {
  const { srv, stop } = await boot();
  try {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/traces");
    await page.setViewportSize({ width: 1440, height: 900 });
    await expect(page.getByTestId("trace-open-2")).toBeVisible({ timeout: 45_000 }); // the extension can take longer than the action timeout to load under a busy machine
    await page.getByTestId("trace-open-2").click();
    const wf = page.getByTestId("waterfall");
    await expect(wf).toBeVisible();
    await expect(wf).not.toHaveClass(/wf-stack/);
    const r = await wf.getByRole("treeitem").first().boundingBox();
    expect(r.height).toBeLessThan(40);
    await context.close();
  } finally { await stop(); }
});
