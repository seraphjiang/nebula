// UX pass 21 (X25.p21-1, X25.p21-5): the Trust key field takes the whole two line .pub file, and an administrator removes a person from the Access page.
// The real binary with sign-in on (the step-up needs a real password). Each runs with axe and no console errors; removal runs at 1440 and 390, light and dark.
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /\b42[02]\b/, /\b409\b/, /Failed to load resource/] } });

const PW = "Correct-horse-battery-9";
const VIEWS = [[1440, "light"], [1440, "dark"], [390, "light"], [390, "dark"]];
let srv, cookie = "", ids = {};
const api = async (method, path, body) => {
  const r = await fetch(srv.url + path, { method, headers: { Cookie: cookie, "X-CSRF-Token": /nebula_csrf=([^;]+)/.exec(cookie)?.[1] ?? "", Origin: new URL(srv.url).origin, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body === undefined ? undefined : JSON.stringify(body) });
  const t = await r.text();
  return { status: r.status, json: t ? JSON.parse(t) : null };
};
test.beforeAll(async () => {
  process.env.NEBULA_UI_USER_ADMIN = "root"; process.env.NEBULA_UI_PASSWORD_ADMIN = PW;
  srv = await startServer({ testMode: false, args: ["--auth", "--auth-insecure-cookies", "--auth-tenant", "acme"] });
  const setup = /"token":"([^"]+)"/.exec(srv.stdout())?.[1];
  const res = await fetch(srv.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "root", password: PW }) });
  if (res.status !== 201) throw new Error("setup failed " + res.status);
  cookie = (await httpLogin(srv.url, "admin", "acme")).storageState.cookies.map((c) => `${c.name}=${c.value}`).join("; ");
  const tok = await api("POST", "/v1/tokens", { scopes: ["admin"], label: "setup", ttlSeconds: 600 });
  await installCoreExtensions(srv.url, tok.json.token);
  for (let i = 0; i < VIEWS.length; i++) await api("POST", "/v1/auth/users", { username: `gone${i}`, password: PW, roles: ["viewer"] });
  ids = Object.fromEntries((await api("GET", "/v1/auth/users")).json.items.map((u) => [u.username, u.id]));
});
test.afterAll(async () => {
  await srv?.stop();
  delete process.env.NEBULA_UI_USER_ADMIN; delete process.env.NEBULA_UI_PASSWORD_ADMIN;
});
const view = async (browser, path, [w, scheme]) => {
  const o = await openOn(browser, srv.url, "admin", "acme", "/");
  await o.page.setViewportSize({ width: w, height: w < 600 ? 844 : 900 });
  await o.page.emulateMedia({ colorScheme: scheme });
  await o.page.goto(srv.url + path);
  await o.page.waitForSelector("html[data-ready]");
  return o;
};
const shot = async (page, testInfo, name) => { const body = await page.screenshot(); await testInfo.attach(name, { body, contentType: "image/png" }); if (process.env.P21_SHOTS) writeFileSync(join(process.env.P21_SHOTS, name), body); };

