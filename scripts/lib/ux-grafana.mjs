// Same density and effort numbers for a local Grafana (comparison only, loopback, anonymous admin; see scripts/ux-compare-grafana.mjs for
// how to start it). Selectors are Grafana 11 specific; a step that does not resolve is recorded as failed, not guessed.
import { chromium } from "@playwright/test";
import { chromiumPath } from "./ux-env.mjs";
import { measurePage } from "./ux-page.mjs";
import { effort } from "./ux-metrics-lib.mjs";

const OPT = { main: "main, [data-testid='data-testid Dashboard page'], .main-view, #pageContent", chrome: ["header", "[data-testid='data-testid navigation mega-menu'], nav[aria-label='Main menu'], .main-view > div > div:first-child nav"] };
const SCREENS = [["home", "/"], ["dashboards-list", "/dashboards"], ["datasources", "/connections/datasources"], ["org-settings", "/org"], ["admin-settings", "/admin/settings"], ["explore", "/explore"]];

export async function measureGrafana(port, { widths = [1440, 390], theme = "light" } = {}) {
  const base = `http://127.0.0.1:${port}`, out = { density: {}, tasks: {} };
  const browser = await chromium.launch({ executablePath: chromiumPath() });
  try {
    for (const w of widths) {
      const ctx = await browser.newContext({ viewport: { width: w, height: w <= 480 ? 844 : 900 }, colorScheme: theme });
      const page = await ctx.newPage();
      for (const [name, path] of SCREENS) {
        try { await page.goto(base + path, { waitUntil: "networkidle", timeout: 20000 }); await page.waitForTimeout(800); out.density[`${name}@${w}`] = await measurePage(page, OPT); }
        catch (e) { console.error(`grafana ${name}@${w}: ${String(e.message).split("\n")[0]}`); }
      }
      await ctx.close();
    }
    // tasks at desktop width, from Home
    const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 } });
    const page = await ctx.newPage();
    const run = async (name, fn) => {
      const steps = []; const step = async (kind, label, action, until) => { const t0 = performance.now(); await action(); if (until) await page.locator(until).first().waitFor({ timeout: 10000 }); steps.push({ kind, label, ms: Math.round(performance.now() - t0) }); };
      try { await page.goto(base + "/", { waitUntil: "networkidle" }); await fn(step); out.tasks[`${name}@1440`] = effort(steps); } catch (e) { out.tasks[`${name}@1440`] = { failed: String(e.message).split("\n")[0] }; }
    };
    await run("first-result:Explore", async (step) => {
      await step("click", "Nav: Explore", () => page.getByRole("link", { name: "Explore" }).first().click(), "[data-testid='data-testid Query field'], .monaco-editor, [data-testid*='query-editor']");
      await step("type", "Query", async () => { await page.keyboard.type("up"); }, null);
      await step("key", "Shift+Enter", () => page.keyboard.press("Shift+Enter"), "[data-testid*='Panel'], canvas, svg");
    });
    await run("add-data-source", async (step) => {
      await step("click", "Nav: Data sources", () => page.goto(base + "/connections/datasources"), "text=Add new data source");
      await step("click", "Add new data source", () => page.getByRole("link", { name: "Add new data source" }).first().click(), "input[placeholder*='Filter'], input[type=search]");
      await step("click", "Pick Prometheus", () => page.getByText("Prometheus", { exact: true }).first().click(), "input[id*='connection-url'], input[placeholder*='localhost']");
      await step("type", "URL", () => page.locator("input[id*='connection-url'], input[placeholder*='localhost']").first().fill("http://127.0.0.1:1"), null);
      await step("click", "Save & test", () => page.getByRole("button", { name: /save & test/i }).click(), "[data-testid*='alert'], [role=alert]");
    });
    await ctx.close();
  } finally { await browser.close(); }
  return out;
}
