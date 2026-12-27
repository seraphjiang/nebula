// Screenshot registry for the findings of docs/UX-REVIEW-3.md: id -> how to reproduce the screen. Run
//   node scripts/ux-capture.mjs shot all      (writes docs/ux/review3/shots/<id>.jpg)
// A finding that is a UI defect has a shot here; a flow problem has a video of the flow of the same name in ux-flows.mjs (video <flow>).
const click = (sel) => async (p) => { await p.locator(sel).first().click(); await p.waitForTimeout(900); };
export const SHOTS = {
  "U01-modal-clipped": { path: "/settings/datasources", width: 1440, act: click("[data-testid=ds-add]") },
  "U02-modal-scrim-host-only": { path: "/admin/extensions", bare: true, width: 1440, act: async (p) => { await p.locator("[role=tab]:text-is('Store')").click(); await p.locator("button:text-is('Install')").click(); await p.waitForTimeout(900); } },
  "U03-toast-covers-action": { path: "/admin/extensions", bare: true, width: 1440, act: async (p) => { await p.locator("[role=tab]:text-is('Store')").click(); await p.locator("button:text-is('Install')").click(); await p.locator("[role=dialog] input[type=checkbox]").click(); await p.locator("[role=dialog] button:text-is('Install')").click(); await p.waitForTimeout(900); } },
  "U04-settings-read-only": { path: "/settings", width: 1440, wait: "[role=tablist]" },
  "U05-token-not-implemented": { path: "/settings", width: 1440, act: async (p) => { await p.locator("[role=tab]:has-text('API tokens')").click(); await p.waitForTimeout(900); } },
  "U06-ds-form-17-fields": { path: "/settings/datasources", width: 1440, act: async (p) => { await p.locator("[data-testid=ds-add]").click(); await p.locator("[data-testid=ds-type-prometheus]").click(); await p.waitForTimeout(700); } },
  "U07-my-extensions-long": { path: "/me/extensions", width: 1440, wait: "input[id^='sw-']" },
  "U08-dashboard-json-query": { path: "/dashboards/checkout-health?edit=1", width: 1440, act: click("button:has-text('Add panel')") },
  "U09-mobile-traces": { path: "/traces", width: 390, wait: "h1" },
  "U10-mobile-datasource-form": { path: "/settings/datasources", width: 390, act: click("[data-testid=ds-add]") },
};
