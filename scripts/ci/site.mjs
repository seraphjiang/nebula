// Generate the static results site (GitHub Pages): latest CI and performance results, history of the last N runs,
// trend sparklines and SVG badges. No network access: previous data is read from --prev (a directory the workflow
// filled with the files of the currently published site, missing files are fine).
//
//   node scripts/ci/site.mjs --out site [--ci ci-results.json] [--perf perf-results.json] [--perf-compare compare.json]
//        [--size-history docs/perf/size-history.jsonl] [--size-report size-report.json]
//        [--diagrams docs/diagrams] [--prev prev-data] [--repo owner/name] [--commit SHA] [--branch main] [--run-url URL] [--max-history 50]
import { readFileSync, writeFileSync, mkdirSync, existsSync } from "node:fs";
import { join, dirname } from "node:path";
import { readdirSync } from "node:fs";
import { badgeSvg, covColor, htmlEsc, pushHistory } from "./lib.mjs";
import { flatten } from "../../tests/perf/lib.mjs";
import { parseHistory, TREND_GROUPS } from "../../tests/perf/size-lib.mjs";

const argv = process.argv.slice(2);
const val = (n, d) => { const i = argv.indexOf("--" + n); return i >= 0 ? argv[i + 1] : d; };
const readJson = (p) => { try { return p && existsSync(p) ? JSON.parse(readFileSync(p, "utf8")) : null; } catch { return null; } };

export function buildSite(o) {
  const files = {};
  const now = new Date().toISOString();
  const meta = { commit: o.commit ?? "", branch: o.branch ?? "", runUrl: o.runUrl ?? "", at: now };
  let ciLatest = o.prev.ciLatest, ciHist = o.prev.ciHistory ?? [];
  if (o.ci) {
    ciLatest = { ...o.ci, ...meta };
    ciHist = pushHistory(ciHist, { kind: "ci", ...meta, total: o.ci.total, passed: o.ci.passed, failed: o.ci.failed, skipped: o.ci.skipped, seconds: o.ci.seconds, coverage: o.ci.coverage?.total ?? null }, o.maxHistory);
  }
  let perfLatest = o.prev.perfLatest, perfHist = o.prev.perfHistory ?? [], perfCmp = o.prev.perfCompare;
  if (o.perf) {
    perfLatest = { ...o.perf, ...meta };
    perfCmp = o.perfCompare ?? null;
    perfHist = pushHistory(perfHist, { kind: "perf", ...meta, ok: perfCmp ? perfCmp.ok : true, metrics: flatten(o.perf) }, o.maxHistory);
  }
  if (ciLatest) files["data/ci-latest.json"] = ciLatest;
  files["data/ci-history.json"] = ciHist;
  if (perfLatest) files["data/perf-latest.json"] = perfLatest;
  if (perfCmp) files["data/perf-compare.json"] = perfCmp;
  files["data/perf-history.json"] = perfHist;

  const badges = {};
  badges["tests.svg"] = ciLatest ? (ciLatest.failed ? badgeSvg("tests", `${ciLatest.failed} failing`, "#c0392b") : badgeSvg("tests", `${ciLatest.passed} passing`, "#3c9d4e")) : badgeSvg("tests", "no data", "#888");
  badges["coverage.svg"] = ciLatest?.coverage ? badgeSvg("coverage", `${ciLatest.coverage.total}%`, covColor(ciLatest.coverage.total)) : badgeSvg("coverage", "no data", "#888");
  badges["perf.svg"] = perfLatest ? (perfCmp && !perfCmp.ok ? badgeSvg("perf budgets", "exceeded", "#c0392b") : badgeSvg("perf budgets", "ok", "#3c9d4e")) : badgeSvg("perf budgets", "no data", "#888");
  for (const [k, v] of Object.entries(badges)) files["badges/" + k] = v;

  files["index.html"] = page("Nebula CI results", "ci", ciPage(ciLatest, ciHist, o));
  files["perf.html"] = page("Nebula performance", "perf", perfPage(perfLatest, perfCmp, perfHist, o));
  const sizeHist = sizeEntries(o);
  if (sizeHist.length) { files["data/size-history.json"] = sizeHist; files["size.html"] = page("Nebula bundle and homepage size", "size", sizePage(sizeHist, o)); }
  Object.assign(files, diagramsFiles(o.diagramsDir));
  files[".nojekyll"] = "";
  return files;
}

