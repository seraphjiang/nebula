// Full OIDC login in a real browser against the mock identity provider (core/server/auth/oidctest, no real IdP):
// /auth/oidc/login -> issuer (auto approves) -> /auth/oidc/callback -> session cookie -> the shell boots as that user.
// The server runs WITHOUT test mode here, so this is the production login path.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, startOidcMock } from "../harness/server.mjs";

test.skip(!!process.env.BASE_URL, "starts its own servers; not meaningful for a remote target");

test.describe.configure({ mode: "serial" }); // one provider and one server for the file

let idp, srv;
test.beforeAll(async () => {
  idp = await startOidcMock();
  srv = await startServer({
    testMode: false,
    args: ({ origin }) => ["--auth", "--auth-insecure-cookies", "--auth-tenant", "idp-tenant", "--oidc-issuer", idp.issuer, "--oidc-client-id", idp.clientId,
      "--oidc-client-secret-file", idp.secretFile, "--oidc-redirect-url", origin + "/auth/oidc/callback", "--oidc-default-role", "viewer"],
  });
});
test.afterAll(async () => { await srv?.stop(); await idp?.stop(); });

test("signs in through the identity provider and lands in the shell as that user", async ({ browser }) => {
  await idp.setUser({ sub: "idp-alice", email: "alice@idp.test", email_verified: true });
  const context = await browser.newContext({ baseURL: srv.url });
  const page = await context.newPage();
  await page.goto("/auth/oidc/login?return_to=/");
  await page.waitForSelector("html[data-ready]");
  expect(new URL(page.url()).origin).toBe(new URL(srv.url).origin); // came back from the issuer
  const boot = await (await context.request.get("/v1/boot")).json();
  expect(boot.tenant.id).toBe("idp-tenant");
  expect(boot.user.roles).toEqual(["viewer"]); // the configured default role for new OIDC users
  await context.close();
});

test("a different identity from the provider is a different user", async ({ browser }) => {
  const ids = [];
  for (const sub of ["idp-bob", "idp-carol"]) {
    await idp.setUser({ sub, email: sub + "@idp.test", email_verified: true });
    const context = await browser.newContext({ baseURL: srv.url });
    const page = await context.newPage();
    await page.goto("/auth/oidc/login?return_to=/");
    await page.waitForSelector("html[data-ready]");
    ids.push((await (await context.request.get("/v1/boot")).json()).user.id);
    await context.close();
  }
  expect(ids[0]).not.toBe(ids[1]);
});

test.describe("a misbehaving provider is refused", () => {
  test.use({ allowedErrors: [/\b(401|403|400|5\d\d)\b/] });
  test("expired id_token: no session, the shell cannot boot", async ({ browser }) => {
    await idp.setUser({ sub: "idp-eve", email: "eve@idp.test", email_verified: true });
    await idp.behave({ Expired: true });
    try {
      const context = await browser.newContext({ baseURL: srv.url });
      const page = await context.newPage();
      const res = await page.goto("/auth/oidc/login?return_to=/");
      expect(res.status()).toBeGreaterThanOrEqual(400);
      expect((await context.request.get("/v1/boot")).status()).toBe(401);
      await context.close();
    } finally {
      await idp.behave({});
    }
  });
});
