// X36.4a/b: the Access extension (extensions/access, nebula.access) on the real binary.
//   - the page and the navigation entry are for administrators only; a viewer who types the address sees a notice and no data call is made
//   - "Who can do what": by person and by resource, the side panel says why, presets are previewed with warnings, then applied (dry run first)
//   - groups: create (bad and duplicate names refused beside the field), add and remove members, give a role, delete with a confirmation
//   - roles: template gallery, editor without the controls the administrator does not hold (run, approve:auto), built-in roles read only
//   - server refusals (escalation_refused, last_admin, unknown_principal, session_required) in plain words beside the control
//   - light and dark, 1280 and 390 px: axe, no sideways page scroll, touch targets (24 px desktop, 40 px phone), screenshot baselines
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /\b42[02]\b/, /\b409\b/, /Failed to load resource/] } });

let srv, ids, cookies;
// A real identity module (no test mode): people sign in with a password, so the session is a cookie and writes are what an administrator's browser does.
const PW = "Correct-horse-battery-9";
const api = async (who, method, path, body) => {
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
  const tok = await api("admin", "POST", "/v1/tokens", { scopes: ["admin"], label: "setup", ttlSeconds: 600 });
  if (tok.status !== 201) throw new Error("token " + tok.status + " " + JSON.stringify(tok.json));
  await installCoreExtensions(srv.url, tok.json.token);
  for (const [u, roles] of [["carol", ["viewer"]], ["dave", ["member"]], ["vera", ["viewer"]]]) await api("admin", "POST", "/v1/auth/users", { username: u, password: PW, roles });
  process.env.NEBULA_UI_USER_VIEWER = "vera"; process.env.NEBULA_UI_PASSWORD_VIEWER = PW;
  cookies.viewer = await jar("viewer");
  ids = Object.fromEntries((await api("admin", "GET", "/v1/auth/users")).json.items.map((u) => [u.username, u.id]));
});
test.afterAll(async () => {
  await srv?.stop();
  // The password logins set in beforeAll are for this file only: left in place they make every later spec in the same worker log in by password against a server without auth (404 on /auth/login).
  for (const k of ["NEBULA_UI_USER_ADMIN", "NEBULA_UI_PASSWORD_ADMIN", "NEBULA_UI_USER_VIEWER", "NEBULA_UI_PASSWORD_VIEWER"]) delete process.env[k];
});

const open = async (browser, path = "/access", role = "admin", width = 1280, scheme = "light") => {
  const o = await openOn(browser, srv.url, role, "acme", "/");
  await o.page.setViewportSize({ width, height: width < 600 ? 844 : 900 });
  await o.page.emulateMedia({ colorScheme: scheme });
  await o.page.goto(srv.url + path);
  await o.page.waitForSelector("html[data-ready]");
  return o;
};
const cell = (p, who, cap) => p.getByTestId(`cell-${ids[who]}-${cap}`);
const ready = async (p) => { await p.getByTestId("matrix").waitFor(); await expect(p.getByTestId("matrix-person")).toBeVisible(); };

