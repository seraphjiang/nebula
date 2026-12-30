// Preflight for the build and the test runner (X25.incident-esbuild): esbuild's native binary must exist, run, and be the version package-lock.json names.
// A missing or half installed binary otherwise shows up as a wall of unrelated failures deep inside a group. This only READS: it never repairs, installs, deletes
// or rewrites anything under node_modules (the fix is a person running `npm ci`).
import { readFileSync, existsSync } from "node:fs";
import { join, resolve, dirname } from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const here = resolve(dirname(fileURLToPath(import.meta.url)), "../..");

/** The esbuild version package-lock.json pins ("" when the lockfile does not say). */
export function expectedEsbuildVersion(root = here) {
  try { return JSON.parse(readFileSync(join(root, "package-lock.json"), "utf8")).packages?.["node_modules/esbuild"]?.version ?? ""; } catch { return ""; }
}

/** The binary esbuild's JavaScript API would run: ESBUILD_BINARY_PATH when set (the way esbuild itself reads it), else the platform package's. */
export function esbuildBinaryPath(root = here, env = process.env) {
  return env.ESBUILD_BINARY_PATH || join(root, "node_modules", "@esbuild", `${process.platform}-${process.arch}`, "bin", process.platform === "win32" ? "esbuild.exe" : "esbuild");
}

/** The version of the esbuild JavaScript package that will load the binary ("" when it is missing or unreadable). It must match too: a JS package of one version with
 * a binary of another is refused by esbuild at the first build, deep inside a group (R121-01). */
export function esbuildPackageVersion(root = here) {
  try { return JSON.parse(readFileSync(join(root, "node_modules", "esbuild", "package.json"), "utf8")).version ?? ""; } catch { return ""; }
}

/** @returns {{ ok: boolean, expected: string, found?: string, pkg?: string, binary: string }} */
export function checkEsbuild({ root = here, env = process.env, expected = expectedEsbuildVersion(root) } = {}) {
  const binary = esbuildBinaryPath(root, env);
  const pkg = esbuildPackageVersion(root);
  if (!expected || !existsSync(binary) || pkg !== expected) return { ok: false, expected, pkg, binary };
  const r = spawnSync(binary, ["--version"], { encoding: "utf8", timeout: 10000, env: { PATH: env.PATH ?? "" } });
  const found = r.status === 0 ? String(r.stdout).trim() : "";
  return { ok: found === expected, expected, found, pkg, binary };
}

export const esbuildMessage = (expected) => `esbuild's native binary is missing or the wrong version (expected ${expected || "the version in package-lock.json"}). Run npm ci.`;

/** Exit 1 at once, with the plain message, when the check fails. */
export function requireEsbuild(opts = {}) {
  const r = checkEsbuild(opts);
  if (!r.ok) {
    console.error(esbuildMessage(r.expected));
    process.exit(1);
  }
}
