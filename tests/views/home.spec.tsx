// Home information design (docs/UX-CRITIQUE.md M4, M5, B1): a compact setup strip once most steps are done, no blank "Jump back in",
// one "default" label per data source type, kit controls only.
import { test } from "node:test";
import assert from "node:assert/strict";
import { Home, greeting } from "../../shell/views/home";
import { fakeApi, mountShadow, click, byText, doc, win } from "./harness";
(globalThis as Record<string, unknown>).localStorage = win.localStorage; // Home reads recent pages and the onboarding flag from it

const ds = [
  { id: "a", name: "otel-logs", type: "opensearch", default: true }, { id: "b", name: "audit-logs", type: "opensearch", default: true },
  { id: "c", name: "prometheus", type: "prometheus", default: true },
];
const api = () => fakeApi({ "GET /v1/datasources": { items: ds }, "GET /v1/datasources/health": { items: [] }, "GET /v1/extensions": { items: [] } });
const apps = [{ title: "Explorer", route: "/explorer", icon: "compass" }, { title: "Metrics", route: "/metrics", icon: "chart-line" }];

test("greeting is plain and uses the first name or the part before the @", () => {
  assert.equal(greeting("Una Lee"), "Welcome back, Una");
  assert.equal(greeting("una@example.com"), "Welcome back, una");
});

test("with more than half of the steps done the checklist is one row; the steps open on request and are not struck through", async () => {
  win.localStorage.setItem("nebula.pages:" + (doc.documentElement.dataset.nebulaScope ?? "undefined"), JSON.stringify([{ route: "/explorer", title: "Explorer", at: Date.now() }]));
  const m = await mountShadow(<Home items={apps} name="Una" navigate={() => {}} api={api()} isAdmin hasQuery />);
  const box = m.q('[data-testid="getting-started"]');
  assert.equal(box.dataset.compact, "true");
  assert.equal(m.qa("ol li").length, 0, "no step list in the compact strip");
  await click(m.q('[data-testid="steps-toggle"]'));
  assert.equal(m.qa("ol li").length, 4);
  assert.doesNotMatch(m.shadow.innerHTML ?? "", /line-through/);
  m.unmount();
});

test("X25.9: Jump back in does not exist before there is history (the apps are listed once, as cards); with history it lists the pages", async () => {
  win.localStorage.clear();
  const m = await mountShadow(<Home items={apps} name="Una" navigate={() => {}} api={api()} isAdmin hasQuery />);
  assert.equal(m.qa('ul[aria-label="Suggested pages"]').length, 0);
  assert.ok(!/Jump back in/.test(m.text()));
  assert.ok(!/Not opened yet/.test(m.text()));
  const links = m.qa("a").filter((a) => a.getAttribute("href") === apps[0].route);
  assert.equal(links.length, 1, "each app is offered once on Home");
  m.unmount();
  win.localStorage.setItem("nebula.pages:" + document.documentElement.dataset.nebulaScope, JSON.stringify([{ route: apps[0].route, title: apps[0].title, at: Date.now() }]));
  const seen = await mountShadow(<Home items={apps} name="Una" navigate={() => {}} api={api()} isAdmin hasQuery />);
  assert.equal(seen.qa('ul[aria-label="Recent pages"] li').length, 1);
  seen.unmount();
  win.localStorage.clear();
});

test("the default label shows once per data source type and health reads the same way for every row", async () => {
  const m = await mountShadow(<Home items={apps} name="Una" navigate={() => {}} api={api()} isAdmin hasQuery />);
  assert.equal((m.text().match(/· default/g) ?? []).length, 2, "opensearch once, prometheus once");
  assert.equal(m.qa(".nb-badge").length, 0, "no badge in the rows");
  m.unmount();
});