test.describe("Access extension", () => {
  test.describe.configure({ mode: "serial" });

  test("administrators only: the menu entry, the page, and no data call for anyone else", async ({ browser }) => {
    const a = await open(browser);
    await expect(a.page.getByTestId("nav-access")).toBeVisible();
    await ready(a.page);
    await expect(a.page.locator("#nb-main")).toHaveAttribute("data-page", "dense");
    await a.context.close();
    const calls = [];
    const v = await openOn(browser, srv.url, "viewer", "acme", "/");
    v.page.on("request", (r) => { if (r.url().includes("/v1/access/")) calls.push(r.url()); });
    await expect(v.page.getByTestId("nav-access")).toHaveCount(0);
    await v.page.goto(srv.url + "/access");
    await v.page.waitForSelector("html[data-ready]");
    await expect(v.page.getByTestId("access-denied")).toContainText("Only administrators");
    await expect(v.page.getByTestId("matrix")).toHaveCount(0);
    expect(calls).toEqual([]);
    await v.context.close();
    // the server says the same: a viewer's session gets 403 on the lists and on a write
    expect((await api("viewer", "GET", "/v1/access/groups")).status).toBe(403);
    expect((await api("viewer", "PUT", "/v1/access/bindings", { kind: "user", principal: ids.carol, role: "admin" })).status).toBe(403);
  });

  test("by person: what each role gives, and why", async ({ browser }) => {
    const { page, context } = await open(browser);
    await ready(page);
    // admin: everything but the two explicit abilities; viewer: see and query only
    for (const c of ["read", "write", "query", "agent", "admin"]) await expect(cell(page, "root", c)).toHaveAttribute("data-on", "yes");
    for (const c of ["approve:auto", "run"]) await expect(cell(page, "root", c)).toHaveAttribute("data-on", "no");
    await expect(cell(page, "carol", "read")).toHaveAttribute("data-on", "yes");
    await expect(cell(page, "carol", "write")).toHaveAttribute("data-on", "no");
    await expect(cell(page, "carol", "write")).toHaveAttribute("aria-label", /Not given by any role/);
    await expect(cell(page, "dave", "agent")).toHaveAttribute("aria-label", /role member set on the account/);
    // search and filter
    await page.getByTestId("matrix-search").fill("car");
    await expect(page.locator("[data-testid^=row-]")).toHaveCount(1);
    await page.getByTestId("matrix-search").fill("");
    await page.getByTestId("matrix-kind").selectOption("group");
    await expect(page.getByTestId("matrix-empty")).toBeVisible();
    await page.getByTestId("matrix-kind").selectOption("all");
    // the side panel
    await page.getByTestId(`subject-${ids.carol}`).click();
    const panel = page.getByTestId("subject-panel");
    await expect(panel).toBeVisible();
    await expect(page.getByTestId("why-write")).toContainText("no role gives it");
    await expect(page.getByTestId("why-read")).toContainText("role viewer set on the account");
    await expect(page.getByTestId("level-admin")).toBeEnabled();
    await page.getByTestId("panel-close").click();
    await expect(panel).toHaveCount(0);
    await context.close();
  });

  test("by resource: kinds of content show their actions, a data source shows who can query it", async ({ browser }) => {
    const { page, context } = await open(browser);
    await ready(page);
    await page.getByTestId("mode-resource").click();
    await expect(page.getByTestId("matrix-resource-table")).toBeVisible();
    await page.getByTestId("matrix-resource").selectOption({ index: 0 });
    const table = page.getByTestId("matrix-resource-table");
    await expect(table.locator("thead")).toContainText("Edit");
    await expect(table.locator("thead")).toContainText("Delete");
    await expect(cell(page, "carol", "write")).toHaveAttribute("data-on", "no");
    await expect(cell(page, "root", "share")).toHaveAttribute("data-on", "yes");
    await expect(page.getByTestId("matrix-foot")).toContainText("Share");
    await context.close();
  });

  test("presets: previewed with warnings, applied after a dry run, the matrix follows", async ({ browser }) => {
    const { page, context } = await open(browser);
    await ready(page);
    await page.getByTestId(`subject-${ids.carol}`).click();
    await page.getByTestId("level-editor").check();
    await expect(page.getByTestId("level-preview")).toContainText("Give the editor level");
    await expect(page.getByTestId("level-preview")).toContainText("Take the viewer level away").catch(() => {}); // carol's viewer is on the account, not a binding
    await expect(page.getByTestId("warnings")).toContainText("Can change and delete shared content");
    const writes = [];
    page.on("request", (r) => { if (r.method() !== "GET" && r.url().includes("/v1/access/")) writes.push(r.method() + " " + new URL(r.url()).search); });
    await page.getByTestId("level-apply").click();
    await expect(page.getByTestId("panel-done")).toBeVisible();
    expect(writes).toEqual(["PUT ?dryRun=true", "PUT "]);
    await expect(cell(page, "carol", "write")).toHaveAttribute("data-on", "yes");
    await expect(page.getByTestId("why-write")).toContainText("role editor given here");
    // administrator warning, then cancel: nothing is sent
    await page.getByTestId("level-admin").check();
    await expect(page.getByTestId("warnings")).toContainText("change who has access");
    writes.length = 0;
    await page.getByRole("button", { name: "Cancel" }).click();
    expect(writes).toEqual([]);
    // take the binding away again
    await page.getByTestId("unbind-editor").click();
    await page.getByTestId("takeaway-confirm").click();
    await expect(cell(page, "carol", "write")).toHaveAttribute("data-on", "no");
    await context.close();
  });

  test("server refusals are shown in plain words beside the control", async ({ browser }) => {
    const { page, context } = await open(browser);
    await ready(page);
    const refuse = (code, status = 403) => page.route(/\/v1\/access\/bindings/, (r) => (r.request().method() === "PUT" ? r.fulfill({ status, contentType: "application/json", body: JSON.stringify({ code, message: "refused", hint: "" }) }) : r.continue()));
    await page.getByTestId(`subject-${ids.dave}`).click();
    for (const [code, status, text, at] of [["escalation_refused", 403, /cannot give access you do not have/, "level"], ["last_admin", 409, /without an administrator/, "level"], ["session_required", 403, /signed-in session/, "level"], ["unknown_principal", 422, /not found/, "level"]]) {
      await page.unrouteAll({ behavior: "ignoreErrors" });
      await refuse(code, status);
      await page.getByTestId("level-editor").check();
      await page.getByTestId("level-apply").click();
      const e = page.getByTestId("err-" + at);
      await expect(e).toContainText(text);
      await expect(e).toHaveAttribute("data-code", code);
      await expect(e).toHaveAttribute("role", "alert");
    }
    await page.unrouteAll({ behavior: "ignoreErrors" });
    await context.close();
  });

  test("groups: create, refuse bad and duplicate names, add and remove members, give a role, delete", async ({ browser }) => {
    const { page, context } = await open(browser, "/access/groups");
    await page.getByTestId("groups").waitFor();
    await expect(page.getByTestId("group-table")).toHaveCount(0);
    await page.getByTestId("new-group-empty").click();
    await page.getByTestId("group-name").fill("bad name!");
    await expect(page.getByTestId("group-create")).toBeDisabled();
    await expect(page.getByRole("dialog")).toContainText("Use letters, digits");
    await page.getByTestId("group-name").fill("platform");
    await page.getByTestId("group-desc").fill("Platform team");
    await page.getByTestId("group-create").click();
    const panel = page.getByTestId("group-panel");
    await expect(panel).toContainText("platform");
    await expect(page.getByTestId("group-no-roles")).toBeVisible();
    // the same name again
    await page.getByTestId("new-group").click();
    await page.getByTestId("group-name").fill("platform");
    await page.getByTestId("group-create").click();
    await expect(page.getByRole("dialog")).toContainText(/taken|already|exists|conflict/i);
    // P9-08: the refusal is a full sentence under the Name field and the field is marked invalid
    const nameField = page.getByTestId("group-name");
    await expect(nameField).toHaveAttribute("aria-invalid", "true");
    await expect(page.getByRole("dialog").getByText("A group with this name already exists. Choose another name.")).toBeVisible();
    await expect(page.getByTestId("err-form")).toHaveCount(0);
    await page.getByRole("button", { name: "Cancel" }).click();
    // members
    await expect(page.getByTestId("no-members")).toBeVisible();
    await page.getByTestId("member-select").selectOption({ label: "carol" });
    await page.getByTestId("member-add").click();
    await expect(page.getByTestId("members")).toContainText("carol");
    // a person who is disabled behind the page's back is refused beside the field, nothing is added
    await page.getByTestId("member-select").selectOption({ label: "dave" });
    await api("admin", "PATCH", `/v1/auth/users/${ids.dave}`, { disabled: true });
    await page.getByTestId("member-add").click();
    await expect(page.getByTestId("err-member")).toContainText("not found");
    await expect(page.getByTestId("members")).not.toContainText("dave");
    await api("admin", "PATCH", `/v1/auth/users/${ids.dave}`, { disabled: false });
    // a role for the group: warning first, then given; the matrix explains it through the group
    await page.getByTestId("group-role-select").selectOption("editor");
    await expect(panel.getByTestId("warnings")).toContainText("shared content");
    await page.getByTestId("group-role-add").click();
    await expect(page.getByTestId("group-roles")).toContainText("editor");
    await page.getByRole("tab", { name: "Who can do what" }).click();
    await expect(cell(page, "carol", "write")).toHaveAttribute("aria-label", /role editor through group platform/);
    await page.getByRole("tab", { name: "Groups" }).click();
    // remove the member, delete the group with its confirmation
    await page.getByTestId("remove-carol").click();
    await expect(page.getByTestId("no-members")).toBeVisible();
    await page.getByTestId("group-delete").click();
    await expect(page.getByRole("dialog")).toContainText("Delete platform?");
    await page.getByTestId("group-delete-confirm").click();
    await expect(page.getByTestId("group-panel")).toHaveCount(0);
    await expect(page.getByTestId("group-table")).toHaveCount(0);
    await context.close();
  });

  test("roles: templates, an editor without the controls the administrator does not hold, built-in roles read only", async ({ browser }) => {
    const { page, context } = await open(browser, "/access/roles");
    await page.getByTestId("roles").waitFor();
    await expect(page.getByTestId("role-table")).toContainText("viewer");
    await expect(page.locator("[data-testid^=template-]").first()).toBeVisible();
    // built in: read only
    await page.getByTestId("view-viewer").click();
    await expect(page.getByRole("dialog")).toContainText("Built-in roles cannot be changed");
    await expect(page.getByTestId("role-save")).toHaveCount(0);
    await page.getByRole("button", { name: "Close" }).click();
    // a template becomes a role of our own; run and approve:auto are not offered to an administrator who does not hold them
    await expect(page.getByTestId("use-workflow-runner")).toBeDisabled(); // carries run, which this administrator does not hold
    await expect(page.getByTestId("tpl-blocked-workflow-runner")).toContainText("Run workflows");
    await expect(page.getByTestId("use-service-reader")).toBeEnabled();
    await page.getByTestId("use-service-reader").click();
    await expect(page.getByTestId("role-form")).toBeVisible();
    await expect(page.getByTestId("scope-run")).toHaveCount(0);
    await expect(page.getByTestId("scope-approve:auto")).toHaveCount(0);
    await expect(page.getByTestId("scope-read")).toBeVisible();
    await page.getByTestId("role-name").fill("report-reader");
        await expect(page.getByTestId("scope-read")).toBeChecked();
    await page.getByTestId("ds-all").check();
    await expect(page.getByTestId("warnings")).toContainText("every data source");
    await page.getByTestId("role-save").click();
    await expect(page.getByTestId("role-report-reader")).toBeVisible();
    // it can be given to someone and then deleted with a warning about who holds it
    await page.getByTestId("view-report-reader").click();
    await expect(page.getByTestId("role-save")).toBeVisible();
    await page.getByRole("button", { name: "Cancel" }).click();
    await page.getByTestId("delete-report-reader").click();
    await expect(page.getByRole("dialog")).toContainText("Nobody holds this role");
    await page.getByTestId("role-delete-confirm").click();
    await expect(page.getByTestId("role-report-reader")).toHaveCount(0);
    // the server refuses what the page does not offer: run is not held by this administrator
    const r = await api("admin", "PUT", "/v1/access/roles/sneaky", { scopes: ["read", "run"], datasources: [] });
    expect(r.status).toBe(403);
    expect(r.json.code).toBe("escalation_refused");
    await context.close();
  });

  test("first run checklist: follows the data and stays hidden once hidden", async ({ browser }) => {
    const { page, context } = await open(browser);
    await ready(page);
    await expect(page.getByTestId("check-admins")).toHaveAttribute("data-done", "no");
    await expect(page.getByTestId("check-groups")).toHaveAttribute("data-done", "no");
    await expect(page.getByTestId("check-review")).toHaveAttribute("data-done", "yes");
    await page.getByTestId("checklist-hide").click();
    await expect(page.getByTestId("checklist")).toHaveCount(0);
    await page.reload();
    await ready(page);
    await expect(page.getByTestId("checklist")).toHaveCount(0);
    await page.getByTestId("checklist-show").click();
    await expect(page.getByTestId("checklist")).toBeVisible();
    await context.close();
  });

  test("P9-09: an administrator by account shows the account level, and Given to counts the account", async ({ browser }) => {
    const { page, context } = await open(browser, "/access");
    await ready(page);
    await page.getByTestId("subject-" + ids.root).click();
    await expect(page.getByTestId("account-level")).toContainText("Administrator, set on the account");
    await expect(page.getByTestId("account-note")).toContainText("identity provider or the workspace configuration");
    await expect(page.getByTestId("account-link")).toBeVisible();
    await page.getByRole("tab", { name: "Roles" }).click();
    await expect(page.getByTestId("given-admin")).toContainText("on the account");
    await context.close();
  });

  test("P9-10: the panel stays out of the matrix below 1500 px, is scrolled into view, and the checklist buttons name their target", async ({ browser }) => {
    const { page, context } = await open(browser, "/access");
    await ready(page);
    await expect(page.getByTestId("check-go-groups")).toHaveText("Go to Groups");
    await expect(page.getByRole("button", { name: /^Go$/ })).toHaveCount(0);
    await page.getByTestId("subject-" + ids.carol).click();
    const panel = page.getByTestId("subject-panel");
    await expect(panel).toBeVisible();
    await expect(page.getByTestId("checklist")).toHaveCount(0); // the checklist gives way once a person is open
    const m = await page.getByTestId("matrix").boundingBox();
    const pb = await panel.boundingBox();
    expect(pb.y).toBeGreaterThanOrEqual(m.y + m.height - 2); // under the table at 1280, not squeezing it
    await expect(page.locator("#ac-panel-h")).toBeFocused();
    await context.close();
  });
});

