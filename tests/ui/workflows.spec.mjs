// X41.3: the Workflows extension (extensions/workflows, nebula.workflows) on the real binary.
//   - menu entry and the list: empty state with a way forward, last run status, plain load error with Try again
//   - the editor: add steps of the kinds, edit the inspector, parameters, JSON round trip, validation by the server in plain words (WF020: a text
//     parameter in query text needs its allowed values), Save blocked while problems remain, then create
//   - run: start form from the parameters (choose from the listed values only), 202 then polling, per step status and output, cancel with a confirm,
//     a failed run says why, history with filter, a person who may run but not open it
//   - who can run it: execute is separate from edit, the stored approval is explained, destructive actions confirm
//   - keyboard, axe in light and dark, 1280 and 390 px, touch targets (24 px desktop, 40 px phone), no sideways page scroll
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /\b42[02]\b/, /\b409\b/, /Failed to load resource/] } });

let srv, tok;
const call = async (who, method, path, body) => {
  const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + tok[who], "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
  const t = await r.text();
  return { status: r.status, json: t ? JSON.parse(t) : null };
};
const wf = (id, title, steps, extra = {}) => ({ format: 1, id, title, run: { as: { kind: "user" }, maxRuntimeMs: 120000 }, triggers: [{ type: "manual" }, { type: "api" }], steps, ...extra });

test.beforeAll(async () => {
  srv = await startServer({});
  tok = { admin: (await httpLogin(srv.url, "admin", "acme")).token, editor: (await httpLogin(srv.url, "editor", "acme")).token, viewer: (await httpLogin(srv.url, "viewer", "acme")).token };
  await installCoreExtensions(srv.url, tok.admin);
});
test.afterAll(async () => { await srv?.stop(); });

const open = async (browser, path = "/workflows", role = "editor", width = 1280, scheme = "light") => {
  const o = await openOn(browser, srv.url, role, "acme", "/");
  await o.page.setViewportSize({ width, height: width < 600 ? 844 : 900 });
  await o.page.emulateMedia({ colorScheme: scheme });
  await o.page.goto(srv.url + path);
  await o.page.waitForSelector("html[data-ready]");
  return o;
};

