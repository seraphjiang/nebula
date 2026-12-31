import { test } from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../../shell/views/api";
import { LoginApp, oidcUrl, signInError, validateSetup } from "../../shell/views/login";
import { byText, click, fakeApi, field, mountShadow, settle, submit, type } from "./harness";

test("validateSetup mirrors the server's password rule and requires a match", () => {
  assert.deepEqual(Object.keys(validateSetup({ token: "", username: "", password: "x", confirm: "y" })).sort(), ["confirm", "password", "token", "username"]);
  assert.deepEqual(validateSetup({ token: "t", username: "u", password: "long enough pass", confirm: "long enough pass" }), {});
});

test("oidcUrl keeps the base path and refuses open redirects", () => {
  assert.equal(oidcUrl("/b", "/b/admin?x=1"), "/b/auth/oidc/login?return_to=%2Fb%2Fadmin%3Fx%3D1");
  assert.equal(oidcUrl("/b", "//evil.example"), "/b/auth/oidc/login?return_to=%2Fb%2F");
});

test("first run shows setup, labelled fields, explains problems, then creates the admin and signs in", async () => {
  let done = 0;
  const api = fakeApi({ "GET /auth/status": { setupRequired: true, localLogin: true, oidc: false }, "POST /auth/setup": { id: "u1" }, "POST /auth/login": { ok: 1 } });
  const m = await mountShadow(<LoginApp api={api} base="" expired={false} done={() => done++} />);
  assert.match(m.q("h1").textContent!, /Set up Nebula/);
  for (const l of ["Setup token", "Username", "Password", "Confirm password"]) assert.ok(field(m, l), l + " is labelled");
  await type(field(m, "Setup token"), "tok");
  await type(field(m, "Username"), "root");
  await type(field(m, "Password"), "short");
  await type(field(m, "Confirm password"), "other");
  await submit(m.q("form"));
  assert.match(m.text(), /at least 12 characters/);
  assert.match(m.text(), /do not match/);
  assert.equal(api.calls.filter((c) => c.method === "POST").length, 0, "nothing is sent while invalid");
  assert.equal(field(m, "Password").getAttribute("aria-invalid"), "true");
  await type(field(m, "Password"), "long enough passphrase");
  await type(field(m, "Confirm password"), "long enough passphrase");
  await submit(m.q("form"));
  assert.deepEqual(api.calls.filter((c) => c.method === "POST").map((c) => c.path), ["/auth/setup", "/auth/login"]);
  assert.deepEqual(api.calls.find((c) => c.path === "/auth/setup")!.body, { token: "tok", username: "root", password: "long enough passphrase" });
  assert.equal(done, 1);
  m.unmount();
});

test("a wrong setup token is reported and nothing is signed in", async () => {
  const api = fakeApi({ "GET /auth/status": { setupRequired: true, localLogin: true, oidc: false },
    "POST /auth/setup": () => { throw new ApiError(403, "bad_setup_token", "the setup token is wrong", "Use the token printed on the server's stdout."); } });
  let done = 0;
  const m = await mountShadow(<LoginApp api={api} base="" expired={false} done={() => done++} />);
  await type(field(m, "Setup token"), "nope"); await type(field(m, "Username"), "root");
  await type(field(m, "Password"), "long enough passphrase"); await type(field(m, "Confirm password"), "long enough passphrase");
  await submit(m.q("form"));
  assert.match(m.q('[role="alert"]').textContent!, /setup token is wrong/);
  assert.equal(done, 0);
  m.unmount();
});

test("sign-in shows the expiry notice, reports bad credentials and offers SSO only when configured", async () => {
  const bad = fakeApi({ "GET /auth/status": { setupRequired: false, localLogin: true, oidc: true },
    "POST /auth/login": () => { throw new ApiError(401, "invalid_credentials", "invalid username or password"); } });
  let done = 0;
  const m = await mountShadow(<LoginApp api={bad} base="/nebula" expired={true} done={() => done++} />);
  assert.match(m.q('[role="status"]').textContent!, /session expired/);
  assert.match(m.q("h1").textContent!, /Sign in/);
  const sso = byText(m, "a", /single sign-on/)!;
  assert.match(sso.getAttribute("href")!, /^\/nebula\/auth\/oidc\/login\?return_to=/);
  await submit(m.q("form"));
  assert.match(m.text(), /Enter your username\./); assert.match(m.text(), /Enter your password\./); // field level errors, one per empty field
  await type(field(m, "Username"), "alice"); await type(field(m, "Password"), "pw");
  await submit(m.q("form"));
  assert.match(m.q('[role="alert"]').textContent!, /invalid username or password\./i);
  assert.equal(done, 0);
  m.unmount();

  const plain = fakeApi({ "GET /auth/status": { setupRequired: false, localLogin: true, oidc: false } });
  const m2 = await mountShadow(<LoginApp api={plain} base="" expired={false} done={() => {}} />);
  assert.equal(byText(m2, "a", /single sign-on/), undefined, "no SSO button without OIDC");
  assert.equal(m2.qa('[role="status"]').length, 0, "no expiry notice on a fresh visit");
  m2.unmount();
});

test("when auth endpoints are missing the page explains instead of crashing", async () => {
  const m = await mountShadow(<LoginApp api={fakeApi({})} base="" expired={false} done={() => {}} />);
  await settle();
  assert.match(m.q('[role="alert"]').textContent!, /Sign-in is not available on this server. Contact your administrator/);
  await click(m.q("h1"));
  m.unmount();
});

test("X25.p23-6: a locked sign-in says the time once and names the real username only when the form has one", () => {
  const locked = new ApiError(429, "locked", "too many failed logins", "The lock lasts 15 minutes. If you cannot wait, ask an administrator ... nebula auth unlock <username> ...", 60, 900);
  const t = signInError(locked, "una");
  assert.equal(t.match(/15 minutes/g)?.length, 1, "the time is said once");
  assert.match(t, /^Too many wrong passwords in a row\. Try again in 15 minutes\. If you cannot wait, ask an administrator to unlock the account\./);
  assert.match(t, /"nebula auth unlock una"/);
  assert.doesNotMatch(signInError(locked, ""), /nebula auth unlock|<username>/);
  assert.doesNotMatch(signInError(locked, "a b; rm"), /nebula auth unlock/, "an odd name is not echoed into a command");
});