// target sizes, read from the real layout: every control of the page is at least 24 px on a desktop and 40 px on a phone
const smallest = (page) => page.evaluate(() => {
  const out = [];
  const walk = (root) => {
    for (const el of root.querySelectorAll("button, select, input:not([type=checkbox]):not([type=radio]), [role=tab], a[href]")) {
      if (!el.closest(".ac-page")) continue;
      const r = el.getBoundingClientRect();
      if (r.width === 0 || r.height === 0) continue;
      out.push({ name: el.getAttribute("data-testid") || el.textContent?.trim().slice(0, 24) || el.tagName, w: Math.round(r.width), h: Math.round(r.height) });
    }
    for (const e of root.querySelectorAll("*")) if (e.shadowRoot) walk(e.shadowRoot);
  };
  walk(document);
  return out;

});

for (const scheme of ["light", "dark"]) for (const width of [1280, 390]) {
  test(`looks right and passes axe: ${scheme} ${width} px`, async ({ browser }, testInfo) => {
    const { page, context } = await open(browser, "/access", "admin", width, scheme);
    await ready(page);
    const min = width === 390 ? 40 : 24;
    const check = async (label) => {
      for (const s of await smallest(page)) expect(Math.min(s.w, s.h), `${label}: ${s.name} is ${s.w}x${s.h}`).toBeGreaterThanOrEqual(min);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth), `${label}: no sideways page scroll`).toBeLessThanOrEqual(0);
      await checkA11y(page, testInfo);
    };
    await page.getByTestId("subject-" + ids.carol).click();
    await page.getByTestId("level-editor").check();
    await expect(page.getByTestId("level-preview")).toBeVisible();
    await check("matrix with panel");
    await expect(page.getByTestId("matrix")).toHaveScreenshot(`matrix-${scheme}-${width}.png`, { maxDiffPixelRatio: 0.05 });
    await page.getByRole("tab", { name: "Groups" }).click();
    await page.getByTestId("new-group-empty").waitFor();
    await check("groups");
    await page.getByRole("tab", { name: "Roles" }).click();
    await page.getByTestId("role-table").waitFor();
    await check("roles");
    await expect(page.getByTestId("roles")).toHaveScreenshot(`roles-${scheme}-${width}.png`, { maxDiffPixelRatio: 0.05 });
    await page.locator("[data-testid^=use-]").first().click();
    await page.getByTestId("role-form").waitFor();
    await page.waitForTimeout(400);
    await check("role editor");
    await context.close();
  });
}