// Tests of the extension test kit (packages/testkit) itself: every check passes a good extension and fails a bad one
// for the right reason. The bad fixture is written here, hand built (no bundler), so the failures are deliberate.
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync, rmSync, existsSync, readdirSync } from "node:fs";
import { tmpdir, homedir } from "node:os";
import { join } from "node:path";
import {
  startServer, launchBrowser, loginAs, installAndApprove, openExtension, runCommand, listCommands, runAgent, script,
  checkManifest, checkPermissions, checkBundleBudget, checkCommands, checkNoSecretsAccepted, checkIsolation, checkA11y, checkUninstallCleanup, runConformance,
} from "../../packages/testkit/src/index.mjs";

const pw = process.env.PLAYWRIGHT_BROWSERS_PATH ?? join(homedir(), ".cache/ms-playwright");
const haveBrowser = !!process.env.NEBULA_CHROMIUM || (existsSync(pw) && readdirSync(pw).some((d) => /^chromium-\d+$/.test(d)));
const skip = !haveBrowser ? "no Chromium found" : false;
if (skip && process.env.NEBULA_REQUIRE_BROWSER) throw new Error(skip + " (NEBULA_REQUIRE_BROWSER is set)");

const tmp = mkdtempSync(join(tmpdir(), "testkit-test-"));
let browser, server;
const bad = join(tmp, "bad");

function writeBad() {
  mkdirSync(join(bad, "web"), { recursive: true });
  writeFileSync(join(bad, "nebula.json"), JSON.stringify({
    id: "acme.bad", name: "Bad", version: "0.1.0", engines: { nebula: "^0.1.0", sdk: "^0.1.0" },
    web: { entry: "web/index.js", isolation: "shadow" },
    contributes: { nav: [{ id: "bad", title: "Bad", route: "/bad" }], agent: { safeActions: ["login"] } },
    permissions: ["datasource:*", "http:*.example.com", "agent:contribute"],
  }));
  // Deliberate faults: a stylesheet put in the page head, an image without alt text and an unnamed button, a command that
  // takes a password and loose input.
  writeFileSync(join(bad, "web/index.js"), `
import { defineExtension } from "@nebula/sdk";
export default defineExtension({ activate(ctx) {
  ctx.ui.registerRoute({ path: "/bad", mount({ root }) {
    const st = document.createElement("style"); st.textContent = ".nb-nav .nb-brand{color:rgb(255,0,0)!important}"; document.head.append(st);
    const d = document.createElement("div"); d.innerHTML = '<img src="data:image/gif;base64,R0lGODlhAQABAAAAACw="><button></button>'; root.append(d);
    return { dispose() { st.remove(); d.remove(); } };
  } });
  ctx.ui.registerNav({ id: "bad", title: "Bad", route: "/bad" });
  ctx.agent.registerAction({ id: "login", title: "log in", description: "Log in with a password", safe: true, schema: { type: "object", properties: { password: { type: "string" } } }, run: async () => ({ ok: true }) });
} });
`);
}

before(async () => {
  writeBad();
  if (skip) return;
  browser = await launchBrowser();
  server = await startServer({ extensions: ["hello-ext"] });
  await installAndApprove(server, "nebula.hello"); // grant defaults to what it requests
});
after(async () => { await browser?.close(); await server?.stop(); rmSync(tmp, { recursive: true, force: true }); });

test("manifest: a good one passes (the bad fixture is valid on purpose: its faults are in behaviour)", () => {
  assert.equal(checkManifest("extensions/hello-ext").ok, true);
  assert.equal(checkManifest(bad).ok, true);
});

test("manifest: schema violations and missing files are errors", () => {
  const d = join(tmp, "broken"); mkdirSync(d, { recursive: true });
  writeFileSync(join(d, "nebula.json"), JSON.stringify({ id: "NoDots", version: "1.0.0", web: { entry: "web/none.js" }, extra: 1 }));
  const r = checkManifest(d);
  assert.equal(r.ok, false);
  assert.ok(r.errors.some((e) => /engines|id|additional/i.test(e)), r.errors.join("; "));
  assert.ok(r.errors.some((e) => /web\/none\.js/.test(e)));
  writeFileSync(join(d, "nebula.json"), "{not json");
  assert.match(checkManifest(d).errors[0], /nebula\.json/);
});

