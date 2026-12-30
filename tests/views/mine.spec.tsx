import { test } from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../../shell/views/api";
import { MyExtensions } from "../../shell/views/mine";
import { byText, fakeApi, fire, mountShadow, settle } from "./harness";

const e = (o: object) => ({ id: "a.b", name: "Alpha", version: "1.0.0", state: "approved", policy: "opt-in", verified: true, ...o });

test("lists only approved extensions, toggles via PUT and offers a reload", async () => {
  const api = fakeApi({
    "GET /v1/extensions": { items: [e({}), e({ id: "x.blocked", name: "Hidden", policy: "blocked" }), e({ id: "r.req", name: "Req", policy: "required", state: "enabled" })] },
    "PUT /v1/me/extensions/a.b": e({ state: "enabled" }),
  });
  let reloaded = 0;
  const m = await mountShadow(<MyExtensions api={api} isAdmin={false} reload={() => reloaded++} />);
  assert.doesNotMatch(m.text(), /Hidden/);
  const sw = m.q<HTMLInputElement>('input[role="switch"]');
  assert.equal(sw.checked, false);
  assert.match(sw.closest("label")!.textContent!, /Alpha/, "the switch has an accessible name that includes the extension");
  const req = m.qa<HTMLInputElement>('input[role="switch"]').find((s) => s.closest("label")!.textContent!.includes("Req"))!;
  assert.equal(req.disabled, true, "required extensions cannot be switched off");
  sw.checked = true; await fire(sw, "change"); await settle();
  assert.deepEqual(api.calls.find((c) => c.method === "PUT")!.body, { enabled: true });
  assert.match(m.text(), /apply after the page reloads/);
  await fire(byText(m, "button", "Reload now")!, "click");
  assert.equal(reloaded, 1);
  m.unmount();
});

test("a failed toggle reports the reason and leaves the list intact", async () => {
  const api = fakeApi({ "GET /v1/extensions": { items: [e({})] }, "PUT /v1/me/extensions/a.b": () => { throw new ApiError(403, "not_approved", "x is not approved", "Ask an admin."); } });
  const m = await mountShadow(<MyExtensions api={api} isAdmin={false} reload={() => {}} />);
  const sw = m.q<HTMLInputElement>('input[role="switch"]');
  sw.checked = true; await fire(sw, "change"); await settle();
  assert.match(m.q('[role="alert"]').textContent!, /Could not change Alpha/);
  assert.equal(m.qa('input[role="switch"]').length, 1);
  m.unmount();
});

test("empty state differs for admins and users", async () => {
  const api = fakeApi({ "GET /v1/extensions": { items: [] } });
  const u = await mountShadow(<MyExtensions api={api} isAdmin={false} reload={() => {}} />);
  assert.match(u.text(), /Ask an administrator/);
  u.unmount();
  const a = await mountShadow(<MyExtensions api={api} isAdmin={true} reload={() => {}} />);
  assert.match(a.text(), /Install and approve some/);
  a.unmount();
});

test("R139-01: a rate refusal while loading shows Try again that counts down, with the sentence once", async () => {
  const api = fakeApi({ "GET /v1/extensions": () => { throw new ApiError(429, "rate_limited", "Too many requests.", undefined, 5); } });
  const m = await mountShadow(<MyExtensions api={api} isAdmin={false} reload={() => {}} />);
  await settle();
  assert.equal(m.text().split("Too many requests.").length, 2, "the sentence once");
  const retry = m.q<HTMLButtonElement>('[data-testid="retry"]');
  assert.equal(retry.disabled, true, "Try again waits");
  assert.match(m.text(), /Try again in [1-5]s/);
});
