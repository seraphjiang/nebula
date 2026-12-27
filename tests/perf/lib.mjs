// Shared helpers for the performance tooling: parse `go test -bench` output, flatten results into metric keys,
// glob matching and the budget/regression comparison. Pure functions, no I/O, covered by perf.test.mjs.

/** Parse `go test -bench -benchmem` text into { "<pkg>/<Name>": {nsPerOp, bytesPerOp, allocsPerOp, iterations} }. */
export function parseGoBench(text) {
  const out = {};
  let pkg = "";
  for (const line of text.split("\n")) {
    const p = line.match(/^pkg:\s+(\S+)/);
    if (p) { pkg = p[1].split("/").slice(-1)[0]; continue; }
    const m = line.match(/^Benchmark(\S+?)(?:-\d+)?\s+(\d+)\s+([\d.]+) ns\/op(.*)$/);
    if (!m) continue;
    const rest = m[4];
    const b = rest.match(/([\d.]+) B\/op/);
    const a = rest.match(/(\d+) allocs\/op/);
    const key = `${pkg}/${m[1]}`;
    const cur = { nsPerOp: Number(m[3]), bytesPerOp: b ? Number(b[1]) : 0, allocsPerOp: a ? Number(a[1]) : 0, iterations: Number(m[2]) };
    // several runs of the same benchmark (-count N): keep the fastest, the least noisy estimate
    if (!out[key] || cur.nsPerOp < out[key].nsPerOp) out[key] = cur;
  }
  return out;
}

/** Flatten a results document into { "load.healthz.p95Ms": 0.4, ... }. Skipped scenarios and nulls are left out. */
export function flatten(results) {
  const flat = {};
  const put = (k, v) => { if (typeof v === "number" && Number.isFinite(v)) flat[k] = v; };
  for (const [name, b] of Object.entries(results.bench ?? {})) {
    put(`bench.${name}.nsPerOp`, b.nsPerOp);
    put(`bench.${name}.bytesPerOp`, b.bytesPerOp);
    put(`bench.${name}.allocsPerOp`, b.allocsPerOp);
  }
  for (const [name, e] of Object.entries(results.load?.endpoints ?? {})) {
    if (e.skipped) continue;
    for (const k of ["rps", "p50Ms", "p95Ms", "p99Ms", "errorRate"]) put(`load.${name}.${k}`, e[k]);
  }
  for (const [name, e] of Object.entries(results.api?.endpoints ?? {})) {
    if (e.skipped) continue;
    for (const [n, st] of Object.entries(e.runs ?? {})) {
      if (st.skipped) continue;
      for (const k of ["rps", "p50Ms", "p95Ms", "p99Ms", "errorRate"]) put(`api.${name}.c${n}.${k}`, st[k]);
    }
  }
  const pg = results.pages?.pages;
  for (const [route, r] of Object.entries(pg ?? {})) {
    for (const [w, modes] of Object.entries(r)) {
      if (typeof modes !== "object" || !modes.cold) continue;
      for (const mode of ["cold", "warm"]) for (const k of ["readyMs", "settledMs", "lcpMs", "bytes"]) put(`page.${route}.w${w}.${mode}.${k}`, modes[mode][k]);
    }
  }
  const s = results.load?.server;
  if (s) { put("load.server.rssPeakKB", s.rssPeakKB); put("load.server.bootMs", s.bootMs); }
  const sh = results.shell;
  if (sh) {
    put("shell.gzipBytes", sh.gzipBytes);
    put("shell.rawBytes", sh.rawBytes);
    put("shell.bootMedianMs", sh.boot?.median);
  }
  const rb = results.rebuild;
  if (rb && !rb.skipped) for (const k of ["initialBuildMs", "shellMs", "serverMs"]) put(`rebuild.${k}`, rb[k]);
  return flat;
}

/** "a.*.b" style glob: * matches any characters except nothing special about dots. */
export function globMatch(pattern, key) {
  const re = new RegExp("^" + pattern.split("*").map((s) => s.replace(/[.+?^${}()|[\]\\]/g, "\\$&")).join(".*") + "$");
  return re.test(key);
}