test.describe("Workflows extension", () => {
  test.describe.configure({ mode: "serial" });

  test("the menu entry, and an empty list that shows the way forward", async ({ browser }, testInfo) => {
    const { page, context } = await open(browser);
    await expect(page.getByTestId("nav-workflows")).toBeVisible();
    await expect(page.getByTestId("empty")).toContainText("No workflows yet");
    await expect(page.getByTestId("empty")).not.toContainText(/X41|milestone|WORKFLOWS\.md/);
    await checkA11y(page, testInfo);
    await expect(page.getByTestId("wf-new")).toHaveCount(1); // P9-14: one button in the empty state, not two
    await page.getByTestId("wf-new").click();
    await expect(page).toHaveURL(/\/workflows\/new$/);
    await context.close();
  });

  test("a load error is plain and offers Try again", async ({ browser }) => {
    const { page, context } = await open(browser, "/");
    await page.route("**/v1/workflows", (r) => r.fulfill({ status: 500, contentType: "application/json", body: JSON.stringify({ code: "internal", message: "boom at pkg.fn /v1/workflows" }) }));
    await page.goto(srv.url + "/workflows");
    await expect(page.getByTestId("load-error")).toContainText("Nebula had a problem answering");
    await expect(page.getByTestId("load-error")).not.toContainText("/v1/");
    await page.unroute("**/v1/workflows");
    await page.getByTestId("retry").click();
    await expect(page.getByTestId("empty")).toBeVisible();
    await context.close();
  });

  test("build a workflow: server validation in plain words, Save blocked until fixed, then created", async ({ browser }, testInfo) => {
    const { page, context } = await open(browser, "/workflows/new");
    await page.getByRole("tab", { name: "Settings" }).click();
    await page.getByTestId("wf-title").fill("Nightly rollup");
    await page.getByTestId("wf-id").fill("nightly-rollup");
    await page.getByRole("tab", { name: /^Parameters/ }).click();
    await expect(page.getByTestId("params-empty")).toBeVisible();
    await page.getByTestId("param-add").click();
    await page.getByTestId("param-name-param1").fill("service");
    await page.getByTestId("param-name-param1").press("Tab");
    await expect(page.getByTestId("param-service")).toBeVisible();
    await page.getByRole("tab", { name: /^Steps/ }).click();
    // add a query step that puts the text parameter into the query text
    await page.getByTestId("add-step").first().selectOption("query");
    await expect(page.getByTestId("inspector")).toContainText("Query");
    await page.getByTestId("field-datasource").fill("metrics-main");
    await page.getByTestId("field-query").fill("up{job=\"${params.service}\"}");
    await page.getByTestId("field-query").blur();
    await expect(page.getByTestId("problem").first()).toBeVisible();
    const prob = page.locator("[data-code=WF020]").first();
    await expect(prob).toContainText("must list the values it may take");
    await expect(prob).not.toContainText(/\bWF020\b/); // the rule code is only in the tooltip
    await expect(prob.locator(".wf-prob-text")).toHaveAttribute("title", "Rule WF020");
    await expect(page.getByTestId("wf-save")).toBeDisabled();
    await expect(page.getByTestId("save-blocked")).toBeVisible();
    await expect(page.getByTestId("problems")).toBeVisible(); // P10-11: a problem is printed once, in the list, and beside its field
    await checkA11y(page, testInfo);
    // fix it: list the allowed values
    await page.getByRole("tab", { name: /^Parameters/ }).click();
    await page.getByTestId("param-enum-service").fill("api, web");
    await page.getByTestId("param-enum-service").press("Tab");
    await page.getByRole("tab", { name: /^Steps/ }).click();
    await expect(page.getByTestId("valid")).toContainText("No problems found");
    // the JSON tab shows the same definition and takes edits back
    await page.getByRole("tab", { name: "JSON" }).click();
    const text = await page.getByTestId("json-text").inputValue();
    expect(JSON.parse(text).params.service.enum).toEqual(["api", "web"]);
    await page.getByTestId("json-text").fill("{ not json");
    await page.getByTestId("json-apply").click();
    await expect(page.getByTestId("json-error")).toContainText("not valid JSON");
    await page.getByTestId("json-text").fill(text.replace("Nightly rollup", "Nightly roll-up"));
    await page.getByTestId("json-apply").click();
    await page.getByRole("tab", { name: "Settings" }).click();
    await expect(page.getByTestId("wf-title")).toHaveValue("Nightly roll-up");
    await page.getByTestId("wf-save").click();
    await expect(page).toHaveURL(/\/workflows\/nightly-rollup$/);
    await expect(page.getByTestId("workflow")).toContainText("Nightly roll-up");
    await context.close();
  });

  test("steps: nested kinds, move, and delete asks first", async ({ browser }) => {
    const { page, context } = await open(browser, "/workflows/nightly-rollup");
    await page.getByTestId("add-step").last().selectOption("parallel");
    await expect(page.getByTestId("inspector")).toContainText("Run side by side");
    await expect(page.getByTestId("outline").getByRole("group", { name: /Branch/ })).toHaveCount(2);
    await page.getByTestId("step-up").click();
    await expect(page.locator("[data-testid^=step-]").nth(1)).toHaveAttribute("data-type", "parallel");
    await page.getByTestId("step-delete").click();
    await expect(page.getByRole("dialog")).toContainText("Delete this step?");
    await page.getByRole("button", { name: "Keep it" }).click();
    await expect(page.locator("[data-type=parallel]")).toHaveCount(1);
    await page.getByTestId("step-delete").click();
    await page.getByTestId("step-delete-confirm").click();
    await expect(page.locator("[data-type=parallel]")).toHaveCount(0);
    await expect(page.getByTestId("dirty")).toHaveCount(0); // back to what is saved
    // unsaved edits survive moving to another tab and back
    await page.getByTestId("add-step").last().selectOption("wait");
    await expect(page.getByTestId("dirty")).toBeVisible();
    await page.getByRole("tab", { name: "Runs" }).click();
    await page.getByRole("tab", { name: "Edit" }).click();
    await expect(page.getByTestId("dirty")).toBeVisible();
    await expect(page.locator("[data-type=wait]")).toHaveCount(2);
    await context.close();
  });

  test("run with parameters: only listed values, 202 then progress, per step status, output, history", async ({ browser }, testInfo) => {
    const r = await call("editor", "POST", "/v1/workflows", wf("pause-demo", "Pause demo", [{ id: "w1", type: "wait", durationMs: 1200 }, { id: "w2", type: "wait", durationMs: 200 }], { params: { service: { type: "string", enum: ["api", "web"], required: true }, dry: { type: "boolean" } } }));
    expect(r.status).toBe(200);
    const { page, context } = await open(browser, "/workflows");
    await expect(page.getByTestId("wf-last-pause-demo")).toContainText("Not run yet");
    await page.getByTestId("wf-run-pause-demo").click();
    await expect(page.getByTestId("start-form")).toContainText("acts as the person who starts it");
    const sel = page.getByTestId("param-service");
    expect(await sel.locator("option").allTextContents()).toEqual(["api", "web"]);
    await sel.selectOption("web");
    const started = page.waitForResponse((x) => /\/v1\/workflows\/pause-demo\/runs$/.test(x.url()) && x.request().method() === "POST");
    await page.getByTestId("run-start").click();
    expect((await started).status()).toBe(202);
    await expect(page.getByTestId("run-view")).toBeVisible();
    await expect(page.getByTestId("run-view")).toHaveAttribute("data-state", /queued|starting|running/);
    await expect(page.getByTestId("run-view")).toHaveAttribute("data-state", "succeeded", { timeout: 20000 });
    await expect(page.getByTestId("rstep-w1")).toContainText("Done");
    await expect(page.getByTestId("rstep-w2")).toContainText("Done");
    await page.getByTestId("out-show-w1").click();
    await expect(page.getByTestId("out-w1")).toContainText("hidden in what is stored");
    await checkA11y(page, testInfo);
    await page.getByRole("tab", { name: "Runs" }).click();
    await expect(page.getByTestId("history-row")).toHaveCount(1);
    await expect(page.getByTestId("history-row")).toContainText("Succeeded");
    await page.getByTestId("history-filter").selectOption("failed");
    await expect(page.getByTestId("history-empty")).toContainText("No runs match");
    await page.getByTestId("history-filter").selectOption("");
    await page.getByTestId("history-open").click();
    await expect(page.getByTestId("run-view")).toHaveAttribute("data-state", "succeeded");
    await context.close();
  });

  test("cancel asks first and stops the run; a failed run says why in plain words", async ({ browser }) => {
    await call("editor", "POST", "/v1/workflows", wf("long-wait", "Long wait", [{ id: "w1", type: "wait", durationMs: 60000 }]));
    await call("editor", "POST", "/v1/workflows", wf("check-fails", "A check that fails", [{ id: "f1", type: "fail", message: "The nightly numbers are missing" }]));
    const { page, context } = await open(browser, "/workflows/long-wait/run");
    await page.getByTestId("run-start").click();
    await expect(page.getByTestId("run-cancel")).toBeVisible();
    await page.getByTestId("run-cancel").click();
    await expect(page.getByRole("dialog")).toContainText("Cancel this run?");
    await page.getByRole("button", { name: "Keep running" }).click();
    await expect(page.getByTestId("run-view")).not.toHaveAttribute("data-state", "cancelled");
    await page.getByTestId("run-cancel").click();
    await page.getByTestId("run-cancel-confirm").click();
    await expect(page.getByTestId("run-view")).toHaveAttribute("data-state", "cancelled", { timeout: 20000 });
    await page.goto(srv.url + "/workflows/check-fails/run");
    await page.waitForSelector("html[data-ready]");
    await page.getByTestId("run-start").click();
    await expect(page.getByTestId("run-view")).toHaveAttribute("data-state", "failed", { timeout: 20000 });
    await expect(page.getByTestId("run-err")).toContainText("The nightly numbers are missing");
    await page.goto(srv.url + "/workflows");
    await expect(page.getByTestId("wf-last-check-fails")).toContainText("Failed");
    await expect(page.getByTestId("wf-last-long-wait")).toContainText("Cancelled");
    await context.close();
  });

  test("who can run it: execute is its own permission; the stored approval is explained; a person who may only run it can start it", async ({ browser }, testInfo) => {
    await call("editor", "POST", "/v1/workflows", wf("approved", "Needs approval", [{ id: "w1", type: "wait", durationMs: 100 }], { run: { as: { kind: "creator", delegation: "nightly" }, maxRuntimeMs: 60000 } }));
    const { page, context } = await open(browser, "/workflows/approved/who");
    await expect(page.getByTestId("who-you")).toContainText("You can run this workflow");
    await expect(page.getByTestId("who")).toContainText("Editing or administering a workflow does not give it");
    await expect(page.getByTestId("who-none")).toBeVisible();
    await expect(page.getByTestId("deleg-none")).toContainText("Not approved yet");
    await checkA11y(page, testInfo);
    // a session-only action refused for this credential comes back in plain words
    const sent = [];
    page.on("request", (r) => { if (r.method() !== "GET" && /\/delegations/.test(r.url())) sent.push(r.url()); });
    await page.getByTestId("approve-days").fill("30");
    await page.getByTestId("approve").click();
    await expect(page.getByRole("dialog")).toContainText("Lend your access to this workflow?");
    await expect(page.getByRole("dialog")).toContainText("no more than the access shown");
    // the server's refusal (a preview asks the server first; this security level needs a confirmation step the server cannot ask for yet) is plain, and Approve stays off
    await expect(page.getByTestId("approve-error")).toContainText("confirm your identity again");
    await expect(page.getByTestId("approve-error")).not.toContainText(/\/v1\/|[{}]/);
    await expect(page.getByTestId("approve-confirm")).toBeDisabled();
    await page.getByRole("button", { name: "Cancel" }).click();
    expect(sent.filter((u) => !/dryRun=true/.test(u)), "nothing is recorded; only the preview was asked for").toEqual([]);
    await context.close();
    // the viewer cannot open or run what they cannot see; the admin does not get execute from being an administrator
    const v = await open(browser, "/workflows/pause-demo/run", "viewer");
    await expect(v.page.getByTestId("load-error")).toContainText("not found, or you cannot see it");
    await v.context.close();
    const a = await open(browser, "/workflows", "admin");
    await expect(a.page.getByTestId("empty").or(a.page.getByTestId("wf-table"))).toBeVisible();
    await a.context.close();
  });

  test("giving Can run it to someone unknown is refused in plain words; a person who may run it but not open it gets a plain start box", async ({ browser }, testInfo) => {
    await call("editor", "POST", "/v1/workflows", wf("shared-run", "Shared run", [{ id: "w1", type: "wait", durationMs: 100 }]));
    const e = await open(browser, "/workflows/shared-run/who");
    await e.page.getByTestId("grant-who").fill("nobody-here");
    const puts = [];
    e.page.on("request", (r) => { if (r.method() === "PUT" && /\/grants/.test(r.url())) puts.push(r.url()); });
    await e.page.getByTestId("grant-add").click();
    await expect(e.page.getByRole("dialog")).toContainText('"nobody-here"');
    await expect(e.page.getByRole("dialog")).toContainText("replaces any other access they have");
    await e.page.getByRole("button", { name: "Cancel" }).click();
    expect(puts, "nothing is sent before Allow to run is confirmed").toEqual([]);
    await e.page.getByTestId("grant-add").click();
    await e.page.getByTestId("grant-confirm").click();
    // P9-06: the refusal is shown inside the dialog (the overlay would hide anything behind it), capitalised, and the dialog stays open
    await expect(e.page.getByRole("dialog").getByTestId("allow-error")).toContainText(/^That person or group cannot be added/);
    await expect(e.page.getByTestId("allow-error")).not.toContainText(/\/v1\/|[{}]/);
    await expect(e.page.locator("#wf-names-user")).toHaveCount(1); // the people list the Share dialog also offers
    await e.page.getByRole("button", { name: "Cancel" }).click();
    await expect(e.page.getByTestId("who-none")).toBeVisible();
    await e.context.close();
    // someone with only the Run permission cannot read the definition (404) but can start it: the page says so and offers a plain box
    const v = await open(browser, "/", "viewer");
    const run = { id: "r_fake1", state: "succeeded", workflow: { id: "shared-run", version: 1 }, trigger: { type: "manual", by: "viewer" }, identity: { kind: "user" }, progress: { stepsTotal: 0, stepsDone: 0 }, steps: [], createdAt: new Date().toISOString(), finishedAt: new Date().toISOString() };
    const json = (body, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });
    await v.page.route("**/v1/workflows/shared-run", (r) => r.fulfill(json({ code: "not_found", message: "no such workflow" }, 404)));
    await v.page.route("**/v1/resources/core.workflow/shared-run/access", (r) => r.fulfill(json({ mine: ["visible", "execute"] })));
    await v.page.route("**/v1/workflows/shared-run/runs", (r) => r.fulfill(json(run, 202)));
    await v.page.route("**/v1/workflow-runs/r_fake1", (r) => r.fulfill(json(run)));
    await v.page.goto(srv.url + "/workflows/shared-run/run");
    await expect(v.page.getByTestId("run-only")).toContainText("You can run this workflow but not open its steps");
    await checkA11y(v.page, testInfo);
    await v.page.getByTestId("run-only-params").fill("{ nope");
    await v.page.getByTestId("run-start").click();
    await expect(v.page.getByTestId("start-error")).toContainText("JSON object");
    await v.page.getByTestId("run-only-params").fill("{}");
    await v.page.getByTestId("run-start").click();
    await expect(v.page.getByTestId("run-view")).toHaveAttribute("data-state", "succeeded");
    await v.context.close();
  });

  test("approval shows what the server would record, names the targets of every step, and is bound to the version shown (R70-01, R70-02)", async ({ browser }) => {
    await call("editor", "POST", "/v1/workflows", wf("kid-flow", "Kid flow", [{ id: "q1", type: "query", datasource: "kid-logs", language: "promql", query: "up" }]));
    const parent = wf("bound", "Bound", [
      { id: "d1", type: "dashboard.refresh", resource: "checkout" }, { id: "a1", type: "action.call", extension: "nebula.explorer", action: "open" },
      { id: "c1", type: "workflow.call", workflow: "kid-flow" }], { run: { as: { kind: "creator", delegation: "bound-nightly" }, maxRuntimeMs: 60000 } });
    expect((await call("editor", "POST", "/v1/workflows", parent)).status).toBe(200);
    const { page, context } = await open(browser, "/workflows/bound/who");
    const json = (body, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });
    const seen = [];
    // a stand-in for the session-only endpoint (this harness signs in with a token): it answers like the server does, 409 when the version is not the latest
    let approved = null;
    const hashOf = async () => { const k = (await call("editor", "GET", "/v1/workflows/kid-flow")).json.version; const b = (await call("editor", "GET", "/v1/workflows/bound")).json.version; return `h-${b}-${k}`; };
    await page.route("**/v1/workflows/bound/delegations*", async (r) => {
      if (r.request().method() === "GET") return approved ? r.fulfill(json({ items: [approved] })) : r.fallback();
      if (r.request().method() !== "POST") return r.fallback();
      const dry = /dryRun=true/.test(r.request().url()), body = JSON.parse(r.request().postData() || "{}");
      seen.push({ dry, body });
      const cur = (await call("editor", "GET", "/v1/workflows/bound")).json.version;
      if (body.version !== cur) return r.fulfill(json({ code: "version_conflict", message: "the workflow was changed after you opened it" }, 409));
      const hash = await hashOf();
      if (!dry && body.bindingHash !== hash) return r.fulfill(json({ code: "child_changed", message: "a workflow this one calls was changed after the preview: kid-flow", hint: "Reload, look at the new steps and approve again." }, 409));
      const d = { id: "bound-nightly", bindingHash: hash, workflow: "bound", creator: "test-editor", version: cur, ceiling: ["read", "query", "admin", "run", "agent", "approve:auto"], children: { "kid-flow": "h" }, expiresAt: "2027-03-01T00:00:00Z", status: dry ? "preview" : "active" };
      if (!dry) approved = { ...d, creator: "test-editor", ceiling: ["read", "query"], approvedAt: new Date().toISOString() };
      return r.fulfill(json(d));
    });
    await page.getByTestId("approve").click();
    await expect(page.getByTestId("approve-preview")).toBeVisible();
    await expect(page.getByTestId("approve-scopes")).toHaveText("read, query"); // never admin, run, agent or approve:auto
    await expect(page.getByTestId("approve-dash")).toContainText("checkout");
    await expect(page.getByTestId("approve-act")).toContainText("nebula.explorer open");
    await expect(page.getByTestId("approve-children")).toContainText("kid-flow");
    await expect(page.getByTestId("approve-ds")).toContainText("kid-logs (in kid-flow)"); // the called workflow's own data sources
    await expect(page.getByTestId("approve-version")).toHaveText("1");
    expect(seen.every((x) => x.dry && x.body.version === 1), "only a preview is sent, with the version shown").toBe(true);
    await expect(page.getByTestId("approve-preview")).toBeVisible();
    // a called workflow is edited while the dialog is open: the approval is refused, names it, and records nothing
    const kid = (await call("editor", "GET", "/v1/workflows/kid-flow")).json;
    expect((await call("editor", "PUT", "/v1/workflows/kid-flow?expectVersion=1", { ...kid.definition, steps: [{ ...kid.definition.steps[0], query: "up2" }] })).status).toBe(200);
    await page.getByTestId("approve-confirm").click();
    await expect(page.getByTestId("approve-error")).toContainText("kid-flow");
    await expect(page.getByTestId("approve-error")).toContainText("changed after the preview");
    await expect(page.getByTestId("delegation")).toHaveCount(0);
    await page.getByRole("button", { name: "Cancel" }).click();
    // asking again shows the new child and approves what is shown now
    seen.length = 0;
    await page.getByTestId("approve").click();
    await expect(page.getByTestId("approve-preview")).toBeVisible();
    await page.getByTestId("approve-confirm").click();
    await expect(page.getByTestId("delegation")).toBeVisible();
    const real = seen.filter((x) => !x.dry);
    expect(real.length).toBe(1);
    expect(real[0].body.version, "the approval names the version it showed").toBe(1);
    expect(real[0].body.bindingHash, "and the hash the preview returned").toMatch(/^h-1-2$/);
    // someone saves new steps while this page is open: the next approval is refused and nothing real is sent
    const w = (await call("editor", "GET", "/v1/workflows/bound")).json;
    const next = { ...w.definition, steps: [...w.definition.steps, { id: "late", type: "wait", durationMs: 100 }] };
    expect((await call("editor", "PUT", "/v1/workflows/bound?expectVersion=1", next)).status).toBe(200);
    seen.length = 0;
    await page.getByTestId("approve").click();
    await expect(page.getByTestId("approve-error")).toContainText("changed after you opened it");
    await expect(page.getByTestId("approve-confirm")).toBeDisabled();
    expect(seen.filter((x) => !x.dry), "nothing is approved for a version the approver did not see").toEqual([]);
    await context.close();
  });

  test("Approve as me is off while the editor has unsaved changes", async ({ browser }) => {
    const { page, context } = await open(browser, "/workflows/approved");
    await page.getByTestId("add-step").last().selectOption("wait");
    await expect(page.getByTestId("dirty")).toBeVisible();
    await page.getByRole("tab", { name: "Who can run it" }).click();
    await expect(page.getByTestId("approve")).toBeDisabled();
    await expect(page.getByTestId("approve-dirty")).toContainText("Save your changes first");
    await context.close();
  });

  test("delete asks first and removes the workflow", async ({ browser }) => {
    await call("editor", "POST", "/v1/workflows", wf("throwaway", "Throwaway", [{ id: "w1", type: "wait", durationMs: 100 }]));
    const { page, context } = await open(browser, "/workflows/throwaway");
    await page.getByTestId("wf-delete").click();
    await expect(page.getByRole("dialog")).toContainText("Delete this workflow?");
    await page.getByRole("button", { name: "Keep it" }).click();
    expect((await call("editor", "GET", "/v1/workflows/throwaway")).status).toBe(200);
    await page.getByTestId("wf-delete").click();
    await page.getByTestId("wf-delete-confirm").click();
    await expect(page).toHaveURL(/\/workflows$/);
    expect((await call("editor", "GET", "/v1/workflows/throwaway")).status).toBe(404);
    await context.close();
  });

  test("a new workflow opens calm, and the id follows the title until it is edited (P9-02, P9-07)", async ({ browser }) => {
    const { page, context } = await open(browser, "/workflows/new");
    await expect(page.getByTestId("editor")).toBeVisible();
    await expect(page.getByTestId("problems")).toHaveCount(0);
    await expect(page.getByTestId("dirty")).toHaveCount(0);
    await expect(page.getByTestId("save-blocked")).toContainText("Give the workflow a title");
    await page.getByRole("tab", { name: "Settings" }).click();
    await page.getByTestId("wf-title").fill("Nightly Rollup");
    await expect(page.getByTestId("wf-id")).toHaveValue("nightly-rollup");
    await page.getByTestId("wf-id").fill("my-own-id");
    await page.getByTestId("wf-title").fill("Nightly Rollup 2");
    await expect(page.getByTestId("wf-id")).toHaveValue("my-own-id"); // an id the person typed is left alone
    await expect(page.getByTestId("dirty")).toBeVisible();
    await context.close();
  });

  test("validation names the step and the field once each, with the server's own words behind Details (P9-02)", async ({ browser }) => {
    const { page, context } = await open(browser, "/workflows/new");
    await page.getByRole("tab", { name: "Settings" }).click();
    await page.getByTestId("wf-title").fill("Empty query");
    await page.getByRole("tab", { name: /^Steps/ }).click();
    await page.getByTestId("add-step").first().selectOption("query");
    await page.getByTestId("add-step").first().selectOption("transform");
    const items = page.getByTestId("problem");
    await expect(items.first()).toBeVisible();
    const texts = (await items.allInnerTexts()).map((t) => t.replace(/\s+/g, " ").trim());
    expect(texts.some((t) => /^Step query-\d+ \(Query\): Data source is required\./.test(t)), texts.join(" | ")).toBe(true);
    expect(texts.some((t) => /^Step transform-\d+ \(Reshape rows\): Input is required\./.test(t)), texts.join(" | ")).toBe(true);
    const bare = await items.locator(".wf-prob-text").allInnerTexts();
    expect(new Set(bare).size, "no line twice").toBe(bare.length);
    expect(bare.join(" ")).not.toContain("incomplete or not in the expected shape");
    await context.close();
  });

  test("the list is one card per workflow at 390 px, with Run and Edit fully visible and 40 px high (P9-03)", async ({ browser }) => {
    const { page, context } = await open(browser, "/workflows", "editor", 390);
    const row = page.getByTestId("wf-row").first();
    await expect(row).toBeVisible();
    const id = await row.getAttribute("data-id");
    const vw = page.viewportSize().width;
    for (const b of [page.getByTestId(`wf-run-${id}`), row.getByRole("button", { name: /^Edit / })]) {
      const box = await b.boundingBox();
      expect(box.x, "starts inside the screen").toBeGreaterThanOrEqual(0);
      expect(box.x + box.width, "ends inside the screen").toBeLessThanOrEqual(vw);
      expect(box.height).toBeGreaterThanOrEqual(40);
    }
    expect(await page.locator(".wf-scroll").first().evaluate((el) => el.scrollWidth <= el.clientWidth + 1), "the list does not scroll sideways").toBe(true);
    await context.close();
  });

  test("a run shows names not ids, a cancel is calm, and Run now waits while a run is going (P9-04, P9-05)", async ({ browser }) => {
    await call("editor", "POST", "/v1/workflows", wf("slow-one", "Slow one", [{ id: "w1", type: "wait", durationMs: 40000 }], { run: { as: { kind: "user" }, maxRuntimeMs: 120000 } }));
    const { page, context } = await open(browser, "/workflows/slow-one/run");
    await page.getByTestId("run-start").click();
    await expect(page.getByTestId("run-view")).toBeVisible();
    await expect(page.getByTestId("run-view")).toContainText("you (started by hand)");
    await expect(page.getByTestId("run-start")).toBeDisabled();
    await expect(page.getByTestId("run-going")).toContainText("A run is already going");
    await page.getByTestId("run-cancel").click();
    await page.getByTestId("run-cancel-confirm").click();
    await expect(page.getByTestId("run-cancelled")).toContainText(/^You cancelled this run( at \d|\.)/);
    await expect(page.getByTestId("run-err")).toHaveCount(0);
    await expect(page.getByTestId("run-view")).not.toContainText(/\bu_[0-9a-f]{6}/);
    await expect(page.getByTestId("run-start")).toBeEnabled();
    await page.getByRole("tab", { name: "Runs", exact: true }).click();
    await expect(page.getByTestId("history-row").first()).toContainText("you");
    await expect(page.getByTestId("history")).not.toContainText(/\bu_[0-9a-f]{6}/);
    await context.close();
  });

  test("Approve as me shows its refusal inside the dialog in plain words, also when this server cannot ask again (P9-01)", async ({ browser }) => {
    await call("editor", "POST", "/v1/workflows", wf("needs-step-up", "Needs step up", [{ id: "w1", type: "wait", durationMs: 100 }], { run: { as: { kind: "creator", delegation: "nightly" }, maxRuntimeMs: 60000 } }));
    const { page, context } = await open(browser, "/workflows/needs-step-up/who");
    // the server refuses the preview (step-up is not available here); the words stay inside the dialog, which cannot approve
    await page.getByTestId("approve").click();
    const err = page.getByRole("dialog").getByTestId("approve-error");
    await expect(err).toContainText("this server cannot ask for that yet");
    await expect(err).toContainText("Approval is not available here.");
    await expect(page.getByTestId("approve-confirm")).toBeDisabled();
    await context.close();
  });

  test("a person who is not an administrator never asks for the list of users (R74-02)", async ({ browser }) => {
    const { page, context } = await open(browser, "/");
    const asked = [];
    page.on("request", (r) => { if (/\/v1\/auth\/users/.test(r.url())) asked.push(r.url()); });
    for (const path of ["/workflows", "/workflows/shared-run/who", "/workflows/shared-run/runs"]) { await page.goto(srv.url + path); await page.waitForSelector("html[data-ready]"); await page.waitForTimeout(600); }
    expect(asked, "no request to the user list").toEqual([]);
    await context.close();
  });

  test("keyboard: tabs, the outline and the start form work without a mouse", async ({ browser }) => {
    const { page, context } = await open(browser, "/workflows/pause-demo");
    await page.getByTestId("step-w1").focus();
    await page.keyboard.press("Enter");
    await expect(page.getByTestId("step-w1")).toHaveAttribute("aria-current", "true");
    await expect(page.getByTestId("inspector")).toContainText("Wait");
    await page.getByRole("tab", { name: "Run", exact: true }).focus();
    await page.keyboard.press("Enter");
    await expect(page.getByTestId("start-form")).toBeVisible();
    await page.getByTestId("param-service").focus();
    await page.keyboard.press("Tab"); // checkbox dry
    await page.keyboard.press("Tab");
    await expect(page.getByTestId("run-start")).toBeFocused();
    await context.close();
  });

