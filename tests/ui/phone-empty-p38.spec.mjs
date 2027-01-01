// X25.p38-4: at 390 px the top bar title is hidden (X25.p37-1), so a page with no data source must name itself: Explorer and Traces show their name as the page heading
// above the empty state.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test("at 390 px Explorer and Traces with no data source name the page as a heading", async ({ browser }, info) => {
  const srv = await startServer({ extensions: ["explorer", "trace"] });
  try {
    const { token } = await httpLogin(srv.url, "admin", "acme");
    await installExtension(srv.url, token, "nebula.explorer", ["datasource:*", "kv", "agent:contribute"]);
    await installExtension(srv.url, token, "nebula.trace", ["datasource:*", "kv", "agent:contribute", "journey:emit"]);
    await installCoreExtensions(srv.url, token);
    for (const [path, name] of [["/explorer", "Explorer"], ["/traces", "Traces"]]) {
      const { page, context } = await openOn(browser, srv.url, "admin", "acme", path);
      await page.setViewportSize({ width: 390, height: 800 });
      const h = page.getByRole("heading", { level: 1, name });
      await expect(h).toBeVisible();
      await expect(page.getByTestId("empty-page-title")).toHaveText(name);
      expect(await page.locator(".nb-crumbs").evaluate((e) => e.getBoundingClientRect().width)).toBeLessThanOrEqual(1); // the bar does not say it
      await checkA11y(page, info);
      await context.close();
    }
  } finally { await srv.stop(); }
});