/** The live architecture diagrams: the interactive single-file viewers (docs/diagrams/NN-*.html) plus diagrams/index.html,
 *  which embeds each in an iframe. The README links this page first. Missing directory: no diagrams, no error. */
export function diagramsFiles(dir) {
  if (!dir || !existsSync(dir)) return {};
  const stems = readdirSync(dir).filter((f) => /^\d\d-[a-z0-9-]+\.html$/.test(f)).map((f) => f.slice(0, -5)).sort();
  if (!stems.length) return {};
  const files = {};
  const items = stems.map((stem) => {
    files[`diagrams/${stem}.html`] = readFileSync(join(dir, stem + ".html"), "utf8");
    const src = readJson(join(dir, "src", stem + ".json"));
    return { stem, title: src?.meta?.title ?? stem, desc: src?.meta?.description ?? "" };
  });
  const body = `<p class="meta">Interactive and live (motion is on by default; the Live switch in each diagram pauses it). Hover or focus a node to trace its connections. Each diagram also opens full screen.</p>` +
    items.map(({ stem, title, desc }, i) => `<section aria-labelledby="h-${stem}"><h2 id="h-${stem}">${htmlEsc(title)}</h2>${desc ? `<p class="meta">${htmlEsc(desc)}</p>` : ""}
<p><a href="${stem}.html">Open ${htmlEsc(title)} full screen</a></p>
<iframe src="${stem}.html" title="${htmlEsc(title)} (interactive diagram)" loading="${i < 1 ? "eager" : "lazy"}" allowfullscreen sandbox="allow-scripts allow-same-origin" class="dg"></iframe></section>`).join("\n");
  files["diagrams/index.html"] = page("Nebula architecture diagrams", "diagrams", body, "../",
    ".dg{display:block;width:100%;height:min(75vh,640px);min-height:420px;border:1px solid var(--line);border-radius:8px;background:var(--card)}main{max-width:1200px}");
  return files;
}

const fmt = (n, d = 1) => (typeof n === "number" ? (Math.abs(n) >= 1000 ? Math.round(n).toLocaleString("en-US") : String(Math.round(n * 10 ** d) / 10 ** d)) : "");
const ago = (iso) => (iso ? iso.replace("T", " ").replace(/\.\d+Z$/, "Z") : "");
const commitLink = (o, c) => (c ? (o.repo ? `<a href="https://github.com/${htmlEsc(o.repo)}/commit/${htmlEsc(c)}"><code>${htmlEsc(c.slice(0, 7))}</code></a>` : `<code>${htmlEsc(c.slice(0, 7))}</code>`) : "");

export function sparkline(values, w = 120, h = 24) {
  const v = values.filter((x) => typeof x === "number");
  if (v.length < 2) return "";
  const lo = Math.min(...v), hi = Math.max(...v), span = hi - lo || 1;
  const pts = values.map((x, i) => (typeof x === "number" ? `${((i / (values.length - 1)) * (w - 2) + 1).toFixed(1)},${(h - 2 - ((x - lo) / span) * (h - 4)).toFixed(1)}` : null)).filter(Boolean).join(" ");
  return `<svg class="spark" width="${w}" height="${h}" viewBox="0 0 ${w} ${h}" role="img" aria-label="trend over the last ${values.length} runs"><polyline fill="none" stroke="currentColor" stroke-width="1.5" points="${pts}"/></svg>`;
}

