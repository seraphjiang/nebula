// X25.p63a: the notices page and the Home list for an administrator.
import { test } from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../../shell/views/api";
import { Notices, UnreadNotices, ownPath } from "../../shell/views/notices";
import { ago, brokenText } from "../../shell/views/audit";
import { click, fakeApi, mountShadow, settle } from "./harness";

const now = new Date().toISOString();
const n = (id: string, over: Record<string, unknown> = {}) => ({ id, kind: "audit.chain_broken", title: "The audit log does not check out", text: "A row of the audit log was changed after it was written.", link: "/settings", createdAt: now, read: false, resolved: false, ...over });

test("ago says minutes, hours and days in plain words", () => {
  const t = Date.parse("2026-12-30T12:00:00Z");
  assert.equal(ago("2026-12-30T11:59:40Z", t), "just now");
  assert.equal(ago("2026-12-30T11:55:00Z", t), "5 minutes ago");
  assert.equal(ago("2026-12-30T11:59:00Z", t), "1 minute ago");
  assert.equal(ago("2026-12-30T09:00:00Z", t), "3 hours ago");
  assert.equal(ago("2026-12-26T12:00:00Z", t), "4 days ago");
});
test("a link from the server is followed only when it is an own path", () => {
  assert.equal(ownPath("/settings"), "/settings");
  assert.equal(ownPath("//evil.example"), "/");
  assert.equal(ownPath("https://evil.example"), "/");
  assert.equal(ownPath("javascript:alert(1)"), "/");
});
test("the notices page lists notices, shows a resolved one quietly and marks one read", async () => {
  let unread = 2;
  const api = fakeApi({ "GET /v1/notices": () => ({ items: [n("ni_a"), n("ni_b", { kind: "store.source_unreachable", title: "A source cannot be reached", text: "The source Prod cannot be reached.", link: "/store", resolved: true, read: true })], unread }), "POST /v1/notices/ni_a/read": () => { unread = 1; return undefined; } });
  const go: string[] = [];
  const m = await mountShadow(<Notices api={api} navigate={(t) => go.push(t)} />);
  await settle();
  const rows = m.qa('[data-testid="notice"]');
  assert.equal(rows.length, 2);
  assert.match(rows[0]!.textContent!, /The audit log does not check out.*New/s);
  assert.match(rows[1]!.textContent!, /Resolved/);
  assert.equal(rows[1]!.dataset.resolved, "true");
  assert.doesNotMatch(m.q('[data-testid="notices-page"]').textContent!, /ni_|\/v1\//, "no id or API path in the text");
  assert.match(m.q('[data-testid="notices-count"]').textContent!, /2 unread/);
  await click(m.q('[data-testid="notice-read"]'));
  await settle();
  assert.equal(api.calls.some((c) => c.method === "POST" && c.path === "/v1/notices/ni_a/read"), true);
  assert.match(m.q('[data-testid="notices-count"]').textContent!, /1 unread/);
  await click(m.qa('[data-testid="notice-open"]')[1]!);
  assert.deepEqual(go, ["/admin/extensions?tab=store"], "a link stored before the fix still lands on the Store tab");
  m.unmount();
});
test("an empty inbox says so in plain words; a failure is a sentence with Try again", async () => {
  const e = await mountShadow(<Notices api={fakeApi({ "GET /v1/notices": { items: [], unread: 0 } })} navigate={() => {}} />);
  await settle();
  assert.match(e.text(), /No notices/);
  e.unmount();
  const f = await mountShadow(<Notices api={fakeApi({ "GET /v1/notices": () => { throw new ApiError(429, "rate_limited", "slow", undefined, 5); } })} navigate={() => {}} />);
  await settle();
  assert.match(f.q('[data-testid="notices-error"]').textContent!, /Too many requests/);
  assert.equal((f.q('[data-testid="notices-error"] button') as HTMLButtonElement).disabled, true);
  f.unmount();
});
test("Home lists only the open unread notices, and nothing when there are none", async () => {
  const m = await mountShadow(<UnreadNotices api={fakeApi({ "GET /v1/notices": { items: [n("ni_a"), n("ni_b", { read: true }), n("ni_c", { resolved: true })], unread: 2 } })} navigate={() => {}} />);
  await settle();
  assert.equal(m.qa('[data-testid="notice"]').length, 1);
  m.unmount();
  const none = await mountShadow(<UnreadNotices api={fakeApi({ "GET /v1/notices": { items: [n("ni_b", { read: true })], unread: 0 } })} navigate={() => {}} />);
  await settle();
  assert.equal(none.qa('[data-testid="home-notices"]').length, 0);
  none.unmount();
});

test("X25.p23-2: a broken chain reads as full sentences, with the stop whether or not the reason had one", () => {
  assert.equal(brokenText({ reason: "Row 4 was changed after it was written" }), "Row 4 was changed after it was written. Treat the log as altered and tell the person who runs this server.");
  assert.equal(brokenText({ reason: "A row was removed." }, "Treat the log as altered."), "A row was removed. Treat the log as altered.");
  assert.equal(brokenText({}), "The audit log chain does not check out. Treat the log as altered and tell the person who runs this server.");
});

test("X25.p24-4: See details on an audit notice goes to the Security row in Settings, other notices keep their own link", async () => {
  const go: string[] = [];
  const m = await mountShadow(<Notices api={fakeApi({ "GET /v1/notices": { items: [n("ni_a", { link: "/" }), n("ni_b", { kind: "store.source_unreachable", link: "/store" })], unread: 2 } })} navigate={(to) => go.push(to)} />);
  await settle();
  const links = m.qa<HTMLAnchorElement>('[data-testid="notice-open"]');
  assert.equal(links[0]!.getAttribute("href"), "/settings?tab=workspace");
  await click(links[0]!);
  await click(links[1]!);
  assert.deepEqual(go, ["/settings?tab=workspace", "/admin/extensions?tab=store"]);
  m.unmount();
});
test("X25.p24-6: a resolved notice drops the alarm wording and says when it was raised", async () => {
  const m = await mountShadow(<Notices api={fakeApi({ "GET /v1/notices": { items: [n("ni_a", { resolved: true, text: "Treat this as a security incident.", createdAt: new Date(Date.now() - 3 * 3600_000).toISOString() })], unread: 0 } })} navigate={() => {}} />);
  await settle();
  const t = m.q('[data-testid="notice"]').textContent!;
  assert.doesNotMatch(t, /security incident/i);
  assert.match(t, /Resolved/);
  assert.match(t, /Ended\. First raised 3 hours ago\./);
  m.unmount();
});

test("X25.p29-2: a blocked version lands on the Revocations tab, an unreachable source on the Store tab, whatever link an older row carries", async () => {
  const go: string[] = [];
  const items = [n("ni_v1", { kind: "store.version_blocked", link: "/admin/extensions?tab=revocations" }), n("ni_v2", { kind: "store.version_blocked", link: "/store" }), n("ni_v3", { kind: "store.version_blocked", link: "/admin/extensions" }),
    n("ni_s1", { kind: "store.source_unreachable", link: "/admin/extensions" })];
  const m = await mountShadow(<Notices api={fakeApi({ "GET /v1/notices": { items, unread: 4 } })} navigate={(to) => go.push(to)} />);
  await settle();
  for (const b of m.qa('[data-testid="notice-open"]')) await click(b);
  assert.deepEqual(go, ["/admin/extensions?tab=revocations", "/admin/extensions?tab=revocations", "/admin/extensions?tab=revocations", "/admin/extensions?tab=store"]);
  m.unmount();
});
