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
  assert.match(m.text(), /Available in [1-5]s/);
  // R140-01: the accessible name and the alert's own text do not change while the countdown runs (a role=alert region would be read again every second)
  const alertText = () => [...m.q('[role="alert"]').childNodes].filter((c) => !(c as Element).querySelector?.('[aria-hidden="true"]') && (c as Element).getAttribute?.("aria-hidden") !== "true").map((c) => c.textContent).join("|");
  const name = () => retry.getAttribute("aria-label"), before = [alertText(), name(), retry.textContent];
  await new Promise((r) => setTimeout(r, 1150)); await settle();
  assert.match(m.text(), /Available in [1-4]s/, "the visible note counts");
  assert.deepEqual([alertText(), name(), retry.textContent], before, "static text, name and label while counting");
  assert.equal(retry.textContent, "Try again");
});

test("R140-02: a Retry-After on a 503 or 404 does not turn Try again off; only a 429 does", async () => {
  for (const status of [503, 404]) {
    const api = fakeApi({ "GET /v1/extensions": () => { throw new ApiError(status, "x", "Not now.", undefined, 0); } });
    const m = await mountShadow(<MyExtensions api={api} isAdmin={false} reload={() => {}} />);
    await settle();
    assert.equal(m.q<HTMLButtonElement>('[data-testid="retry"]').disabled, false, String(status));
    assert.doesNotMatch(m.text(), /Available in/);
  }
});

// X25.p34-3: Your settings sit below all the cards, so a link at the top jumps to them.
test("X25.p34-3: a link at the top leads to Your settings, and the section heading can take focus", async () => {
  const api = fakeApi({ "GET /v1/extensions": { items: [e({})] }, "GET /v1/ext-settings/a.b": { extId: "a.b", schema: [], values: {}, set: [], stale: [] } });
  const m = await mountShadow(<MyExtensions api={api} isAdmin={false} reload={() => undefined} />);
  await settle();
  const link = m.q<HTMLAnchorElement>('[data-testid="mine-settings-link"]');
  assert.match(link.textContent!, /your settings/i);
  assert.equal(m.q("#mine-settings-h").getAttribute("tabindex"), "-1");
  const before = m.q("main, .nbv")!.innerHTML.indexOf("mine-settings-link"), after = m.q(".nbv")!.innerHTML.indexOf("nbv-ext-grid");
  assert.ok(before >= 0 && before < after, "the link comes before the cards");
  m.unmount();
});
