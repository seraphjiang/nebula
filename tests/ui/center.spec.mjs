// X45.2e: the Extension center extension (extensions/center, nebula.center) on the real binary.
//   - the status bar: a center that is off, a center that is on (administrator sees the index key)
//   - an administrator invites a publisher (code shown once); a publisher (not an administrator) joins, claims a namespace, is verified
//   - what a publisher may not do: no review queue in the page, and the server refuses the review calls
//   - submit a signed package and read the gate result; review it (permission diff, scan, comments, request changes, approve, publish)
//   - published versions: yank, unyank, deprecate, revoke (acknowledged), and the difference between yank and revoke said on the page
//   - axe, screenshots, no sideways scroll at 1440 and 390 px in light and dark
import { execFileSync } from "node:child_process";
import { createHash, createPrivateKey, sign as edSign } from "node:crypto";
import { mkdtempSync, mkdirSync, writeFileSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[0134]\b/, /\b409\b/, /\b422\b/, /\b500\b/, /Failed to load resource/] } });

const bin = () => process.env.NEBULA_UI_BIN;
const work = mkdtempSync(join(tmpdir(), "center-ui-"));
const nebula = (...a) => execFileSync(bin(), a, { encoding: "utf8" });
const keygen = (name) => { nebula("ext", "keygen", "--out", join(work, name)); return { secret: join(work, name + ".key"), pub: join(work, name + ".pub") }; };
/** Pack and sign an extension of the publisher acme: returns the package and signature paths. */
const pack = (version, permissions = ["help:viewer"], key, tag = "", extra = {}) => {
  const d = join(work, "ext-" + version + tag);
  mkdirSync(join(d, "web"), { recursive: true });
  writeFileSync(join(d, "nebula.json"), JSON.stringify({ id: "acme.tool", name: "Acme Tool", version, publisher: "acme", description: "A test tool.", engines: { nebula: "^0.1.0", sdk: "^0.1.0" }, web: { entry: "web/index.js" }, permissions, ...extra }));
  writeFileSync(join(d, "web/index.js"), "export default { activate() { return { dispose() {} }; } };\n");
  const out = join(work, `${extra.id ?? "acme.tool"}-${version}${tag}.nebulaext`);
  nebula("ext", "pack", d, "--out", out, "--key", key.secret);
  return { pkg: out, sig: out + ".minisig" };
};

/** A minisign signature by a nebula secret key (base64 of key id and seed) over msg, as the old key signs a rotation statement. */
const signStatement = (secretFile, msg, comment = "key-rotation") => {
  const raw = Buffer.from(readFileSync(secretFile, "utf8").trim(), "base64");
  const id = raw.subarray(0, 8), seed = raw.subarray(8);
  const priv = createPrivateKey({ key: Buffer.concat([Buffer.from("302e020100300506032b657004220420", "hex"), seed]), format: "der", type: "pkcs8" });
  const sig = edSign(null, createHash("blake2b512").update(msg).digest(), priv);
  const global = edSign(null, Buffer.concat([sig, Buffer.from(comment)]), priv);
  return `untrusted comment: signature from nebula\n${Buffer.concat([Buffer.from("ED"), id, sig]).toString("base64")}\ntrusted comment: ${comment}\n${global.toString("base64")}\n`;
};

let srv, tok, indexKey, pubKey, newKey2, thirdKey;
let inviteCode = "";
const noSideways = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true);
const openAs = async (browser, who, path = "/center", width = 1440, scheme = "light") => {
  const o = await openOn(browser, srv.url, who, "acme", "/");
  await o.page.setViewportSize({ width, height: width < 600 ? 844 : 900 });
  await o.page.emulateMedia({ colorScheme: scheme });
  await o.page.goto(srv.url + path);
  await o.page.waitForSelector("html[data-ready]");
  return o;
};
/** Attaches the screenshot to the report and, with CENTER_SHOTS=<dir>, also writes it there (passing runs keep no attachments). */
const shot = async (page, testInfo, name) => {
  const body = await page.screenshot();
  await testInfo.attach(name, { body, contentType: "image/png" });
  if (process.env.CENTER_SHOTS) writeFileSync(join(process.env.CENTER_SHOTS, name), body);
};
const tab = async (page, name) => { await page.getByRole("tab", { name }).click(); };
const fill = async (page, id, v) => page.getByTestId(id).fill(v);
const reasonDialog = async (page, id, text) => { await fill(page, `${id}-text`, text); await page.getByTestId(`${id}-confirm`).click(); };