test("Home uses kit controls: no raw <button> without a kit class", async () => {
  const m = await mountShadow(<Home items={apps} name="Una" navigate={() => {}} api={api()} isAdmin hasQuery />);
  const bare = m.qa("button").filter((b) => !/\bnb-(btn|iconbtn|link-quiet)\b/.test(b.className));
  assert.deepEqual(bare.map((b) => b.outerHTML.slice(0, 80)), []);
  assert.ok(byText(m, "a", "Manage")?.className.includes("nb-link-quiet"));
  m.unmount();
});

test("X25.20/X25.33: Explorer, Metrics and Traces are cards with a line of text; there is no Apps row repeating the sidebar; Shortcuts is a panel", async () => {
  win.localStorage.clear();
  const all = [...apps, { title: "Traces", route: "/traces", icon: "clock" }, { title: "Dashboards", route: "/dashboards", icon: "grid" }];
  const m = await mountShadow(<Home items={all} name="Una" navigate={() => {}} api={api()} isAdmin hasQuery />);
  for (const id of ["logs", "metrics", "traces"]) assert.ok(m.q(`[data-testid="home-signal-${id}"]`).querySelector(".nbh-sub")?.textContent, id);
  for (const r of ["/explorer", "/metrics", "/traces"]) assert.equal(m.qa("a").filter((a) => a.getAttribute("href") === r).length, 1, r);
  assert.equal(m.qa('ul[aria-label="Apps"]').length, 0, "no Apps row: the sidebar lists the pages");
  assert.ok(!m.qa("h2").some((h) => h.textContent === "Apps"));
  assert.equal(m.qa("a").filter((a) => a.getAttribute("href") === "/dashboards").length, 0, "Dashboards is in the sidebar, not repeated on Home");
  assert.match(m.q('[data-testid="home-shortcuts"]').textContent ?? "", /Ctrl K|⌘ K/);
  m.unmount();
});

const extApi = (items: unknown[]) => fakeApi({ "GET /v1/datasources": { items: ds }, "GET /v1/datasources/health": { items: [] }, "GET /v1/extensions": { items } });
const stat = (m: { qa(s: string): HTMLElement[] }) => m.qa(".nbh-stat").map((e) => e.textContent);

test("X25.33 and P8-13: unsigned extensions count as needing attention, except when every extension is unsigned (then one neutral line, count 0)", async () => {
  const unsigned = ["a", "b", "c"].map((id) => ({ id, name: id, state: "enabled", policy: "enabled", verified: false }));
  const m = await mountShadow(<Home items={apps} name="Una" navigate={() => {}} api={extApi(unsigned)} isAdmin hasQuery />);
  assert.deepEqual(stat(m), ["3installed", "0need attention"]);
  const list = m.q('ul[aria-label="Needs attention"]');
  assert.equal(list.querySelectorAll("li").length, 1, "one line for all unsigned, not one per extension");
  assert.match(list.textContent ?? "", /All 3 extensions are unsigned/);
  m.unmount();
});

test("X25.33: a problem extension is listed by name and is counted once even when it is also unsigned; signed and healthy counts 0", async () => {
  const mixed = [{ id: "r", name: "Revoked one", state: "revoked", verified: false }, { id: "u", name: "U", state: "enabled", verified: false }, { id: "s", name: "S", state: "enabled", verified: true }];
  const m = await mountShadow(<Home items={apps} name="Una" navigate={() => {}} api={extApi(mixed)} isAdmin hasQuery />);
  assert.deepEqual(stat(m), ["3installed", "2need attention"]);
  const lis = m.qa('ul[aria-label="Needs attention"] li').map((l) => l.textContent ?? "");
  assert.equal(lis.length, 2); assert.match(lis[0], /Revoked one/); assert.match(lis[1], /1 unsigned/);
  m.unmount();
  const ok = await mountShadow(<Home items={apps} name="Una" navigate={() => {}} api={extApi([{ id: "s", name: "S", state: "enabled", verified: true }])} isAdmin hasQuery />);
  assert.deepEqual(stat(ok), ["1installed", "0need attention"]);
  assert.equal(ok.qa('ul[aria-label="Needs attention"]').length, 0);
  ok.unmount();
});