function ciPage(latest, hist, o) {
  if (!latest) return "<p>No test results have been published yet.</p>";
  const rows = Object.entries(latest.groups ?? {}).map(([g, a]) => `<tr><td>${htmlEsc(g)}</td><td class="n">${a.passed}</td><td class="n ${a.failed ? "bad" : ""}">${a.failed}</td><td class="n">${a.skipped}</td><td class="n">${fmt(a.seconds)}</td></tr>`).join("");
  const fails = (latest.failures ?? []).map((f) => `<details><summary><b>${htmlEsc(f.group)}</b> ${htmlEsc(f.name)}</summary><pre>${htmlEsc(f.detail || f.message)}</pre></details>`).join("");
  const slow = (latest.slowest ?? []).map((s) => `<tr><td>${htmlEsc(s.name)}</td><td>${htmlEsc(s.group)}</td><td class="n">${fmt(s.time, 2)}</td></tr>`).join("");
  const cov = latest.coverage ? `<h2>Go coverage: ${latest.coverage.total}%</h2><table><thead><tr><th>Package</th><th class="n">Statements</th><th class="n">Coverage</th></tr></thead><tbody>${latest.coverage.packages.map((p) => `<tr><td>${htmlEsc(p.name)}</td><td class="n">${p.statements}</td><td class="n">${p.percent}%</td></tr>`).join("")}</tbody></table>` : "";
  const h = [...hist].reverse().map((e) => `<tr><td>${ago(e.at)}</td><td>${commitLink(o, e.commit)} ${htmlEsc(e.branch ?? "")}</td><td class="n">${e.passed}</td><td class="n ${e.failed ? "bad" : ""}">${e.failed}</td><td class="n">${e.coverage ?? ""}</td><td class="n">${fmt(e.seconds)}</td><td>${e.runUrl ? `<a href="${htmlEsc(e.runUrl)}">run</a>` : ""}</td></tr>`).join("");
  return `<p class="status ${latest.failed ? "bad" : "good"}">${latest.failed ? `${latest.failed} of ${latest.total} tests failed` : `All ${latest.passed} tests passed`}${latest.skipped ? `, ${latest.skipped} skipped` : ""}</p>
<p class="meta">Commit ${commitLink(o, latest.commit)} on ${htmlEsc(latest.branch || "")}, ${ago(latest.at)}. ${latest.runUrl ? `<a href="${htmlEsc(latest.runUrl)}">Workflow run</a>.` : ""} Raw data: <a href="data/ci-latest.json">ci-latest.json</a>, <a href="data/ci-history.json">ci-history.json</a>.</p>
<h2>Suites</h2><table><thead><tr><th>Suite</th><th class="n">Passed</th><th class="n">Failed</th><th class="n">Skipped</th><th class="n">Seconds</th></tr></thead><tbody>${rows}</tbody></table>
${fails ? `<h2>Failures</h2>${fails}` : ""}
<h2>Slowest tests</h2><table><thead><tr><th>Test</th><th>Suite</th><th class="n">Seconds</th></tr></thead><tbody>${slow}</tbody></table>
${cov}
<h2>History (last ${hist.length} runs)</h2><table><thead><tr><th>When (UTC)</th><th>Commit</th><th class="n">Passed</th><th class="n">Failed</th><th class="n">Cov %</th><th class="n">Seconds</th><th></th></tr></thead><tbody>${h}</tbody></table>`;
}

