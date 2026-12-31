// Helpers for the CI reporting scripts. Pure functions, no network, no dependencies. Tested in ci.test.mjs.

const xmlEsc = (s) => String(s).replace(/[^\u0009\u000A\u000D\u0020-\uD7FF\uE000-\uFFFD]/g, "").replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
const xmlUnesc = (s) => s.replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&quot;/g, '"').replace(/&apos;/g, "'").replace(/&#(\d+);/g, (_, n) => String.fromCodePoint(Number(n))).replace(/&amp;/g, "&");
export const htmlEsc = (s) => String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
const clip = (s, n) => (s.length > n ? s.slice(0, n) + "\n... (truncated)" : s);

/**
 * Convert `go test -json` output (text) into suites: [{name, cases:[{classname,name,time,status,output}]}].
 * status is pass | fail | skip. A package that fails without any failing test (build error, panic, timeout)
 * gets a synthetic "[package]" case carrying its output so the failure is never silent.
 */
/**
 * The named tests (a test name, or "package-suffix:TestName") that did not run to a pass in `go test -json` text: missing (the package was not run or the
 * name matches nothing) or skipped (no stack). A live integration job uses it so that a stack that was not reached never reads as green (M8.12).
 */
export function notPassed(text, required) {
  const passed = new Set(), seen = [];
  for (const line of text.split("\n")) {
    if (!line.startsWith("{")) continue;
    let e;
    try { e = JSON.parse(line); } catch { continue; }
    if (e.Test && e.Package && e.Action === "pass") passed.add(e.Package + ":" + e.Test);
  }
  for (const r of required) {
    const [suffix, name] = r.includes(":") ? r.split(":") : ["", r];
    const ok = [...passed].some((k) => { const i = k.lastIndexOf(":"); return k.slice(i + 1) === name && k.slice(0, i).endsWith(suffix); });
    if (!ok) seen.push(r);
  }
  return seen;
}

export function goTestToSuites(text) {
  const pkgs = new Map();
  const get = (p) => { if (!pkgs.has(p)) pkgs.set(p, { tests: new Map(), out: [], result: null, elapsed: 0 }); return pkgs.get(p); };
  for (const line of text.split("\n")) {
    if (!line.startsWith("{")) continue;
    let e;
    try { e = JSON.parse(line); } catch { continue; }
    if (!e.Package) continue;
    const p = get(e.Package);
    const t = e.Test ? (p.tests.get(e.Test) ?? p.tests.set(e.Test, { out: [], result: null, elapsed: 0 }).get(e.Test)) : null;
    if (e.Action === "output") { (t ?? p).out.push(e.Output ?? ""); if (t) p.out.push(e.Output ?? ""); }
    else if (["pass", "fail", "skip"].includes(e.Action)) { (t ?? p).result = e.Action; (t ?? p).elapsed = e.Elapsed ?? 0; }
  }
  const suites = [];
  for (const [name, p] of [...pkgs].sort((a, b) => a[0].localeCompare(b[0]))) {
    const cases = [];
    for (const [tn, t] of p.tests) {
      if (!t.result) continue; // never finished (the package died): covered by the package-level case below
      cases.push({ classname: name, name: tn, time: t.elapsed, status: t.result, output: t.out.join("") });
    }
    const failedTests = cases.some((c) => c.status === "fail");
    if (p.result === "fail" && !failedTests) {
      cases.push({ classname: name, name: "[package]", time: p.elapsed, status: "fail", output: p.out.join("") });
    } else if (p.tests.size > 0 && [...p.tests.values()].some((t) => !t.result) && !failedTests) {
      cases.push({ classname: name, name: "[package]", time: p.elapsed, status: "fail", output: "tests did not finish\n" + p.out.join("") });
    }
    if (cases.length) suites.push({ name, cases });
  }
  return suites;
}

const firstLines = (s, n = 3) => s.split("\n").map((l) => l.trim()).filter((l) => l && !l.startsWith("=== ") && !l.startsWith("--- ")).slice(0, n).join(" | ");

export function suitesToJUnit(suites, rootName = "go") {
  let total = 0, fail = 0, skip = 0, time = 0;
  const body = suites.map((s) => {
    const f = s.cases.filter((c) => c.status === "fail").length, k = s.cases.filter((c) => c.status === "skip").length;
    const t = s.cases.reduce((a, c) => a + c.time, 0);
    total += s.cases.length; fail += f; skip += k; time += t;
    const cases = s.cases.map((c) => {
      const attrs = `classname="${xmlEsc(c.classname)}" name="${xmlEsc(c.name)}" time="${c.time.toFixed(3)}"`;
      if (c.status === "fail") return `    <testcase ${attrs}><failure message="${xmlEsc(firstLines(c.output) || "failed")}">${xmlEsc(clip(c.output, 6000))}</failure></testcase>`;
      if (c.status === "skip") return `    <testcase ${attrs}><skipped/></testcase>`;
      return `    <testcase ${attrs}/>`;
    }).join("\n");
    return `  <testsuite name="${xmlEsc(s.name)}" tests="${s.cases.length}" failures="${f}" skipped="${k}" time="${t.toFixed(3)}">\n${cases}\n  </testsuite>`;
  }).join("\n");
  return `<?xml version="1.0" encoding="UTF-8"?>\n<testsuites name="${xmlEsc(rootName)}" tests="${total}" failures="${fail}" skipped="${skip}" time="${time.toFixed(3)}">\n${body}\n</testsuites>\n`;
}

/** One-case JUnit for a command that is not a test runner (typecheck, contract check, build). */
export function singleCaseJUnit(name, ok, output, seconds) {
  return suitesToJUnit([{ name, cases: [{ classname: name, name, time: seconds, status: ok ? "pass" : "fail", output }] }], name);
}

/**
 * Parse JUnit XML (ours and Node's built-in reporter, which may put testcases directly under <testsuites>) into
 * [{suite, classname, name, time, status, message, detail}]. Nested suites are flattened.
 */
export function parseJUnit(xml) {
  const out = [];
  const attr = (s, n) => { const m = s.match(new RegExp(`\\b${n}="([^"]*)"`)); return m ? xmlUnesc(m[1]) : ""; };
  const re = /<testsuite\b([^>]*?)\/?>|<testcase\b([^>]*?)(\/>|>([\s\S]*?)<\/testcase>)/g;
  let suite = "";
  let m;
  while ((m = re.exec(xml))) {
    if (m[1] !== undefined) { suite = attr(m[1], "name"); continue; }
    const a = m[2], b = m[4] ?? "";
    const f = b.match(/<(failure|error)\b([^>]*?)(\/>|>([\s\S]*?)<\/\1>)/);
    const status = f ? "fail" : /<skipped\b/.test(b) ? "skip" : "pass";
    out.push({ suite, classname: attr(a, "classname"), name: attr(a, "name"), time: Number(attr(a, "time")) || 0, status,
      message: f ? attr(f[2], "message") : "", detail: f ? xmlUnesc((f[4] ?? "").replace(/<!\[CDATA\[|\]\]>/g, "")) : "" });
  }
  return out;
}

/** Aggregate test cases by report group: { groups:{name:{total,failed,skipped,passed,seconds}}, slowest:[], failures:[] }. */
export function aggregate(groups, slowN = 10) {
  const res = { groups: {}, slowest: [], failures: [], total: 0, passed: 0, failed: 0, skipped: 0, seconds: 0 };
  const all = [];
  for (const [g, cases] of Object.entries(groups)) {
    const a = { total: cases.length, failed: 0, skipped: 0, passed: 0, seconds: 0 };
    for (const c of cases) {
      a.seconds += c.time;
      if (c.status === "fail") { a.failed++; res.failures.push({ group: g, ...c }); } else if (c.status === "skip") a.skipped++; else a.passed++;
      all.push({ group: g, ...c });
    }
    a.seconds = Math.round(a.seconds * 1000) / 1000;
    res.groups[g] = a;
    res.total += a.total; res.passed += a.passed; res.failed += a.failed; res.skipped += a.skipped; res.seconds += a.seconds;
  }
  res.seconds = Math.round(res.seconds * 1000) / 1000;
  res.slowest = all.filter((c) => c.status !== "skip").sort((a, b) => b.time - a.time).slice(0, slowN).map((c) => ({ group: c.group, name: (c.classname && c.classname !== c.name ? c.classname.replace(/^nebula\.dev\/nebula\//, "") + " " : "") + c.name, time: Math.round(c.time * 1000) / 1000 }));
  return res;
}

export function summaryMarkdown(agg, cov, title = "Test results") {
  const L = [`## ${title}: ${agg.failed ? `${agg.failed} FAILED` : "all passed"}`, "", "| Suite | Passed | Failed | Skipped | Time (s) |", "|---|---:|---:|---:|---:|"];
  for (const [g, a] of Object.entries(agg.groups)) L.push(`| ${g} | ${a.passed} | ${a.failed ? "**" + a.failed + "**" : 0} | ${a.skipped} | ${a.seconds.toFixed(1)} |`);
  L.push(`| **Total** | ${agg.passed} | ${agg.failed} | ${agg.skipped} | ${agg.seconds.toFixed(1)} |`, "");
  if (agg.failures.length) {
    L.push("### Failures", "");
    for (const f of agg.failures.slice(0, 25)) {
      const lines = (f.detail || f.message).split("\n").map((l) => l.trim()).filter(Boolean).slice(0, 4).join("\n");
      L.push(`<details><summary><b>${f.group}</b> ${htmlEsc(f.name)}</summary>\n\n\`\`\`\n${lines.replace(/```/g, "'''")}\n\`\`\`\n</details>`, "");
    }
    if (agg.failures.length > 25) L.push(`... and ${agg.failures.length - 25} more (see the uploaded reports).`, "");
  }
  if (agg.slowest.length) {
    L.push("<details><summary>Slowest tests</summary>", "", "| Test | Suite | Seconds |", "|---|---|---:|");
    for (const s of agg.slowest) L.push(`| ${htmlEsc(s.name)} | ${s.group} | ${s.time.toFixed(2)} |`);
    L.push("", "</details>", "");
  }
  if (cov) L.push(coverageMarkdown(cov));
  return L.join("\n");
}

/** Parse a Go coverprofile (mode: atomic|set|count) into per-package statement coverage. */
export function parseCoverProfile(text, modulePath = "") {
  const pk = new Map();
  const seen = new Map(); // block key -> {stmts, covered}: merge duplicate blocks from several test binaries
  for (const line of text.split("\n")) {
    const m = line.match(/^(.+?):(\d+\.\d+,\d+\.\d+) (\d+) (\d+)$/);
    if (!m) continue;
    const key = m[1] + ":" + m[2];
    const cur = seen.get(key) ?? { file: m[1], stmts: Number(m[3]), covered: false };
    if (Number(m[4]) > 0) cur.covered = true;
    seen.set(key, cur);
  }
  for (const b of seen.values()) {
    const dir = b.file.includes("/") ? b.file.slice(0, b.file.lastIndexOf("/")) : ".";
    const pkg = modulePath && dir.startsWith(modulePath + "/") ? dir.slice(modulePath.length + 1) : dir;
    const p = pk.get(pkg) ?? { stmts: 0, covered: 0 };
    p.stmts += b.stmts;
    if (b.covered) p.covered += b.stmts;
    pk.set(pkg, p);
  }
  const packages = [...pk].map(([name, p]) => ({ name, statements: p.stmts, covered: p.covered, percent: p.stmts ? Math.round(p.covered / p.stmts * 1000) / 10 : 0 })).sort((a, b) => a.name.localeCompare(b.name));
  const ts = packages.reduce((a, p) => a + p.statements, 0), tc = packages.reduce((a, p) => a + p.covered, 0);
  return { total: ts ? Math.round(tc / ts * 1000) / 10 : 0, statements: ts, covered: tc, packages };
}

export function coverageMarkdown(cov) {
  const L = [`### Go coverage: ${cov.total}% of ${cov.statements} statements`, "", "| Package | Statements | Coverage |", "|---|---:|---:|"];
  for (const p of cov.packages) L.push(`| ${p.name} | ${p.statements} | ${p.percent}% |`);
  return L.join("\n") + "\n";
}

/** Flat shields-style SVG badge. */
export function badgeSvg(label, value, color) {
  const w = (s) => Math.round(s.length * 6.4 + 12);
  const lw = w(label), vw = w(value), tw = lw + vw;
  return `<svg xmlns="http://www.w3.org/2000/svg" width="${tw}" height="20" role="img" aria-label="${htmlEsc(label)}: ${htmlEsc(value)}"><title>${htmlEsc(label)}: ${htmlEsc(value)}</title>` +
    `<linearGradient id="s" x2="0" y2="100%"><stop offset="0" stop-color="#bbb" stop-opacity=".1"/><stop offset="1" stop-opacity=".1"/></linearGradient>` +
    `<clipPath id="r"><rect width="${tw}" height="20" rx="3" fill="#fff"/></clipPath><g clip-path="url(#r)"><rect width="${lw}" height="20" fill="#555"/><rect x="${lw}" width="${vw}" height="20" fill="${color}"/><rect width="${tw}" height="20" fill="url(#s)"/></g>` +
    `<g fill="#fff" text-anchor="middle" font-family="Verdana,Geneva,DejaVu Sans,sans-serif" font-size="11"><text x="${lw / 2}" y="14">${htmlEsc(label)}</text><text x="${lw + vw / 2}" y="14">${htmlEsc(value)}</text></g></svg>\n`;
}

export const covColor = (p) => (p >= 80 ? "#3c9d4e" : p >= 60 ? "#c9a227" : "#c0392b");

/** Append an entry to a history list: newest last, one entry per commit, trimmed to the last n. */
export function pushHistory(history, entry, n = 50) {
  const h = (Array.isArray(history) ? history : []).filter((e) => !(entry.commit && e.commit === entry.commit && e.kind === entry.kind));
  h.push(entry);
  return h.slice(-n);
}
