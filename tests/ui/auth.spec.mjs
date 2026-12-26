// Login per role and per tenant through the harness fixtures (test login endpoint, storageState reuse).
import { test, expect } from "../harness/fixtures.mjs";

const bootOf = async (page) => (await page.context().request.get("/v1/boot", { headers: await bearer(page) })).json();
async function bearer(page) {
  const t = await page.evaluate(() => sessionStorage.getItem("nebula.token")).catch(() => null);
  return t ? { Authorization: "Bearer " + t } : {};
}

for (const role of ["admin", "editor", "viewer"]) {
  test(`starts logged in as ${role} @remote`, async ({ asRole }) => {
    const page = await asRole(role, "acme");
    await page.goto("/");
    await page.waitForSelector("html[data-ready]");
    const boot = await bootOf(page);
    expect(boot.user.roles).toContain(role);
    expect(boot.tenant.id).toBe("acme");
  });
}

test("tenants are separate: the same role in two tenants sees two tenants", async ({ asRole }) => {
  const a = await asRole("admin", "acme");
  const g = await asRole("admin", "globex");
  await a.goto("/");
  await g.goto("/");
  expect((await bootOf(a)).tenant.id).toBe("acme");
  expect((await bootOf(g)).tenant.id).toBe("globex");
});

test("roles map to scopes: the viewer reads but cannot write; the admin can", async ({ apiAs }) => {
  const viewer = await apiAs("viewer");
  const admin = await apiAs("admin");
  expect((await viewer.get("/v1/extensions")).status()).toBe(200);
  const body = { id: "nebula.hello", allowUnsigned: true };
  const headers = { "Idempotency-Key": "viewer-write-1" };
  expect((await viewer.post("/v1/extensions", { data: body, headers })).status()).toBe(403);
  // the admin reaches the operation (409/422 mean it is already installed; what matters is it is not refused)
  expect([201, 409, 422]).toContain((await admin.post("/v1/extensions", { data: body, headers: { "Idempotency-Key": "admin-write-1" } })).status());
});

test("without credentials the API refuses", async ({ playwright, baseURL }) => {
  const anon = await playwright.request.newContext({ baseURL });
  expect((await anon.get("/v1/extensions")).status()).toBe(401);
  const bad = await playwright.request.newContext({ baseURL, extraHTTPHeaders: { Authorization: "Bearer not-a-token" } });
  expect((await bad.get("/v1/extensions")).status()).toBe(401);
});