function perfPage(latest, cmp, hist, o) {
  if (!latest) return "<p>No performance results have been published yet. They come from the nightly and manual perf workflow.</p>";
  const m = latest.machine ?? {};
  const keys = Object.keys(hist.at(-1)?.metrics ?? flatten(latest));
  const rows = keys.map((k) => {
    const series = hist.map((e) => e.metrics?.[k]);
    const cur = series.at(-1);
    const nums = series.filter((x) => typeof x === "number");
    const bad = cmp?.violations?.some((v) => v.key === k);
    return `<tr class="${bad ? "badrow" : ""}"><td><code>${htmlEsc(k)}</code></td><td class="n">${fmt(cur, 3)}</td><td class="n">${fmt(Math.min(...nums), 3)}</td><td class="n">${fmt(Math.max(...nums), 3)}</td><td>${sparkline(series)}</td></tr>`;
  }).join("");
  const viol = cmp && !cmp.ok ? `<h2>Budget violations</h2><ul>${cmp.violations.map((v) => `<li><code>${htmlEsc(v.key)}</code> = ${htmlEsc(v.value ?? "n/a")}: ${htmlEsc(v.note)}</li>`).join("")}</ul>` : "";
  return `<p class="status ${cmp && !cmp.ok ? "bad" : "good"}">${cmp && !cmp.ok ? `${cmp.violations.length} budget violation(s)` : "All performance budgets met"}</p>
<p class="meta">Commit ${commitLink(o, latest.commit)}, ${ago(latest.at)}, mode ${htmlEsc(latest.mode ?? "")}. Runner: ${htmlEsc(m.os ?? "")}/${htmlEsc(m.arch ?? "")}, ${htmlEsc(m.cpus ?? "")} CPUs, ${htmlEsc(m.goVersion ?? "")}. These are CI-runner numbers on shared hardware: compare trends, not absolute values. Raw data: <a href="data/perf-latest.json">perf-latest.json</a>, <a href="data/perf-history.json">perf-history.json</a>.</p>
${viol}
<h2>Metrics over the last ${hist.length} run(s)</h2><table><thead><tr><th>Metric</th><th class="n">Latest</th><th class="n">Min</th><th class="n">Max</th><th>Trend</th></tr></thead><tbody>${rows}</tbody></table>
<p class="meta">Units: nsPerOp nanoseconds, *Ms milliseconds, rps requests per second, *Bytes bytes, rssPeakKB kilobytes.</p>`;
}

/** The git-kept size history plus, when this run measured one, a final entry for the published commit (not written back to git). */
function sizeEntries(o) {
  const hist = o.sizeHistory ? parseHistory(o.sizeHistory) : [];
  const m = o.sizeReport?.metrics;
  if (m) {
    const sha = (o.commit ?? o.sizeReport.sha ?? "").slice(0, 7);
    if (hist.at(-1)?.sha !== sha || JSON.stringify(hist.at(-1)?.metrics) !== JSON.stringify(m)) hist.push({ v: 1, sha, subject: "published build", ts: new Date().toISOString(), metrics: m });
  }
  return hist;
}

const sizeFmt = (k, v) => (typeof v !== "number" ? "" : /\.(raw|gzip|brotli|bytes)$|transfer/i.test(k) ? (v >= 10240 ? (v / 1024).toFixed(1) + " KiB" : v + " B") : /Ms$/.test(k) ? v.toFixed(1) + " ms" : String(Math.round(v * 10) / 10));
function sizePage(hist, o) {
  const last = hist.at(-1), prev = hist.at(-2), ten = hist.length > 10 ? hist.at(-11) : hist[0];
  const keys = [...new Set(hist.flatMap((e) => Object.keys(e.metrics)))];
  const delta = (k, ref) => (ref && typeof ref.metrics[k] === "number" && typeof last.metrics[k] === "number" ? last.metrics[k] - ref.metrics[k] : null);
  const dfmt = (k, d) => (d === null ? "" : d === 0 ? "0" : (d > 0 ? "+" : "-") + sizeFmt(k, Math.abs(d)));
  const sections = TREND_GROUPS.map(([title, re]) => {
    const ks = keys.filter((k) => re.test(k) && !/\.files$/.test(k) && (!/\.raw$/.test(k) || /^(home|homeLoaded|login|shell)\./.test(k)));
    if (!ks.length) return "";
    const rows = ks.map((k) => `<tr><td><code>${htmlEsc(k)}</code></td><td class="n">${sizeFmt(k, last.metrics[k])}</td><td class="n">${dfmt(k, delta(k, prev))}</td><td class="n">${dfmt(k, delta(k, ten))}</td><td>${sparkline(hist.slice(-30).map((e) => e.metrics[k]))}</td></tr>`).join("");
    return `<h2>${htmlEsc(title)}</h2><table><thead><tr><th>Metric</th><th class="n">Latest</th><th class="n">vs previous</th><th class="n">vs 10 runs ago</th><th>Trend</th></tr></thead><tbody>${rows}</tbody></table>`;
  }).join("");
  return `<p class="meta">${hist.length} run(s). Latest ${commitLink(o, last.sha)} ${htmlEsc(last.subject ?? "")}, ${ago(last.ts)}. Gzip level 9, brotli quality 11. Browser numbers are headless Chromium on loopback with a cold cache. Raw data: <a href="data/size-history.json">size-history.json</a>.</p>${sections}`;
}

