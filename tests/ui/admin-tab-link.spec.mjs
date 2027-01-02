// X25.p29-2: /admin/extensions?tab=<tab> opens that tab (a notice for a blocked version links to Revocations); an unknown name opens the first tab.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer } from "../harness/server.mjs";
import { openOn } from "../harness/agent.mjs";

let srv;
test.beforeAll(async () => { srv = await startServer({ extensions: [] }); });
test.afterAll(async () => { await srv?.stop(); });

const selected = (page) => page.locator('[role="tab"][aria-selected="true"]').first();

for (const [q, want] of [["revocations", "Revocations"], ["store", "Store"], ["audit", "Audit log"], ["nope", "Installed"], ["", "Installed"]]) {
  test(`?tab=${q || "(none)"} opens ${want}`, async ({ browser }) => {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/admin/extensions" + (q ? "?tab=" + q : ""));
    await expect(selected(page)).toHaveText(want);
    await context.close();
  });
}

// X25.p52-1: the address follows the tab and the Installed filter, so a reload or a shared link lands where the person was.
test("choosing a tab updates the address, and a reload stays on it", async ({ browser }) => {
  const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/admin/extensions?tab=revocations");
  await page.getByRole("tab", { name: "Store" }).click();
  await expect.poll(() => new URL(page.url()).searchParams.get("tab")).toBe("store");
  // the shell must not read the rewritten address as another page: a later route() call (a popstate here) keeps the mounted view, so what was typed stays
  await page.getByRole("searchbox", { name: "Search the store" }).fill("zzz");
  await page.evaluate(() => dispatchEvent(new PopStateEvent("popstate")));
  await page.waitForTimeout(500);
  await expect(page.getByRole("searchbox", { name: "Search the store" })).toHaveValue("zzz");
  await page.reload();
  await expect(selected(page)).toHaveText("Store");
  await context.close();
});

test("a filter in the address is kept on Installed across a reload (the list itself is covered in tests/views/admin.spec.tsx)", async ({ browser }) => {
  const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/admin/extensions?tab=installed&filter=nebula.search");
  await expect(selected(page)).toHaveText("Installed");
  await page.reload();
  await expect(selected(page)).toHaveText("Installed");
  expect(new URL(page.url()).searchParams.get("filter")).toBe("nebula.search");
  await context.close();
});
