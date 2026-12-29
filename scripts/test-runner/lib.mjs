// Core of the test runner (docs/TEST-RUNNER.md): manifest loading and validation, DAG ordering, the load-aware scheduler,
// selection (--changed), flake policy and the report formats. Pure functions and an injectable `exec`, so the logic is
// unit tested (tests/unit/test-runner.test.mjs) without running real suites. The CLI is scripts/test.mjs.
import { readFileSync } from "node:fs";

/** Glob match on slash separated paths: `*` within a segment, `**` across segments, `?` one char (same dialect as core/dev/graph). */
export function globMatch(pattern, path) {
  const esc = (x) => x.replace(/[.+^${}()|[\]\\]/g, "\\$&").replace(/\?/g, "[^/]").replace(/\*/g, "[^/]*");
  const re = pattern.split("**/").map((chunk) => chunk.split("**").map(esc).join(".*")).join("(?:.*/)?");
  return new RegExp("^" + re + "$").test(path);
}

const ID = /^[a-z][a-z0-9-]*$/;

/**
 * Reads tests/groups.json. A group with `shards: N` becomes N groups `<id>-1`..`<id>-N` whose command has `{{shard}}` replaced by `i/N`;
 * other groups that list the template id in `needs` depend on all its shards. Returns the validated groups in manifest order.
 */
export function loadManifest(file) {
  return expandManifest(JSON.parse(readFileSync(file, "utf8")));
}

export function expandManifest(doc) {
  const defaults = doc.defaults ?? {};
  const out = [];
  const shardsOf = new Map();
  for (const raw of doc.groups ?? []) {
    const g = { needs: [], produces: [], env: {}, paths: [], graph: [], ...defaults, ...raw };
    if (g.variants?.length) {
      // `variants` split one command by an argument (Go `-run`/`-skip` filters): <id>-1..N, `{{variant}}` replaced by the i-th entry
      const ids = g.variants.map((v, i) => {
        const id = `${g.id}-${i + 1}`;
        out.push({ ...g, id, shardOf: g.id, variants: undefined, title: `${g.title ?? g.id} (part ${i + 1}/${g.variants.length})`, command: g.command.replaceAll("{{variant}}", () => v) });
        return id;
      });
      shardsOf.set(g.id, ids);
    } else if (g.shards > 1) {
      const ids = [];
      for (let i = 1; i <= g.shards; i++) {
        const id = `${g.id}-${i}`;
        ids.push(id);
        out.push({ ...g, id, shard: `${i}/${g.shards}`, shardOf: g.id, shards: undefined, title: `${g.title ?? g.id} (shard ${i}/${g.shards})`, command: g.command.replaceAll("{{shard}}", `${i}/${g.shards}`) });
      }
      shardsOf.set(g.id, ids);
    } else out.push(g);
  }
  for (const g of out) g.needs = g.needs.flatMap((n) => shardsOf.get(n) ?? [n]);
  validate(out, doc);
  return out;
}

export function validate(groups, doc = {}) {
  const ids = new Set();
  const errs = [];
  for (const g of groups) {
    if (!ID.test(g.id ?? "")) errs.push(`bad group id ${JSON.stringify(g.id)}`);
    if (ids.has(g.id)) errs.push(`duplicate group id ${g.id}`);
    ids.add(g.id);
    if (typeof g.command !== "string" || !g.command.trim()) errs.push(`${g.id}: command is required`);
  }
  const artifacts = new Set(Object.keys(doc.artifacts ?? {}));
  for (const g of groups) {
    for (const n of g.needs) if (!ids.has(n)) errs.push(`${g.id}: needs unknown group ${n}`);
    for (const a of g.produces) if (doc.artifacts && !artifacts.has(a)) errs.push(`${g.id}: produces unknown artifact ${a}`);
  }
  if (errs.length) throw new Error("tests/groups.json: " + errs.join("; "));
  const order = topoOrder(groups); // throws on a cycle
  if (order.length !== groups.length) throw new Error("tests/groups.json: dependency cycle");
}

/** Topological order (dependencies first, manifest order among equals). Throws naming the cycle. */
export function topoOrder(groups) {
  const byId = new Map(groups.map((g) => [g.id, g]));
  const state = new Map();
  const order = [];
  const visit = (id, stack) => {
    if (state.get(id) === 2) return;
    if (state.get(id) === 1) throw new Error("dependency cycle: " + [...stack.slice(stack.indexOf(id)), id].join(" -> "));
    state.set(id, 1);
    for (const n of byId.get(id)?.needs ?? []) visit(n, [...stack, id]);
    state.set(id, 2);
    order.push(id);
  };
  for (const g of groups) visit(g.id, []);
  return order;
}