function page(title, active, body, up = "", extraCss = "") {
  return `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>${htmlEsc(title)}</title>
<style>
:root{--bg:#fff;--fg:#1c1f24;--mut:#5b6470;--line:#d8dde3;--good:#1f7a3a;--bad:#b3261e;--card:#f6f8fa}
@media (prefers-color-scheme:dark){:root{--bg:#14171b;--fg:#e6e8eb;--mut:#9aa3ad;--line:#2d333b;--good:#56c271;--bad:#ff6b61;--card:#1b1f24}}
body{margin:0;background:var(--bg);color:var(--fg);font:15px/1.5 system-ui,sans-serif}main{max-width:980px;margin:0 auto;padding:16px}
nav a{margin-right:16px;color:var(--mut);text-decoration:none}nav a.on{color:var(--fg);font-weight:600;border-bottom:2px solid var(--fg)}
h1{font-size:22px;margin:16px 0 4px}h2{font-size:17px;margin:28px 0 8px}table{border-collapse:collapse;width:100%;display:block;overflow-x:auto}
th,td{padding:5px 10px;border-bottom:1px solid var(--line);text-align:left;white-space:nowrap}th{color:var(--mut);font-weight:600}.n{text-align:right;font-variant-numeric:tabular-nums}
.status{font-size:18px;font-weight:600}.good{color:var(--good)}.bad{color:var(--bad)}.badrow{background:color-mix(in srgb,var(--bad) 12%,transparent)}.meta{color:var(--mut)}
pre{background:var(--card);padding:10px;overflow-x:auto;border-radius:6px}code{font-size:13px}.spark{vertical-align:middle;color:var(--mut)}details{margin:6px 0}a{color:inherit}a:focus-visible{outline:2px solid currentColor;outline-offset:2px}${extraCss}
</style></head><body><main id="main"><nav aria-label="Pages"><a href="${up}index.html"${active === "ci" ? ' class="on" aria-current="page"' : ""}>Tests</a><a href="${up}perf.html"${active === "perf" ? ' class="on" aria-current="page"' : ""}>Performance</a><a href="${up}size.html"${active === "size" ? ' class="on" aria-current="page"' : ""}>Size</a><a href="${up}diagrams/index.html"${active === "diagrams" ? ' class="on" aria-current="page"' : ""}>Diagrams</a></nav><h1>${htmlEsc(title)}</h1>${body}</main></body></html>`;
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const prevDir = val("prev");
  const p = (f) => readJson(prevDir && join(prevDir, f));
  const files = buildSite({
    ci: readJson(val("ci")), perf: readJson(val("perf")), perfCompare: readJson(val("perf-compare")),
    prev: { ciLatest: p("ci-latest.json"), ciHistory: p("ci-history.json"), perfLatest: p("perf-latest.json"), perfHistory: p("perf-history.json"), perfCompare: p("perf-compare.json") },
    repo: val("repo", process.env.GITHUB_REPOSITORY), commit: val("commit", process.env.GITHUB_SHA), branch: val("branch", process.env.GITHUB_REF_NAME),
    sizeHistory: (() => { try { return val("size-history") ? readFileSync(val("size-history"), "utf8") : null; } catch { return null; } })(), sizeReport: readJson(val("size-report")),
    diagramsDir: val("diagrams"), runUrl: val("run-url", ""), maxHistory: Number(val("max-history", "50")),
  });
  const out = val("out", "site");
  for (const [f, c] of Object.entries(files)) {
    mkdirSync(join(out, f, ".."), { recursive: true });
    writeFileSync(join(out, f), typeof c === "string" ? c : JSON.stringify(c, null, 2) + "\n");
  }
  console.error(`site: ${Object.keys(files).length} files in ${out}`);
}