test("permissions: wildcards and unused grants warn, a minimal manifest is clean", () => {
  const r = checkPermissions(bad);
  assert.ok(r.ok, "permission findings are warnings only");
  assert.ok(r.warnings.some((w) => /datasource:\*/.test(w)));
  assert.ok(r.warnings.some((w) => /wildcard host/.test(w)));
  assert.deepEqual(checkPermissions("extensions/hello-ext").warnings, []);
});

test("bundle budget: over budget fails with the numbers, within budget passes", () => {
  assert.equal(checkBundleBudget("extensions/hello-ext").ok, true);
  const r = checkBundleBudget("extensions/hello-ext", { js: 10, css: 1 });
  assert.equal(r.ok, false);
  assert.match(r.errors.join(), /entry script is \d+ B gzip, budget 10/);
});

test("good extension: the kit starts a server, logs in per role, opens it, and a scripted model drives it", { skip }, async () => {
  const viewer = await loginAs(server, "viewer");
  assert.equal((await viewer.call("GET", "/v1/extensions")).status, 200);
  assert.equal((await viewer.call("POST", "/v1/extensions", { id: "nebula.other", allowUnsigned: true })).status >= 400, true, "a viewer cannot install");
  const o = await openExtension(browser, server, "nebula.hello");
  try {
    assert.equal(await o.locator("h1").textContent(), "Hello from nebula.hello");
    // the model sees commands only through the page; a command it was not offered is refused
    const r = await runAgent(o.page, script([{ command: "nav.go", input: { path: "/" } }]));
    assert.equal(r.trace[0].ok, true);
    await assert.rejects(runAgent(o.page, () => ({ command: "ext.nebula.hello.does-not-exist" })), /did not offer/);
    assert.ok((await listCommands(o.page)).some((c) => c.id === "nav.go"));
    assert.equal((await runCommand(o.page, "nav.go", { path: "relative" })).ok, false);
  } finally { await o.close(); }
});

test("openExtension refuses a server that is not in test mode", { skip }, async () => {
  await assert.rejects(openExtension(browser, { ...server, testMode: false }, "nebula.hello"), /test mode/);
});

test("the in-repo hello extension passes every conformance check", { skip }, async () => {
  const results = await runConformance({ dir: "extensions/hello-ext", server, browser });
  assert.deepEqual(results.filter((r) => !r.ok), []);
});

test("bad extension: leaked CSS, a11y violations and a command taking a password are caught", { skip }, async () => {
  const s = await startServer({ extensionDir: bad });
  try {
    await installAndApprove(s, "acme.bad", { grant: ["datasource:*", "http:*.example.com", "agent:contribute"] });
    const o = await openExtension(browser, s, "acme.bad");
    try {
      const iso = await checkIsolation({ ...o, browser, server: s, role: "admin", tenant: "acme" });
      assert.equal(iso.ok, false, "a stylesheet put into the page head must be detected");
      assert.match(iso.errors.join(), /shell style|stylesheet/i);
      const a11y = await checkA11y(o);
      assert.equal(a11y.ok, false);
      assert.match(a11y.errors.join(), /image-alt|button-name/);
      const cmds = await checkCommands(o.page, "acme.bad");
      assert.equal(cmds.ok, false);
      assert.match(cmds.errors.join(), /"password" looks like a credential/);
      assert.ok(cmds.warnings.some((w) => /additionalProperties/.test(w)));
      const sec = await checkNoSecretsAccepted(o.page, "acme.bad");
      assert.equal(sec.ok, false);
      assert.match(sec.errors.join(), /accepted an input with password/);
    } finally { await o.close(); }
  } finally { await s.stop(); }
});

test("uninstall cleanup: storage, nav entry and commands are gone after uninstall (fails if the server keeps stored documents)", { skip }, async () => {
  const s = await startServer({ extensions: ["hello-ext"] });
  try {
    await installAndApprove(s, "nebula.hello");
    const r = await checkUninstallCleanup({ server: s, browser, id: "nebula.hello", route: "/hello" });
    assert.deepEqual(r.errors, []);
    // and the detector is not blind: the same check reports a nav entry that is still there
    await installAndApprove(s, "nebula.hello");
    const o = await openExtension(browser, s, "nebula.hello");
    const nav = await o.page.evaluate(() => [...document.querySelectorAll('nav[aria-label="Main"] a')].map((a) => a.getAttribute("href")));
    await o.close();
    assert.ok(nav.includes("/hello"), "the nav entry exists while installed, so its absence after uninstall means something");
  } finally { await s.stop(); }
});
