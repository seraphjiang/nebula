// R86-01: the admin scope does not mean every data source. A role with the admin scope and a list keeps its list when it is opened and saved in the
// editor, the matrix and the panel say what the server enforces, and a restricted administrator is not offered "Every data source".
// 1440 and 390 px, light and dark, axe, no console errors.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /\b42[02]\b/, /\b409\b/, /Failed to load resource/] } });

const PW = "Correct-horse-battery-9";
const VIEWS = [[1440, "light"], [1440, "dark"], [390, "light"], [390, "dark"]];
let srv, cookies, ids;
const api = async (method, path, body, who = "admin") => {
  const r = await fetch(srv.url + path, { method, headers: { Cookie: cookies[who], "X-CSRF-Token": /nebula_csrf=([^;]+)/.exec(cookies[who])?.[1] ?? "", Origin: new URL(srv.url).origin, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
  const t = await r.text();
  return { status: r.status, json: t ? JSON.parse(t) : null };
};
test.beforeAll(async () => {
  srv = await startServer({ testMode: false, args: ["--auth", "--auth-insecure-cookies", "--auth-tenant", "acme"] });
  const setup = /"token":"([^"]+)"/.exec(srv.stdout())?.[1];
  const res = await fetch(srv.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "root", password: PW }) });
  if (res.status !== 201) throw new Error("setup failed " + res.status);
  process.env.NEBULA_UI_USER_ADMIN = "root"; process.env.NEBULA_UI_PASSWORD_ADMIN = PW;
  const jar = async (role) => (await httpLogin(srv.url, role, "acme")).storageState.cookies.map((c) => `${c.name}=${c.value}`).join("; ");
  cookies = { admin: await jar("admin") };
  const tok = await api("POST", "/v1/tokens", { scopes: ["admin"], label: "setup", ttlSeconds: 600 });
  await installCoreExtensions(srv.url, tok.json.token);
  for (let i = 0; i < VIEWS.length; i++) {
    expect((await api("PUT", `/v1/access/roles/delegate${i}`, { scopes: ["admin", "read", "query"], datasources: ["prometheus"] })).status).toBe(200);
    expect((await api("POST", "/v1/auth/users", { username: `frank${i}`, password: PW, roles: [`delegate${i}`] })).status).toBe(201);
    process.env[`NEBULA_UI_USER_FRANK${i}`] = `frank${i}`; process.env[`NEBULA_UI_PASSWORD_FRANK${i}`] = PW;
  }
  ids = Object.fromEntries((await api("GET", "/v1/auth/users")).json.items.map((u) => [u.username, u.id]));
});
test.afterAll(async () => {
  await srv?.stop();
  for (const k of Object.keys(process.env)) if (/^NEBULA_UI_(USER|PASSWORD)_(ADMIN|FRANK\d)$/.test(k)) delete process.env[k];
});
const view = async (browser, role, path, [w, scheme]) => {
  const o = await openOn(browser, srv.url, role, "acme", "/");
  await o.page.setViewportSize({ width: w, height: w < 600 ? 844 : 900 });
  await o.page.emulateMedia({ colorScheme: scheme });
  await o.page.goto(srv.url + path);
  await o.page.waitForSelector("html[data-ready]");
  return o;
};
const axe = async (page, ti) => { await page.waitForTimeout(450); await checkA11y(page, ti); };

test.describe("Access, R86-01", () => {
  test.describe.configure({ mode: "serial" });
  VIEWS.forEach((v, i) => {
    test(`an administrator role with a data source list keeps it when saved, and the screens say so at ${v[0]} ${v[1]}`, async ({ browser }, testInfo) => {
      const { page, context } = await view(browser, "admin", "/access/roles", v);
      await page.getByTestId(`view-delegate${i}`).click();
      await expect(page.getByTestId("ds-some")).toBeChecked();
      await expect(page.getByTestId("ds-all")).not.toBeChecked();
      await expect(page.getByTestId("ds-admin-note")).toContainText("apply to the data sources you pick");
      await axe(page, testInfo);
      await page.getByTestId("scope-agent").check();
      await page.getByTestId("role-save").click();
      await expect(page.getByTestId("role-form")).toHaveCount(0);
      const role = (await api("GET", "/v1/access/roles")).json.items.find((r) => r.name === `delegate${i}`);
      expect(role.datasources).toEqual(["prometheus"]);
      expect(role.scopes).toContain("agent");
      // the matrix does not say "All" for the person who holds it
      await page.goto(srv.url + "/access");
      await page.waitForSelector("html[data-ready]");
      await expect(page.getByTestId(`cell-${ids["frank" + i]}-ds`)).not.toContainText("All");
      await page.getByTestId(`subject-${ids["frank" + i]}`).click();
      await expect(page.getByTestId("why-ds")).not.toContainText("all of them");
      await axe(page, testInfo);
      await context.close();
    });
    test(`a restricted administrator is not offered every data source at ${v[0]} ${v[1]}`, async ({ browser }, testInfo) => {
      const { page, context } = await view(browser, `frank${i}`, "/access/roles", v);
      await page.getByTestId("new-role").click();
      await expect(page.getByTestId("ds-all")).toBeDisabled();
      await expect(page.getByRole("dialog")).toContainText("do not reach every data source");
      await axe(page, testInfo);
      await context.close();
    });
  });
});
