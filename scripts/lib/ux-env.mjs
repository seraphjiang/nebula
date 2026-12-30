// Boots the real nebula binary with fake data sources and the first-party extensions, for scripts/ux-metrics.mjs and
// scripts/ux-capture.mjs. Loopback only; `stop()` stops everything that was started. Same seed as scripts/ux-shots.mjs.
import { chromium } from "@playwright/test";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { startServer, installExtension, installCoreExtensions } from "../../tests/harness/server.mjs";
import { httpLogin } from "../../tests/harness/auth.mjs";
import { startFakeTraces } from "../../tests/harness/faketrace.mjs";
import { startFakeProm } from "../../tests/harness/fakeprom.mjs";
import { ALLOW_LOOPBACK } from "../../tests/harness/fakedata.mjs";
import { root } from "../../tests/harness/env.mjs";
import { captureRoots } from "../../tests/e2e/lib.mjs";

export function chromiumPath() {
  if (process.env.NEBULA_CHROMIUM) return process.env.NEBULA_CHROMIUM;
  const cache = process.env.PLAYWRIGHT_BROWSERS_PATH ?? join(homedir(), ".cache/ms-playwright");
  if (!existsSync(cache)) return undefined;
  const d = readdirSync(cache).filter((x) => /^chromium-\d+$/.test(x)).sort().pop();
  const p = d && join(cache, d, "chrome-linux64/chrome");
  return p && existsSync(p) ? p : undefined;
}

const OPTIONAL = ["hello-ext", "dashboards", "search", "agent-sample", "explorer", "trace", "metrics", "sample-data", "alerting", "devtools", "migrate"];
const IDS = { "hello-ext": "nebula.hello", dashboards: "nebula.dashboards", search: "nebula.search", "agent-sample": "nebula.agent-sample", explorer: "nebula.explorer", trace: "nebula.trace", metrics: "nebula.metrics", "sample-data": "nebula.sample-data", devtools: "nebula.devtools", migrate: "nebula.migrate", alerting: "nebula.alerting" };
const grants = (e) => JSON.parse(readFileSync(join(root, "extensions", e, "nebula.json"), "utf8")).permissions ?? [];

