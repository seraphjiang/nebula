// Documentation screenshots of the whole UI (docs/DESIGN.md). Not a regression test: it only runs when NEBULA_SHOTS
// names an output directory, e.g.  NEBULA_SHOTS=/tmp/shots npm run test:ui:e2e -- tests/ui/screens.spec.mjs
// Each scene is captured in light and dark, on a desktop (1280x800) and a phone (390x800) viewport.
import { captureRoots } from "../e2e/lib.mjs";
import { test } from "../harness/fixtures.mjs";
import { mkdirSync } from "node:fs";
import { join } from "node:path";

const out = process.env.NEBULA_SHOTS;
test.skip(!out, "set NEBULA_SHOTS=<dir> to capture documentation screenshots");
test.use({ allowedErrors: { any: [/\b401\b/, /\b404\b/, /\b403\b/] } });
if (out) mkdirSync(out, { recursive: true });

const SIZES = { desktop: { width: 1280, height: 800 }, mobile: { width: 390, height: 800 } };
const SCHEMES = ["light", "dark"];
const only = (process.env.NEBULA_SHOTS_ONLY || "").split(",").filter(Boolean);

const SSE = (events) => events.map((e) => `event: ${e.type}\ndata: ${JSON.stringify(e)}\n\n`).join("");
async function mockAgent(page) {
  await page.route("**/v1/agent/sessions", (r) => r.request().method() === "POST" ? r.fulfill({ status: 201, json: { id: "s1" } }) : r.continue());
  await page.route("**/v1/agent/sessions/*/messages", (r) => r.fulfill({ status: 200, headers: { "content-type": "text/event-stream" }, body: SSE([
    { type: "message", text: "I found one extension that is installed but not yet approved. " },
    { type: "tool_call", id: "t1", name: "listExtensions", input: { state: "installed" } },
    { type: "tool_result", id: "t1", output: { items: [{ id: "nebula.hello", version: "0.1.0", state: "awaiting-approval" }] } },
    { type: "message", text: "I can approve it as opt-in so people can turn it on themselves." },
    { type: "approval_request", approvalId: "a1", action: "setExtensionPolicy", input: { id: "nebula.hello", policy: "opt-in" },
      diff: { before: { id: "nebula.hello", policy: "blocked", enabledFor: 0 }, after: { id: "nebula.hello", policy: "opt-in", enabledFor: 0 } } },
    { type: "done", usage: { tokens: 412 } },
  ]) }));
}

const scenes = {
  async "signin"(ctx) {
    const page = await ctx.anon();
    await page.route("**/auth/status", (r) => r.fulfill({ json: { setupRequired: false, localLogin: true, oidc: true } }));
    await page.goto("/");
    await page.getByRole("button", { name: "Sign in", exact: true }).waitFor();
    return page;
  },
  async "signin-error"(ctx) {
    const page = await ctx.anon();
    await page.route("**/auth/status", (r) => r.fulfill({ json: { setupRequired: false, localLogin: true, oidc: false } }));
    await page.route("**/auth/login", (r) => r.fulfill({ status: 401, json: { code: "invalid_credentials", message: "That username and password do not match." } }));
    await page.goto("/");
    await page.getByLabel("Username").fill("ada");
    await page.getByLabel("Password").fill("not-the-password");
    await page.getByRole("button", { name: "Sign in", exact: true }).click();
    await page.getByRole("alert").waitFor();
    return page;
  },
  async "setup"(ctx) {
    const page = await ctx.anon();
    await page.route("**/auth/status", (r) => r.fulfill({ json: { setupRequired: true, localLogin: true, oidc: false } }));
    await page.goto("/");
    await page.getByRole("button", { name: "Create administrator" }).waitFor();
    return page;
  },
  async "admin-installed"(ctx) { return ctx.admin("/admin/extensions", async (p) => { await p.getByRole("tab", { name: "Installed" }).waitFor(); await p.locator("tr[data-ext]").first().waitFor(); }); },
  async "admin-store"(ctx) { return ctx.admin("/admin/extensions", async (p) => { await p.getByRole("tab", { name: "Store" }).click(); await p.getByRole("table").waitFor().catch(() => {}); }); },
  async "admin-revocations"(ctx) { return ctx.admin("/admin/extensions", async (p) => { await p.getByRole("tab", { name: "Revocations" }).click(); }); },
  async "admin-audit"(ctx) { return ctx.admin("/admin/extensions", async (p) => { await p.getByRole("tab", { name: "Audit log" }).click(); await p.getByRole("table").waitFor().catch(() => {}); }); },
  async "admin-settings"(ctx) { return ctx.admin("/admin/extensions", async (p) => { await p.getByRole("tab", { name: "Trust" }).click(); await p.getByText("Trusted publisher keys").waitFor(); }); },
  async "my-extensions"(ctx) { return ctx.admin("/me/extensions", async (p) => { await p.getByText("Hello").first().waitFor(); }); },
  async "hello"(ctx) { return ctx.admin("/hello", async (p) => { await p.locator('[data-extension="nebula.hello"]').waitFor(); }); },
  async "not-found"(ctx) { return ctx.admin("/no/such/page"); },
  async "agent-approval"(ctx) {
    return ctx.admin("/", async (p) => {
      await mockAgent(p);
      await p.getByRole("button", { name: "Open agent panel" }).click();
      await p.getByLabel("Message").fill("Approve the hello extension for my team");
      await p.getByRole("button", { name: "Send", exact: true }).click();
      await p.locator("[data-approval]").waitFor();
    });
  },
  async "palette"(ctx) {
    return ctx.admin("/", async (p) => {
      await p.getByRole("button", { name: /Search or run a command/ }).click();
      await p.getByRole("dialog", { name: "Command palette" }).waitFor();
    });
  },
};

for (const [name, scene] of Object.entries(scenes)) {
  for (const scheme of SCHEMES) for (const [size, viewport] of Object.entries(SIZES)) {
    test(`${name} ${scheme} ${size}`, async ({ browser, baseURL, asRole, problems }) => {
      test.skip(only.length > 0 && !only.includes(name), "filtered");
      const ctx = {
        anon: async () => {
          const c = await browser.newContext({ baseURL, viewport, colorScheme: scheme, reducedMotion: "reduce" });
          await captureRoots(c, { forceOpen: true }); // the sign-in root is closed (R190-01)
          problems.hook(c);
          return c.newPage();
        },
        admin: async (path, after) => {
          const page = await asRole("admin");
          await page.setViewportSize(viewport);
          await page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
          await page.goto(path);
          await page.waitForSelector("html[data-ready]");
          if (after) await after(page);
          return page;
        },
      };
      const page = await scene(ctx);
      await page.waitForTimeout(500);
      await page.screenshot({ path: join(out, `${name}-${scheme}-${size}.png`) });
    });
  }
}
