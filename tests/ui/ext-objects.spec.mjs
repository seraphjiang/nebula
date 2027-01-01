// G10.3b: export and import of the objects of a kind in the Settings hub, a tab for administrators (tests/e2e/fixtures/objects-demo declares one kind). Paged export into one file,
// import by file with a dry run first (problem list, Import waits for a clean check), a later page that fails (said plainly), the workspace scope for
// administrators (the server lets only an administrator session reach an extension's objects), axe in light and dark, 390px.
import { join } from "node:path";
import { readFile } from "node:fs/promises";
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { root } from "../harness/env.mjs";
import { checkA11y } from "../harness/a11y.mjs";

const EXT = "acme.objects-demo", KIND = "acme.objects-demo.note";
let srv;
test.beforeAll(async () => {
  srv = await startServer({ extensions: [], fixtures: [join(root, "tests/e2e/fixtures/objects-demo")] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  await installExtension(srv.url, token, EXT, ["kv"]);
});
test.afterAll(async () => { await srv?.stop(); });
test.use({ allowedErrors: [/409/, /import_stopped/i, /422/] });

const bundle = (items) => ({ format: "nebula.objects/1", kind: { id: KIND, version: 1 }, items });
const notes = (n, prefix) => Array.from({ length: n }, (_, i) => ({ id: `${prefix}-${i}`, value: { name: `Note ${i}` } }));
const seed = async (role, scope, items) => {
  const { token } = await httpLogin(srv.url, role, "acme");
  for (let i = 0; i < items.length; i += 500) {
    const r = await fetch(`${srv.url}/v1/ext-objects/${KIND}/import`, { method: "POST", headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: JSON.stringify({ bundle: bundle(items.slice(i, i + 500)), scope }) });
    if (r.status !== 200) throw new Error(`seed: ${r.status} ${await r.text()}`);
  }
};
const open = async (browser, role) => {
  const o = await openOn(browser, srv.url, role, "acme", "/settings?tab=objects");
  await expect(o.page.getByTestId("objects-transfer")).toBeVisible();
  return o;
};
const file = (items, name = "in.json") => ({ name, mimeType: "application/json", buffer: Buffer.from(JSON.stringify(bundle(items))) });
const noSideways = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true);

test("the page names the kind in plain words, never an id", async ({ browser }) => {
  const { page, context } = await open(browser, "admin");
  await expect(page.getByTestId("objects-kind")).toContainText("Saved notes");
  await expect(page.getByTestId("objects-transfer")).not.toContainText(KIND);
  await context.close();
});

test("X25.p36-1/3: the intro is said once, and the file chooser is the kit button with the file's name beside it", async ({ browser }) => {
  const { page, context } = await open(browser, "admin");
  await expect(page.getByText("bring a file back in")).toHaveCount(1); // the tab's hint; the page does not say it again
  const choose = page.getByTestId("objects-choose");
  await expect(choose).toBeVisible();
  await expect(choose).toHaveClass(/nb-btn/);
  expect(await page.getByTestId("objects-file").evaluate((e) => getComputedStyle(e).opacity)).toBe("0"); // the browser's grey control is not drawn
  await expect(page.getByTestId("objects-file-name")).toHaveText("No file chosen");
  await page.getByTestId("objects-file").setInputFiles(file(notes(1, "name")));
  await expect(page.getByTestId("objects-file-name")).toHaveText("in.json");
  await context.close();
});

test("export walks every page into one file", async ({ browser }) => {
  await seed("admin", "user", notes(520, "seed"));
  const { page, context } = await open(browser, "admin");
  const asked = [];
  page.on("request", (r) => { if (r.url().includes("/export")) asked.push(r.url()); });
  const [dl] = await Promise.all([page.waitForEvent("download"), page.getByTestId("objects-export").click()]);
  const path = await dl.path();
  const txt = await readFile(path, "utf8");
  expect(txt, "compact, so a full export stays inside what the page imports back").not.toContain("\n  ");
  const b = JSON.parse(txt);
  expect(b.format).toBe("nebula.objects/1"); expect(b.kind.id).toBe(KIND); expect(b.items.length).toBe(520);
  expect(asked.length).toBe(2);
  await expect(page.getByTestId("objects-note")).toContainText("Exported 520 items");
  await context.close();
});

test("import by file: the check lists problems and Import waits for a clean check, then the objects are there", async ({ browser }) => {
  const { page, context } = await open(browser, "admin");
  const good = notes(3, "imp");
  await page.getByTestId("objects-file").setInputFiles(file([...good, { id: "imp-long", value: { name: "x".repeat(60) } }]));
  await expect(page.getByTestId("objects-import")).toBeDisabled();
  await page.getByTestId("objects-check").click();
  await expect(page.getByTestId("objects-report")).toContainText("The file has problems");
  await expect(page.getByTestId("objects-problems")).toContainText("imp-long");
  await expect(page.getByTestId("objects-import")).toBeDisabled();
  await page.getByTestId("objects-file").setInputFiles(file(good));
  await expect(page.getByTestId("objects-report")).toHaveCount(0); // a new file needs a new check
  await expect(page.getByTestId("objects-import")).toBeDisabled();
  await page.getByTestId("objects-check").click();
  await expect(page.getByTestId("objects-report")).toContainText("The file is fine");
  await page.getByTestId("objects-import").click();
  await expect(page.getByTestId("objects-note")).toContainText("3 objects added");
  // X25.p36-4: the file is done with: no stale hint, nothing left loaded
  await expect(page.getByTestId("objects-file-info")).toHaveCount(0);
  await expect(page.getByText("Check the file first")).toHaveCount(0);
  await expect(page.getByTestId("objects-file-name")).toHaveText("No file chosen");
  // again: the same objects are left as they were
  await page.getByTestId("objects-file").setInputFiles(file(good));
  await page.getByTestId("objects-check").click();
  await expect(page.getByTestId("objects-report")).toContainText("3 left as they are");
  await context.close();
});

test("a file of the wrong kind or not an export is refused in plain words", async ({ browser }) => {
  const { page, context } = await open(browser, "admin");
  await page.getByTestId("objects-file").setInputFiles({ name: "x.json", mimeType: "application/json", buffer: Buffer.from("nope") });
  await expect(page.getByTestId("objects-file-error")).toContainText("not valid JSON");
  await page.getByTestId("objects-file").setInputFiles({ name: "y.json", mimeType: "application/json", buffer: Buffer.from(JSON.stringify({ format: "nebula.objects/1", kind: { id: "acme.x.y", version: 1 }, items: [] })) });
  await expect(page.getByTestId("objects-file-error")).toContainText("different kind");
  await context.close();
});

test("a later page that fails is said plainly: earlier pages stay, later ones were not imported", async ({ browser }) => {
  const { page, context } = await open(browser, "admin");
  let real = 0;
  await page.route("**/v1/ext-objects/*/import", async (route) => {
    const u = new URL(route.request().url());
    if (u.searchParams.get("dryRun") === "true" || ++real < 2) return route.continue();
    await route.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ error: { code: "import_stopped", message: "Another change got in the way.", hint: "Try again." } }) });
  });
  await page.getByTestId("objects-file").setInputFiles(file(notes(520, "pg")));
  await expect(page.getByTestId("objects-file-info")).toContainText("sent in 2 pages");
  await expect(page.getByTestId("objects-file-info")).toContainText("If a later page fails, the pages before it stay imported");
  await page.getByTestId("objects-check").click();
  await expect(page.getByTestId("objects-report")).toContainText("The file is fine");
  await page.getByTestId("objects-import").click();
  const t = page.getByTestId("objects-note");
  await expect(t).toContainText("Stopped at page 2 of 2");
  await expect(t).toContainText("Pages 1 to 1 were imported and stay in place");
  await expect(t).toContainText("Run the import again");
  await context.close();
});