/** Boot a "full" workspace (extensions installed, two data sources, two dashboards) and a "bare" one (nothing installed). */
export async function bootEnv({ exts = OPTIONAL.filter((e) => e !== "devtools" && e !== "migrate"), withBare = true, seedFeedback = true, sandboxPack = false } = {}) {
  process.env.NEBULA_UI_BIN ||= process.env.NEBULA_BIN || join(root, "bin/nebula");
  const fakeT = await startFakeTraces(), fakeP = await startFakeProm();
  // the harness picks a free port and starts the binary on it: another process can take it in between (EADDRINUSE), so try again
  const start = async (opts) => { for (let i = 0; ; i++) { try { return await startServer(opts); } catch (e) { if (i >= 3 || !/address already in use/.test(String(e.message))) throw e; } } };
  const full = await start({ env: ALLOW_LOOPBACK, extensions: exts, ...(sandboxPack ? { fixtures: [join(root, "tests/e2e/fixtures/viz-sbx-benign")] } : {}) }); // X25.58: a third party pack that runs in the sandbox frame
  const bare = withBare ? await start({ env: ALLOW_LOOPBACK, extensions: [] }) : null;
  const tokenFull = (await httpLogin(full.url, "admin", "acme")).token;
  const api = (srv, tok) => async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + tok, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: body && JSON.stringify(body) });
    const t = await r.text(); if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`); return t ? JSON.parse(t) : null;
  };
  for (const e of exts) await installExtension(full.url, tokenFull, IDS[e], grants(e)).catch((x) => console.error("install", e, String(x).slice(0, 120)));
  const A = api(full, tokenFull);
  if (sandboxPack) { await A("POST", "/v1/extensions", { id: "acme.viz-sbx-benign", allowUnsigned: true }); await A("PATCH", "/v1/extensions/acme.viz-sbx-benign", { policy: "default-on", grantPermissions: ["viz:render", "kv"] }); }
  await A("POST", "/v1/datasources", { name: "otel-logs", type: "opensearch", config: { baseUrl: fakeT.url } }).catch((x) => console.error(String(x).slice(0, 200)));
  await A("POST", "/v1/datasources", { name: "prometheus", type: "prometheus", config: { baseUrl: fakeP.url } }).catch((x) => console.error(String(x).slice(0, 200)));
  await installCoreExtensions(full.url, tokenFull).catch((x) => console.error("core", String(x).slice(0, 160)));
  // a realistic inbox: five items sent through the API (X25.19 measures the inbox with rows, not with one)
  if (seedFeedback) for (const [category, text, route] of [["bug", "The Home page shows an empty health list", "/"], ["idea", "Let me pin a time range to a dashboard", "/dashboards"], ["question", "Where do I add a Grafana dashboard?", "/migrate"], ["bug", "Trace waterfall labels are cut off on a phone", "/traces"], ["idea", "A theme switch in the top bar", "/"]])
    await A("POST", "/v1/feedback", { category, text, route }).catch((x) => console.error("seed feedback", String(x).slice(0, 160)));
  // X41.3: a couple of workflows so the Workflows list and editor are measured with rows and steps, not an empty state (waits and a check only: no data source needed)
  const wfDef = (id, title, steps) => ({ format: 1, id, title, run: { as: { kind: "user" }, maxRuntimeMs: 120000 }, triggers: [{ type: "manual" }, { type: "api" }], steps });
  for (const d of [
    wfDef("refresh-latency", "Refresh the latency dashboard", [{ id: "settle", type: "wait", durationMs: 500 }, { id: "check", type: "decision", cases: [{ when: "1 == 1", steps: [{ id: "pause", type: "wait", durationMs: 200 }] }], otherwise: [{ id: "stop", type: "fail", message: "Nothing to do" }] }]),
    wfDef("nightly-check", "Nightly check", [{ id: "pause-a", type: "wait", durationMs: 200 }]),
  ]) await A("POST", "/v1/workflows", d).catch((x) => console.error("seed workflow", String(x).slice(0, 160)));
  // seeded dashboards point at the real Prometheus source with real queries (X25.25: panels that fail to load measured an error state, not a dashboard)
  const dsIds = Object.fromEntries(((await A("GET", "/v1/datasources").catch(() => ({ items: [] }))).items ?? []).map((d) => [d.name, d.id]));
  const QUERIES = ["sum by (service) (rate(http_requests_total[5m]))", "process_cpu_usage", "sum(rate(http_requests_total[5m]))"];
  const board = (id, name, panels) => ({ id, name, timeRange: { from: "now-1h", to: "now" }, updatedAt: new Date(Date.now() - 3600e3).toISOString(), panels: panels.map(([x, y, w, h], i) => ({ id: "p" + i, title: ["Request rate", "CPU usage", "Total throughput"][i] ?? "Panel " + (i + 1), datasourceId: dsIds.prometheus ?? "x", query: { type: "range", expr: QUERIES[i % QUERIES.length] }, viz: "timeseries", x, y, w, h })) });
  for (const b of [board("checkout-health", "Checkout health", [[0, 0, 6, 4], [6, 0, 6, 4], [0, 4, 12, 3]]), board("payments", "Payments latency", [[0, 0, 12, 4]])])
    await A("PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:" + b.id, { value: b }).catch((x) => console.error("seed", String(x).slice(0, 160)));
  const browser = await chromium.launch({ executablePath: chromiumPath() });
  let bareToken;
  /** A fresh signed-in browser context (open shadow roots so locators reach extension UIs). opts: width, height, theme, video {dir,size}. */
  async function context({ width = 1440, height, theme = "light", bare: useBare = false, video, anon = false } = {}) {
    const srv = useBare ? bare : full;
    const tok = useBare ? (bareToken ??= (await httpLogin(bare.url, "admin", "acme")).token) : tokenFull;
    const ctx = await browser.newContext({ viewport: { width, height: height ?? (width <= 480 ? 844 : 900) }, colorScheme: theme, deviceScaleFactor: 1, ...(video ? { recordVideo: { dir: video.dir, size: video.size } } : {}) });
    if (anon) await ctx.addInitScript((th) => { try { localStorage.setItem("nebula.theme", th); } catch { /* blocked */ } }, theme);
    else await ctx.addInitScript(([t, th]) => { try { sessionStorage.setItem("nebula.token", t); localStorage.setItem("nebula.theme", th); } catch { /* storage may be blocked */ } }, [tok, theme]);
    await captureRoots(ctx, { forceOpen: true });
    return { ctx, url: srv.url };
  }
  return {
    full, bare, browser, context, url: full.url, promUrl: fakeP.url, bareUrl: bare?.url,
    async stop() { await browser.close(); await full.stop(); await bare?.stop(); await fakeT.stop(); await fakeP.stop(); },
  };
}

/** Wait until the shell and the routed page have settled. */
export async function ready(p) {
  await p.waitForSelector("html[data-ready]", { timeout: 15000 });
  await p.locator(".nb-route-loading").waitFor({ state: "detached", timeout: 8000 }).catch(() => {});
}
