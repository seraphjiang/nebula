// Comparison screenshots of a locally running open-source Grafana (docs/UX-COMPARISON.md). For comparison only: nothing from
// Grafana is copied into the product. Start it on loopback yourself:
//   docker run -d --name nebula-dev-grafana --network host -e GF_SERVER_HTTP_ADDR=127.0.0.1 -e GF_SERVER_HTTP_PORT=<port> \
//     -e GF_AUTH_ANONYMOUS_ENABLED=true -e GF_AUTH_ANONYMOUS_ORG_ROLE=Admin grafana/grafana-oss:11.3.0
//   node scripts/ux-compare-grafana.mjs <port> <outDir> [--widths=1440,1024,390] [--themes=light,dark]
import { chromium } from "@playwright/test";
import { existsSync, readdirSync, mkdirSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";

const args = process.argv.slice(2);
const flag = (n, d) => (args.find((a) => a.startsWith(`--${n}=`)) || `--${n}=${d}`).split("=")[1].split(",");
const pos = args.filter((a) => !a.startsWith("--"));
const port = pos[0], out = resolve(pos[1] || "/tmp/grafana-shots");
if (!/^\d+$/.test(port || "")) throw new Error("usage: ux-compare-grafana.mjs <port> <outDir>");
const base = `http://127.0.0.1:${port}`;
mkdirSync(out, { recursive: true });
function chromiumPath() {
  if (process.env.NEBULA_CHROMIUM) return process.env.NEBULA_CHROMIUM;
  const cache = join(homedir(), ".cache/ms-playwright");
  const d = existsSync(cache) && readdirSync(cache).filter((x) => /^chromium-\d+$/.test(x)).sort().pop();
  const p = d && join(cache, d, "chrome-linux64/chrome");
  return p && existsSync(p) ? p : undefined;
}
const j = (m, p, b) => fetch(base + p, { method: m, headers: { "Content-Type": "application/json" }, body: b && JSON.stringify(b) }).then((r) => r.json());
const ds = (await j("GET", "/api/datasources"))[0];
const panel = (id, title, expr, x, y, type = "timeseries") => ({ id, title, type, gridPos: { x, y, w: 12, h: 8 }, datasource: { type: "prometheus", uid: ds.uid }, targets: [{ refId: "A", expr, datasource: { type: "prometheus", uid: ds.uid } }] });
const dash = await j("POST", "/api/dashboards/db", { overwrite: true, dashboard: { uid: "cmp-demo", title: "Service overview", time: { from: "now-1h", to: "now" }, panels: [
  panel(1, "Request rate", "sum by (job) (rate(prometheus_http_requests_total[5m]))", 0, 0), panel(2, "Goroutines", "go_goroutines", 12, 0),
  panel(3, "Heap in use", "go_memstats_heap_inuse_bytes", 0, 8), panel(4, "Scrape duration", "scrape_duration_seconds", 12, 8)] } });
const explore = `/explore?schemaVersion=1&panes=${encodeURIComponent(JSON.stringify({ a: { datasource: ds.uid, queries: [{ refId: "A", expr: "sum by (job) (rate(prometheus_http_requests_total[5m]))", datasource: { type: "prometheus", uid: ds.uid } }], range: { from: "now-1h", to: "now" } } }))}&orgId=1`;
const scenes = {
  home: { path: "/" },
  explore: { path: explore, wait: 2500 },
  dashboard: { path: "/d/cmp-demo/service-overview", wait: 3500 },
  "dashboards-empty": { path: "/dashboards?query=zzzz-nothing", wait: 1200 },
  datasources: { path: "/connections/datasources" },
  settings: { path: "/org" },
  admin: { path: "/admin/settings", wait: 1200 },
  palette: { path: "/", act: async (p) => { await p.keyboard.press("Control+k"); await p.waitForTimeout(700); } },
  "palette-typed": { path: "/", act: async (p) => { await p.keyboard.press("Control+k"); await p.waitForTimeout(400); await p.keyboard.type("explore"); await p.waitForTimeout(700); } },
  "not-found": { path: "/no/such/page" },
};
const browser = await chromium.launch({ executablePath: chromiumPath() });
let n = 0;
try {
  for (const w of flag("widths", "1440,1024,390").map(Number)) for (const theme of flag("themes", "light,dark")) {
    const ctx = await browser.newContext({ viewport: { width: w, height: w <= 480 ? 844 : 900 }, colorScheme: theme });
    for (const [name, s] of Object.entries(scenes)) {
      const p = await ctx.newPage();
      try {
        await p.goto(base + s.path + (s.path.includes("?") ? "&" : "?") + `theme=${theme}`, { waitUntil: "domcontentloaded" });
        await p.waitForTimeout(s.wait ?? 1800); if (s.act) await s.act(p);
        await p.screenshot({ path: join(out, `${name}-${theme}-${w}.png`) }); n++;
      } catch (e) { console.error("FAIL", name, theme, w, String(e.message).split("\n")[0]); }
      await p.close();
    }
    await ctx.close();
  }
} finally { await browser.close(); }
console.log(`${n} screenshots in ${out}`);