test("X25.p21-1: the Trust key field takes the whole two line .pub file that `nebula ext keygen` writes, and a refusal is a plain sentence", async ({ browser }, testInfo) => {
  const dir = mkdtempSync(join(tmpdir(), "p21-key-"));
  execFileSync(process.env.NEBULA_UI_BIN, ["ext", "keygen", "--out", join(dir, "k")], { encoding: "utf8" });
  const pub = readFileSync(join(dir, "k.pub"), "utf8");
  expect(pub.trim().split("\n")).toHaveLength(2); // a comment line and the key
  // the API takes the same text
  const viaApi = await api("POST", "/v1/store/trust?dryRun=true", { publicKey: pub, label: "api" });
  expect([200, 201, 204]).toContain(viaApi.status); // the whole file is accepted as it is
  const { page, context } = await view(browser, "/admin/extensions", VIEWS[0]);
  await page.getByRole("tab", { name: "Trust" }).click();
  const field = page.getByTestId("trust-key");
  await expect(field).toHaveJSProperty("tagName", "TEXTAREA");
  await field.fill("untrusted comment: not a key\nthis is not base64");
  await page.getByRole("button", { name: "Trust key" }).click();
  const bad = page.getByRole("alert").filter({ hasText: "minisign" });
  await expect(bad).toContainText("That is not a minisign public key.");
  await expect(bad).toContainText("Paste the whole .pub file");
  await expect(bad).not.toContainText("publicKey");
  await shot(page, testInfo, "p21-1-trust-refused.png");
  await field.fill(pub);
  await page.getByLabel("Label").fill("Real two line file");
  await page.getByRole("button", { name: "Trust key" }).click();
  await expect(page.getByRole("row", { name: /Real two line file/ })).toBeVisible();
  await shot(page, testInfo, "p21-1-trust-accepted.png");
  await checkA11y(page, testInfo);
  await context.close();
});

for (const [i, vp] of VIEWS.entries()) {
  test(`X25.p21-5: remove a person from the Access page, step-up and all (${vp[0]} ${vp[1]})`, async ({ browser }, testInfo) => {
    const id = ids[`gone${i}`];
    const { page, context } = await view(browser, "/access", vp);
    await page.getByTestId(`subject-${id}`).click();
    await expect(page.getByTestId("subject-panel")).toBeVisible();
    await page.getByTestId("remove-open").scrollIntoViewIfNeeded();
    await page.getByTestId("remove-open").click();
    const dlg = page.getByTestId("remove-dialog");
    await expect(dlg).toContainText("Erased:");
    await expect(dlg).toContainText("Handed over:");
    await expect(dlg).toContainText("Kept:");
    await expect(page.getByTestId("remove-check")).toBeDisabled(); // no password yet
    await page.waitForTimeout(400); // the dialog fades in; axe measures contrast at the settled opacity
    await shot(page, testInfo, `p21-5-remove-dialog-${vp[0]}-${vp[1]}.png`);
    await checkA11y(page, testInfo);
    // a wrong password is refused in plain words and nothing is erased
    await page.getByTestId("remove-password").fill("not-my-password");
    await page.getByTestId("remove-check").click();
    await expect(page.getByTestId("remove-error")).toContainText("That password is not right.");
    expect((await api("GET", "/v1/auth/users")).json.items.map((u) => u.id)).toContain(id);
    // the right one: checked first (a dry run), then removed for good
    await page.getByTestId("remove-password").fill(PW);
    await page.getByTestId("remove-check").click();
    await expect(page.getByTestId("remove-checked")).toContainText("Nothing has been erased yet");
    expect((await api("GET", "/v1/auth/users")).json.items.map((u) => u.id)).toContain(id);
    await shot(page, testInfo, `p21-5-remove-checked-${vp[0]}-${vp[1]}.png`);
    await page.getByTestId("remove-confirm").click();
    await expect(page.getByTestId("person-removed")).toContainText(`Removed gone${i}.`);
    await expect(page.getByTestId(`subject-${id}`)).toHaveCount(0);
    expect((await api("GET", "/v1/auth/users")).json.items.map((u) => u.id)).not.toContain(id);
    await shot(page, testInfo, `p21-5-removed-${vp[0]}-${vp[1]}.png`);
    await checkA11y(page, testInfo);
    await context.close();
  });
}

test("X25.p21-5: your own row says you cannot remove yourself, and the server refuses it", async ({ browser }) => {
  const root = ids.root;
  const { page, context } = await view(browser, "/access", VIEWS[0]);
  await page.getByTestId(`subject-${root}`).click();
  await expect(page.getByTestId("remove-self")).toContainText("cannot remove your own account");
  await expect(page.getByTestId("remove-open")).toHaveCount(0);
  const refused = await api("DELETE", `/v1/auth/users/${root}`, { password: PW });
  expect(refused.status).toBe(409);
  await context.close();
});
