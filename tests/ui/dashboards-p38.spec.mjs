// X25.p38-1: a multi-value variable that declares its options is a checkbox group (a search box when there are many, the chosen values shown), not a comma text box.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /Failed to load resource/] } });

test("a multi-value variable with options is a checkbox picker, with a search box when there are many options", async ({ browser }, info) => {
  const srv = await startServer({ extensions: ["dashboards"] });
  try {
    const { token } = await httpLogin(srv.url, "admin", "acme");
    await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
    await installCoreExtensions(srv.url, token);
    const call = async (method, path, body) => {
      const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
      if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${await r.text()}`);
      const t = await r.text(); return t ? JSON.parse(t) : null;
    };
    const ds = (await call("POST", "/v1/datasources", { name: "alpha", type: "static", config: { frames: [{ name: "a", meta: { shape: "table" }, fields: [{ name: "v", type: "string" }], values: [["x"]] }] } })).id;
    const regions = ["eu-west", "eu-east", "eu-north", "us-west", "us-east", "us-south", "ap-south", "ap-north", "sa-east", "af-south", "me-west"];
    await call("PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:pick", { value: { id: "pick", name: "Pickers", timeRange: { from: "now-1h", to: "now" }, updatedAt: "2026-01-01T00:00:00Z", requires: [{ id: "nebula.viz.table" }], schemaVersion: 2,
      variables: [{ name: "env", kind: "custom", multi: true, options: ["prod", "stage", "dev"], default: "prod" }, { name: "region", kind: "custom", multi: true, options: regions, default: "eu-west" }],
      panels: [{ id: "p", title: "T", viz: { type: "nebula.viz.table", options: {} }, queries: [{ ref: "A", datasourceId: ds, query: { mode: "frames" } }], x: 0, y: 0, w: 6, h: 4 }] } });
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/dashboards/pick");
    const env = page.getByTestId("var-env");
    await expect(env).toBeVisible();
    await expect(env.getByRole("checkbox")).toHaveCount(3);
    await expect(env.getByRole("checkbox", { name: "prod" })).toBeChecked();
    await expect(page.locator("input[placeholder='a,b,c']")).toHaveCount(0);
    await expect(page.getByTestId("var-env-chosen")).toHaveText("1 chosen: prod");
    await env.getByRole("checkbox", { name: "stage" }).check();
    await expect(page.getByTestId("var-env-chosen")).toHaveText("2 chosen: prod, stage");
    await expect(page).toHaveURL(/var-env=prod(%2C|,)stage/);
    await env.getByRole("checkbox", { name: "prod" }).uncheck();
    await expect(page.getByTestId("var-env-chosen")).toHaveText("1 chosen: stage");
    // few options: no search box; many options: one, and what is chosen stays listed while the list is filtered
    await expect(env.getByRole("searchbox")).toHaveCount(0);
    const region = page.getByTestId("var-region");
    await expect(region.getByRole("searchbox", { name: "Find in region" })).toBeVisible();
    await expect(region.getByRole("checkbox")).toHaveCount(regions.length);
    await region.getByRole("searchbox").fill("us-");
    await expect(region.getByRole("checkbox")).toHaveCount(4); // the three us- regions and the chosen eu-west
    await region.getByRole("checkbox", { name: "us-east" }).check();
    await expect(page.getByTestId("var-region-chosen")).toHaveText("2 chosen: eu-west, us-east");
    await region.getByRole("searchbox").fill("zzz");
    await expect(region.getByRole("checkbox")).toHaveCount(2); // nothing matches, the two chosen stay in sight
    // X25.p39-5: with the tall pickers in the bar, the time range and the other controls start at the top of the row, not in the middle of the picker's height
    const top = async (l) => (await l.first().boundingBox()).y;
    const range = page.locator(".nbd-group", { has: page.getByRole("button", { name: "1h" }) }).first();
    const tall = page.locator(".nbd-group", { has: page.getByTestId("var-region") }).first();
    expect(Math.abs((await top(range)) - (await top(tall))), "the time range starts where the tall picker starts").toBeLessThanOrEqual(3);
    await checkA11y(page, info);
    await context.close();
  } finally { await srv.stop(); }
});
