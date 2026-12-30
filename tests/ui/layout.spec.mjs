// M2f/M2g.1: collapsible navigation, resizable panes (mouse and keyboard), the agent sidebar (resize, maximize, restore),
// per-user persistence, and the same operations as commands. Behaviour only: no colours are asserted.
import { test, expect } from "../harness/fixtures.mjs";
import { runCommand, describe } from "../harness/agent.mjs";

test.use({ allowedErrors: { any: [/\b404\b/, /\b403\b/] } });
const ready = async (page, path = "/") => { await page.goto(path); await page.waitForSelector("html[data-ready]"); await page.locator(".nb-route-loading").waitFor({ state: "detached" }); };
const navBox = (page) => page.locator("#nb-nav").boundingBox();
const dock = (page) => page.locator("#nb-agent").locator(".nb-agent-dock");
const cur = (page) => page.evaluate(() => document.documentElement.style.getPropertyValue("--nb-nav-cur"));

test.describe("navigation", () => {
  test("collapses to an icon rail, hides, expands; keyboard shortcut and command do the same; labels stay accessible", async ({ asRole }) => {
    const page = await asRole("admin");
    await ready(page);
    expect((await navBox(page)).width).toBeGreaterThan(200);
    await page.getByTestId("nav-collapse").click();
    await expect(page.locator(".nb-app")).toHaveAttribute("data-nav", "rail");
    expect((await navBox(page)).width).toBeLessThan(80);
    await expect(page.getByTestId("nav-collapse")).toHaveAttribute("aria-expanded", "false");
    await expect(page.getByTestId("nav-me-extensions")).toHaveAttribute("aria-label", "My extensions"); // still named without its text
    await page.keyboard.press("Control+b");
    await expect(page.locator(".nb-app")).toHaveAttribute("data-nav", "expanded");
    const r = await runCommand(page, "layout.nav.set", { mode: "hidden" });
    expect(r.ok).toBe(true);
    await expect(page.locator(".nb-app")).toHaveAttribute("data-nav", "hidden");
    await expect(page.locator("#nb-nav")).toBeHidden();
    expect((await describe(page)).layout.nav).toBe("hidden");
    await page.getByTestId("nav-collapse").click(); // comes back expanded from hidden
    await expect(page.locator(".nb-app")).toHaveAttribute("data-nav", "expanded");
    expect((await runCommand(page, "layout.nav.set", { mode: "sideways" })).code).toBe("invalid_input");
  });

  test("X25.22: on the icon rail every entry shows its label at once on hover and on keyboard focus, and keeps its accessible name", async ({ asRole }) => {
    const page = await asRole("admin");
    await ready(page);
    await page.getByTestId("nav-collapse").click();
    await expect(page.locator(".nb-app")).toHaveAttribute("data-nav", "rail");
    const items = page.locator("#nb-nav .nb-nav-item");
    const n = await items.count();
    expect(n).toBeGreaterThan(3);
    for (let i = 0; i < n; i++) {
      const item = items.nth(i);
      const name = await item.getAttribute("aria-label");
      expect(name, "item " + i + " has an accessible name").toBeTruthy();
      await item.hover();
      await expect(page.getByTestId("rail-tip")).toHaveText(name);
      const tip = await page.getByTestId("rail-tip").boundingBox(), box = await item.boundingBox();
      expect(tip.x).toBeGreaterThanOrEqual(box.x + box.width); // beside the rail, not clipped by it
    }
    await page.mouse.move(600, 400);
    await expect(page.getByTestId("rail-tip")).toBeHidden();
    await items.nth(1).focus();
    await expect(page.getByTestId("rail-tip")).toHaveText((await items.nth(1).getAttribute("aria-label")));
    await page.keyboard.press("Escape");
    await expect(page.getByTestId("rail-tip")).toBeHidden();
    await page.keyboard.press("Control+b"); // expanded: labels are visible, no tooltip
    await items.nth(1).hover();
    await expect(page.getByTestId("rail-tip")).toBeHidden();
  });

  test("resize by drag and by keyboard, clamped; double-click resets; separator has ARIA values", async ({ asRole }) => {
    const page = await asRole("admin");
    await ready(page);
    const bar = page.getByTestId("nav-resize");
    await expect(bar).toHaveAttribute("role", "separator");
    await expect(bar).toHaveAttribute("aria-orientation", "vertical");
    const w0 = (await navBox(page)).width;
    await expect(bar).toHaveAttribute("aria-valuenow", String(Math.round(w0)));
    const b = await bar.boundingBox();
    await page.mouse.move(b.x + b.width / 2, 300);
    await page.mouse.down();
    await page.mouse.move(b.x + b.width / 2 + 80, 300, { steps: 4 });
    await page.mouse.up();
    expect((await navBox(page)).width).toBeCloseTo(w0 + 80, -1);
    await page.mouse.move(b.x + 80, 300); await page.mouse.down(); await page.mouse.move(b.x + 2000, 300, { steps: 3 }); await page.mouse.up();
    expect((await navBox(page)).width).toBeLessThanOrEqual(420); // max
    await bar.focus();
    await page.keyboard.press("Home");
    expect((await navBox(page)).width).toBe(180); // min
    await page.keyboard.press("ArrowRight");
    expect((await navBox(page)).width).toBe(196);
    await page.keyboard.press("Shift+ArrowRight");
    expect((await navBox(page)).width).toBe(260);
    await expect(bar).toHaveAttribute("aria-valuenow", "260");
    await bar.dblclick();
    expect((await navBox(page)).width).toBe(248);
    await page.keyboard.press("Enter"); // Enter on the bar hides the pane
    await expect(page.locator(".nb-app")).toHaveAttribute("data-nav", "hidden");
  });

  test("layout persists per user and is not shared with another workspace user key", async ({ asRole, browser }) => {
    const page = await asRole("admin");
    await ready(page);
    await runCommand(page, "layout.pane.resize", { pane: "nav", size: 300 });
    await runCommand(page, "layout.nav.set", { mode: "rail" });
    await page.reload(); await page.waitForSelector("html[data-ready]");
    await expect(page.locator(".nb-app")).toHaveAttribute("data-nav", "rail");
    const keys = await page.evaluate(() => Object.keys(localStorage).filter((k) => k.startsWith("nebula.layout.")));
    expect(keys.length).toBeGreaterThan(0);
    expect(keys[0]).toMatch(/^nebula\.layout\.acme:[^.]+\.shell$/); // scoped to workspace and user
    await runCommand(page, "layout.pane.reset", { pane: "nav" });
    expect((await navBox(page)).width).toBe(248);
    // a layout stored for somebody else is ignored
    await page.evaluate(() => localStorage.setItem("nebula.layout.acme:someone-else.shell", JSON.stringify({ nav: "hidden" })));
    await page.reload(); await page.waitForSelector("html[data-ready]");
    await expect(page.locator(".nb-app")).toHaveAttribute("data-nav", "expanded");
  });

  test("clicking the toolbar button and running the command share the dispatcher", async ({ asRole }) => {
    const page = await asRole("admin");
    await ready(page);
    await page.getByTestId("nav-collapse").click();
    await runCommand(page, "layout.nav.toggle", {});
    const h = await page.evaluate(() => window.nebula.commands.history().filter((x) => x.id === "layout.nav.toggle").map((x) => x.source));
    expect(h).toEqual(["ui", "automation"]);
    expect(await cur(page)).toBe("248px");
  });
});