test("R40-03: Home follows nextCursor so counts pass 100, and shows N+ when it stops reading pages", async () => {
  const mk = (from: number, n: number) => Array.from({ length: n }, (_, i) => ({ id: `e${from + i}`, name: `e${from + i}`, state: "enabled", verified: true }));
  const paged = fakeApi({ "GET /v1/datasources": { items: ds }, "GET /v1/datasources/health": { items: [] },
    "GET /v1/extensions": (o: { query?: Record<string, unknown> }) => o.query?.cursor === "p2" ? { items: mk(100, 40) } : { items: mk(0, 100), nextCursor: "p2" } });
  const m = await mountShadow(<Home items={apps} name="Una" navigate={() => {}} api={paged} isAdmin hasQuery />);
  assert.deepEqual(stat(m), ["140installed", "0need attention"]);
  assert.equal(paged.calls.filter((c) => c.path === "/v1/extensions").length, 2);
  m.unmount();
  const endless = fakeApi({ "GET /v1/datasources": { items: ds }, "GET /v1/datasources/health": { items: [] }, "GET /v1/extensions": { items: mk(0, 100), nextCursor: "more" } });
  const m2 = await mountShadow(<Home items={apps} name="Una" navigate={() => {}} api={endless} isAdmin hasQuery />);
  assert.match(stat(m2)[0] ?? "", /^1000\+installed$/);
  m2.unmount();
});

test("X25.p18-8: Install an app is ticked by an app that reads data, not by Access, Jobs or Alerting being there", async () => {
  win.localStorage.clear();
  const only = [{ title: "Access", route: "/access", icon: "shield" }, { title: "Jobs", route: "/jobs", icon: "clock" }, { title: "Alerting", route: "/alerting", icon: "bell" }];
  const none = await mountShadow(<Home items={only} name="Una" navigate={() => {}} api={fakeApi({ "GET /v1/datasources": { items: [] }, "GET /v1/datasources/health": { items: [] }, "GET /v1/extensions": { items: [] } })} isAdmin hasQuery />);
  assert.equal(none.q('[data-testid="step-ext"]').getAttribute("data-done"), "false", "no data app: not ticked");
  none.unmount();
  const some = await mountShadow(<Home items={[...only, apps[0]]} name="Una" navigate={() => {}} api={api()} isAdmin hasQuery />);
  assert.equal(some.q('[data-testid="step-ext"]').getAttribute("data-done"), "true", "Explorer is installed: ticked");
  some.unmount();
});

test("X25.p37-2: on the first-group sentence only the word Alerting is the link, not the whole sentence", async () => {
  const a = fakeApi({ "GET /v1/datasources": { items: ds }, "GET /v1/datasources/health": { items: [] }, "GET /v1/extensions": { items: [] }, "GET /v1/alerting/groups": { items: [] }, "GET /v1/alerting/instances": { items: [] } });
  const m = await mountShadow(<Home items={[{ title: "Alerting", route: "/alerting", icon: "bell" }]} name="Una" navigate={() => {}} api={a} isAdmin hasQuery />);
  await new Promise((r) => setTimeout(r, 50));
  const line = m.q('[data-testid="home-firing"]'), link = m.q('[data-testid="home-firing-link"]');
  assert.equal(line.tagName, "SPAN", "the sentence is not itself a link");
  assert.equal(link.tagName, "A"); assert.equal(link.textContent, "Alerting"); assert.equal(link.getAttribute("href"), "/alerting");
  assert.match(line.textContent ?? "", /^Nothing is being checked yet: no alert group exists\. Create the first one in Alerting\.$/);
  assert.doesNotMatch(m.q(".nb-page-desc").textContent ?? "", /\.\./, "one full stop, not two");
  m.unmount();
});
