// X36.5a: the Share dialog of Dashboards on the real binary: a new dashboard is private to its owner; the owner adds a group (view), gives
// everyone edit access, the people it is shared with see the right controls and nothing else; an administrator's policy forbids
// everyone-can-edit; a wrong name is refused in plain words; both themes and a phone. SHARING_SHOTS=<dir> keeps the screenshots for review.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /Failed to load resource/] } });
const T = "2026-01-01T00:00:00Z";
// The dashboards list card button (`.db-open`) has an aria-label that differs from its visible text: a finding of the page behind the dialog, not of the dialog (tracked in the backlog, X36.5a notes).
// the dialog fades in; axe must measure settled colours, not a mid-fade blend
async function settled(p) {
  await expect.poll(() => p.evaluate(() => {
    const walk = (root) => { const d = root.querySelector("[data-testid=share-dialog]"); if (d) return d; for (const e of root.querySelectorAll("*")) { if (e.shadowRoot) { const x = walk(e.shadowRoot); if (x) return x; } } return null; };
    const d = walk(document);
    if (!d) return "1";
    // the dialog and its overlay fade separately; both must be done
    let n = d, worst = 1;
    while (n) { if (n.nodeType === 1) worst = Math.min(worst, Number(getComputedStyle(n).opacity)); n = n.parentNode && (n.parentNode.host || n.parentNode); }
    return String(worst);
  }), { message: "the dialog finished fading in" }).toBe("1");
}
const PAGE_BEHIND = { disable: ["label-content-name-mismatch"] };
const shot = async (page, name) => (process.env.SHARING_SHOTS ? (await page.waitForTimeout(400), page.screenshot({ path: `${process.env.SHARING_SHOTS}/${name}.png` })) : undefined);

async function boot() {
  const srv = await startServer({ extensions: ["dashboards"] });
  const admin = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, admin.token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
  await installCoreExtensions(srv.url, admin.token);
  const editor = await httpLogin(srv.url, "editor", "acme");
  const call = async (token, method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
    const t = await r.text();
    return { status: r.status, json: t ? JSON.parse(t) : null };
  };
  await call(editor.token, "PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:sh1", { value: { id: "sh1", name: "Checkout health", timeRange: { from: "now-1h", to: "now" }, panels: [], variables: [], requires: [], schemaVersion: 2, updatedAt: T } });
  return { srv, admin, editor, call };
}

// R52-01: what others are shown is the server key (sh1, a dash, six characters), not the id the owner chose.
const OPEN_OTHERS = /^db-open-sh1-[0-9a-z]{6}$/;