test("the workspace scope exports and imports what everyone shares", async ({ browser }) => {
  const { page, context } = await open(browser, "admin");
  await page.getByTestId("objects-scope").selectOption("tenant");
  await page.getByTestId("objects-file").setInputFiles(file(notes(2, "ws")));
  await page.getByTestId("objects-check").click();
  await page.getByTestId("objects-import").click();
  await expect(page.getByTestId("objects-note")).toContainText("2 objects added");
  const [dl] = await Promise.all([page.waitForEvent("download"), page.getByTestId("objects-export").click()]);
  const b = JSON.parse(await readFile(await dl.path(), "utf8"));
  expect(b.items.map((i) => i.id).sort()).toEqual(["ws-0", "ws-1"]);
  await context.close();
});

for (const scheme of ["light", "dark"]) {
  test(`no accessibility violations and a 390px layout, ${scheme}`, async ({ browser }, testInfo) => {
    const { page, context } = await open(browser, "admin");
    await page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
    await page.setViewportSize({ width: 390, height: 900 });
    await page.getByTestId("objects-file").setInputFiles(file([...notes(2, "a11y"), { id: "a11y-long", value: { name: "x".repeat(60) } }]));
    await page.getByTestId("objects-check").click();
    await expect(page.getByTestId("objects-problems")).toBeVisible();
    await noSideways(page);
    await checkA11y(page, testInfo);
    await page.getByTestId("objects-transfer").screenshot({ path: testInfo.outputPath(`objects-390-${scheme}.png`) });
    await context.close();
  });
}
