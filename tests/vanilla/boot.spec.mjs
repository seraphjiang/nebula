// Vanilla Nebula: the platform with no extensions. It must boot, sign people in, say clearly that there is nothing to show,
// and keep its administration screens working and accessible. The error gate (any console error, failed request or HTTP
// error fails a test) is on for every test here.
import { test, expect } from "../harness/fixtures.mjs";

test.describe("vanilla core", () => {
  test("health and boot payload: no extensions, no import map entries", async ({ request, baseURL, apiAs }) => {
    const h = await request.get(baseURL + "/healthz");
    expect(h.ok()).toBe(true);
    expect((await h.json()).status).toBe("ok");
    const boot = await (await (await apiAs("admin")).get("/v1/boot")).json();
    expect(boot.extensions).toEqual([]);
    expect(boot.importMap.imports).toEqual({});
    expect(boot.user.roles).toContain("admin");
  });

  test("home says there is nothing here yet, and the nav holds only core entries", async ({ asRole }) => {
    const page = await asRole("admin");
    await page.goto("/");
    await page.waitForSelector("html[data-ready]");
    // X25.33: Home no longer lists apps (the sidebar does); an empty workspace says there is no data source to connect yet
    await expect(page.getByText("No data sources yet")).toBeVisible();
    await expect(page.getByText(/Connect one to start exploring/i)).toBeVisible();
    const links = await page.locator('nav[aria-label="Main"] a').evaluateAll((as) => as.map((a) => a.getAttribute("href")));
    // Home, My extensions and the admin screens: nothing from an extension
    expect(links.sort()).toEqual(["/", "/admin/extensions", "/me/extensions", "/notices", "/settings"].sort());
    await expect(page).toHaveTitle(/Nebula/);
  });

  test("a viewer sees no administration entries", async ({ asRole }) => {
    const page = await asRole("viewer");
    await page.goto("/");
    await page.waitForSelector("html[data-ready]");
    const links = await page.locator('nav[aria-label="Main"] a').evaluateAll((as) => as.map((a) => a.getAttribute("href")));
    expect(links.some((l) => l.startsWith("/admin"))).toBe(false);
    await expect(page.getByText("No data sources yet")).toBeVisible();
    await expect(page.getByText("Ask an administrator to connect one.")).toBeVisible();
  });

  test("My extensions explains it (admin and viewer get different advice)", async ({ asRole }) => {
    const admin = await asRole("admin");
    await admin.goto("/me/extensions");
    await expect(admin.getByText("No extensions yet")).toBeVisible();
    await expect(admin.getByText(/Install and approve some under Extensions/)).toBeVisible();
    const viewer = await asRole("viewer");
    await viewer.goto("/me/extensions");
    await expect(viewer.getByText(/Ask an administrator/)).toBeVisible();
  });

  test("data sources are managed by an extension: vanilla core says to install it, from the old route and from Settings", async ({ asRole }) => {
    const page = await asRole("admin");
    await page.goto("/admin/datasources");
    await page.waitForSelector("html[data-ready]");
    await expect(page.getByTestId("extension-missing")).toContainText("Install the Datasources extension");
    await page.goto("/settings?tab=datasources");
    await page.waitForSelector("html[data-ready]");
    await expect(page.getByTestId("settings-datasources-missing")).toContainText("Install the Datasources extension");
  });

  test("the extension manager is reachable for an admin: installed, store, revocations, audit and settings tabs", async ({ asRole }) => {
    const page = await asRole("admin");
    await page.goto("/");
    await page.waitForSelector("html[data-ready]");
    await page.locator('nav a[href="/admin/extensions"]').click();
    await expect(page.getByText("Nothing is installed yet")).toBeVisible();
    for (const tab of ["Store", "Revocations", "Audit log", "Trust"]) {
      await page.getByRole("tab", { name: tab }).click();
      await expect(page.getByRole("tab", { name: tab, selected: true })).toBeVisible();
    }
    await expect(page.getByText("Trusted publisher keys")).toBeVisible();
  });

  test("an unknown page is a clear not-found, not a blank screen", async ({ asRole }) => {
    const page = await asRole("admin");
    await page.goto("/no/such/page");
    await expect(page.getByText("Page not found")).toBeVisible();
  });

  test("the first paint loads no extension code and stays within the core size budget", async ({ asRole }) => {
    const page = await asRole("admin");
    const reqs = [];
    page.on("response", async (r) => { const u = new URL(r.url()); if (u.origin === new URL(r.url()).origin) reqs.push({ path: u.pathname, req: r.request() }); });
    await page.goto("/");
    await page.waitForSelector("html[data-ready]");
    await page.waitForLoadState("networkidle");
    expect(reqs.filter((r) => /^\/(_ext|ext)\//.test(r.path) && r.path !== "/ext/_session").map((r) => r.path), "no extension asset may be requested").toEqual([]);
    let bytes = 0;
    for (const r of reqs) { const s = await r.req.sizes().catch(() => null); if (s) bytes += s.responseBodySize; }
    console.log(`# vanilla first paint: ${reqs.length} requests, ${bytes} B on the wire`);
    // Compressed bytes on the wire; raise the budget deliberately, in the same commit as the change that needs it.
    expect(bytes).toBeLessThanOrEqual(BUDGET_WIRE_BYTES);
  });
});

// Measured 68.7 KB on the wire (29 requests: shell, kit styles, themes, boot calls) with no extension; headroom about 15%.
// X21 UX pass: 126.1 KB measured = 77.6 KB of code and styles (kit stylesheet, Home v2, the lazy palette chunk loaded with the agent panel) plus the 48.4 KB bundled UI font
// (shell/fonts/inter-latin.woff2, preloaded, cached for a year); budget 135 KB.
// X23 + X21.9 merge (kit seal, kit mode, sign-in and nav work in the shell): measured 135.6 KB; budget 138 KB.
// X26.1 (shell services for extensions: openDialog, page capture and context hooks, client error log): measured 138.4 KB; budget 141 KB.
// R36-01..03 (token snapshot, trusted-input listener, guard wiring, dialog rate limit in app.ts): measured 141.1 KB; budget 142 KB.
// X25.20 + X25.22..24 (lanes G and F merged): measured about 142.6 KB each alone; budget 145 KB.
// X28 G2 (merged visualization lanes: the host.ts ctx.viz gate, the loader call in app.ts; the registry itself is a lazy chunk): measured 145.3 KB; budget 147 KB.
// X30.1 (help hook in the shell: loadHelp, the help icon, the registry chunk is not fetched without a help viewer) on top of main: on top of main (145.3 KB): measured about 145.5 KB; the budget stays 147 KB.
// X25.34..40: toast hold cap, Select groups, scan sentence: measured 147,014 B; budget 147.5 KB.
// X33.2 (journey telemetry): the shell hooks add about 1 KB; the harness runs in test mode, where telemetry.journey.mode defaults to local, so the lazy recorder chunk (about 3 KB) is
// fetched too. With the mode off (production default) only the hooks are paid. Measured 151,465 B; budget 152 KB.
// X25.54 (lane C): the 40 px touch rules in ui.css and the shell kit (about 0.6 KB on the wire); measured 152,063 B; budget 153 KB.
// X39 (observability density tokens in the kit stylesheet): measured 153.3 KB on the wire against 152 KB; budget 155 KB.
// R75-01, R77 (the SDK host guard covers the service identity, trigger key and agent routes) and the UX pass 8 to 9 shell changes (sign out button, 501 text): measured 155,002 B on the wire against 155,000; budget 156 KB.
// X34.2d-3, X45.3b, R92-04 (the ctx.alerts host code and its guard, the center:admin guard, permission texts in the initial app): measured 156,618 B on the wire against 156,000; budget 157 KB.
const BUDGET_WIRE_BYTES = 145_300; // p153a shell-gzip-diet (sdk.js shares chunks with the shell, boot.js minified, data.css text no longer in the lazy admin chunk): 145,265 B measured over 60 requests (brotli on the wire, first paint does not load the lazy chunks the diet shrank, so the wire size did not fall; three more small chunk requests), kept at 145,300. Before that: p149a (X25.p50-1 lastMessageText sentences, RouteDef.title, the nav id cap): 145,042 B measured over 57 requests, 145,000 -> 145,300. Before that: p146a (R197-01/02/04: shell nav caps, prepareMessage, Tabs lookup): 144,865 B measured, 144,700 -> 145,000. Before that: p145a merged on p144a (tab-bar fade, four kit icons): 144,379 B measured, 144,400 -> 144,700. Before that: p144a (R196-01..03: typed register checks and nav cap in the SDK host, nav-safe, own-key lookups, the context freeze, the chat block error boundary): 144,166 B measured, 143,500 -> 144,400. Before that: p143a (R195-01/02: icon lookup by own property in the kit, nav isolation, registration snapshots): 143,269 B measured, 143,100 -> 143,500. Before that: p142a (R194-01 host text checks, plain() at the dock render points, the focus fallback): 142,841 B measured, 142,500 -> 143,100. Before that: p141b (X25.p45-1/2/3: focus-return module, Panels menu key queue, focus restore): 142,385 B measured over 57 requests, 142,200 -> 142,500. Before that: p141a merged on main (the Panels menu click, key and arrow handling): 142,003 B measured in batch 203 (141,973 B in the lane; gzip shifts a few bytes between builds), 142,000 -> 142,200 for headroom.
// earlier: 142_000; p141a (R192/X25.p44-1: Panels menu arrow-key navigation, composed-path outside click; first paint): 141,973 B measured, 141,800 -> 142,000. Before that: p139a (X25.p42-3/p43-1: the Panels menu in the dock header, the dock focus and Escape handling in the shell; both ship in the first paint): 141,748 B measured, 141,100 -> 141,800.
// earlier: 141_100; p137a merged on main (p136a print and refusal text plus the framed key space guard): 141,047 B measured, 141,000 -> 141,100. // p137a (G3.1 slice 3: the framed key space guard in the SDK host and the registerFramedPanels call in app.js; the panel code is in the lazy page frame chunk, off the first paint): 140,938 B measured, 140,900 -> 141,000. // p131a+p132a merged (R187 guards, the failed-load block and print rules in the shell): 140,750 B measured, 140,500 -> 140,900. // p131a (R187: the route guard keeps a third party under its own pages, exclusive declared ids): 140,431 B measured, 140,400 -> 140,500. // p129a merged on the p130a diet (R186 registration guards in the SDK host): 140,296 B measured, 140,200 -> 140,400. // p130a shell-gzip-diet (the build minifies the stylesheets it embeds): 139,906 B measured, 143,300 -> 140,200 (lowered). // p128a (deferred loading state, short palette titles and palette focus, merged with p127a): 143,079 B measured, 142,600 -> 143,300. // p127a (R185: the canonical route and namespace rules, the registerCommand guard and the onRoute tie in the shell bundle): 142,485 B measured, 141,800 -> 142,600. // p126a (R184 hardening: loading every matching deferred extension, the stub guard and the shared load helper in shell/app.ts): 141,731 B measured, 141,500 -> 141,800. // p124a (G5.1 activation events: the deferral glue in shell/app.ts; the activation module is a lazy chunk): 141,419 B measured, 141,300 -> 141,500. // p115a merged on main (ctx.objects in the SDK host) on top of p114a: 141,010 B measured, 141,000 -> 141,300. p114a (X25.p34 clip, the Go to your settings button, the role-aware notice; R179-03 kv:read wording): 140,500 -> 141,000 (measured 140,508). p110a (X25.p32: plain permission words, the held toast, the crumb wrap CSS in app.js and shell.css): 140,000 -> 140,500 (measured 140,026). p108b (G9.2: the form CSS in the kit stylesheet and ApiError.details; the form is a lazy chunk off the first paint): 139,500 -> 140,000 (measured 139,686). p106b (R175 consent key and owner text in app.js): 139,100 -> 139,500. p103c (X25.p31 toasts around a framed command): 138,800 -> 139,100. p103b (R174 first-run confirm and evaluator fallback in app.js): 138,300 -> 138,800. p101a (G3.1 slice 2: framed command registration in app.js): 137,900 -> 138,300, to be re-measured by the vanilla group. p100a+p100b+p100c merged: 137,513 B measured before p100c, 137,500 -> 137,900. Earlier: // p100a (G6.2: the `when` hooks in app.js): 137,430 B measured, 137,200 -> 137,500. Earlier: p99b (X25.p28-1..3: the third-party marker and the labelled bar in shell.css and app.js): 137,090 B measured, 137,000 -> 137,200. Earlier: X48.1 (the kit stylesheet text is no longer a second copy inside the scripts: shell.css is the page's own sheet and the shadow roots copy from it): 135,958 B measured against 146,297 before; budget 147,000 -> 137,000. Earlier: p63a (notice inbox: Notices nav entry, Home notices list, tries-left and lock sentences in the shell responses): 146,497 B measured against 144,000; budget 144,000 -> 147,000. Earlier: // p65a (merged p61a and p62a on main: the Retry-After and held-back wording on sign-in, the step-up and inbox text, Home and Settings call the audit verify route and show its answer, shell and boot responses): 143,817 B measured against 141,900; budget 141,900 -> 144,000. The p65a backend change itself adds under 30 B (the `cached` field). Earlier: // p40a (shell views carry Retry-After, the LoadError countdown component; shell gzip +465 B): 141,774 B measured against 141,700; budget 141,700 -> 141,900. Earlier: // p20a (Retry-After in the SDK host and the kit ErrorState countdown, the phone crumb title): 141,584 B measured against 141,500; budget 141,700. Earlier: // R124-01 (the font STAT table is dropped as the script says): 141,386 B measured against 141,600, budget 141,600 -> 141,500. Earlier: // // R123-04 (the font keeps its copyright, version and licence name entries, +296 B): 141,454 B measured against 141,300, budget 141,300 -> 141,600. Earlier: // // X2.shell-diet (the bundled Inter font subset to wght 400-700 and the features the product uses, 48,444 -> 28,064 B, preloaded): 141,158 B measured against 161,700, budget 161,700 -> 141,300. Earlier: // // p17a/p17b/p17c merged (second administrator wording, canReadJob in the shared group sentence): 161,606 B measured against 161,600; budget 161,700. Earlier: // R118-01 to R118-04 and R118-02/03 (the unknown sentence, the corrected automatic run wording and the block key and digest in the first-paint shell): 161,367 B measured against 161,200, budget 161,200 -> 161,600; // R117-01 to R117-05 (the unknown, paused and rate sentences read from the shell) on top of R116-04/06: 160,849 B measured against 160,800, budget 160,800 -> 161,200; // R116-04/R116-06 (the no-click action list in the approve dialog and the stable block id in the first-paint shell): 160,579 B measured against 160,200, budget 160,200 -> 160,800; // X25.p16-2 (the shared group-state module: one sentence per group state, read by Home in the first-paint shell): 159,982 B measured against 159,400, budget 159,400 -> 160,200; // M7.4, R115-01/R115-02/R115-03 and R116-01 (the Result block, the fail-closed schema validator and the reviewed safe action rule in the first-paint shell): 159,223 B measured against 158,800, budget 158,800 -> 159,400; // X25.p15-11 (the unchecked count in the first-paint shell): 158,652 B measured against 158,600, budget 158,600 -> 158,800; // R106-01/R106-04 and M2b.6 (the draft note and the SDK ask guard in the first-paint shell): 158,457 B measured against 158,400, budget 158,400 -> 158,600; // ux-p14b (R101-05 rule fetch, Center enabled flag in the shell): 158,225 B measured against 158,200, budget 158,200 -> 158,400; // X25.p14-1 (shell/firing.ts reads the groups as well: the honest 'nothing is being checked' line on Home and the nav badge tooltip): 158,016 B measured against 157,700, budget 157,700 -> 158,200; // R94-02, R94-03, R96-04 (the notify and routing policy guards and pathSegments in the SDK host): 157,524 B measured against 157,500, budget 157,500 -> 157,700; // X25.p13-2 (shell/firing.ts: the firing count on Home and the Alerting nav badge) and X25.p13-9 (ctx.permissions in the SDK host): 157,402 B measured against 157,000, budget 157,000 -> 157,500 // p125b (batch 188, (batch 188: p125a Home link word, top bar own-heading rule and the objects file text in the shell): 141,595 B measured, 141,500 -> 141,700.)

test.describe("vanilla accessibility, light and dark", () => {
  const screens = [["home", "/"], ["my extensions", "/me/extensions"], ["installed", "/admin/extensions"], ["not found", "/no/such/page"]];
  for (const scheme of ["light", "dark"]) {
    for (const [name, path] of screens) {
      test(`${name} (${scheme}) has no serious axe violations`, async ({ asRole, a11y }) => {
        const page = await asRole("admin");
        await page.emulateMedia({ colorScheme: scheme });
        await page.goto(path);
        await page.waitForSelector("html[data-ready]");
        await page.locator("main").waitFor();
        await page.waitForTimeout(200);
        await a11y(page);
      });
    }
  }
  test("the extension manager tabs have no serious axe violations", async ({ asRole, a11y }) => {
    const page = await asRole("admin");
    await page.goto("/admin/extensions");
    for (const tab of ["Installed", "Store", "Revocations", "Audit log", "Trust"]) {
      await page.getByRole("tab", { name: tab }).click();
      await page.waitForTimeout(150);
      await a11y(page);
    }
  });
});
