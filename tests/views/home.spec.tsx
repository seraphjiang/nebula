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

test("Jump back in is never a blank gap: it suggests the apps before anything was opened", async () => {
  win.localStorage.clear();
  const m = await mountShadow(<Home items={apps} name="Una" navigate={() => {}} api={api()} isAdmin hasQuery />);
  assert.equal(m.qa('ul[aria-label="Suggested pages"] li').length, 2);
  m.unmount();
  const none = await mountShadow(<Home items={[]} name="Una" navigate={() => {}} api={api()} isAdmin hasQuery />);
  assert.ok(none.q('[data-testid="recent-empty"]'), "an explicit empty row, not a bare sentence");
  none.unmount();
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
