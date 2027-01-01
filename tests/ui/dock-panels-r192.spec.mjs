// R192-01..03: the dock's Panels menu works with a real pointer (the dock is a closed root, so the outside-click handler must use the composed path),
// opens by registry key (two extensions may give a view the same id), and one Escape that declines a shell confirm does not also close the dock.
import { mkdtempSync, mkdirSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn, runCommand } from "../harness/agent.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /Failed to load resource/] } });

/** Two realm extensions that both register a view with the id "notes" (keys acme.dup-a.notes and acme.dup-b.notes). */
function dupFixtures() {
  const dir = mkdtempSync(join(tmpdir(), "nebula-r192-"));
  const out = [];
  for (const [id, name, text] of [["acme.dup-a", "Notes A", "panel body A"], ["acme.dup-b", "Notes B", "panel body B"]]) {
    const d = join(dir, id); mkdirSync(join(d, "web"), { recursive: true });
    writeFileSync(join(d, "nebula.json"), JSON.stringify({ id, name, version: "0.0.1", description: "TEST FIXTURE ONLY. R192-02.", engines: { nebula: "^0.1.0", sdk: "^0.1.0" }, web: { entry: "web/index.js", isolation: "shadow" },
      contributes: { agent: { views: [{ id: "notes", title: name }] } }, permissions: ["agent:contribute"] }, null, 2));
    writeFileSync(join(d, "web/index.js"), `export default { activate(ctx) { ctx.agent.registerSidePanelView({ id: "notes", title: ${JSON.stringify(name)}, mount({ root }) { const p = document.createElement("p"); p.setAttribute("data-testid", "dup-body"); p.textContent = ${JSON.stringify(text)}; root.append(p); return { dispose: () => p.remove() }; } }); } };\n`);
    out.push(d);
  }
  return out;
}

test("Panels menu: a real pointer picks an item, and a colliding view id opens the right extension's panel", async ({ browser }) => {
  const srv = await startServer({ extensions: [], fixtures: dupFixtures() });
  try {
    const token = (await httpLogin(srv.url, "admin", "acme")).token;
    await installCoreExtensions(srv.url, token);
    for (const id of ["acme.dup-a", "acme.dup-b"]) await installExtension(srv.url, token, id, ["agent:contribute"]);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/me/extensions");
    await page.getByTestId("agent-toggle").click();
    const agent = page.locator("#nb-agent");
    await expect(agent.getByTestId("agent-panels")).toBeVisible();
    for (const [title, body] of [["Notes B", "panel body B"], ["Notes A", "panel body A"]]) {
      await agent.getByTestId("agent-panels").click(); // a real pointer: pointerdown, pointerup, click
      const items = agent.getByTestId("agent-panel-item");
      await expect(items).toHaveCount(2);
      await items.filter({ hasText: title }).click();
      await expect(agent.getByTestId("agent-panels-list")).toHaveCount(0);
      await expect(agent.getByTestId("dup-body")).toHaveText(body);
    }
    // a pointer press outside the menu still closes it
    await agent.getByTestId("agent-panels").click();
    await expect(agent.getByTestId("agent-panels-list")).toBeVisible();
    await page.mouse.click(5, 400);
    await expect(agent.getByTestId("agent-panels-list")).toHaveCount(0);
    await context.close();
  } finally { await srv.stop(); }
});

test("Panels menu keyboard: Arrow Down opens and moves, Home/End jump, Enter opens the panel, Escape closes and returns to the button", async ({ browser }) => {
  const srv = await startServer({ extensions: [], fixtures: dupFixtures() });
  try {
    const token = (await httpLogin(srv.url, "admin", "acme")).token;
    await installCoreExtensions(srv.url, token);
    for (const id of ["acme.dup-a", "acme.dup-b"]) await installExtension(srv.url, token, id, ["agent:contribute"]);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/me/extensions");
    await page.getByTestId("agent-toggle").click();
    const agent = page.locator("#nb-agent");
    const btn = agent.getByTestId("agent-panels");
    const items = agent.getByTestId("agent-panel-item");
    // both extensions register their panel as they activate; under load the second can arrive after the first key, so the opening key is tried until both are listed
    await expect(async () => {
      await btn.focus();
      await page.keyboard.press("ArrowDown");
      await page.waitForTimeout(400);
      const n = await items.count();
      if (n !== 2) { if (n > 0) await page.keyboard.press("Escape"); throw new Error("the list has " + n + " entries"); } // Escape only while the menu is open: with no menu it would close the dock
    }).toPass({ timeout: 20000 });
    await expect(items.nth(0)).toBeFocused();
    await page.keyboard.press("ArrowDown");
    await expect(items.nth(1)).toBeFocused();
    await page.keyboard.press("ArrowDown"); // wraps
    await expect(items.nth(0)).toBeFocused();
    await page.keyboard.press("End");
    await expect(items.nth(1)).toBeFocused();
    await page.keyboard.press("Home");
    await expect(items.nth(0)).toBeFocused();
    await page.keyboard.press("ArrowUp"); // wraps back
    await expect(items.nth(1)).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(agent.getByTestId("agent-panels-list")).toHaveCount(0);
    await expect(btn).toBeFocused();
    await expect(page.locator("#nb-agent-dock")).toBeVisible(); // Escape closed the menu only
    await page.keyboard.press("ArrowDown");
    await expect(items.nth(0)).toBeFocused();
    await page.keyboard.press("ArrowDown");
    await expect(items.nth(1)).toBeFocused();
    const key = await items.nth(1).getAttribute("data-panel"); // entry order is the extensions' activation order, so the second entry is either one
    await page.keyboard.press("Enter");
    await expect(agent.getByTestId("dup-body")).toHaveText(key.includes("dup-b") ? "panel body B" : "panel body A");
    await context.close();
  } finally { await srv.stop(); }
});

test("Escape that declines a shell confirm leaves the dock open", async ({ browser }) => {
  const srv = await startServer({ extensions: [] });
  try {
    const token = (await httpLogin(srv.url, "admin", "acme")).token;
    await installCoreExtensions(srv.url, token);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/me/extensions");
    await page.getByTestId("agent-toggle").click();
    await expect(page.locator("#nb-agent-dock")).toBeVisible();
    const pending = runCommand(page, "ext.nebula.datasources.create", { name: "esc-a", type: "opensearch", config: { baseUrl: "http://127.0.0.1:9" } });
    await page.getByTestId("automation-confirm-cancel").waitFor();
    await page.keyboard.press("Escape");
    const r = await pending;
    expect(r.ok).toBe(false);
    await page.waitForTimeout(300);
    await expect(page.locator("#nb-agent-dock")).toBeVisible();
    await page.keyboard.press("Escape"); // with no dialog, Escape closes the dock as before
    await expect(page.locator("#nb-agent-dock")).toHaveCount(0);
    await context.close();
  } finally { await srv.stop(); }
});
