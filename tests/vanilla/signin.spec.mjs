// Vanilla Nebula, real sign-in (no test mode): the first run creates the administrator with the one-time setup token,
// then that person signs in through the form and lands in a shell with no extensions. Also the anonymous screen.
import { randomBytes } from "node:crypto";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer } from "../../packages/testkit/src/index.mjs";

test.use({ allowedErrors: { any: [/\b401\b/, /\b404\b/] } }); // the anonymous boot call is refused by design

test("local sign-in: setup token, then username and password, then an empty shell", async ({ page }) => {
  const s = await startServer({ testMode: false, args: ["--auth", "--auth-insecure-cookies"] });
  try {
    expect(s.ids).toEqual([]);
    await page.goto(s.url + "/");
    await expect(page.getByRole("heading", { name: /Set up Nebula/ })).toBeVisible();
    await expect(page.locator("nav")).toHaveCount(0);

    const setup = /"token":"([^"]+)"/.exec(s.stdout())?.[1];
    expect(setup, "the server prints a one-time setup token").toBeTruthy();
    const password = randomBytes(18).toString("base64url");
    const res = await fetch(s.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "vanilla-admin", password }) });
    expect(res.status).toBe(201);
    const again = await fetch(s.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "second", password }) });
    expect(again.status, "the setup token works once").toBe(403);

    await page.goto(s.url + "/");
    await expect(page.getByRole("heading", { name: /Sign in to Nebula/ })).toBeVisible();
    await page.getByLabel("Username").fill("vanilla-admin");
    await page.getByLabel("Password").fill("wrong-" + password);
    await page.getByRole("button", { name: "Sign in" }).click();
    await expect(page.getByRole("alert").first()).toBeVisible(); // refused, still on the sign-in page
    await expect(page.locator("nav")).toHaveCount(0);

    await page.getByLabel("Password").fill(password);
    await page.getByRole("button", { name: "Sign in" }).click();
    await page.waitForSelector("html[data-ready]");
    await expect(page.locator('nav[aria-label="Main"]')).toBeVisible();
    await expect(page.getByText("No extension pages yet")).toBeVisible();
    await expect(page.locator('nav a[href="/admin/extensions"]')).toBeVisible();
    await page.waitForLoadState("networkidle"); // lazy chunks (agent panel) finish before the server goes away
  } finally { await s.stop(); }
});