test.describe("agent sidebar", () => {
  test("open, resize by keyboard, maximize and restore by button and command, state persists", async ({ asRole }) => {
    const page = await asRole("admin");
    await ready(page);
    await page.getByTestId("agent-toggle").waitFor();
    await runCommand(page, "agent.panel.open", {});
    await expect(dock(page)).toBeVisible();
    const w0 = Math.round((await dock(page).boundingBox()).width);
    expect(w0).toBe(380);
    expect(await page.evaluate(() => document.body.style.paddingRight)).toBe("380px"); // the page is pushed aside
    const bar = page.locator("#nb-agent").getByTestId("agent-resize");
    await bar.focus();
    await page.keyboard.press("Shift+ArrowLeft"); // dragging left grows the sidebar
    expect(Math.round((await dock(page).boundingBox()).width)).toBe(444);
    await runCommand(page, "layout.pane.resize", { pane: "agent", size: 500 });
    expect(Math.round((await dock(page).boundingBox()).width)).toBe(500);
    expect((await runCommand(page, "layout.pane.resize", { pane: "agent", size: 100 })).ok).toBe(true);
    expect(Math.round((await dock(page).boundingBox()).width)).toBe(320); // min
    await runCommand(page, "layout.pane.resize", { pane: "agent", size: 420 });
    // maximize with the button
    await page.locator("#nb-agent").getByTestId("agent-maximize").click();
    await expect(dock(page)).toHaveAttribute("data-maximized", "true");
    const nav = await navBox(page);
    // the dock slides to its maximized place: read the box until it has settled, not on the first frame after the attribute appears
    await expect.poll(async () => Math.abs((await dock(page).boundingBox()).x - nav.width), { timeout: 5000 }).toBeLessThan(2); // next to the navigation
    const box = await dock(page).boundingBox();
    expect(box.width + nav.width).toBeCloseTo(1280, -1);
    expect((await describe(page)).agentPanel).toMatchObject({ open: true, maximized: true });
    await page.reload(); await page.waitForSelector("html[data-ready]");
    await runCommand(page, "agent.panel.open", {});
    await expect(dock(page)).toHaveAttribute("data-maximized", "true"); // persisted
    expect((await runCommand(page, "agent.panel.restore", {})).ok).toBe(true);
    await expect(dock(page)).not.toHaveAttribute("data-maximized", "true");
    expect(Math.round((await dock(page).boundingBox()).width)).toBe(420);
    await runCommand(page, "agent.panel.maximize", {});
    await expect(dock(page)).toHaveAttribute("data-maximized", "true");
    await runCommand(page, "agent.panel.close", {});
    await expect(dock(page)).toHaveCount(0);
    expect(await page.evaluate(() => document.body.style.paddingRight)).toBe("");
  });

  test("layout.pane.toggle hides and shows both panes; separators expose ARIA values", async ({ asRole }) => {
    const page = await asRole("admin");
    await ready(page);
    await page.getByTestId("agent-toggle").waitFor();
    await runCommand(page, "layout.pane.toggle", { pane: "agent" });
    await expect(dock(page)).toBeVisible();
    const bar = page.locator("#nb-agent").getByTestId("agent-resize");
    await expect(bar).toHaveAttribute("role", "separator");
    await expect(bar).toHaveAttribute("aria-valuenow", "380");
    await expect(bar).toHaveAttribute("aria-valuemin", "0");
    await bar.dblclick();
    await runCommand(page, "layout.pane.toggle", { pane: "agent" });
    await expect(dock(page)).toHaveCount(0);
    await runCommand(page, "layout.pane.toggle", { pane: "nav" });
    await expect(page.locator(".nb-app")).toHaveAttribute("data-nav", "hidden");
    await runCommand(page, "layout.pane.toggle", { pane: "nav" });
    await expect(page.locator(".nb-app")).toHaveAttribute("data-nav", "expanded");
  });
});

test.describe("agent sidebar: core experience", () => {
  test("context chips show the page, slash commands run locally (/help, /max, /new)", async ({ asRole }) => {
    const page = await asRole("admin");
    await ready(page, "/me/extensions");
    await page.getByTestId("agent-toggle").waitFor();
    await runCommand(page, "agent.panel.open", {});
    const agent = page.locator("#nb-agent");
    await expect(agent.getByTestId("agent-chips")).toContainText("My extensions");
    const box = agent.getByLabel("Message");
    await box.fill("/help");
    await box.press("Enter");
    await expect(page.locator(".nb-toast")).toContainText("/new - Start a new conversation");
    await box.fill("/max");
    await box.press("Enter");
    await expect(dock(page)).toHaveAttribute("data-maximized", "true");
    // none of the slash commands reached the server as a message
    await expect(agent.getByText("/help", { exact: true })).toHaveCount(0);
  });
});
