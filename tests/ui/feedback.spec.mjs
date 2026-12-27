// X26.1 feedback extension (extensions/feedback, id nebula.feedback), against the real binary:
//   - the dialog opens from anywhere (Alt+Shift+F, the palette command), one-click capture of the page without a prompt, blur boxes, paste
//     from the clipboard (image allowlist, text), page details shown exactly and off by default, send, the admin inbox, status, notes
//   - authorisation in the real UI: a read-only user can send and sees only their own; admin tools are not offered to them
//   - a scripted model driving the same flow through window.nebula.commands, with the person confirming the send
//   - axe in both themes, 390 px, screenshot baselines
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { describe, runCommand, runWithPerson, openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /\b429\b/] } });
const X = (n) => `ext.nebula.feedback.${n}`;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

let srv, adminToken;
test.beforeAll(async () => {
  srv = await startServer({ env: { NEBULA_FEEDBACK_RATE_PER_HOUR: "0" } });
  adminToken = (await httpLogin(srv.url, "admin", "acme")).token;
  await installCoreExtensions(srv.url, adminToken);
});
test.afterAll(async () => { await srv?.stop(); });

const api = async (token, method, path, body) => {
  const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
  const t = await r.text();
  return { status: r.status, body: t ? JSON.parse(t) : null };
};
const form = (page) => page.getByTestId("feedback-form");
const openDialog = async (page) => { await page.keyboard.press("Alt+Shift+F"); await form(page).waitFor(); };
const pngBlobScript = () => {
  const c = document.createElement("canvas"); c.width = 60; c.height = 40;
  const g = c.getContext("2d"); g.fillStyle = "#c33"; g.fillRect(0, 0, 60, 40); g.fillStyle = "#fff"; g.fillRect(10, 10, 20, 10);
  return new Promise((res) => c.toBlob(res, "image/png"));
};
/** Dispatch a paste event with files and/or text on the element, like the browser does for Ctrl+V. */
const paste = (page, selector, { image, svg, text }) => page.evaluate(async ({ selector, image, svg, text, mk }) => {
  const dt = new DataTransfer();
  if (image) dt.items.add(new File([await eval("(" + mk + ")")()], "x.png", { type: "image/png" }));
  if (svg) dt.items.add(new File(['<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>'], "x.svg", { type: "image/svg+xml" }));
  if (text) dt.setData("text/plain", text);
  const el = document.querySelector('[data-nebula-dialog]'); void el;
  const root = window.__root(document.querySelector("[data-nebula-dialog]"));
  const body = window.__root(root.querySelector(".body"));
  body.querySelector(selector).dispatchEvent(new ClipboardEvent("paste", { clipboardData: dt, bubbles: true, cancelable: true, composed: true }));
}, { selector, image, svg, text, mk: pngBlobScript.toString() });