/** The given groups plus everything they need, transitively. */
export function closure(groups, ids) {
  const byId = new Map(groups.map((g) => [g.id, g]));
  const want = new Set();
  const add = (id) => {
    if (!byId.has(id)) throw new Error(`unknown group ${id} (known: ${groups.map((g) => g.id).join(", ")})`);
    if (want.has(id)) return;
    want.add(id);
    byId.get(id).needs.forEach(add);
  };
  ids.forEach(add);
  return groups.filter((g) => want.has(g.id));
}

/** Expands names given on the command line: a group id, or a shard template id (all its shards). */
export function resolveIds(groups, names) {
  const out = [];
  for (const n of names) {
    const hit = groups.filter((g) => g.id === n || g.shardOf === n);
    if (!hit.length) throw new Error(`unknown group ${n} (known: ${[...new Set(groups.map((g) => g.shardOf ?? g.id))].join(", ")})`);
    out.push(...hit.map((g) => g.id));
  }
  return out;
}

/**
 * Selects the groups a change affects. `changed` are repo relative paths, `affected` the build target ids the dependency graph
 * (core/dev/graph, via cmd/nebula-affected) reports, `ignore` globs that need no tests. A changed file that no group claims (neither a
 * group `paths` glob nor a graph target, and not ignored) selects everything: the safe answer is more tests, never fewer.
 */
export function selectChanged(groups, { changed, affected = [], ignore = [] }) {
  const hit = new Set();
  const reasons = new Map();
  const mark = (g, why) => { hit.add(g.id); if (!reasons.has(g.id)) reasons.set(g.id, why); };
  let all = null;
  for (const f of changed) {
    let claimed = false;
    for (const g of groups) {
      if (g.paths.some((p) => globMatch(p, f))) { mark(g, f); claimed = true; }
    }
    if (!claimed && !ignore.some((p) => globMatch(p, f))) {
      // a file only the graph knows (an extension source, the shell) is claimed through the graph targets below
      const viaGraph = affected.length > 0 && groups.some((g) => g.graph.some((t) => affected.some((a) => globMatch(t, a))));
      if (!viaGraph) all ??= f;
    }
  }
  for (const g of groups) for (const t of g.graph) if (affected.some((a) => globMatch(t, a))) mark(g, "graph:" + t);
  if (all) return { ids: groups.map((g) => g.id), reasons: new Map(), all: `unclaimed file ${all}` };
  return { ids: groups.filter((g) => hit.has(g.id)).map((g) => g.id), reasons, all: null };
}

/** Longest remaining chain (sum of weights) through each group: the scheduler starts the long poles first. */
export function criticalPath(groups) {
  const byId = new Map(groups.map((g) => [g.id, g]));
  const dependents = new Map(groups.map((g) => [g.id, []]));
  for (const g of groups) for (const n of g.needs) dependents.get(n)?.push(g.id);
  const memo = new Map();
  const len = (id) => {
    if (memo.has(id)) return memo.get(id);
    const g = byId.get(id);
    const v = (g.weight ?? 10) + Math.max(0, ...dependents.get(id).map(len));
    memo.set(id, v);
    return v;
  };
  return new Map(groups.map((g) => [g.id, len(g.id)]));
}

/**
 * Runs the groups by their DAG. `exec(group)` resolves to `{ ok, ms, flaky?, error? }` and never rejects (a rejection counts as red).
 * options: jobs (max groups at once), capacity() ({cpu, browser} limits, read at every decision, so it can follow the machine load),
 * failFast (after the first red group nothing new starts; those groups report "not-run"), stopTier (after the first red group the groups of
 * this tier and later, the slow browser stage, do not start and report "not-run"; cheaper groups still run so one run lists every cheap failure),
 * onEvent(ev). Ready groups start longest chain first (`weight` summed along `needs`, so the slow browser shards and the big Go groups go before the quick checks and the long poles never start last); `tier` (default 1) only breaks ties, unless `tierFirst` restores the old order (cheapest tier first).
 * Statuses: passed, flaky (passed after a named retry), failed, skipped (a needed group was red), not-run (fail-fast).
 */
