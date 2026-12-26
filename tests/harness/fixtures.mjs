// The test object every UI test imports:   import { test, expect } from "../harness/fixtures.mjs";
//
// Adds to Playwright's own fixtures:
//   baseURL            the target (BASE_URL, else the local server the global setup started)
//   asRole(role, tenant?)  a Page that is already logged in as admin | editor | viewer in that tenant
//                      (own browser context, storageState cached per role and tenant, closed after the test)
//   apiAs(role, tenant?)   an authenticated APIRequestContext (bearer token or cookie) for setup and assertions
//   allowedErrors      option, RegExp or { any: RegExp[] }: console errors, page errors and failed requests that are expected in this test
//   a11y(page, opts)   runs axe-core and fails on serious or critical violations
//   An automatic gate: any console.error, uncaught page error, failed request or HTTP >= 400 response in any page
//   of the test fails the test, unless it matches allowedErrors.
import { test as base, expect as pwExpect } from "@playwright/test";
import { ensureState, credentialKind } from "./auth.mjs";
import { baseURL, roles } from "./env.mjs";
import { checkA11y, axePath } from "./a11y.mjs";
import { captureRoots } from "../e2e/lib.mjs";

export const DEFAULT_TENANT = "acme";

function describeErr(kind, text) { return `${kind}: ${text}`; }

/** Collects problems from a page. Exposed for tests of the gate itself. */
export function watchPage(page, sink) {
  page.on("pageerror", (e) => sink.push(describeErr("pageerror", String(e && e.message || e))));
  page.on("console", (m) => { if (m.type() === "error") sink.push(describeErr("console.error", `${m.text()} (${m.location().url || "?"})`)); });
  page.on("requestfailed", (r) => {
    const f = r.failure()?.errorText || "failed";
    if (/ERR_ABORTED/.test(f)) return; // navigation away or cancelled by the page itself
    sink.push(describeErr("requestfailed", `${r.method()} ${r.url()} ${f}`));
  });
  page.on("response", (r) => { if (r.status() >= 400) sink.push(describeErr("http", `${r.status()} ${r.request().method()} ${r.url()}`)); });
}

export const test = base.extend({
  allowedErrors: [[], { option: true }],
  baseURL: async ({}, use) => { await use(baseURL()); },

  // The default context also gets axe (before boot.js freezes the built-ins) and open extension roots for locators.
  context: async ({ context }, use) => {
    await context.addInitScript({ path: axePath });
    await captureRoots(context, { forceOpen: true });
    await use(context);
  },

  // The problems seen by every page of the test (default context and contexts made by asRole).
  problems: async ({ context }, use) => {
    const sink = [];
    const hook = (c) => { c.on("page", (p) => watchPage(p, sink)); };
    hook(context);
    sink.hook = hook;
    await use(sink);
  },
  // Automatic: fails the test after it ran when anything unexpected was seen.
  errorGate: [async ({ problems, allowedErrors }, use) => {
    await use();
    // Playwright reads an array given to test.use() as [value, options], so several patterns go in as { any: [...] }.
    const allowed = Array.isArray(allowedErrors) ? allowedErrors : allowedErrors?.any ?? (allowedErrors ? [allowedErrors] : []);
    const bad = problems.filter((p) => !allowed.some((re) => re.test(p)));
    pwExpect(bad, "console errors, page errors or failed requests (allow them with test.use({ allowedErrors: [/.../] }))").toEqual([]);
  }, { auto: true }],

  asRole: async ({ browser, baseURL: base, problems }, use) => {
    const opened = [];
    await use(async (role, tenant = DEFAULT_TENANT) => {
      if (!roles.includes(role)) throw new Error(`unknown role ${role}`);
      const { file, token } = await ensureState(base, role, tenant);
      const context = await browser.newContext({ baseURL: base, storageState: file });
      // The shell keeps a bearer token in sessionStorage, which storageState does not carry.
      if (token) await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, token);
      await context.addInitScript({ path: axePath }); // before shell/boot.js freezes the built-ins
      // Extension roots are closed; Playwright locators and axe need to see inside. The isolation guarantees themselves
      // are asserted by tests/e2e/isolation.test.mjs, which never uses forceOpen.
      await captureRoots(context, { forceOpen: true });
      problems.hook(context);
      opened.push(context);
      return context.newPage();
    });
    for (const c of opened) await c.close();
  },

  apiAs: async ({ playwright, baseURL: base }, use) => {
    const opened = [];
    await use(async (role, tenant = DEFAULT_TENANT) => {
      const { file, token } = await ensureState(base, role, tenant);
      const ctx = await playwright.request.newContext({ baseURL: base, storageState: file, extraHTTPHeaders: token ? { Authorization: "Bearer " + token } : {} });
      opened.push(ctx);
      return ctx;
    });
    for (const c of opened) await c.dispose();
  },

  a11y: async ({}, use, testInfo) => { await use((page, opts) => checkA11y(page, testInfo, opts)); },
});

export const expect = pwExpect;
export { credentialKind };

/** Skip a test on targets where the credential for a role is unavailable (remote runs without that token). */
export function needsRole(role) {
  return credentialKind(role) === null ? `no credential for ${role} on this target` : false;
}
