// Screenshot registry for the findings of docs/UX-REVIEW-3.md: id -> how to reproduce the screen. Run
//   node scripts/ux-capture.mjs shot all      (writes docs/ux/review3/shots/<id>.jpg)
// A finding that is a UI defect has a shot here; a flow problem has a video of the flow of the same name in ux-flows.mjs (video <flow>).
const click = (sel) => async (p) => { await p.locator(sel).first().click(); await p.waitForTimeout(900); };
export const SHOTS = {
  "U01-modal-clipped": { path: "/settings/datasources", width: 1440, act: click("[data-testid=ds-add]") },
  "U02-modal-scrim-host-only": { path: "/admin/extensions", bare: true, width: 1440, act: async (p) => { await p.locator("[role=tab]:text-is('Store')").click(); await p.locator("button:text-is('Install')").first().click(); await p.waitForTimeout(900); } },
  "U03-toast-covers-action": { path: "/admin/extensions", bare: true, width: 1440, act: async (p) => { await p.locator("[role=tab]:text-is('Store')").click(); await p.locator("button:text-is('Install')").first().click(); await p.locator("[role=dialog] input[type=checkbox]").click(); await p.locator("[role=dialog] button:text-is('Install')").click(); await p.waitForTimeout(900); } },
  "U04-settings-read-only": { path: "/settings", width: 1440, wait: "[role=tablist]" },
  "U05-token-not-implemented": { path: "/settings", width: 1440, act: async (p) => { await p.locator("[role=tab]:has-text('API tokens')").click(); await p.waitForTimeout(900); } },
  "U06-ds-form-17-fields": { path: "/settings/datasources", width: 1440, act: async (p) => { await p.locator("[data-testid=ds-add]").click(); await p.locator("[data-testid=ds-type-prometheus]").click(); await p.waitForTimeout(700); } },
  "U07-my-extensions-long": { path: "/me/extensions", width: 1440, wait: "input[id^='sw-']" },
  "U08-dashboard-json-query": { path: "/dashboards/checkout-health?edit=1", width: 1440, act: click("button:has-text('Add panel')") },
  "U09-mobile-traces": { path: "/traces", width: 390, wait: "h1" },
  // X25.12 after-fix evidence (written to shots-after/): the Related links on a log row, the trail chip on trace detail and on Metrics, Traces with the filters folded
  "X25.12-row-related": { path: "/explorer", width: 1440, wait: "[data-testid=event-row]", act: async (p) => { await p.locator("[data-testid=event-row]").nth(1).hover(); await p.waitForTimeout(400); } },
  "X25.12-trace-trail": { path: "/explorer", width: 1440, act: async (p) => { await p.locator("[data-testid=event-row]").first().waitFor(); await p.locator("[data-testid=row-related-trace-1]").click(); await p.locator("[data-testid=back-chip]").waitFor(); await p.waitForTimeout(600); } },
  "X25.12-metrics-trail": { path: "/explorer", width: 1440, act: async (p) => { await p.locator("[data-testid=event-row]").first().waitFor(); await p.locator("[data-testid=row-related-trace-1]").click(); await p.locator("[data-testid=related-metrics]").click(); await p.locator("[data-testid=back-hop-logs]").waitFor(); await p.waitForTimeout(900); } },
  "X25.12-traces-first-result": { path: "/traces", width: 1440, wait: "[data-testid=trace-results]" },
  "X25.12-trace-trail-390": { path: "/explorer", width: 390, act: async (p) => { await p.locator("[data-testid=event-row]").first().waitFor(); await p.locator("[data-testid=row-related-trace-1]").click(); await p.locator("[data-testid=back-chip]").waitFor(); await p.waitForTimeout(600); } },
  // X25 pass 2 (docs/UX-REVIEW-3.md, "Pass 2")
  "P2-01-feedback-capture-fidelity": { path: "/", width: 1440, act: async (p) => { await p.keyboard.press("Alt+Shift+F"); await p.getByTestId("feedback-form").waitFor(); await p.getByTestId("feedback-text").fill("The Home page shows an empty health list"); await p.getByTestId("capture").click(); await p.getByTestId("shot-preview").waitFor({ timeout: 25000 }); await p.waitForTimeout(500); } },
  "P2-02-migration-four-vs-five-steps": { path: "/migrate", width: 1440, act: click("[data-testid=new-migration]") },
  "P2-03-feedback-inbox-sparse": { path: "/feedback", width: 1440, wait: "[data-testid=feedback-inbox]" },
  "P2-04-explorer-icon-rail": { path: "/explorer", width: 1440, wait: "[data-testid=event-row]" },
  "P2-05-traces-first-open-chrome": { path: "/traces", width: 1440, wait: "[data-testid=trace-results]" },
  "P2-06-mobile-feedback-picture": { path: "/", width: 390, act: async (p) => { await p.keyboard.press("Alt+Shift+F"); await p.getByTestId("feedback-form").waitFor(); await p.getByTestId("feedback-text").fill("The Home page shows an empty health list"); await p.getByTestId("capture").click(); await p.getByTestId("shot-preview").waitFor({ timeout: 25000 }); await p.waitForTimeout(500); } },
  "P2-07-mobile-extensions-tabs-targets": { path: "/admin/extensions", width: 390, wait: "button[aria-label^='Actions for']" },
  // X25 pass 2, lane F: the "after" pictures of X25.21 to X25.24 (docs/ux/review3/fixes-f/; the "before" are the P2-02, P2-04 and P2-07 shots)
  "F-21-migration-tiles": { path: "/migrate", width: 1440, wait: "[data-testid=start-source-prometheus]" },
  "F-21-migration-wizard-from-tile": { path: "/migrate", width: 1440, act: async (p) => { await p.locator("[data-testid=start-source-prometheus]").click(); await p.locator("[data-testid=next-1]").waitFor(); await p.waitForTimeout(300); } },
  "F-21-migration-tiles-390": { path: "/migrate", width: 390, wait: "[data-testid=start-source-prometheus]" },
  "F-22-explorer-rail-label": { path: "/explorer", width: 1440, wait: "[data-testid=event-row]", act: async (p) => { await p.locator("#nb-nav .nb-nav-item[aria-label='Migration']").hover(); await p.locator("[data-testid=rail-tip]").waitFor(); } },
  "F-23-mobile-extensions-grouped": { path: "/admin/extensions", width: 390, wait: "button[aria-label^='Actions for'], [data-testid^=group-]" },
  "F-23-mobile-tabs-cue": { path: "/admin/extensions", width: 390, wait: "[role=tablist]" },
  "F-24-policy-menu-current": { path: "/admin/extensions", width: 1440, act: async (p) => { await p.locator("button[aria-label^='Actions for']").first().click(); await p.locator("[role=menuitemradio]").first().waitFor(); } },
  "P2-02-topbar-feedback-390": { path: "/", width: 390, wait: "[data-testid=topbar-feedback]" },
  "P2-02-topbar-feedback-1440": { path: "/", width: 1440, wait: "[data-testid=topbar-feedback]" },
  "U10-mobile-datasource-form": { path: "/settings/datasources", width: 390, act: click("[data-testid=ds-add]") },
};