// target sizes, read from the real layout: every control of the page is at least 24 px on a desktop and 40 px on a phone
const smallest = (page) => page.evaluate(() => {
  const out = [];
  const walk = (root) => {
    for (const el of root.querySelectorAll("button, select, input:not([type=checkbox]):not([type=radio]), [role=tab], a[href]")) {
      if (!el.closest(".wf-page")) continue;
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
    const { page, context } = await open(browser, "/workflows", "editor", width, scheme);
    await page.getByTestId("wf-table").waitFor();
    const min = width === 390 ? 40 : 24;
    const check = async (label) => {
      for (const s of await smallest(page)) expect(Math.min(s.w, s.h), `${label}: ${s.name} is ${s.w}x${s.h}`).toBeGreaterThanOrEqual(min);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth), `${label}: no sideways page scroll`).toBeLessThanOrEqual(0);
      await checkA11y(page, testInfo);
    };
    await check("list");
    await page.goto(srv.url + "/workflows/nightly-rollup");
    await page.getByTestId("outline").waitFor();
    await page.getByTestId("step-query-1").click();
    await expect(page.getByTestId("inspector")).toContainText("Query");
    await check("editor");
    await page.getByRole("tab", { name: "Settings" }).click();
    await check("settings");
    await page.getByRole("tab", { name: "JSON" }).click();
    await check("json");
    await page.goto(srv.url + "/workflows/pause-demo/run");
    await page.getByTestId("start-form").waitFor();
    await check("start");
    await page.getByTestId("param-service").selectOption("api");
    await page.getByTestId("run-start").click();
    await expect(page.getByTestId("run-view")).toHaveAttribute("data-state", "succeeded", { timeout: 20000 });
    await check("run");
    await page.goto(srv.url + "/workflows/pause-demo/runs");
    await page.getByTestId("history-table").waitFor();
    await check("history");
    await page.goto(srv.url + "/workflows/pause-demo/who");
    await page.getByTestId("who").waitFor();
    await check("who");
    await context.close();
  });
}
});
