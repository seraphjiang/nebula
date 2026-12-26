// UX guards (docs/UX-AUDIT.md, docs/DESIGN.md): what the design pass improved must stay improved.
//   interaction timing (palette opens under 100 ms), keyboard-only flows, focus order and restoration, density, layout at 390 px
//   (no horizontal overflow, no layout shift), accessibility with the palette open in both themes, and screenshot baselines of the
//   screens the pass redesigned (Home, palette) in both themes. Baselines change only on purpose (npm run test:ui:e2e:update).
import { test, expect } from "../harness/fixtures.mjs";

test.use({ allowedErrors: { any: [/\b401\b/, /\b404\b/] } });
const ready = async (page) => { await page.waitForSelector("html[data-ready]"); await page.locator(".nb-route-loading").waitFor({ state: "detached" }); };
const palette = (page) => page.getByTestId("palette");
const openPalette = async (page) => { await page.keyboard.press("Control+k"); await palette(page).waitFor(); };
const FIXED = new Date("2026-03-04T10:30:00Z");

test.describe("command palette", () => {
  test("opens in under 100 ms (in-page, from keydown to a painted dialog)", async ({ asRole }) => {
    const page = await asRole("admin");
    await page.goto("/"); await ready(page);
    await page.getByRole("button", { name: /Search or run a command/ }).waitFor();
    const best = await page.evaluate(async () => {
      const root = () => document.getElementById("nb-agent")?.shadowRoot;
      const times = [];
      for (let i = 0; i < 3; i++) {
        const t0 = performance.now();
        document.dispatchEvent(new KeyboardEvent("keydown", { key: "k", ctrlKey: true, bubbles: true, cancelable: true }));
        await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
        const found = !!root()?.querySelector('[data-testid="palette"]');
        times.push(found ? performance.now() - t0 : Infinity);
        document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
        root()?.querySelector('[data-testid="palette-input"]')?.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
        await new Promise((r) => setTimeout(r, 50));
      }
      return Math.min(...times);
    });
    expect(best, "palette painted within two frames of the shortcut").toBeLessThan(100);
  });

  test("keyboard only: open, type, arrow, Enter navigates; Escape returns focus to where it was", async ({ asRole }) => {
    const page = await asRole("admin");
    await page.goto("/me/extensions"); await ready(page);
    const trigger = page.getByTestId("palette-open");
    await trigger.focus();
    await page.keyboard.press("Control+k");
    const input = page.getByTestId("palette-input");
    await expect(input).toBeFocused();
    await expect(input).toHaveAttribute("role", "combobox");
    await page.keyboard.press("Escape");
    await expect(palette(page)).toHaveCount(0);
    await expect(trigger).toBeFocused();
    await page.keyboard.press("Control+k");
    await expect(input).toBeFocused();
    await page.keyboard.type("adm ext");
    const first = page.getByTestId("palette-item").first();
    await expect(first).toContainText("Extensions");
    await expect(input).toHaveAttribute("aria-activedescendant", (await first.getAttribute("id")) ?? "");
    await page.keyboard.press("Enter");
    await expect(page).toHaveURL(/\/admin\/extensions$/);
  });

  test("fuzzy matches highlight characters and rank prefix matches first", async ({ asRole }) => {
    const page = await asRole("admin");
    await page.goto("/"); await ready(page);
    await openPalette(page);
    await page.keyboard.type("mye");
    await expect(page.getByTestId("palette-item").first()).toContainText("My extensions");
    await expect(page.getByTestId("palette-item").first().locator("mark").first()).toBeVisible();
    await page.keyboard.press("Control+a"); await page.keyboard.type("zzzzqq");
    // nothing matches: the agent fallback is offered instead of an empty list
    await expect(page.getByTestId("palette-item")).toHaveCount(1);
    await expect(page.getByTestId("palette-item").first()).toContainText("Ask the agent: zzzzqq");
    await page.keyboard.press("Control+a"); await page.keyboard.type("zz");
    await expect(palette(page).getByRole("status")).toContainText("No results");
  });

  test("a command with input fields opens an inline form and runs through the shell dispatcher", async ({ asRole }) => {
    const page = await asRole("admin");
    await page.goto("/"); await ready(page);
    await openPalette(page);
    await page.keyboard.type("density");
    await page.getByTestId("palette-item").first().click();
    const form = page.getByTestId("palette-form");
    await expect(form).toBeVisible();
    await form.getByLabel(/density/).selectOption("compact");
    await form.getByRole("button", { name: "Run" }).click();
    await expect(page.locator("html")).toHaveAttribute("data-density", "compact");
    await expect(form.getByRole("status")).toContainText("compact");
  });

  for (const scheme of ["light", "dark"]) {
    test(`accessible with results and with a form open (${scheme})`, async ({ asRole, a11y }) => {
      const page = await asRole("admin");
      await page.emulateMedia({ colorScheme: scheme });
      await page.goto("/"); await ready(page);
      await openPalette(page);
      await page.waitForTimeout(400); // the dialog fades in; axe measures contrast at the settled opacity
      await a11y(page);
      await page.keyboard.type("density");
      await page.getByTestId("palette-item").first().click();
      await page.getByTestId("palette-form").waitFor();
      await page.waitForTimeout(400);
      await a11y(page);
    });
  }
});

