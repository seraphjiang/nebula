// Navigation-effort flows and screen scenes shared by scripts/ux-metrics.mjs (counts steps and time) and scripts/ux-capture.mjs
// (screenshots and short videos of the same flows). A flow starts on Home, signed in, and walks the shortest path a person would
// take with mouse and keyboard. One step = one click, one typed field, one key press or one required decision (a choice from a list).
import { ready } from "./ux-env.mjs";
import { diagnose } from "./ux-diag.mjs";

/** Thrown by a flow that cannot honestly run on this build (the runner records a skip with the reason, not a failure). */
export class Skip extends Error {}

export class Task {
  /** pace: ms to pause after each step so a recorded video is readable (0 when measuring). */
  constructor(page, { pace = 0, mobile = false, diagDir = "", diagName = "task" } = {}) { this.page = page; this.steps = []; this.pace = pace; this.mobile = mobile; this.diagDir = diagDir; this.diagName = diagName; }
  async #do(kind, label, action, until, timeout = 12000) {
    // X25.p14-11: phones keep the page h1 in the page (the top bar carries no title): the flow waits on the h1 itself, at every width
    const t0 = performance.now();
    try {
      await action();
      if (until) await this.page.locator(until).first().waitFor({ state: "visible", timeout });
      else await this.page.locator(".nb-route-loading").waitFor({ state: "detached", timeout: 4000 }).catch(() => {});
    } catch (e) {
      // X25.30: a step that fails or times out records where the page was (URL, visible text, screenshot) before the error leaves
      e.message = `step "${label}": ${String(e.message).split("\n")[0]}`;
      e.diagnostics = await diagnose(this.page, { dir: this.diagDir, name: `${this.diagName}-step${this.steps.length + 1}` });
      throw e;
    }
    this.steps.push({ kind, label, ms: Math.round(performance.now() - t0) });
    if (this.pace) await this.page.waitForTimeout(this.pace);
  }
  /** `timeout` is how long the wait for `until` may take (default 12 s): a step that starts a render under load names the longer wait it needs, and the wait stays condition based (harness-viz-controls-wait). */
  click(sel, label, until, timeout) { return this.#do("click", label, () => this.page.locator(sel).first().click({ timeout: 6000 }), until, timeout); }
  type(sel, text, label, until) { return this.#do("type", label, () => this.page.locator(sel).first().fill(text), until); }
  key(combo, label, until) { return this.#do("key", label, () => this.page.keyboard.press(combo), until); }
  /** A required choice from a list (select option); counted once. */
  decide(sel, value, label, until) { return this.#do("decision", label, () => this.page.locator(sel).first().selectOption(value), until); }
  /** A required choice of the first real option of a select that is still empty (nothing to choose when it already has a value). */
  async decideFirst(sel, label, until) {
    const el = this.page.locator(sel).first();
    if (await el.inputValue()) return;
    const v = await el.evaluate((n) => [...n.options].find((o) => o.value)?.value ?? "");
    await this.decide(sel, v, label, until);
  }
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
  ["feedback", "Feedback", "[data-testid=feedback-inbox]"], ["settings", "Settings", H1("Settings")], ["me-extensions", "My extensions", H1("My extensions")], ["devtools", "Developer tools", H1("Developer tools")],
];

/** Task flows. `env` says which workspace: "full" (extensions and data sources present) or "bare" (nothing installed); `mutates` flows change server state; `fresh` flows (read only) still run on their own freshly booted workspace, with a full query rate budget. */
export const FLOWS = {
  ...Object.fromEntries(FEATURES.map(([id, label, h]) => [`reach:${label}`, { env: "full", run: (t) => t.nav(id, `Nav: ${label}`, h) }])),
  "reach:Explorer via palette": { env: "full", run: async (t) => { await t.key("Control+k", "Ctrl+K", "[role=dialog] input, [role=combobox]"); await t.type("[role=dialog] input, [role=combobox]", "explorer", "Type 'explorer'"); await t.key("Enter", "Enter", H1("Explorer")); } },
  "first-result:Explorer": { env: "full", run: (t) => t.nav("explorer", "Nav: Explorer", "[data-testid=event-row]") },
  "first-result:Metrics": { env: "full", run: (t) => t.nav("metrics", "Nav: Metrics", 'svg[aria-label^="Metrics:"]') },
  "first-result:Traces": { env: "full", run: (t) => t.nav("traces", "Nav: Traces", "[data-testid=trace-results]") },
  // X25.7: the type tile for Prometheus is preselected, the name defaults to the type, "Save and test" saves and tests in one action.
  "add-data-source": { env: "full", mutates: true, run: async (t) => {
    await t.nav("settings-datasources", "Nav: Data sources", H1("Data sources"));
    await t.click("[data-testid=ds-add]", "Add data source", "[data-testid=ds-type-prometheus][aria-checked=true]");
    await t.type("#dsf-baseUrl", t.dsUrl, "URL");
    await t.click("[role=dialog] [data-testid=dialog-confirm]", "Save and test", "[data-testid^=ds-test-result-]:has-text('ealthy')");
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
    // X25.23: on a phone the approved extensions of one publisher are one collapsed group: open it first (one more step)
    if (t.mobile) await t.click("[data-testid^=group-] summary", "Open the extension group", "button[aria-label='Actions for Agent extension points sample']");
    await t.click("button[aria-label='Actions for Agent extension points sample']", "Row menu", "[role=menuitemradio]");
    // X25.24: the current policy is marked and choosing it again changes nothing: pick any other one (so the flow can run again on the same workspace)
    await t.click("[role=menuitemradio][aria-checked=false]", "Other policy", "[data-testid=toast], [role=status]:has-text('Agent extension points sample')");
  } },
  "configure:api-token": { env: "full", mutates: true, run: async (t) => {
    await t.nav("settings", "Nav: Settings", H1("Settings"));
    await t.click("[role=tab]:has-text('API tokens')", "Tab: API tokens", "[data-testid=settings-tokens]");
    // the harness build answers 501 for /v1/tokens and the tab says so: there is no flow to measure, and none is invented (X25.25)
    if (await t.page.locator("[data-testid=settings-tokens][data-unavailable=true]").count()) throw new Skip("the harness boots in NEBULA_TEST_MODE (a built-in dev identity): the auth module that answers /v1/tokens is off, so GET /v1/tokens answers 501 (core/server/httpapi/planned_m3.go) and the tab says so. The create flow is covered by tests/views/tokens.spec.tsx");
    await t.click("[data-testid=token-new]", "New token", "input[placeholder='ci, notebook, agent']");
    await t.type("input[placeholder='ci, notebook, agent']", "ux-token", "Label");
    await t.click("[role=dialog] button:text-is('Create token')", "Create", "[data-testid=token-secret]");
  } },
  // X25.12: the Related links sit on every row (no need to open it), every page has Related and a trail back
  "correlate:log-to-trace": { env: "full", run: async (t) => {
    await t.nav("explorer", "Nav: Explorer", "[data-testid=event-row]");
    await t.click("[data-testid=row-related-trace-1]", "Related: Trace", "svg[role=tree]");
  } },
  "correlate:log-to-trace-to-metrics-and-back": { env: "full", run: async (t) => {
    await t.nav("explorer", "Nav: Explorer", "[data-testid=event-row]");
    await t.click("[data-testid=row-related-trace-1]", "Related: Trace", "svg[role=tree]");
    await t.click("[data-testid=related-metrics]", "Related: Metrics", 'svg[aria-label^="Metrics:"]');
    await t.click("[data-testid=back-hop-logs]", "Back to Logs", "[data-testid=event-row]");
  } },
  // X25.30: runs the Metrics query, so it gets its own fresh workspace (and with it a full 120/min query budget) instead of what the earlier flows left on the shared one
  "correlate:metrics-to-traces": { env: "full", fresh: true, run: async (t) => {
    await t.nav("metrics", "Nav: Metrics", 'svg[aria-label^="Metrics:"]');
    await t.click("[data-testid=related-traces]", "Traces for service", "[data-testid=trace-results]");
  } },
  // X25 pass 2: the feedback extension (Alt+Shift+F, one-click capture, inbox) and the migration wizard
  "send-feedback": { env: "full", mutates: true, run: async (t) => {
    await t.key("Alt+Shift+F", "Alt+Shift+F", "[data-testid=feedback-form]");
    await t.type("[data-testid=feedback-text]", "The default time range is hard to find", "Message", "[data-testid=send]:not([disabled])");
    await t.click("[data-testid=send]", "Send feedback", "[data-testid=sent]");
  } },
  "send-feedback-with-picture": { env: "full", mutates: true, run: async (t) => {
    await t.key("Alt+Shift+F", "Alt+Shift+F", "[data-testid=feedback-form]");
    await t.type("[data-testid=feedback-text]", "The health list is empty", "Message", "[data-testid=send]:not([disabled])");
    await t.click("[data-testid=capture]", "Capture this page", "[data-testid=shot-preview]");
    await t.click("[data-testid=send]", "Send feedback", "[data-testid=sent]");
  } },
  "send-feedback-via-topbar": { env: "full", mutates: true, run: async (t) => {
    await t.click("[data-testid=topbar-feedback]", "Top bar: Feedback", "[data-testid=feedback-form]");
    await t.type("[data-testid=feedback-text]", "The default time range is hard to find", "Message", "[data-testid=send]:not([disabled])");
    await t.click("[data-testid=send]", "Send feedback", "[data-testid=sent]");
  } },
  "send-feedback-via-nav": { env: "full", mutates: true, run: async (t) => {
    await t.nav("feedback", "Nav: Feedback", "[data-testid=feedback-inbox]");
    await t.click("[data-testid=new-feedback]", "Send feedback", "[data-testid=feedback-form]");
    await t.type("[data-testid=feedback-text]", "The default time range is hard to find", "Message", "[data-testid=send]:not([disabled])");
    await t.click("[data-testid=send]", "Send", "[data-testid=sent]");
  } },
  "start-migration": { env: "full", mutates: true, run: async (t) => {
    await t.nav("migrate", "Nav: Migration", H1("Migration"));
    // X25.21: the Prometheus tile starts the wizard with the source, a name and the target already chosen
    await t.click("[data-testid=start-source-prometheus]", "Tile: Prometheus", "[data-testid=next-1]:not([disabled])");
    // a workspace with several data sources of the type leaves that one choice to the person (counted as a decision); with one it is preselected
    const choose = async (id, label) => { const sel = t.page.locator(`[data-testid=${id}]`); if ((await sel.count()) && (await sel.evaluate((el) => !el.value))) await t.decide(`[data-testid=${id}]`, { index: 1 }, label); };
    await choose("source-ds", "Source data source");
    await t.click("[data-testid=next-1]", "Continue", "[data-testid=step-scope]");
    await choose("sink-ds", "Target data source");
    await t.click("[data-testid=create]", "Save and continue to plan", "[data-testid=plan-run]");
  } },
  // X25.8: the unsigned acknowledgement and the policy are on the install dialog, "Install and enable" approves the listed permissions and turns it on; the page loads again by itself.
  "install-and-enable-extension": { env: "bare", mutates: true, run: async (t) => {
    await t.nav("admin-extensions", "Nav: Extensions", H1("Extensions"));
    await t.click("[role=tab]:text-is('Store')", "Tab: Store", "button:text-is('Install')");
    await t.click("button:text-is('Install')", "Install", "[data-testid=install-unsigned-ack]");
    await t.click("[data-testid=install-unsigned-ack]", "Accept unsigned", "[data-testid=install-enable]:not([disabled])");
    await t.click("[data-testid=install-enable]", "Install and enable", "[data-testid=nav-settings-datasources], [data-testid=reload-now]"); // X25.p14-11: the page offers "Reload now" first, the nav entry follows the reload
  } },
  // X25.58: the surfaces of passes 4 to 6 that had no flow: Help, the ? key, templates, Share, a panel of every viz pack, a sandboxed third party pack
  "help:open-from-page": { env: "full", run: async (t) => {
    await t.nav("explorer", "Nav: Explorer", "[data-testid=event-row]");
    await t.click("[data-testid=topbar-help]", "Top bar: Help", "[data-testid=help-article]");
  } },
  "help:question-mark-key": { env: "full", run: async (t) => {
    if (t.mobile) throw new Skip("a phone has no keyboard; the top bar Help button is measured by help:open-from-page");
    await t.nav("explorer", "Nav: Explorer", "[data-testid=event-row]");
    await t.key("?", "Key: ?", "[data-testid=help-article]");
  } },
  // X25.47: the template that needs Prometheus data: install the sample data in the dialog on the card (the right source is preselected), then use it
  "templates:install-sample-data-and-use": { env: "full", mutates: true, run: async (t) => {
    await t.nav("dashboards", "Nav: Dashboards", "[data-testid=db-tpl-action-otel-red]");
    await t.click("[data-testid=db-tpl-action-otel-red]", "Install sample data (card)", "[data-testid=db-tpl-install-go]");
    await t.click("[data-testid=db-tpl-install-go]", "Install (dialog)", "[data-testid=db-tpl-use-otel-red]:not([disabled])");
    await t.click("[data-testid=db-tpl-use-otel-red]", "Use template", "[data-testid=dashboard]");
  } },
  "share:add-group": { env: "full", mutates: true, run: async (t) => {
    await t.nav("dashboards", "Nav: Dashboards", "[data-testid=db-open-checkout-health]");
    await t.click("[data-testid=db-menu-checkout-health]", "Row menu", "[data-testid=db-share-checkout-health]");
    await t.click("[data-testid=db-share-checkout-health]", "Share", "[data-testid=share-dialog]");
    await t.decide("[data-testid=share-add-kind]", "group", "Kind: group");
    await t.type("[data-testid=share-add-name]", "viewer", "Group name");
    await t.click("[data-testid=share-add]", "Add", "[data-testid=share-row-group-viewer]");
  } },
  ...Object.fromEntries([["nebula.viz.table", "table (viz-basic)"], ["nebula.viz.markdown", "markdown (viz-text)"], ["nebula.viz.controls", "controls (viz-controls)"], ["acme.viz.sbx-benign", "sandboxed third party pack"]].map(([type, label]) => [
    `add-panel:${label}`, { env: type.startsWith("acme.") ? "sandbox" : "full", run: async (t) => {
      await t.nav("dashboards", "Nav: Dashboards", "[data-testid=db-open-checkout-health]");
      await t.click("[data-testid=db-open-checkout-health]", "Open a dashboard", "[data-testid=dashboard]");
      await t.click("button:text-is('Edit')", "Edit", "[data-testid=db-add-panel]");
      await t.click("[data-testid=db-add-panel]", "Add panel", "[data-testid=pd-type]");
      await t.decide("[data-testid=pd-type]", type, "Visualization: " + label, "[data-testid=pd-apply]:not([disabled])");
      // every panel type has a data source and a query in the editor (the first source is OpenSearch, an empty query there is an error panel): the person picks Prometheus and writes a query, two steps
      await t.decide("[role=dialog] select >> nth=0", { label: "prometheus (prometheus)" }, "Data source: Prometheus");
      await t.type("[data-testid=pd-query]", "process_cpu_usage", "Query", "[data-testid=pd-apply]:not([disabled])");
      await t.click("[data-testid=pd-apply]", "Apply", '[data-panel]:has-text("New panel") [data-testid=viz-host][data-state=ready]', 40000); // the pack loads and draws: under load this took over 12 s, and a wait on the state is not a guess at the time
      if (type.startsWith("acme.")) await t.see('iframe[src*="/_sbx/frame/"]', 15000); // a look, not a step: the pack really draws in the sandbox frame, not a fallback
    } }])),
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
  { name: "admin-store", path: "/admin/extensions", bare: true, act: async (p) => { await p.locator("[role=tab]:text-is('Store')").click(); await p.locator("button:text-is('Install')").first().waitFor(); } },
  { name: "admin-audit", path: "/admin/extensions", act: async (p) => { await p.locator("[role=tab]:text-is('Audit log')").click(); await p.waitForTimeout(600); } },
  { name: "me-extensions", path: "/me/extensions", wait: "input[id^='sw-']" },
  { name: "devtools", path: "/devtools", wait: H1("Developer tools") },
  { name: "hello", path: "/hello", wait: "#hello-user" },
  { name: "feedback-dialog", path: "/", act: async (p) => { await p.keyboard.press("Alt+Shift+F"); await p.getByTestId("feedback-form").waitFor(); await p.waitForTimeout(400); } },
  { name: "feedback-inbox", path: "/feedback", wait: "[data-testid=feedback-table]" }, // seeded with five items in ux-env.mjs (a single row says nothing about density)
  { name: "workflows", path: "/workflows", wait: "[data-testid=wf-table]" },
  { name: "workflow-editor", path: "/workflows/refresh-latency", wait: "[data-testid=outline]" },
  { name: "jobs", path: "/jobs", wait: "[data-testid=jb-table]" },
  { name: "alerting", path: "/alerting", wait: "[data-testid=coverage]", exts: ["alerting"] }, // its own boot with Alerting installed (scripts/ux-metrics.mjs); the card is the first-run state
  { name: "center", path: "/center", wait: "[data-testid=center-status]" },
  { name: "migrate-wizard", path: "/migrate", act: async (p) => { await p.locator("[data-testid=new-migration]").first().click(); await p.locator("[data-testid=name]").waitFor(); await p.waitForTimeout(400); } },
  { name: "palette", path: "/", act: async (p) => { await p.keyboard.press("Control+k"); await p.waitForTimeout(500); } },
  { name: "agent-panel", path: "/", act: async (p) => { await p.locator("button[aria-label='Open agent panel']").click(); await p.waitForTimeout(700); } },
  { name: "signin", path: "/", anon: true, wait: "button:text-is(\"Sign in\")" },
  { name: "not-found", path: "/no/such/page", wait: "h1, h2" },
];

/**
 * Waits until the main area stops changing instead of a fixed 400 ms (X25.flake-4: under load an extension finished rendering after the
 * measurement, so `search@390` read an empty page). The page counts as settled when its text length and height are the same in 3
 * samples 150 ms apart and at least 400 ms have passed; gives up after 20 s (the budget check then reports what it measured).
 */
async function settled(page) {
  const t0 = Date.now();
  let last = "", same = 0;
  while (Date.now() - t0 < 20000) {
    await page.waitForTimeout(150);
    const sig = await page.evaluate(() => { const m = document.querySelector("#nb-main"); return m ? `${m.innerText.length}:${m.scrollHeight}:${m.querySelectorAll("*").length}` : "none"; }).catch(() => "err");
    same = sig === last ? same + 1 : 0;
    last = sig;
    if (same >= 3 && Date.now() - t0 >= 400) return;
  }
}

export async function openScreen(env, s, { width, theme }) {
  const { ctx, url } = await env.context({ width, theme, bare: !!s.bare, anon: !!s.anon });
  const page = await ctx.newPage();
  await page.goto(url + s.path);
  if (!s.anon) await ready(page);
  if (s.wait) await page.locator(s.wait).first().waitFor({ timeout: 10000 }).catch(() => {});
  if (s.act) await s.act(page);
  await settled(page);
  return { page, ctx };
}
