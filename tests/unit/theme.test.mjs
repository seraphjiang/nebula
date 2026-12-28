// Theme contract (docs/THEMING.md): every theme file defines every token of the kit and keeps WCAG AA contrast, is plain CSS (no logic),
// and a new theme needs no code change anywhere.
import { test, after } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync, mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { check, readTokens } from "../../packages/ui/scripts/contrast.mjs";
import { buildShell } from "../../scripts/build.mjs";

const root = join(dirname(fileURLToPath(import.meta.url)), "../..");
const themeDir = join(root, "shell/theme");
const kit = readTokens(readFileSync(join(root, "packages/ui/src/styles.css"), "utf8"));
const files = readdirSync(themeDir).filter((f) => f.endsWith(".css"));
const missing = (t, ref) => Object.keys(ref).filter((k) => !(k in t));

test("there is at least one theme besides the built-in one", () => assert.ok(files.length >= 1));

for (const f of files) {
  const css = readFileSync(join(themeDir, f), "utf8");
  const id = f.replace(/\.css$/, "");
  test(`theme ${id}: declares itself, uses the theme layer and contains no logic`, () => {
    assert.match(css, new RegExp(`@theme ${id} "[^"]{1,40}"`));
    assert.match(css, /@layer nb-base, nb-theme;/);
    assert.match(css, /@layer nb-theme \{/);
    assert.doesNotMatch(css, /@import|url\(|expression\(|javascript:|<script|behavior:/i, "a theme is declarative CSS only, with no fetches");
  });
  test(`theme ${id}: defines every token in light, dark and OS-dark`, () => {
    const t = readTokens(css);
    for (const mode of ["light", "dark", "osDark"]) assert.deepEqual(missing(t[mode], kit[mode]), [], `${mode} tokens missing from ${f}`);
    assert.deepEqual(check(t).drift, [], "the OS-dark block must equal the explicit dark block");
  });
  test(`theme ${id}: every colour pair keeps WCAG AA contrast`, () => {
    const bad = check(readTokens(css)).rows.filter((r) => !r.ok).map((r) => `${r.theme} ${r.ratio} < ${r.min}: ${r.fg} on ${r.bg}`);
    assert.deepEqual(bad, []);
  });
}

test("the contract can fail: a theme with a missing token or a washed-out colour is caught", () => {
  const css = readFileSync(join(themeDir, files[0]), "utf8");
  const noPrimary = readTokens(css.replace("--nb-primary-hover:", "--x-primary-hover:"));
  assert.ok(missing(noPrimary.light, kit.light).includes("--nb-primary-hover"));
  const faint = readTokens(css.replace(/--nb-muted-fg: #[0-9a-f]{6}/, "--nb-muted-fg: #c8c0b0"));
  assert.ok(check(faint).rows.some((r) => !r.ok));
});

test("the build ships every theme file and lists it; a theme is picked up by name only", async () => {
  mkdirSync(join(root, "dist"), { recursive: true });
  const out = mkdtempSync(join(root, "dist/theme-shell-")); // own build output: never wipes the dist/shell other groups read (docs/TEST-RUNNER.md)
  await buildShell(root, { out });
  after(() => rmSync(out, { recursive: true, force: true }));
  const idx = JSON.parse(readFileSync(join(out, "themes/index.json"), "utf8")).themes;
  assert.deepEqual(idx.map((t) => t.id), ["nebula", ...files.map((f) => f.replace(/\.css$/, ""))]);
  for (const f of files) assert.equal(readFileSync(join(out, "themes", f), "utf8"), readFileSync(join(themeDir, f), "utf8"));
});

test("the shell code does not mention any theme by name (adding a theme never touches logic)", () => {
  const ids = files.map((f) => f.replace(/\.css$/, ""));
  const code = ["shell/app.ts", "shell/theme/manager.ts", "shell/automation/builtins.ts", "shell/automation/install.ts", "packages/ui/src/styles.ts"].map((p) => readFileSync(join(root, p), "utf8")).join("\n");
  for (const id of ids) assert.ok(!new RegExp(`["'\`]${id}["'\`]`).test(code), `code refers to theme ${id}`);
});

test("R32-01: no shared theme sheet is published on a global; only a clone-per-call hook crosses to extension kits", () => {
  for (const p of ["shell/theme/manager.ts", "packages/ui/src/styles.ts", "shell/app.ts"]) {
    const code = readFileSync(join(root, p), "utf8");
    assert.doesNotMatch(code, /nebula\.ui\.themeSheet/, p + " must not use the old global sheet key");
    assert.doesNotMatch(code, /globalThis\)?\s*as[^;]*\)\[\w+\]\s*=\s*sheet|\[SHEET\]\s*=/, p + " must not assign a sheet to a global");
  }
  const m = readFileSync(join(root, "shell/theme/manager.ts"), "utf8");
  assert.match(m, /writable: false, configurable: false/, "the extension hook is non-writable and non-configurable");
  assert.match(readFileSync(join(root, "shell/app.ts"), "utf8"), /bindThemeSource\(/, "the shell binds its private kit's theme source");
});