export async function schedule(groups, { exec, jobs = 4, capacity = () => ({ cpu: Infinity, browser: Infinity }), failFast = false, stopTier = Infinity, tierFirst = false, onEvent = () => {} }) {
  const byId = new Map(groups.map((g) => [g.id, g]));
  const prio = criticalPath(groups);
  const results = new Map();
  const running = new Map();
  let aborted = false;
  let held = false;
  const pending = () => groups.filter((g) => !results.has(g.id) && !running.has(g.id));
  const use = () => { let cpu = 0, browser = 0; for (const g of running.values()) { cpu += g.cpu ?? 1; browser += g.browser ? 1 : 0; } return { cpu, browser }; };
  const done = (g) => results.has(g.id) && ["passed", "flaky"].includes(results.get(g.id).status);
  return new Promise((resolve) => {
    const pump = () => {
      // propagate: a group whose needed group is red, skipped or not-run can never run
      for (let changed = true; changed;) {
        changed = false;
        for (const g of pending()) {
          const bad = g.needs.find((n) => results.has(n) && !done(byId.get(n)));
          if (bad) { results.set(g.id, { id: g.id, status: "skipped", reason: `needs ${bad}: ${results.get(bad).status}`, ms: 0 }); onEvent({ type: "skipped", group: g }); changed = true; }
        }
      }
      if (aborted) for (const g of pending()) results.set(g.id, { id: g.id, status: "not-run", reason: "fail-fast", ms: 0 });
      if (held) for (const g of pending()) if ((g.tier ?? 1) >= stopTier) results.set(g.id, { id: g.id, status: "not-run", reason: "an earlier group is red (cheap checks first)", ms: 0 });
      const tierOf = (g) => g.tier ?? 1;
      const ready = pending().filter((g) => g.needs.every((n) => results.has(n) && done(byId.get(n)))).sort((a, b) => tierFirst ? tierOf(a) - tierOf(b) || prio.get(b.id) - prio.get(a.id) : prio.get(b.id) - prio.get(a.id) || tierOf(a) - tierOf(b));
      for (const g of ready) {
        if (running.size >= jobs) break;
        const exclusive = g.exclusive && running.size > 0;
        const anyExclusive = [...running.values()].some((r) => r.exclusive);
        const cap = capacity(), u = use();
        const fits = running.size === 0 || (!exclusive && !anyExclusive && u.cpu + (g.cpu ?? 1) <= cap.cpu && (!g.browser || u.browser + 1 <= cap.browser));
        if (!fits) continue;
        running.set(g.id, g);
        onEvent({ type: "start", group: g, running: running.size });
        Promise.resolve().then(() => exec(g)).catch((e) => ({ ok: false, ms: 0, error: String(e?.stack ?? e) })).then((r) => {
          running.delete(g.id);
          const status = r.ok ? (r.flaky?.length ? "flaky" : "passed") : "failed";
          results.set(g.id, { id: g.id, ...r, status });
          onEvent({ type: "end", group: g, result: results.get(g.id) });
          if (!r.ok && failFast) aborted = true;
          if (!r.ok && (g.tier ?? 1) < stopTier) held = true; // only a cheaper group holds the browser stage back: a red browser group must not turn the browser groups still waiting for a slot into not-run
          pump();
        });
      }
      if (running.size === 0 && pending().length === 0) resolve(groups.map((g) => results.get(g.id)));
      else if (running.size === 0 && !ready.length) {
        for (const g of pending()) results.set(g.id, { id: g.id, status: "not-run", reason: "unschedulable", ms: 0 });
        resolve(groups.map((g) => results.get(g.id)));
      }
    };
    pump();
  });
}

/** Exit code and verdict: red when any selected group failed, was skipped or did not run. */
export function verdict(results) {
  const bad = results.filter((r) => !["passed", "flaky"].includes(r.status));
  return { ok: bad.length === 0, bad: bad.map((r) => r.id) };
}

/** Failing spec files in a log: Playwright ("1) [chromium] > tests/ui/x.spec.mjs:1:1") and node:test ("test at file:///.../x.test.mjs:1:1"). */
export function failedSpecs(log) {
  const found = new Set();
  for (const m of log.matchAll(/^\s*\d+\)\s.*?((?:tests|packages|core|scripts)\/[\w./-]+?\.(?:spec|test)\.mjs)(?::\d+)/gm)) found.add(m[1]);
  for (const m of log.matchAll(/test at (?:file:\/\/)?[^\s]*?\/((?:tests|packages|core|scripts)\/[\w./-]+?\.(?:spec|test)\.mjs):\d+/g)) found.add(m[1]);
  return [...found].sort();
}

