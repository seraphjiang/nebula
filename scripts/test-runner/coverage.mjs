// Coverage parity (docs/TEST-RUNNER.md): the set of test units the serial reference chain (`npm run test:serial`) runs must equal the set the
// groups of tests/groups.json run. A unit id is a test file (`node:<file>`, `pw:<file>`, `views:<file>`, `ui:<file>`), a Go package (`go:<pkg>`),
// a type-checked project (`tsc:<project>`), a build (`build:<what>`) or a check (`check:<name>`). Both sides are derived from command strings by the
// same parser, so a test that exists in only one of them shows up as a difference.
import { readFileSync, readdirSync, existsSync } from "node:fs";
import { join } from "node:path";
import { execFileSync } from "node:child_process";
import { globMatch } from "./lib.mjs";

const walk = (dir, base) => {
  const out = [];
  for (const e of readdirSync(join(base, dir), { withFileTypes: true })) {
    if (e.name === "node_modules" || e.name === ".build") continue;
    const rel = dir ? `${dir}/${e.name}` : e.name;
    if (e.isDirectory()) out.push(...walk(rel, base)); else out.push(rel);
  }
  return out;
};

/** Spec files a Playwright config runs: testDir (always `tests` in this repository) and the testMatch globs read from the config text. */
export function playwrightFiles(root, config) {
  const text = readFileSync(join(root, config), "utf8");
  const m = /testMatch:\s*\[([^\]]*)\]/.exec(text);
  const globs = m ? [...m[1].matchAll(/"([^"]+)"/g)].map((x) => x[1]) : ["**/*.spec.mjs"];
  // the vanilla config spreads the harness config and overrides testMatch; a config without testMatch inherits nothing here
  return walk("tests", root).filter((f) => globs.some((g) => globMatch(g, f.slice("tests/".length)))).sort();
}

export function goPackages(root) {
  return execFileSync("go", ["list", "./..."], { cwd: root, encoding: "utf8" }).trim().split("\n").map((p) => p.replace(/^nebula\.dev\/nebula/, ".") || ".");
}

/** Splits a shell line on && and ; at top level. Quoted strings stay whole. */
const segments = (cmd) => cmd.split(/\s*(?:&&|;)\s*/).map((s) => s.trim()).filter(Boolean);

/**
 * Units of one command line. `scripts` resolves `npm run <name>`; `go` is `{ all: [...pkgs], select: pkgs|null }` (select = the group's own packages, or null = all).
 */
export function unitsOf(cmd, { root, scripts, go, seen = new Set() }) {
  const units = new Set();
  for (const seg of segments(cmd)) {
    const t = seg.split(/\s+/);
    if (t[0] === "npm" && t[1] === "run") {
      const name = t[2];
      if (name === "ui:typecheck") { units.add("tsc:packages/ui"); continue; }
      if (name === "ui:test") { for (const f of readdirSync(join(root, "packages/ui/test")).filter((f) => /\.spec\.tsx?$/.test(f))) units.add(`ui:packages/ui/test/${f}`); continue; }
      if (name === "ui:build") continue;
      if (seen.has(name)) continue;
      if (!scripts[name]) throw new Error(`npm run ${name}: no such script`);
      for (const u of unitsOf(scripts[name], { root, scripts, go, seen: new Set([...seen, name]) })) units.add(u);
    } else if (t[0] === "node" && t[1] === "--test") {
      for (const a of t.slice(2)) if (/\.mjs$/.test(a)) units.add(`node:${a}`);
    } else if (t[0] === "node" && t[1] === "tests/views/run.mjs") {
      for (const f of readdirSync(join(root, "tests/views")).filter((f) => /\.spec\.tsx?$/.test(f))) units.add(`views:tests/views/${f}`);
    } else if (t[0] === "node" && t[1] === "tests/contract/check.mjs") units.add("check:contract");
    else if (t[0] === "node" && t[1] === "scripts/build.mjs") units.add("build:" + t.slice(2).join(":"));
    else if (t[0] === "tsc") { const i = t.indexOf("-p"); units.add("tsc:" + t[i + 1]); }
    else if (t[0] === "playwright" && t[1] === "test") {
      const i = t.indexOf("-c");
      for (const f of playwrightFiles(root, t[i + 1])) units.add(`pw:tests/${f.slice("tests/".length)}`);
    } else if (t[0] === "gofmt" || (t[0] === "go" && t[1] === "vet") || /^gofmt/.test(seg)) {
      if (/gofmt/.test(seg) || /go vet/.test(seg)) units.add("go:lint");
    } else if (t[0] === "go" && t[1] === "test") {
      // packages named on the line (`go test ... ./core/secscan ./core/server/extscan`) are exactly those; `./...` or none is the group's selection
      const named = t.slice(2).filter((a) => /^\.(\/|$)/.test(a) && !a.includes("..."));
      for (const p of named.length ? named : go.select ?? go.all) units.add("go:" + p);
    } else if (t[0] === "node" && /\.mjs$/.test(t[1] ?? "")) units.add("script:" + t[1]);
  }
  // the lint line mixes gofmt, vet and tests in one && chain: handled per segment above
  return units;
}

