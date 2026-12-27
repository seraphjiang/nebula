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

test("X25.9: Jump back in does not exist before there is history (the apps are listed once, in Apps); with history it lists the pages", async () => {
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

test("X25.20: Explorer, Metrics and Traces are cards with a line of text and are not listed again in Apps; Shortcuts is a panel", async () => {
  win.localStorage.clear();
  const all = [...apps, { title: "Traces", route: "/traces", icon: "clock" }, { title: "Dashboards", route: "/dashboards", icon: "grid" }];
  const m = await mountShadow(<Home items={all} name="Una" navigate={() => {}} api={api()} isAdmin hasQuery />);
  for (const id of ["logs", "metrics", "traces"]) assert.ok(m.q(`[data-testid="home-signal-${id}"]`).querySelector(".nbh-sub")?.textContent, id);
  for (const r of ["/explorer", "/metrics", "/traces"]) assert.equal(m.qa("a").filter((a) => a.getAttribute("href") === r).length, 1, r);
  assert.equal(m.qa('ul[aria-label="Apps"] li').length, 1, "only Dashboards is left in Apps");
  assert.match(m.q('[data-testid="home-shortcuts"]').textContent ?? "", /Ctrl K|⌘ K/);
  m.unmount();
});