/** Names of the failing tests in a log, for the summary: node:test ("✖ name", "not ok N - name"), Playwright ("  1) [chromium] > file:1:1 > name"), tsc ("file(1,2): error TS"). At most `max`. */
export function failingNames(log, max = 20) {
  const names = new Set();
  for (const l of log.split("\n")) {
    let m;
    if ((m = /^\s*✖\s+(.+?)(?:\s+\([\d.]+ms\))?\s*$/.exec(l)) && !/^failing tests:?$/i.test(m[1])) names.add(m[1]);
    else if ((m = /^\s*not ok \d+ - (.+)$/.exec(l))) names.add(m[1]);
    else if ((m = /^\s*\d+\)\s+(\[.*)$/.exec(l))) names.add(m[1]);
    else if ((m = /^(\S+\(\d+,\d+\): error TS\d+: .*)$/.exec(l))) names.add(m[1]);
    else if ((m = /^--- FAIL: (\S+)/.exec(l))) names.add("go " + m[1]);
  }
  return [...names].slice(0, max);
}

/**
 * Flake policy: a red group is retried only when every failing spec file is named in the group's `retry.specs`, and then only those files run again
 * (`retry.command` with `{{files}}`). Anything else stays red. Returns the retry plan or null.
 */
export function retryPlan(group, log) {
  const r = group.retry;
  if (!r || !r.command || !(r.specs ?? []).length) return null;
  const failed = failedSpecs(log);
  if (!failed.length || !failed.every((f) => r.specs.includes(f))) return null;
  return { files: failed, command: r.command.replaceAll("{{files}}", () => failed.join(" ")) };
}

const xml = (s) => String(s).replace(/[<>&"']/g, (c) => ({ "<": "&lt;", ">": "&gt;", "&": "&amp;", '"': "&quot;", "'": "&apos;" })[c]).replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f]/g, "");

/** JUnit XML, one testsuite for the run with one testcase per group; red groups carry the tail of their log. */
export function junit(results, { tails = {}, name = "nebula-test-groups" } = {}) {
  const failures = results.filter((r) => r.status === "failed").length;
  const errors = results.filter((r) => ["skipped", "not-run"].includes(r.status)).length;
  const total = results.reduce((a, r) => a + (r.ms ?? 0), 0) / 1000;
  const cases = results.map((r) => {
    const t = ((r.ms ?? 0) / 1000).toFixed(3);
    const body = r.status === "failed" ? `<failure message="group failed">${xml(tails[r.id] ?? "")}</failure>`
      : ["skipped", "not-run"].includes(r.status) ? `<error message="${xml(r.status + ": " + (r.reason ?? ""))}"/>`
      : r.status === "flaky" ? `<system-out>${xml("flaky, passed after retrying: " + r.flaky.join(", "))}</system-out>` : "";
    return `  <testcase classname="${name}" name="${xml(r.id)}" time="${t}">${body}</testcase>`;
  });
  return `<?xml version="1.0" encoding="UTF-8"?>\n<testsuites>\n<testsuite name="${name}" tests="${results.length}" failures="${failures}" errors="${errors}" time="${total.toFixed(3)}">\n${cases.join("\n")}\n</testsuite>\n</testsuites>\n`;
}

/** The summary table: one row per group with status and seconds, then the verdict line. */
export function table(results, groups, wall) {
  const w = Math.max(5, ...results.map((r) => r.id.length));
  const rows = results.map((r) => {
    const g = groups.find((x) => x.id === r.id);
    const note = r.status === "flaky" ? "retried: " + r.flaky.join(", ") : r.reason ?? "";
    return `${r.id.padEnd(w)}  ${r.status.padEnd(7)}  ${((r.ms ?? 0) / 1000).toFixed(1).padStart(7)}s  ${(g?.title ?? "").slice(0, 38).padEnd(38)} ${note}`;
  });
  const v = verdict(results);
  const sum = results.reduce((a, r) => a + (r.ms ?? 0), 0) / 1000;
  return [`${"group".padEnd(w)}  status   seconds  title`, ...rows, `${results.length} groups, wall ${(wall / 1000).toFixed(1)}s, sum of groups ${sum.toFixed(1)}s, ${v.ok ? "GREEN" : "RED: " + v.bad.join(", ")}`].join("\n");
}

/** Capacity from the machine: cores minus the load that is not ours (other processes), never below `floor`. */
export function loadAwareCapacity({ cores, load1, ownCpu, floor = 3, browserPerCores = 4, reserve = 0 }) {
  const foreign = Math.max(0, load1 - ownCpu);
  const cpu = Math.max(floor, Math.round(cores - reserve - foreign));
  return { cpu: Math.min(cores, cpu), browser: Math.max(1, Math.floor(Math.min(cores, cpu) / browserPerCores)) };
}
