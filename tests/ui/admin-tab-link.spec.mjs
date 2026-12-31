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