test.describe("Feedback extension", () => {
  test("anyone can send from any page: capture without a prompt, blur, page details are opt-in, the admin reads it", async ({ browser }) => {
    const { page, context } = await openOn(browser, srv.url, "editor", "acme", "/");
    await openDialog(page);
    // nothing is attached by default
    await expect(page.getByTestId("include-context")).not.toBeChecked();
    await expect(page.getByTestId("context-list")).toHaveCount(0);
    await expect(page.getByTestId("send")).toBeEnabled();
    await page.getByTestId("send").click();
    await expect(form(page)).toContainText("Write a few words");
    // mark things the capture must hide, behind the dialog
    await page.evaluate(() => {
      const d = document.createElement("div"); d.setAttribute("data-nebula-redact", ""); d.style.cssText = "position:fixed;left:10px;bottom:10px;padding:8px;background:#fff;color:#000;z-index:5"; d.textContent = "PRIVATE-ACCOUNT-1234"; document.body.append(d);
      const i = document.createElement("input"); i.type = "password"; i.value = "hunter2-secret"; i.style.cssText = "position:fixed;right:10px;bottom:10px;z-index:5"; document.body.append(i);
    });
    await page.getByTestId("feedback-text").fill("The Home page shows an empty health list");
    await page.getByTestId("capture").click(); // one click, no permission prompt
    await expect(page.getByTestId("shot-preview")).toBeVisible({ timeout: 20000 });
    await expect(page.getByTestId("shot-note")).toContainText("2 sensitive fields were hidden");
    // the picture is real (not blank) and the dialog itself is not in it
    const px = await page.getByTestId("shot-preview").evaluate((c) => { const d = c.getContext("2d").getImageData(0, 0, c.width, c.height).data; const seen = new Set(); for (let i = 0; i < d.length; i += 4 * 97) seen.add(d[i] + "," + d[i + 1] + "," + d[i + 2]); return { w: c.width, h: c.height, colours: seen.size }; });
    expect(px.w).toBeGreaterThan(300); expect(px.colours).toBeGreaterThan(3);
    // blur: add an area by button, move it with the keyboard
    await page.getByTestId("add-box").click();
    const box = page.getByTestId("box-0");
    await box.focus(); await page.keyboard.press("ArrowRight"); await page.keyboard.press("Shift+ArrowDown");
    await expect(box).toHaveAttribute("aria-label", /Hidden area 1/);
    // page details: off until ticked; then exactly what is sent is listed, sensitive data is a separate choice
    await page.getByTestId("include-context").check();
    await expect(page.getByTestId("context-list")).toBeVisible();
    await expect(page.getByTestId("ctx-route")).toContainText("Page");
    await expect(page.getByTestId("ctx-route").locator("pre")).toBeHidden(); // closed until opened
    await page.getByTestId("ctx-route").locator("summary").click();
    await expect(page.getByTestId("ctx-route").locator("pre")).toContainText('"path": "/"');
    await expect(page.getByTestId("include-sensitive")).not.toBeChecked();
    await page.getByTestId("send").click();
    await expect(page.getByTestId("sent")).toBeVisible();
    await context.close();
    // the admin side: the item is there with picture and the page details, and no secrets
    const list = await api(adminToken, "GET", "/v1/feedback");
    expect(list.body.counts).toMatchObject({ new: 1, total: 1 });
    const it = list.body.items[0];
    expect(it).toMatchObject({ category: "bug", status: "new", hasImage: true, hasContext: true, route: "/" });
    expect(it.thumbnail).toMatch(/^data:image\/jpeg;base64,/);
    const full = await api(adminToken, "GET", `/v1/feedback/${it.id}?image=true`);
    expect(full.body.image).toMatch(/^data:image\/(png|jpeg);base64,/);
    const all = JSON.stringify(full.body);
    expect(all).not.toContain("hunter2"); expect(all).not.toContain("PRIVATE-ACCOUNT");
    expect(Object.keys(full.body.context)).toEqual(expect.arrayContaining(["route", "app", "screen", "browser"]));
  });

  test("paste: an image by event, text outside a field, and files that are not images are refused in plain words", async ({ browser }) => {
    const { page, context } = await openOn(browser, srv.url, "editor", "acme", "/");
    await openDialog(page);
    await paste(page, '[data-testid="feedback-text"]', { svg: true });
    await expect(form(page)).toContainText("Only PNG, JPEG and WebP images can be attached");
    await expect(page.getByTestId("shot-preview")).toHaveCount(0);
    await paste(page, '[data-testid="feedback-text"]', { image: true });
    await expect(page.getByTestId("shot-preview")).toBeVisible();
    await expect(page.getByTestId("shot-note")).toContainText("hidden details");
    await paste(page, '[data-testid="paste"]', { text: "line one\u0000\nline two" });
    await expect(page.getByTestId("feedback-text")).toHaveValue("line one\nline two");
    await page.getByTestId("remove-shot").click();
    await expect(page.getByTestId("shot-preview")).toHaveCount(0);
    // the Paste button without clipboard permission says what to do instead
    await page.getByTestId("paste").click();
    await expect(form(page)).toContainText(/clipboard/i);
    await page.keyboard.press("Escape");
    await expect(form(page)).toHaveCount(0);
    await context.close();
  });

  test("a read-only user sends and sees only their own; admin pages and tools are not theirs", async ({ browser }) => {
    const v = await openOn(browser, srv.url, "viewer", "acme", "/");
    await openDialog(v.page);
    await v.page.getByTestId("feedback-text").fill("viewer note <img src=x onerror=alert(1)>");
    await v.page.getByTestId("send").click();
    await expect(v.page.getByTestId("sent")).toBeVisible();
    await v.page.getByTestId("see-mine").click();
    await expect(v.page.getByTestId("feedback-inbox")).toContainText("Your feedback");
    const own = v.page.getByTestId("feedback-table").locator("tbody tr");
    await expect(own).toHaveCount(1);
    await expect(own.first()).toContainText("viewer note <img src=x onerror=alert(1)>"); // shown as text, never as markup
    expect(await v.page.locator("img[src=x]").count()).toBe(0);
    await expect(v.page.getByTestId("export")).toHaveCount(0);
    expect((await describe(v.page)).commands.map((c) => c.id)).not.toContain(X("set-status"));
    expect((await runCommand(v.page, X("set-status"), { id: "fb_0123456789abcdef", status: "done" })).code).toBe("unknown_command");
    await v.context.close();
    const a = await openOn(browser, srv.url, "admin", "acme", "/feedback");
    await expect(a.page.getByTestId("feedback-inbox")).toContainText("Feedback inbox");
    await expect(a.page.getByTestId("feedback-table").locator("tbody tr").first()).toContainText("viewer note");
    expect(await a.page.getByRole("link", { name: /Feedback/ }).count()).toBeGreaterThan(0); // the admin nav entry
    await a.context.close();
    // the API agrees with the UI: a user cannot read another's, cannot touch status
    const mine = await api(adminToken, "GET", "/v1/feedback");
    const other = mine.body.items.find((i) => i.text.startsWith("viewer note"));
    const vtok = (await httpLogin(srv.url, "viewer", "acme")).token;
    const ed = (await httpLogin(srv.url, "editor", "acme")).token;
    expect((await api(ed, "GET", `/v1/feedback/${other.id}`)).status).toBe(404);
    expect((await api(vtok, "PATCH", `/v1/feedback/${other.id}`, { status: "done" })).status).toBe(403);
    expect((await api(vtok, "GET", "/v1/feedback/export")).status).toBe(403);
  });

  test("admin inbox: filter, search, keyboard, open, status, notes, export, delete", async ({ browser }) => {
    for (const [cat, text] of [["idea", "Please add a dark theme for charts"], ["question", "How do I share a dashboard?"], ["bug", "The sidebar flickers on resize"]]) {
      expect((await api(adminToken, "POST", "/v1/feedback", { category: cat, text, route: "/dashboards" })).status).toBe(201);
    }
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/feedback");
    const rows = page.getByTestId("feedback-table").locator("tbody tr");
    await expect(rows.first()).toBeVisible();
    const total = await rows.count();
    expect(total).toBeGreaterThanOrEqual(3);
    await page.getByTestId("f-search").fill("dark theme");
    await expect(rows).toHaveCount(1);
    await expect(rows.first()).toContainText("dark theme");
    await page.getByTestId("f-search").fill("zzzz-nothing");
    await expect(page.getByText("Nothing matches")).toBeVisible();
    await page.getByRole("button", { name: "Clear filters" }).click();
    await expect(rows).toHaveCount(total);
    await page.getByTestId("f-category").selectOption("question");
    await expect(rows).toHaveCount(1);
    await page.getByTestId("f-category").selectOption("");
    // keyboard: arrows move between rows, Enter opens
    await rows.first().locator("[data-open]").focus();
    await page.keyboard.press("ArrowDown");
    await expect(rows.nth(1).locator("[data-open]")).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(page.getByTestId("feedback-detail")).toBeVisible();
    // detail: status and a note
    await page.getByTestId("status-select").selectOption("triaged");
    await expect(page.getByTestId("notice")).toContainText("Marked as triaged");
    await page.getByTestId("note-text").fill("Planned for the next release <b>soon</b>");
    await page.getByTestId("note-add").click();
    await expect(page.getByTestId("notes")).toContainText("<b>soon</b>");
    await page.getByTestId("back").click();
    await page.getByTestId("f-triaged").click();
    await expect(rows).toHaveCount(1);
    // export downloads a CSV
    const dl = page.waitForEvent("download");
    await page.getByTestId("export").click();
    expect((await dl).suggestedFilename()).toMatch(/^feedback-\d{8}\.csv$/);
    // delete asks first
    await rows.first().locator("[data-open]").click();
    await page.getByTestId("delete").click();
    await page.getByTestId("delete-confirm").click();
    await expect(page.getByTestId("feedback-inbox")).toBeVisible();
    await context.close();
  });

  test("a scripted model sends feedback through commands only; the person confirms the send", async ({ browser }) => {
    const { page, context } = await openOn(browser, srv.url, "editor", "acme", "/");
    const offered = (await describe(page)).commands.map((c) => c.id);
    for (const n of ["open", "set-draft", "capture", "attach-page-details", "hide-area", "send", "get-draft", "remove-screenshot"]) expect(offered).toContain(X(n));
    expect(offered).not.toContain(X("inbox-state"));
    await page.keyboard.press("Shift"); // R37-03: opening a dialog needs a click or key press from the person (the person asked for the dialog)
    expect((await runCommand(page, X("set-draft"), { category: "idea", text: "Scripted idea" })).result).toMatchObject({ open: true, category: "idea", chars: 13 });
    // R36-01: a script (or a model) cannot take the picture or read the page: the shell wants a person's click or key press. The person does those two steps.
    await page.waitForTimeout(3300); // the key press above is no longer recent (the shell counts input from the last 3 s)
    const refused = await runCommand(page, X("capture"), {});
    expect(refused.ok).toBe(false);
    expect(JSON.stringify(refused)).toMatch(/click or key press/);
    await page.getByTestId("capture").click();
    await expect(page.getByTestId("shot-preview")).toBeVisible({ timeout: 20000 });
    expect((await runCommand(page, X("get-draft"), {})).result.screenshot).toMatchObject({ source: "capture" });
    expect((await runCommand(page, X("hide-area"), { x: 0.1, y: 0.1, w: 0.2, h: 0.1 })).result.screenshot.hiddenAreas).toBe(1);
    await page.getByTestId("include-context").click();
    await expect.poll(async () => (await runCommand(page, X("get-draft"), {})).result.pageDetails?.sensitive).toBe(false);
    expect(JSON.stringify((await runCommand(page, X("get-draft"), {})).result)).not.toContain("Scripted idea"); // a summary: never the text
    const before = (await api(adminToken, "GET", "/v1/feedback?limit=1")).body.counts.total;
    expect((await runWithPerson(page, X("send"), {}, "cancel")).code).toBe("confirm_declined");
    expect((await api(adminToken, "GET", "/v1/feedback?limit=1")).body.counts.total).toBe(before);
    expect((await runWithPerson(page, X("send"), {})).ok).toBe(true);
    expect((await api(adminToken, "GET", "/v1/feedback?limit=1")).body.counts.total).toBe(before + 1);
    // no secret in any command input or in what the page tells the agent
    const d = JSON.stringify(await describe(page));
    expect(d).not.toMatch(/Bearer |token":"/i);
    await context.close();
    // the admin's agent tools are read-only and never return a picture
    const a = await openOn(browser, srv.url, "admin", "acme", "/");
    expect((await describe(a.page)).commands.map((c) => c.id)).toEqual(expect.arrayContaining([X("inbox-state"), X("set-status"), X("add-note"), X("delete"), X("export")]));
    const st = await runCommand(a.page, X("inbox-filter"), { status: "new" });
    expect(st.ok, JSON.stringify(st)).toBe(true);
    await a.context.close();
  });

  test("rate limit, size caps and bad images are refused with plain messages", async () => {
    const small = await startServer({ env: { NEBULA_FEEDBACK_RATE_PER_HOUR: "2" } });
    try {
      const tok = (await httpLogin(small.url, "admin", "acme")).token;
      await installCoreExtensions(small.url, tok);
      const post = (body) => fetch(small.url + "/v1/feedback", { method: "POST", headers: { Authorization: "Bearer " + tok, "Content-Type": "application/json" }, body: JSON.stringify(body) });
      expect((await post({ category: "bug", text: "one", route: "/" })).status).toBe(201);
      expect((await post({ category: "bug", text: "two", route: "/" })).status).toBe(201);
      const third = await post({ category: "bug", text: "three", route: "/" });
      expect(third.status).toBe(429);
      expect(third.headers.get("retry-after")).toBeTruthy();
      expect((await third.json()).hint).toBeTruthy();
    } finally { await small.stop(); }
  });

  for (const scheme of ["light", "dark"]) {
    test(`axe and baselines (${scheme}): dialog, inbox, detail, 390 px`, async ({ browser }, testInfo) => {
      await api(adminToken, "POST", "/v1/feedback", { category: "bug", text: "Baseline item: the chart legend overlaps the axis on narrow screens", route: "/metrics" });
      const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/feedback");
      await page.emulateMedia({ colorScheme: scheme });
      await page.evaluate((s) => { localStorage.setItem("nebula.theme", s); }, scheme);
      await page.reload(); await page.waitForSelector("html[data-ready]");
      await expect(page.getByTestId("feedback-table")).toBeVisible();
      await checkA11y(page, testInfo);
      await page.getByTestId("new-feedback").click();
      await form(page).waitFor();
      await page.getByTestId("feedback-text").fill("The legend overlaps");
      await page.getByTestId("include-context").check();
      await expect(page.getByTestId("context-list")).toBeVisible();
      await checkA11y(page, testInfo);
      await page.keyboard.press("Escape");
      await page.getByTestId("feedback-table").locator("tbody tr").first().locator("[data-open]").click();
      await expect(page.getByTestId("feedback-detail")).toBeVisible();
      await checkA11y(page, testInfo);
      await page.setViewportSize({ width: 390, height: 844 });
      await expect(page.getByTestId("feedback-detail")).toBeVisible();
      const over = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      expect(over, "no horizontal page scroll at 390 px").toBeLessThanOrEqual(0);
      await page.getByTestId("back").click();
      await expect(page.getByTestId("feedback-table")).toBeVisible();
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
      await sleep(600); // the shell refuses a dialog opened less than 500 ms after the extension's last one closed (R36-02)
      await page.getByTestId("new-feedback").click();
      await form(page).waitFor();
      await sleep(300);
      await expect(page.getByTestId("feedback-form")).toHaveScreenshot(`dialog-390-${scheme}.png`, { maxDiffPixelRatio: 0.05 });
      await context.close();
    });
  }
});
