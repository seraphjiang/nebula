#!/usr/bin/env node
// Release version x.y.z. One source: the VERSION file. Usage:
//   node scripts/version.mjs show | check
//   node scripts/version.mjs bump patch|minor|major|<x.y.z> [--tag]
// bump rewrites VERSION, the root package.json, the OpenAPI info.version and the Helm chart version (iac/k8s), and puts a dated section with the commit subjects
// since the last v* tag at the top of CHANGELOG.md. --tag also commits those files and creates the annotated tag vX.Y.Z (never pushes).
import { readFileSync, writeFileSync, existsSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const P = (f) => join(root, f);
const SEMVER = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/;

export const readVersion = () => readFileSync(P("VERSION"), "utf8").trim();
export function next(cur, how) {
  if (SEMVER.test(how)) return how;
  const m = SEMVER.exec(cur);
  if (!m) throw new Error(`current version "${cur}" is not x.y.z`);
  const [a, b, c] = m.slice(1).map(Number);
  if (how === "major") return `${a + 1}.0.0`;
  if (how === "minor") return `${a}.${b + 1}.0`;
  if (how === "patch") return `${a}.${b}.${c + 1}`;
  throw new Error(`bump takes patch, minor, major or x.y.z, got "${how}"`);
}
const openapiVersion = () => /^info:\n(?:[ ]{2}.*\n)*?[ ]{2}version: (\S+)/m.exec(readFileSync(P("api/openapi.yaml"), "utf8"))?.[1];
export function problems() {
  const v = readVersion(), out = [];
  if (!SEMVER.test(v)) out.push(`VERSION "${v}" is not x.y.z`);
  const pj = JSON.parse(readFileSync(P("package.json"), "utf8")).version;
  if (pj !== v) out.push(`package.json version ${pj} differs from VERSION ${v}`);
  const oa = openapiVersion();
  if (oa !== v) out.push(`api/openapi.yaml info.version ${oa} differs from VERSION ${v}`);
  const [cv, ca] = chartVersions();
  if (cv !== v) out.push(`${CHART} version ${cv} differs from VERSION ${v}`);
  if (ca !== v) out.push(`${CHART} appVersion ${ca} differs from VERSION ${v}`);
  return out;
}
const CHART = "iac/k8s/helm/nebula/Chart.yaml";
const chartVersions = () => { const t = readFileSync(P(CHART), "utf8"); return [/^version: (\S+)/m.exec(t)?.[1], /^appVersion: "?([^"\s]+)"?/m.exec(t)?.[1]]; };
const git = (...a) => execFileSync("git", a, { cwd: root, encoding: "utf8" }).trim();

function bump(how, tag) {
  const cur = readVersion(), v = next(cur, how);
  if (v === cur) throw new Error(`already at ${v}`);
  writeFileSync(P("VERSION"), v + "\n");
  const pj = readFileSync(P("package.json"), "utf8");
  writeFileSync(P("package.json"), /"version":/.test(pj) ? pj.replace(/"version": "[^"]*"/, `"version": "${v}"`) : pj.replace(/^\{\n/, `{\n  "version": "${v}",\n`));
  writeFileSync(P("api/openapi.yaml"), readFileSync(P("api/openapi.yaml"), "utf8").replace(/^(info:\n(?:[ ]{2}.*\n)*?[ ]{2}version: )\S+/m, `$1${v}`));
  const ch = readFileSync(P(CHART), "utf8");
  writeFileSync(P(CHART), ch.replace(/^version: \S+/m, `version: ${v}`).replace(/^appVersion: .*$/m, `appVersion: "${v}"`));
  let since = "";
  try { since = git("describe", "--tags", "--match", "v*", "--abbrev=0"); } catch { /* no tag yet: everything */ }
  const subjects = git("log", "--no-merges", "--pretty=%s", since ? `${since}..HEAD` : "HEAD").split("\n").filter((s) => s && !/^Merge /.test(s));
  const day = new Date().toISOString().slice(0, 10);
  const section = `## ${v} (${day})\n\n${subjects.map((s) => `- ${s}`).join("\n") || "- no changes recorded"}\n\n`;
  const old = existsSync(P("CHANGELOG.md")) ? readFileSync(P("CHANGELOG.md"), "utf8") : "# Changelog\n\nVersions are x.y.z (semantic): major breaks a public interface, minor adds, patch fixes. Source: the VERSION file; `node scripts/version.mjs bump`.\n\n";
  const i = old.indexOf("\n## ");
  writeFileSync(P("CHANGELOG.md"), i < 0 ? old.replace(/\n*$/, "\n\n") + section : old.slice(0, i + 1) + section + old.slice(i + 1));
  if (tag) {
    git("add", "VERSION", "package.json", "api/openapi.yaml", CHART, "CHANGELOG.md");
    git("commit", "-m", `Release ${v}\n\nCo-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`);
    git("tag", "-a", `v${v}`, "-m", `Nebula ${v}`);
  }
  return v;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const [cmd, arg, flag] = process.argv.slice(2);
  try {
    if (cmd === "show") console.log(readVersion());
    else if (cmd === "check") { const p = problems(); if (p.length) { console.error(p.join("\n")); process.exit(1); } console.log(`version ${readVersion()} consistent`); }
    else if (cmd === "bump" && arg) console.log(`${readVersion()} -> ${bump(arg, flag === "--tag")}`);
    else { console.error("usage: version.mjs show | check | bump patch|minor|major|x.y.z [--tag]"); process.exit(2); }
  } catch (e) { console.error(e.message); process.exit(1); }
}