/** Higher is better only for throughput; everything else is a cost. */
export function direction(key) {
  return key.endsWith(".rps") ? "higher" : "lower"; // bytes and times are costs too
}

/**
 * Compare flattened results against budgets and an optional baseline (a flattened earlier run).
 * budgets: { metrics: {key: {max?, min?, required?}}, regression: {maxPct, perMetric:[{match,maxPct}], ignore:[glob], noiseFloor:[{match,below}]} }
 * Returns { ok, rows:[{key,value,budget,baseline,deltaPct,status,note}], violations:[...] }.
 */
export function compare(flat, budgets, baselineFlat) {
  const rows = [];
  const violations = [];
  const add = (row) => { rows.push(row); if (row.status === "FAIL") violations.push(row); };
  for (const [key, b] of Object.entries(budgets.metrics ?? {})) {
    const v = flat[key];
    if (v === undefined) {
      add({ key, value: null, budget: b, status: b.required ? "FAIL" : "skip", note: b.required ? "required metric missing" : "not measured in this run" });
      continue;
    }
    let status = "ok", note = "";
    if (b.max !== undefined && v > b.max) { status = "FAIL"; note = `above budget max ${b.max}`; }
    if (b.min !== undefined && v < b.min) { status = "FAIL"; note = `below budget min ${b.min}`; }
    add({ key, value: v, budget: b, status, note });
  }
  // generic budgets: a glob over every measured key (the api and page suites have one entry per endpoint and page)
  for (const [glob, b] of Object.entries(budgets.patterns ?? {})) {
    for (const [key, v] of Object.entries(flat)) {
      if (!globMatch(glob, key) || budgets.metrics?.[key]) continue;
      let status = "ok", note = "";
      if (b.max !== undefined && v > b.max) { status = "FAIL"; note = `above budget max ${b.max} (${glob})`; }
      if (b.min !== undefined && v < b.min) { status = "FAIL"; note = `below budget min ${b.min} (${glob})`; }
      add({ key, value: v, budget: b, status, note });
    }
  }
  const reg = budgets.regression;
  if (reg && baselineFlat) {
    for (const [key, v] of Object.entries(flat)) {
      const base = baselineFlat[key];
      if (base === undefined || base === 0) continue;
      if ((reg.ignore ?? []).some((g) => globMatch(g, key))) continue;
      const floor = (reg.noiseFloor ?? []).find((f) => globMatch(f.match, key));
      if (floor && Math.max(v, base) < floor.below) continue;
      const max = (reg.perMetric ?? []).find((m) => globMatch(m.match, key))?.maxPct ?? reg.maxPct;
      if (max === undefined) continue;
      const worse = direction(key) === "higher" ? (base - v) / base * 100 : (v - base) / base * 100;
      if (worse > max) {
        add({ key, value: v, baseline: base, deltaPct: Math.round(worse * 10) / 10, status: "FAIL", note: `regressed ${Math.round(worse)}% vs baseline (limit ${max}%)` });
      }
    }
  }
  return { ok: violations.length === 0, rows, violations };
}

/** Markdown for a job summary. */
export function compareMarkdown(res, title = "Performance budgets") {
  const lines = [`### ${title}: ${res.ok ? "all within budget" : `${res.violations.length} violation(s)`}`, ""];
  if (!res.ok) {
    lines.push("| Metric | Value | Baseline | Problem |", "|---|---:|---:|---|");
    for (const v of res.violations) lines.push(`| \`${v.key}\` | ${v.value ?? "n/a"} | ${v.baseline ?? ""} | ${v.note} |`);
    lines.push("");
  }
  const checked = res.rows.filter((r) => r.status === "ok").length;
  const skipped = res.rows.filter((r) => r.status === "skip").length;
  lines.push(`${checked} budget(s) met, ${skipped} not measured in this run.`, "");
  return lines.join("\n");
}