test.describe("density and navigation", () => {
  test("density switches from the theme menu, persists across reloads, and is a command", async ({ asRole }) => {
    const page = await asRole("admin");
    await page.goto("/"); await ready(page);
    await page.getByRole("button", { name: /^Theme/ }).click();
    await page.getByTestId("density-compact").click();
    await expect(page.locator("html")).toHaveAttribute("data-density", "compact");
    await page.reload(); await ready(page);
    await expect(page.locator("html")).toHaveAttribute("data-density", "compact");
    const r = await page.evaluate(() => window.nebula.commands.run("density.set", { density: "default" }));
    expect(r).toEqual({ density: "default" });
    await expect(page.locator("html")).not.toHaveAttribute("data-density", /.+/);
    await page.evaluate(() => window.nebula.commands.run("density.set", { density: "bogus" })).then(() => { throw new Error("must refuse"); }, (e) => expect(String(e)).toMatch(/invalid_input|enum/));
  });

  test("focus order starts at the skip link, then the navigation, before page content", async ({ asRole }) => {
    const page = await asRole("admin");
    await page.goto("/"); await ready(page);
    await page.keyboard.press("Tab");
    await expect(page.locator(".nb-skip")).toBeFocused();
    await page.keyboard.press("Tab");
    const inNav = await page.evaluate(() => !!document.activeElement?.closest(".nb-sidebar, nav"));
    expect(inNav, "second tab stop is in the navigation").toBe(true);
  });

  test("the current page is the only highlighted navigation item and resting items are neutral", async ({ asRole }) => {
    const page = await asRole("admin");
    await page.goto("/admin/extensions"); await ready(page);
    const cur = page.locator('.nb-nav-item[aria-current="page"]');
    await expect(cur).toHaveCount(1);
    const rest = page.locator('.nb-nav-item:not([aria-current="page"])').first();
    const [a, b] = await Promise.all([cur.evaluate((e) => getComputedStyle(e).color), rest.evaluate((e) => getComputedStyle(e).color)]);
    expect(a).not.toEqual(b);
    const muted = await page.evaluate(() => { const probe = document.createElement("i"); probe.style.color = "var(--nb-muted-fg)"; document.body.append(probe); const c = getComputedStyle(probe).color; probe.remove(); return c; });
    expect(b, "resting navigation items use the muted foreground, not the link colour").toEqual(muted);
  });
});

test.describe("Home", () => {
  test("shows a getting-started checklist for a fresh workspace and data source and extension sections", async ({ asRole }) => {
    const page = await asRole("admin");
    await page.goto("/"); await ready(page);
    const home = page.locator('[data-view="home"]');
    await expect(home.getByRole("heading", { level: 1 })).toContainText(/Good (morning|afternoon|evening)|Working late/);
    await expect(home.getByTestId("getting-started")).toBeVisible();
    await expect(home.getByRole("progressbar")).toHaveAttribute("aria-valuemax", /\d/);
    await expect(home.getByRole("heading", { name: "Data sources" })).toBeVisible();
    await expect(home.getByRole("heading", { name: "Jump back in" })).toBeVisible();
    await home.getByRole("button", { name: /Dismiss/ }).click().catch(() => home.getByText("Dismiss").click());
    await expect(home.getByTestId("getting-started")).toHaveCount(0);
  });

  test("jump back in lists pages that were opened, newest first", async ({ asRole }) => {
    const page = await asRole("admin");
    await page.goto("/me/extensions"); await ready(page);
    await page.goto("/admin/extensions"); await ready(page);
    await page.goto("/"); await ready(page);
    const rows = page.locator('[data-view="home"] ul[aria-label="Recent pages"] li');
    await expect(rows.first()).toContainText("/admin/extensions");
    await expect(rows.nth(1)).toContainText("/me/extensions");
  });
});

test.describe("narrow screens (390 px)", () => {
  for (const path of ["/", "/me/extensions", "/admin/extensions", "/settings", "/no/such/page"]) {
    test(`${path} has no horizontal overflow and no layout shift`, async ({ asRole }) => {
      const page = await asRole("admin");
      await page.setViewportSize({ width: 390, height: 844 });
      await page.addInitScript(() => { window.__cls = 0; try { new PerformanceObserver((l) => { for (const e of l.getEntries()) if (!e.hadRecentInput) window.__cls += e.value; }).observe({ type: "layout-shift", buffered: true }); } catch { /* unsupported */ } });
      await page.goto(path); await ready(page);
      await page.waitForTimeout(700);
      const m = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, iw: innerWidth, cls: window.__cls }));
      expect(m.sw, "document wider than the viewport").toBeLessThanOrEqual(m.iw);
      expect(m.cls, "cumulative layout shift").toBeLessThan(0.1);
    });
  }
});

test.describe("screenshot baselines", () => {
  for (const scheme of ["light", "dark"]) {
    for (const [name, size] of [["desktop", { width: 1280, height: 800 }], ["mobile", { width: 390, height: 800 }]]) {
      test(`home ${scheme} ${name}`, async ({ asRole }) => {
        const page = await asRole("admin");
        await page.clock.setFixedTime(FIXED);
        await page.emulateMedia({ colorScheme: scheme });
        await page.setViewportSize(size);
        await page.goto("/"); await ready(page);
        await page.getByRole("heading", { name: "Data sources" }).waitFor();
        await page.waitForTimeout(300);
        await expect(page).toHaveScreenshot(`home-${scheme}-${name}.png`, { maxDiffPixelRatio: 0.04 });
      });
    }
    test(`palette ${scheme}`, async ({ asRole }) => {
      const page = await asRole("admin");
      await page.clock.setFixedTime(FIXED);
      await page.emulateMedia({ colorScheme: scheme });
      await page.setViewportSize({ width: 1280, height: 800 });
      await page.goto("/"); await ready(page);
      await openPalette(page);
      await page.waitForTimeout(300);
      await expect(page).toHaveScreenshot(`palette-${scheme}.png`, { maxDiffPixelRatio: 0.04 });
    });
  }
});