test.beforeAll(async () => {
  indexKey = keygen("index");
  pubKey = keygen("pub");
  srv = await startServer({ env: { NEBULA_CENTER_ENABLED: "1", NEBULA_CENTER_INDEX_KEY: indexKey.secret } });
  tok = { admin: (await httpLogin(srv.url, "admin", "acme")).token };
  await installCoreExtensions(srv.url, tok.admin);
});
test.afterAll(async () => { await srv?.stop(); });

test.describe("Extension center", () => {
  test.describe.configure({ mode: "serial" });

  test("an instance without a center says so and offers nothing else", async ({ browser }, testInfo) => {
    const off = await startServer({});
    try {
      const t = (await httpLogin(off.url, "admin", "acme")).token;
      await installCoreExtensions(off.url, t);
      const o = await openOn(browser, off.url, "admin", "acme", "/");
      const bad = []; // X25.p14-8b: asking an instance without a center is a 200 with enabled false: no 4xx answer for /v1/center, so no console error
      o.page.on("response", (r) => { if (/\/v1\/center/.test(r.url()) && r.status() >= 400) bad.push(r.status() + " " + r.url()); });
      await o.page.goto(off.url + "/center");
      await expect(o.page.getByTestId("center-status")).toHaveAttribute("data-kind", "off");
      expect(bad).toEqual([]);
      await expect(o.page.getByTestId("center-status-text")).toContainText("your operator switches it on");
      await expect(o.page.getByTestId("center-status-text")).toContainText("open the Store on the Extensions page"); // X25.p12-08, X25.p14-10: the way out of the dead end
      await expect(o.page.getByRole("heading", { name: "Publish extensions" })).toBeVisible();
      await expect(o.page.getByRole("tab")).toHaveCount(0);
      // X25 first-run bar: the three states in one card, the main action (the Store) on the first
      const card = o.page.getByTestId("center-first");
      await expect(card.locator("ol > li")).toHaveCount(3);
      await expect(card.getByRole("button").first()).toHaveText("Open the Store");
      await expect(card.getByTestId("center-state-publish")).toContainText("Publishing is off");
      await expect(card.getByTestId("center-state-review")).toContainText("Nothing is waiting");
      await testInfo.attach("center-first-run-1440.png", { body: await o.page.screenshot(), contentType: "image/png" });
      await checkA11y(o.page, testInfo);
      for (const [w, scheme] of [[390, "light"], [390, "dark"], [1440, "dark"]]) {
        await o.page.setViewportSize({ width: w, height: w < 600 ? 844 : 900 }); await o.page.emulateMedia({ colorScheme: scheme });
        await expect(card).toBeVisible();
        expect(await o.page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), `${w} ${scheme}: no sideways scroll`).toBe(true);
        await testInfo.attach(`center-first-run-${w}-${scheme}.png`, { body: await o.page.screenshot(), contentType: "image/png" });
        await checkA11y(o.page, testInfo);
      }
      await card.getByTestId("center-store").click();
      await expect.poll(() => o.page.url()).toContain("/admin/extensions");
      await o.context.close();
    } finally { await off.stop(); }
  });

  test("the administrator sees the status bar with the index key, and an invite is shown once", async ({ browser }, testInfo) => {
    const { page, context } = await openAs(browser, "admin");
    await expect(page.getByTestId("nav-center")).toBeVisible();
    await expect(page.getByTestId("nav-center")).toContainText("Publish extensions"); // X25.p12-08: not confused with Extensions (install)
    await expect(page.getByTestId("center-status")).toHaveAttribute("data-kind", "on");
    await expect(page.getByTestId("center-status-text")).toContainText("Index serial 0");
    await expect(page.getByTestId("index-key")).toContainText("RW");
    await expect(page.getByTestId("no-publishers")).toContainText("No publishers yet");
    // X25.p35-4: the extension icon (puzzle), not the fallback grid that means dashboards
    await expect(page.getByTestId("no-publishers").locator(".nb-empty-icon path").first()).toHaveAttribute("d", /^M10 4a2 2 0 1 1 4 0v1h3/);
    await checkA11y(page, testInfo);
    await page.getByTestId("invite-open").click();
    await page.getByTestId("invite-create").click();
    await expect(page.getByTestId("invite-code")).toBeVisible();
    inviteCode = (await page.getByTestId("invite-code").textContent()).trim();
    expect(inviteCode.length).toBeGreaterThan(10);
    await page.waitForTimeout(400); // X25.flake-10: the dialog fades in; axe measures contrast at the settled opacity (as in ux.spec)
    await checkA11y(page, testInfo);
    await page.getByTestId("invite-done").click();
    await page.getByTestId("invite-open").click();
    await expect(page.getByTestId("invite-code")).toHaveCount(0); // never shown again
    await page.keyboard.press("Escape");
    await context.close();
  });

  test("a publisher who is not an administrator joins, and sees no review queue", async ({ browser }, testInfo) => {
    const { page, context } = await openAs(browser, "editor");
    await expect(page.getByTestId("center-status")).toHaveAttribute("data-kind", "on");
    await expect(page.getByTestId("publisher-table-pane")).toHaveCount(0); // administrator only
    await expect(page.getByRole("tab", { name: "Review" })).toHaveCount(0);
    await expect(page.getByTestId("index-key")).toHaveCount(0);
    await expect(page.getByTestId("join")).toBeVisible();
    // checks before sending: a secret key is refused on the page
    await fill(page, "join-invite", inviteCode); await fill(page, "join-id", "acme"); await fill(page, "join-name", "Acme Tools"); await fill(page, "join-contact", "dev@acme.example");
    await fill(page, "join-key", "untrusted comment: minisign secret key\nRWRTY0Iyxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx");
    await page.getByTestId("join-go").click();
    await expect(page.getByText("looks like a secret key")).toBeVisible();
    await checkA11y(page, testInfo);
    const pub = (await import("node:fs")).readFileSync(pubKey.pub, "utf8");
    await fill(page, "join-key", pub);
    await page.getByTestId("join-go").click();
    await expect(page.getByTestId("my-account")).toContainText("Waiting for verification");
    await expect(page.getByTestId("my-key")).toHaveCount(1);
    await page.getByTestId("claim-go").click();
    await expect(page.getByTestId("my-ns-row")).toContainText("waiting for verification");
    // not verified yet: the form is off and says why
    await tab(page, "Submit");
    await expect(page.getByTestId("submit-blocked")).toContainText("administrator has to verify");
    await expect(page.getByTestId("submit-go")).toBeDisabled();
    // the page does not show the queue and a typed address says why
    await page.goto(srv.url + "/center/review");
    await page.waitForSelector("html[data-ready]");
    await expect(page.getByTestId("review-denied")).toBeVisible();
    await expect(page.getByTestId("tab-review")).toHaveCount(0);
    // and the server refuses the calls themselves, whatever the page shows
    const refused = await page.evaluate(async () => {
      const r = async (method, path) => (await fetch(path, { method, headers: { "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: method === "POST" ? JSON.stringify({ reason: "nope" }) : undefined })).status;
      return [await r("GET", "/v1/center"), await r("GET", "/v1/center/publishers"), await r("POST", "/v1/center/invites"), await r("POST", "/v1/center/submissions/x/approve")];
    });
    for (const s of refused) expect([401, 403, 404]).toContain(s);
    expect(refused.slice(0, 3)).toEqual([403, 403, 403]);
    await context.close();
  });

  test("the administrator verifies the publisher and the namespace; a reason is required", async ({ browser }, testInfo) => {
    const { page, context } = await openAs(browser, "admin");
    const row = page.locator('[data-testid=publisher-row][data-id="acme"]');
    await expect(row).toContainText("Waiting for verification");
    await expect(row).toContainText("dev@acme.example");
    await page.getByTestId("verify-acme").click();
    await reasonDialog(page, "status", "ab");
    await expect(page.getByTestId("status-error")).toContainText("at least 3 characters");
    await checkA11y(page, testInfo);
    await reasonDialog(page, "status", "Identity checked by phone");
    await expect(row).toContainText("Verified");
    await expect(page.getByTestId("reason-acme")).toContainText("Identity checked by phone");
    await page.getByTestId("verify-ns-acme.").click();
    await reasonDialog(page, "ns", "Owner confirmed in the contract");
    await expect(page.locator('[data-testid=ns-row][data-prefix="acme."]')).toContainText("verified");
    await context.close();
  });

  test("the publisher submits a package, reads the gate result, and a reviewer sends one back and approves another", async ({ browser }, testInfo) => {
    const v1 = pack("1.0.0", ["help:viewer"], pubKey);
    const v2 = pack("1.1.0", ["help:viewer", "http:api.acme.example"], pubKey);
    const bad = pack("1.1.0", ["help:viewer", "access:share"], pubKey, "-bad");
    const pub = await openAs(browser, "editor", "/center/submit");
    // a bad signature file is refused on the page, before anything is sent
    await pub.page.getByTestId("pkg-file").setInputFiles(v1.pkg);
    await pub.page.getByTestId("sig-file").setInputFiles(v1.pkg);
    // the page reads the chosen file asynchronously; on a loaded machine the click can land before the read ends (X25.flake-20), so click again until the page has read it
    await expect(async () => {
      await pub.page.getByTestId("submit-go").click();
      await expect(pub.page.getByTestId("submit-error")).toContainText("not a signature", { timeout: 3000 });
    }).toPass({ timeout: 20000 });
    await pub.page.getByTestId("sig-file").setInputFiles(v1.sig);
    await pub.page.getByTestId("submit-go").click();
    const res = pub.page.getByTestId("gate-result");
    await expect(res).toContainText("acme.tool@1.0.0");
    await expect(res).toContainText("Waiting for review");
    await expect(pub.page.getByTestId("diff-summary")).toContainText("First version");
    await expect(pub.page.getByTestId("permissions")).toContainText("help:viewer");
    await expect(pub.page.getByTestId("scan")).toBeVisible();
    await expect(pub.page.getByTestId("deps-note")).toContainText("resolve");
    await checkA11y(pub.page, testInfo);
    await shot(pub.page, testInfo, "gate-result.png");
    // the same bytes again are a harmless retry; a changed package under the same version is refused with a sentence that says what to do
    await pub.page.getByTestId("submit-go").click();
    await expect(pub.page.getByTestId("gate-result")).toContainText("acme.tool@1.0.0");
    const dup = pack("1.0.0", ["help:viewer", "kv"], pubKey, "-changed");
    await pub.page.getByTestId("pkg-file").setInputFiles(dup.pkg);
    await pub.page.getByTestId("sig-file").setInputFiles(dup.sig);
    await pub.page.getByTestId("submit-go").click();
    await expect(pub.page.getByTestId("gate-refused")).toContainText("new version number");
    // the automated scan stops a package that asks for the right to change who opens documents, and says which rule
    await pub.page.getByTestId("pkg-file").setInputFiles(bad.pkg);
    await pub.page.getByTestId("sig-file").setInputFiles(bad.sig);
    await pub.page.getByTestId("submit-go").click();
    await expect(pub.page.getByTestId("gate-refused")).toContainText("MAN-PERM-ACCESS");
    // a second, higher version that asks for one more host
    await pub.page.getByTestId("pkg-file").setInputFiles(v2.pkg);
    await pub.page.getByTestId("sig-file").setInputFiles(v2.sig);
    await pub.page.getByTestId("submit-go").click();
    await expect(pub.page.getByTestId("gate-result")).toContainText("acme.tool@1.1.0");
    await expect(pub.page.getByTestId("diff-perm+")).toContainText("api.acme.example");
    await expect(pub.page.getByTestId("my-submission")).toHaveCount(2);

    const adm = await openAs(browser, "admin");
    await tab(adm.page, "Review");
    await expect(adm.page.getByTestId("queue-row")).toHaveCount(2);
    await checkA11y(adm.page, testInfo);
    // 1.1.0: asks for more than before: the warning, the diff, a comment, then back to the publisher
    await adm.page.locator('[data-testid=queue-row]', { hasText: "1.1.0" }).getByRole("button", { name: /^Review/ }).click();
    await expect(adm.page.getByTestId("care")).toContainText("Read the changes");
    await expect(adm.page.getByTestId("diff-perm+")).toContainText("Call api.acme.example over the network");
    await adm.page.getByTestId("comment-text").fill("Why does a tool need this host?");
    await adm.page.getByTestId("comment-send").click();
    await expect(adm.page.getByTestId("comments")).toContainText("Why does a tool need this host?");
    await adm.page.getByTestId("request-changes").click();
    await reasonDialog(adm.page, "changes", "x");
    await expect(adm.page.getByTestId("changes-error")).toBeVisible();
    await reasonDialog(adm.page, "changes", "Drop the host and resubmit");
    await expect(adm.page.getByTestId("review-detail")).toContainText("Changes requested");
    await expect(adm.page.getByTestId("decisions")).not.toContainText("Approve");
    await adm.page.getByTestId("back").click();
    // 1.0.0: approve exactly the package shown, then publish it
    await adm.page.locator('[data-testid=queue-row]', { hasText: "1.0.0" }).getByRole("button", { name: /^Review/ }).click();
    await expect(adm.page.getByTestId("diff-summary")).toContainText("First version");
    await adm.page.getByTestId("approve").click();
    await expect(adm.page.getByTestId("approve-digest")).toContainText(/[0-9a-f]{64}/);
    await adm.page.getByTestId("approve-confirm").click();
    await expect(adm.page.getByTestId("review-detail")).toContainText("Approved, not published");
    await adm.page.getByTestId("publish").click();
    await expect(adm.page.getByTestId("review-detail")).toContainText("Live in the signed index");
    await expect(adm.page.getByTestId("diff-summary")).toContainText("This is the first published version."); // p22-3: not "First version" once it is published
    await expect(adm.page.getByTestId("diff-summary")).not.toContainText("First version of this extension");
    await shot(adm.page, testInfo, "p22-3-center-after-publish.png");
    await adm.page.getByTestId("back").click();
    await expect(adm.page.getByTestId("queue-empty")).toBeVisible();
    // the publisher sees the reviewer's reason and comment on the sent back version
    await pub.page.reload(); await pub.page.waitForSelector("html[data-ready]");
    const back = pub.page.locator('[data-testid=my-submission][data-state=changes_requested]');
    await expect(back).toContainText("Drop the host");
    await back.getByRole("button", { name: /^Open/ }).click();
    await expect(pub.page.getByTestId("my-detail")).toContainText("Why does a tool need this host?");
    await adm.context.close(); await pub.context.close();
  });

  // X25.p21-2, p21-3, p21-4: a version that waits is compared with what is published now; contributions read as sentences; the diff and the scan stay after Publish
  test("X25.p21: a waiting version is compared with what is published, contributions are sentences, and Publish keeps the diff and the scan on screen", async ({ browser }, testInfo) => {
    const v12 = pack("1.2.0", ["help:viewer"], pubKey, "-contrib", { contributes: { datasourceTypes: [{ id: "acme-db", label: "Acme DB", configSchema: { type: "object" }, querySchema: { type: "object" }, capabilities: [] }], queryLanguages: [{ id: "acmeql", label: "AcmeQL" }] } });
    const pub = await openAs(browser, "editor", "/center/submit");
    await pub.page.getByTestId("pkg-file").setInputFiles(v12.pkg);
    await pub.page.getByTestId("sig-file").setInputFiles(v12.sig);
    await expect(async () => { await pub.page.getByTestId("submit-go").click(); await expect(pub.page.getByTestId("gate-result")).toContainText("acme.tool@1.2.0", { timeout: 3000 }); }).toPass({ timeout: 20000 });
    const adm = await openAs(browser, "admin");
    await tab(adm.page, "Review");
    await adm.page.locator("[data-testid=queue-row]", { hasText: "1.2.0" }).getByRole("button", { name: /^Review/ }).click();
    await expect(adm.page.getByTestId("diff-summary")).toContainText("since 1.0.0"); // p21-4: against 1.0.0, which is published now
    await expect(adm.page.getByTestId("diff-summary")).not.toContainText("First version");
    const contrib = adm.page.getByTestId("diff-contrib+");
    await expect(contrib).toContainText("Adds a data source type: acme-db.");
    await expect(contrib).toContainText("Adds a query language: acmeql.");
    await expect(contrib).not.toContainText("datasourceType:");
    await shot(adm.page, testInfo, "p21-3-center-review-contrib.png");
    await checkA11y(adm.page, testInfo);
    await adm.page.getByTestId("approve").click();
    await adm.page.getByTestId("approve-confirm").click();
    await expect(adm.page.getByTestId("review-detail")).toContainText("Approved, not published");
    await adm.page.getByTestId("publish").click();
    await expect(adm.page.getByTestId("review-detail")).toContainText("Live in the signed index");
    await expect(adm.page.getByTestId("diff-summary")).not.toContainText("No comparison is available"); // p21-2
    await expect(adm.page.getByTestId("diff-contrib+")).toContainText("Adds a data source type: acme-db.");
    await expect(adm.page.getByTestId("scan")).not.toContainText("No scan result");
    await shot(adm.page, testInfo, "p21-2-center-after-publish.png");
    await adm.context.close(); await pub.context.close();
  });

  test("published versions: yank is not revoke; unyank, deprecate, and a revoke that must be acknowledged", async ({ browser }, testInfo) => {
    const pub = await openAs(browser, "editor", "/center/published");
    await expect(pub.page.getByTestId("yank-vs-revoke")).toContainText("Copies already installed keep running");
    await expect(pub.page.getByTestId("yank-vs-revoke")).toContainText("There is no undo");
    const row = pub.page.locator('[data-testid=ver-row][data-version="1.0.0"]');
    await expect(row).toContainText("Available");
    await pub.page.getByTestId("yank-acme.tool@1.0.0").click();
    await reasonDialog(pub.page, "yank", "no");
    await expect(pub.page.getByTestId("yank-error")).toBeVisible();
    await checkA11y(pub.page, testInfo);
    await reasonDialog(pub.page, "yank", "Broken build, will fix");
    await expect(row).toHaveAttribute("data-state", "yanked");
    await expect(row.getByTestId("ver-text")).toContainText("installed copies keep running");
    await pub.page.getByTestId("unyank-acme.tool@1.0.0").click();
    await expect(row).toHaveAttribute("data-state", "available");
    await pub.page.getByTestId("deprecate-acme.tool@1.0.0").click();
    await reasonDialog(pub.page, "deprecate", "Use acme.tool2");
    await expect(row.getByTestId("ver-deprecated")).toContainText("Use acme.tool2");
    await expect(row).toHaveAttribute("data-state", "available"); // deprecated is still installable
    // a publisher can revoke their own version; the box has to be ticked
    await pub.page.getByTestId("revoke-acme.tool@1.0.0").click();
    await fill(pub.page, "revoke-text", "Leaks a token in a log line");
    await pub.page.getByTestId("revoke-confirm").click();
    await expect(pub.page.getByTestId("revoke-error")).toContainText("Tick the box");
    await pub.page.getByTestId("revoke-ack").check();
    await pub.page.getByTestId("revoke-confirm").click();
    await expect(row).toHaveAttribute("data-state", "revoked");
    await expect(row.getByTestId("ver-text")).toContainText("Blocked on instances");
    await expect(row.getByRole("button")).toHaveCount(0); // no way back
    await pub.context.close();
    // the administrator sees all published versions, and the status bar counts them
    const adm = await openAs(browser, "admin", "/center/published");
    await expect(adm.page.getByTestId("ext")).toHaveCount(1);
    await expect(adm.page.getByTestId("center-status-text")).toContainText("1 extension");
    await adm.context.close();
  });

  test("keys: a publisher hands over to a new key; the old key retires and the new one is active", async ({ browser }, testInfo) => {
    newKey2 = keygen("pub2");
    const { page, context } = await openAs(browser, "editor");
    await expect(page.getByTestId("my-key")).toHaveCount(1);
    await page.locator("[data-testid^=rotate-]:not([data-testid^=rotate-go])").first().click();
    await expect(page.getByTestId("rotate-form")).toBeVisible();
    await page.waitForTimeout(500); // the dialog fades in; axe reads the colors mid-fade otherwise
    await checkA11y(page, testInfo);
    // a wrong key is refused before anything is sent
    await fill(page, "rotate-key", "not a key");
    await page.getByTestId("rotate-go").click();
    await expect(page.getByRole("alert").first()).toBeVisible();
    await fill(page, "rotate-key", readFileSync(newKey2.pub, "utf8"));
    const msg = (await page.getByTestId("rotate-msg-acme.tool").textContent()).trim();
    expect(msg).toContain("nebula-key-rotation");
    // no signature yet: the page says so and sends nothing
    await page.getByTestId("rotate-go").click();
    await expect(page.getByTestId("rotate-sig-error")).toBeVisible();
    await fill(page, "rotate-sig-acme.tool", signStatement(pubKey.secret, msg));
    await page.getByTestId("rotate-go").click();
    await expect(page.getByTestId("key-done")).toContainText("Handed over");
    await expect(page.getByTestId("my-key")).toHaveCount(2);
    await expect(page.locator('[data-testid=my-key][data-state=retired]')).toHaveCount(1);
    await expect(page.locator('[data-testid=my-key][data-state=active]')).toHaveCount(1);
    await checkA11y(page, testInfo);
    await context.close();
  });

  test("keys: revoking needs the box ticked and says it blocks every version signed with the key", async ({ browser }, testInfo) => {
    thirdKey = keygen("pub3");
    const { page, context } = await openAs(browser, "editor");
    await fill(page, "add-key-text", readFileSync(thirdKey.pub, "utf8"));
    await page.getByTestId("add-key").click();
    await expect(page.getByTestId("my-key")).toHaveCount(3);
    const active = page.locator("[data-testid=my-key][data-state=active]");
    await expect(active).toHaveCount(2);
    await active.last().locator("[data-testid^=revoke-key-]").click();
    await expect(page.getByRole("dialog")).toContainText("blocks every version signed with this key");
    await reasonDialog(page, "revoke-key", "Laptop was stolen");
    await expect(page.getByTestId("revoke-key-error")).toContainText("Tick the box");
    await checkA11y(page, testInfo);
    await page.getByTestId("revoke-key-ack").check();
    await page.getByTestId("revoke-key-confirm").click();
    await expect(page.getByTestId("key-done")).toContainText("revoked");
    await expect(page.locator("[data-testid=my-key][data-state=revoked]")).toHaveCount(1);
    await expect(page.locator("[data-testid=my-key][data-state=revoked] [data-testid^=revoke-key-]")).toHaveCount(0);
    await context.close();
  });

  test("keys: an administrator can revoke any publisher's key", async ({ browser }, testInfo) => {
    const { page, context } = await openAs(browser, "admin");
    const all = page.locator("[data-testid^=admin-revoke-]");
    const before = await all.count();
    expect(before).toBeGreaterThan(0);
    const btn = all.first();
    await btn.click();
    await expect(page.getByRole("dialog")).toContainText("blocks every version signed with this key");
    await page.getByTestId("revoke-key-ack").check();
    await reasonDialog(page, "revoke-key", "Reported compromised");
    await expect(all).toHaveCount(before - 1);
    await checkA11y(page, testInfo);
    await context.close();
  });

  const SHOTS = [[1440, "light"], [1440, "dark"], [390, "light"], [390, "dark"]];
  for (const [width, scheme] of SHOTS) {
    test(`administrator pages at ${width} px in ${scheme}: axe, screenshot, no sideways scroll, touch targets`, async ({ browser }, testInfo) => {
      const { page, context } = await openAs(browser, "admin", "/center", width, scheme);
      for (const [name, probe] of [["Publishers", "publisher-table"], ["Submit", "submit-needs-account"], ["Review", "review-queue"], ["Published", "published"]]) {
        await tab(page, name);
        await expect(page.getByTestId(probe).first()).toBeVisible();
        await noSideways(page);
        await checkA11y(page, testInfo);
        await shot(page, testInfo, `admin-${name.toLowerCase()}-${width}-${scheme}.png`);
      }
      if (width < 600) for (const b of await page.locator("[data-testid=invite-open]").all()) expect((await b.boundingBox())?.height ?? 40).toBeGreaterThanOrEqual(24);
      await context.close();
    });
    test(`publisher pages at ${width} px in ${scheme}: axe, screenshot, no sideways scroll`, async ({ browser }, testInfo) => {
      const { page, context } = await openAs(browser, "editor", "/center", width, scheme);
      for (const [name, probe] of [["Publishers", "my-account"], ["Submit", "submit"], ["Published", "published"]]) {
        await tab(page, name);
        await expect(page.getByTestId(probe).first()).toBeVisible();
        await noSideways(page);
        await checkA11y(page, testInfo);
        await shot(page, testInfo, `publisher-${name.toLowerCase()}-${width}-${scheme}.png`);
      }
      await context.close();
    });
  }

  test("a load error is plain and offers Try again", async ({ browser }) => {
    const { page, context } = await openAs(browser, "admin", "/center/published");
    await page.route("**/v1/center/extensions", (r) => r.fulfill({ status: 500, contentType: "application/json", body: JSON.stringify({ code: "internal", message: "boom at pkg.fn /v1/center" }) }));
    await page.goto(srv.url + "/center/published");
    await expect(page.getByTestId("load-error")).toContainText("Nebula had a problem answering");
    await expect(page.getByTestId("load-error")).not.toContainText("/v1/");
    await page.unroute("**/v1/center/extensions");
    await page.getByTestId("retry").click();
    await expect(page.getByTestId("ext")).toHaveCount(1);
    await context.close();
  });

  // X25.p21-6: an administrator who submitted a version cannot approve it; the button says so before the click
  test("X25.p21-6: Approve is off for the administrator's own submission, with the reason beside it", async ({ browser }, testInfo) => {
    const bossKey = keygen("boss");
    const own = pack("1.0.0", ["help:viewer"], bossKey, "-boss", { id: "boss.tool", publisher: "boss", name: "Boss Tool" });
    const adm = await openAs(browser, "admin", "/center");
    await adm.page.getByTestId("invite-open").click();
    await adm.page.getByTestId("invite-create").click();
    const code = (await adm.page.getByTestId("invite-code").textContent()).trim();
    await adm.page.getByTestId("invite-done").click();
    await fill(adm.page, "join-invite", code); await fill(adm.page, "join-id", "boss"); await fill(adm.page, "join-name", "Boss Tools"); await fill(adm.page, "join-contact", "boss@acme.example");
    await fill(adm.page, "join-key", readFileSync(bossKey.pub, "utf8"));
    await adm.page.getByTestId("join-go").click();
    await expect(adm.page.getByTestId("my-account")).toContainText("Waiting for verification");
    await adm.page.getByTestId("claim-go").click();
    await expect(adm.page.getByTestId("my-ns-row")).toContainText("waiting for verification");
    await adm.page.reload(); await adm.page.waitForSelector("html[data-ready]"); // the publisher table reads the new publisher
    await adm.page.getByTestId("verify-boss").click(); await reasonDialog(adm.page, "status", "The administrator is the publisher");
    await adm.page.getByTestId("verify-ns-boss.").click(); await reasonDialog(adm.page, "ns", "Owner is the administrator");
    await expect(adm.page.locator('[data-testid=ns-row][data-prefix="boss."]')).toContainText("verified");
    await tab(adm.page, "Submit");
    await adm.page.getByTestId("pkg-file").setInputFiles(own.pkg);
    await adm.page.getByTestId("sig-file").setInputFiles(own.sig);
    await expect(async () => { await adm.page.getByTestId("submit-go").click(); await expect(adm.page.getByTestId("gate-result")).toContainText("boss.tool@1.0.0", { timeout: 3000 }); }).toPass({ timeout: 20000 });
    await tab(adm.page, "Review");
    await adm.page.locator("[data-testid=queue-row]", { hasText: "boss.tool" }).getByRole("button", { name: /^Review/ }).click();
    await expect(adm.page.getByTestId("approve")).toBeDisabled();
    await expect(adm.page.getByTestId("own-submission")).toContainText("another administrator has to approve it");
    await expect(adm.page.getByTestId("reject")).toBeEnabled();
    await shot(adm.page, testInfo, "p21-6-approve-own.png");
    await checkA11y(adm.page, testInfo);
    await adm.context.close();
  });
});