test("share a dashboard: private first, then a group, then everyone, with the policy that forbids edit for everyone", async ({ browser }, testInfo) => {
  const b = await boot();
  try {
    // the owner: the list shows it, the dialog starts with nobody else
    const owner = await openOn(browser, b.srv.url, "editor", "acme", "/dashboards");
    const p = owner.page;
    await expect(p.getByTestId("db-open-sh1")).toBeVisible();
    await p.getByTestId("db-menu-sh1").click();
    await p.getByTestId("db-share-sh1").click();
    const dlg = p.getByTestId("share-dialog");
    await expect(dlg).toBeVisible();
    await expect(p.getByTestId("share-general")).toHaveValue("none");
    await expect(p.getByTestId("share-row-owner")).toContainText("You");
    await expect(p.locator("[data-testid^=share-row-group-], [data-testid^=share-row-user-]")).toHaveCount(0);
    await shot(p, "share-private");
    await settled(p);
    await checkA11y(p, testInfo, PAGE_BEHIND);

    // the other two people see nothing yet
    const viewer = await openOn(browser, b.srv.url, "viewer", "acme", "/dashboards");
    const admin = await openOn(browser, b.srv.url, "admin", "acme", "/dashboards");
    await expect(viewer.page.getByTestId(OPEN_OTHERS)).toHaveCount(0);
    await expect(admin.page.getByTestId(OPEN_OTHERS)).toHaveCount(0);

    // a name that does not exist is refused in plain words and nothing is added
    await p.getByTestId("share-add-name").fill("nobody-here");
    await p.getByTestId("share-add").click();
    await expect(p.getByTestId("share-error")).toContainText(/that person or group cannot be added/i);
    await expect(p.locator("[data-testid^=share-row-user-]")).toHaveCount(0);

    // add the viewer group, view only
    await p.getByTestId("share-add-kind").selectOption("group");
    await p.getByTestId("share-add-name").fill("viewer");
    await p.getByTestId("share-add").click();
    await expect(p.getByTestId("share-row-group-viewer")).toBeVisible();
    await expect(p.getByTestId("share-error")).toHaveCount(0);
    await shot(p, "share-group");

    // the viewer now finds it, can open it, and has no Edit and no Share
    await viewer.page.reload(); await viewer.page.waitForSelector("html[data-ready]");
    await expect(viewer.page.getByTestId(OPEN_OTHERS)).toBeVisible();
    await viewer.page.getByTestId(OPEN_OTHERS).click();
    await expect(viewer.page.getByTestId("dashboard")).toBeVisible();
    await expect(viewer.page.getByTestId("db-access-state")).toContainText("to view");
    await expect(viewer.page.getByRole("button", { name: "Edit", exact: true })).toHaveCount(0);
    await expect(viewer.page.getByTestId("db-share")).toHaveCount(0);
    await expect(viewer.page.getByTestId("db-copy")).toBeVisible(); // a copy of their own is always possible

    // the owner gives everyone in the workspace edit access (the owner's own choice)
    await p.getByTestId("share-general").selectOption("write");
    await expect(p.getByTestId("share-general")).toHaveValue("write");
    await admin.page.reload(); await admin.page.waitForSelector("html[data-ready]");
    await admin.page.getByTestId(OPEN_OTHERS).click();
    await expect(admin.page.getByTestId("db-access-state")).toContainText("to edit");
    await expect(admin.page.getByRole("button", { name: "Edit", exact: true })).toBeVisible();
    await expect(admin.page.getByTestId("db-share")).toHaveCount(0); // edit does not include sharing

    // the administrator forbids everyone-can-edit: the owner's dialog says so and the option is off
    const r = await b.call(b.admin.token, "PATCH", "/v1/config", { set: { "sharing.everyone_write": false } });
    expect(r.status).toBe(200);
    await p.getByTestId("share-done").click();
    await p.getByTestId("db-menu-sh1").click();
    await p.getByTestId("db-share-sh1").click();
    await expect(p.getByTestId("share-general")).toBeVisible();
    await expect(p.getByText("Your administrator does not allow giving everyone edit access.")).toBeVisible();
    await p.getByTestId("share-general").selectOption("none");
    await expect(p.getByTestId("share-general")).toHaveValue("none");
    await expect(p.getByRole("option", { name: "Everyone in this workspace can edit" })).toBeDisabled();
    await shot(p, "share-policy");

    // taking everything back: the viewer group is removed, the viewer loses it at once
    await p.getByTestId("share-remove-group-viewer").click();
    await expect(p.getByTestId("share-row-group-viewer")).toHaveCount(0);
    await viewer.page.goto(b.srv.url + "/dashboards"); await viewer.page.waitForSelector("html[data-ready]");
    await expect(viewer.page.getByTestId(OPEN_OTHERS)).toHaveCount(0);

    // dark theme and a phone
    for (const [scheme, size] of [["dark", { width: 1280, height: 800 }], ["light", { width: 390, height: 844 }]]) {
      await p.emulateMedia({ colorScheme: scheme });
      await p.setViewportSize(size);
      await expect(p.getByTestId("share-dialog")).toBeVisible();
      await shot(p, `share-${scheme}-${size.width}`);
      if (scheme === "dark") {
        await settled(p);
        await p.waitForTimeout(600); // the theme switch runs colour transitions; axe must see the end state
        await checkA11y(p, testInfo, PAGE_BEHIND);
      }
    }
    for (const c of [owner.context, viewer.context, admin.context]) await c.close();
  } finally { await b.srv.stop(); }
});