/** Units of the serial chain: `npm run test:serial` expanded. */
export function serialUnits(root) {
  const pkg = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));
  const all = goPackages(root);
  return unitsOf("npm run test:serial", { root, scripts: pkg.scripts, go: { all, select: null } });
}

/** Units of the parallel groups; a Go group lists its packages (`go: [...]`) or the rest (`go: "rest"`). */
export function groupUnits(root, groups) {
  const pkg = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));
  const all = goPackages(root);
  const named = new Set(groups.flatMap((g) => (Array.isArray(g.go) ? g.go : [])));
  const out = new Map();
  for (const g of groups) {
    const select = Array.isArray(g.go) ? g.go : g.go === "rest" ? all.filter((p) => !named.has(p)) : null;
    out.set(g.id, unitsOf(g.command.replaceAll("{{shard}}", "1/1").replaceAll("{{gocover}}", "").replaceAll("{{go}}", (select ?? all).join(" ")), { root, scripts: pkg.scripts, go: { all, select } }));
  }
  return out;
}

/** Compares both sides. A sharded template's shards each list the same units; they are one claim. Returns { missing, extra, duplicated }. */
export function compare(serial, perGroup, groups) {
  const claimed = new Map();
  for (const g of groups) {
    for (const u of perGroup.get(g.id) ?? []) {
      const key = g.shardOf ? g.shardOf : g.id;
      const prev = claimed.get(u) ?? new Set();
      prev.add(key);
      claimed.set(u, prev);
    }
  }
  const missing = [...serial].filter((u) => !claimed.has(u)).sort();
  const extra = [...claimed.keys()].filter((u) => !serial.has(u)).sort();
  const duplicated = [...claimed].filter(([, ids]) => ids.size > 1).map(([u, ids]) => `${u} in ${[...ids].join(", ")}`).sort();
  return { missing, extra, duplicated };
}

/** A shard template must cover everything exactly once: the union of `playwright test --list --shard=i/n` equals the full list. Needs no browser. */
export function shardCompleteness(root, config, shards, env = process.env) {
  const list = (extra) => {
    const out = execFileSync("npx", ["playwright", "test", "-c", config, "--list", ...extra], { cwd: root, encoding: "utf8", env: { ...env, NEBULA_UI_REPORT_DIR: join(root, "reports/shard-check") } });
    return out.split("\n").filter((l) => /›/.test(l));
  };
  const full = new Set(list([]));
  const seen = [];
  for (let i = 1; i <= shards; i++) seen.push(...list([`--shard=${i}/${shards}`]));
  const union = new Set(seen);
  return { total: full.size, missing: [...full].filter((x) => !union.has(x)), duplicated: seen.length - union.size };
}
export { existsSync };
