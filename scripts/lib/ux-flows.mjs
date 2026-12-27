// Navigation-effort flows and screen scenes shared by scripts/ux-metrics.mjs (counts steps and time) and scripts/ux-capture.mjs
// (screenshots and short videos of the same flows). A flow starts on Home, signed in, and walks the shortest path a person would
// take with mouse and keyboard. One step = one click, one typed field, one key press or one required decision (a choice from a list).
import { ready } from "./ux-env.mjs";

export class Task {
  /** pace: ms to pause after each step so a recorded video is readable (0 when measuring). */
  constructor(page, { pace = 0, mobile = false } = {}) { this.page = page; this.steps = []; this.pace = pace; this.mobile = mobile; }
  async #do(kind, label, action, until, timeout = 8000) {
    // phones hide the page h1 (the top bar carries the title): wait for the title there instead
    if (this.mobile && until) until = until.replace(/h1:text-is\("([^"]+)"\)/g, 'header :text-is("$1")');
    const t0 = performance.now();
    try {
      await action();
      if (until) await this.page.locator(until).first().waitFor({ state: "visible", timeout });
      else await this.page.locator(".nb-route-loading").waitFor({ state: "detached", timeout: 4000 }).catch(() => {});
    } catch (e) { e.message = `step "${label}": ${String(e.message).split("\n")[0]}`; throw e; }
    this.steps.push({ kind, label, ms: Math.round(performance.now() - t0) });
    if (this.pace) await this.page.waitForTimeout(this.pace);
  }
  click(sel, label, until) { return this.#do("click", label, () => this.page.locator(sel).first().click({ timeout: 6000 }), until); }
  type(sel, text, label, until) { return this.#do("type", label, () => this.page.locator(sel).first().fill(text), until); }
  key(combo, label, until) { return this.#do("key", label, () => this.page.keyboard.press(combo), until); }
  /** A required choice from a list (select option); counted once. */
  decide(sel, value, label, until) { return this.#do("decision", label, () => this.page.locator(sel).first().selectOption(value), until); }
  /** The browser Back button (a key press for counting). */
  back(label, until) { return this.#do("key", label, () => this.page.goBack(), until); }
  /** Open a sidebar destination (on a phone the navigation drawer first: one more click). */
  async nav(id, label, until) {
    if (this.mobile) await this.click("[data-testid=nav-toggle]", "Open navigation");
    await this.click(`[data-testid=nav-${id}]`, label, until);
  }
  /** A look: the number of results or a value had to be read; not a step, only waits. */
  async see(sel, timeout = 8000) { await this.page.locator(sel).first().waitFor({ state: "visible", timeout }); }
}

const H1 = (t) => `h1:text-is("${t}")`;

/** Sidebar destinations: id, label and the heading that proves the page opened. */
export const FEATURES = [
  ["explorer", "Explorer", H1("Explorer")], ["metrics", "Metrics", H1("Metrics")], ["traces", "Traces", H1("Traces")],
  ["dashboards", "Dashboards", H1("Dashboards")], ["search", "Search", H1("Search")], ["sample-data", "Sample data", H1("Sample data")],
  ["migrate", "Migration", H1("Migration")], ["settings-datasources", "Data sources", H1("Data sources")], ["admin-extensions", "Extensions", H1("Extensions")],
  ["settings", "Settings", H1("Settings")], ["me-extensions", "My extensions", H1("My extensions")], ["devtools", "Developer tools", H1("Developer tools")],
];

/** Task flows. `env` says which workspace: "full" (extensions and data sources present) or "bare" (nothing installed); `mutates` flows change server state. */
export const FLOWS = {
  ...Object.fromEntries(FEATURES.map(([id, label, h]) => [`reach:${label}`, { env: "full", run: (t) => t.nav(id, `Nav: ${label}`, h) }])),
  "reach:Explorer via palette": { env: "full", run: async (t) => { await t.key("Control+k", "Ctrl+K", "[role=dialog] input, [role=combobox]"); await t.type("[role=dialog] input, [role=combobox]", "explorer", "Type 'explorer'"); await t.key("Enter", "Enter", H1("Explorer")); } },
  "first-result:Explorer": { env: "full", run: (t) => t.nav("explorer", "Nav: Explorer", "[data-testid=event-row]") },
  "first-result:Metrics": { env: "full", run: (t) => t.nav("metrics", "Nav: Metrics", 'svg[aria-label^="Metrics:"]') },
  "first-result:Traces": { env: "full", run: async (t) => { await t.nav("traces", "Nav: Traces", H1("Traces")); await t.click("[data-testid=search]", "Search", "[data-testid=trace-results]"); } },
  "add-data-source": { env: "full", mutates: true, run: async (t) => {
    await t.nav("settings-datasources", "Nav: Data sources", H1("Data sources"));
    await t.click("[data-testid=ds-add]", "Add data source", "#ds-type");
    await t.decide("#ds-type", "prometheus", "Choose type", "#dsf-baseUrl");
    await t.type("#ds-name", "ux-prom", "Name");
    await t.type("#dsf-baseUrl", t.dsUrl, "URL");
    await t.click("[role=dialog] button:text-is('Add data source')", "Save", "[data-testid=ds-row-ux-prom]");
    await t.click("[data-testid=ds-test-ux-prom]", "Test", "[data-testid=ds-test-result-ux-prom]:has-text('ealthy')");
  } },
  "add-sample-data": { env: "full", mutates: true, run: async (t) => {
    await t.nav("sample-data", "Nav: Sample data", H1("Sample data"));
    await t.click("button:text-is('Install sample data'), button:text-is('Refresh sample data')", "Install (defaults)", "h2:text-is('Refresh')");
  } },
  "configure:theme": { env: "full", run: async (t) => {
    await t.click("button[aria-label^='Theme']", "Theme menu", "[role=menuitem]:has-text('Dark'), button:has-text('Dark')");
    await t.click("button:has-text('Dark')", "Dark");
  } },
  "configure:extension-policy": { env: "full", mutates: true, run: async (t) => {
    await t.nav("admin-extensions", "Nav: Extensions", H1("Extensions"));
    await t.click("button[aria-label='Actions for Hello']", "Row menu", "[role=menuitem]");
    await t.click("[role=menuitem]:has-text('Policy: Blocked')", "Policy: Blocked", "[data-testid=toast], [role=status]:has-text('Hello'), [role=status]:has-text('blocked')");
  } },
  "configure:api-token": { env: "full", run: async (t) => {
    await t.nav("settings", "Nav: Settings", H1("Settings"));
    await t.click("[role=tab]:has-text('API tokens')", "Tab: API tokens", "[data-testid=settings-tokens]");
    await t.click("[data-testid=settings-tokens]", "New token", "input[placeholder='ci, notebook, agent']");
    await t.type("input[placeholder='ci, notebook, agent']", "ux-token", "Label");
    await t.click("[role=dialog] button:text-is('Create token')", "Create", "[data-testid=token-secret]");
  } },
  "correlate:log-to-trace": { env: "full", run: async (t) => {
    await t.nav("explorer", "Nav: Explorer", "[data-testid=event-row]");
    await t.click("[data-testid=row-toggle-1]", "Open row", "a:text-is('Open trace')");
    await t.click("a:text-is('Open trace')", "Open trace", "[data-testid=trace-title], h1");
  } },
  "correlate:log-to-trace-to-metrics-and-back": { env: "full", run: async (t) => {
    await t.nav("explorer", "Nav: Explorer", "[data-testid=event-row]");
    await t.click("[data-testid=row-toggle-1]", "Open row", "a:text-is('Open trace')");
    await t.click("a:text-is('Open trace')", "Open trace", "svg[role=tree]");
    await t.click("a:text-is('payment')", "Metrics for payment", 'svg[aria-label^="Metrics:"]');
    await t.back("Back to trace", "svg[role=tree]");
    await t.back("Back to log", "[data-testid=event-row]");
  } },
  "correlate:metrics-to-traces": { env: "full", run: async (t) => {
    await t.nav("metrics", "Nav: Metrics", 'svg[aria-label^="Metrics:"]');
    await t.click("a:has-text('demo'), a:text-is('demo')", "Traces for service", "[data-testid=search], h1:text-is('Traces')");
  } },
  "install-and-enable-extension": { env: "bare", mutates: true, run: async (t) => {
    await t.nav("admin-extensions", "Nav: Extensions", H1("Extensions"));
    await t.click("[role=tab]:text-is('Store')", "Tab: Store", "button:text-is('Install')");
    await t.click("button:text-is('Install')", "Install", "[role=dialog] input[type=checkbox]");
    await t.click("[role=dialog] input[type=checkbox]", "Accept unsigned", "[role=dialog] button:text-is('Install'):not([disabled])");
    await t.click("[role=dialog] button:text-is('Install')", "Confirm install", "button:has-text('Review and approve')");
    await t.click("button:has-text('Review and approve')", "Review and approve", "button:text-is('Approve and grant')");
    await t.click("button:text-is('Approve and grant')", "Approve (default opt-in)", "[role=tab]:text-is('Installed')");
    await t.nav("me-extensions", "Nav: My extensions", H1("My extensions"));
    await t.click("[role=switch], input[type=checkbox][id^='sw-']", "Turn on for me", "button:text-is('Reload now')");
    await t.click("button:text-is('Reload now')", "Reload now", "[data-testid=nav-settings-datasources]");
  } },
};

/** Screens measured for density: name, route, optional bare workspace, optional action to reach the state, `wait` selector. */
const openRow = async (p) => { await p.locator("[data-testid=event-row]").first().waitFor(); await p.locator("[data-testid=row-toggle-1]").click(); await p.waitForTimeout(400); };
export const SCREENS = [
  { name: "home", path: "/" }, { name: "home-empty", path: "/", bare: true },
  { name: "explorer", path: "/explorer", wait: "[data-testid=event-row]" }, { name: "explorer-row-open", path: "/explorer", act: openRow },
  { name: "metrics", path: "/metrics", wait: 'svg[aria-label^="Metrics:"]' },
  { name: "traces", path: "/traces", wait: H1("Traces") },
  { name: "traces-results", path: "/traces", act: async (p) => { await p.locator("[data-testid=search]").click(); await p.locator("[data-testid=trace-results]").waitFor(); } },
  { name: "trace-detail", path: "/traces/a1b2c3d4e5f60718293a4b5c6d7e8f90", wait: "svg[role=tree]", search: true },
  { name: "dashboards", path: "/dashboards", wait: "button[aria-label^='Open ']" },
  { name: "dashboard-view", path: "/dashboards/checkout-health", wait: "h1" },
  { name: "dashboard-editor", path: "/dashboards/checkout-health?edit=1", wait: "h1" },
  { name: "dashboard-panel-editor", path: "/dashboards/checkout-health?edit=1", act: async (p) => { await p.locator("button:has-text('Add panel')").click(); await p.locator("[role=dialog]").waitFor(); await p.waitForTimeout(400); } },
  { name: "search", path: "/search", wait: "#sx-q" },
  { name: "datasources", path: "/settings/datasources", wait: "[data-testid=ds-add]" },
  { name: "datasources-add", path: "/settings/datasources", act: async (p) => { await p.locator("[data-testid=ds-add]").click(); await p.locator("#ds-type").waitFor(); await p.waitForTimeout(500); } },
  { name: "sample-data", path: "/sample-data", wait: H1("Sample data") },
  { name: "migrate", path: "/migrate", wait: H1("Migration") },
  { name: "settings", path: "/settings", wait: "[role=tablist]" },
  { name: "settings-tokens", path: "/settings", act: async (p) => { await p.locator("[role=tab]:has-text('API tokens')").click(); await p.locator("[data-testid=settings-tokens]").waitFor(); } },
  { name: "admin-installed", path: "/admin/extensions", wait: "button[aria-label^='Actions for']" },
  { name: "admin-store", path: "/admin/extensions", bare: true, act: async (p) => { await p.locator("[role=tab]:text-is('Store')").click(); await p.locator("button:text-is('Install')").waitFor(); } },
  { name: "admin-audit", path: "/admin/extensions", act: async (p) => { await p.locator("[role=tab]:text-is('Audit log')").click(); await p.waitForTimeout(600); } },
  { name: "me-extensions", path: "/me/extensions", wait: "input[id^='sw-']" },
  { name: "devtools", path: "/devtools", wait: H1("Developer tools") },
  { name: "hello", path: "/hello", wait: "#hello-user" },
  { name: "palette", path: "/", act: async (p) => { await p.keyboard.press("Control+k"); await p.waitForTimeout(500); } },
  { name: "agent-panel", path: "/", act: async (p) => { await p.locator("button[aria-label='Open agent panel']").click(); await p.waitForTimeout(700); } },
  { name: "signin", path: "/", anon: true, wait: "button:text-is(\"Sign in\")" },
  { name: "not-found", path: "/no/such/page", wait: "h1, h2" },
];

export async function openScreen(env, s, { width, theme }) {
  const { ctx, url } = await env.context({ width, theme, bare: !!s.bare, anon: !!s.anon });
  const page = await ctx.newPage();
  await page.goto(url + s.path);
  if (!s.anon) await ready(page);
  if (s.wait) await page.locator(s.wait).first().waitFor({ timeout: 10000 }).catch(() => {});
  if (s.act) await s.act(page);
  await page.waitForTimeout(400);
  return { page, ctx };
}
