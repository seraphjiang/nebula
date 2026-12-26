// WCAG contrast check of the design tokens in src/styles.css (light and dark).
//   node packages/ui/scripts/contrast.mjs        prints the table, exits 1 on a failure
// The unit test (test/contrast.spec.ts) calls the same functions. Every pair is a real foreground/background that the
// stylesheet uses; "text" needs 4.5:1 (WCAG 1.4.3 AA), "ui" (borders of inputs, focus ring, icons) needs 3:1 (1.4.11).
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
export const CSS_PATH = join(here, "../src/styles.css");

/** Token block as {name: value} for "light" or "dark" (the explicit [data-theme="dark"] block). */
export function readTokens(css = readFileSync(CSS_PATH, "utf8")) {
  const body = css.slice(css.indexOf("/* @tokens-start */"), css.indexOf("/* @tokens-end */"));
  const decls = (block) => Object.fromEntries([...block.matchAll(/(--nb-[\w-]+):\s*([^;]+);/g)].map((m) => [m[1], m[2].trim()]));
  const light = decls(body.slice(body.indexOf(":root, :host, .nb-root {"), body.indexOf(':root[data-theme="dark"]')));
  const darkStart = body.indexOf(':root[data-theme="dark"]');
  const dark = { ...light, ...decls(body.slice(darkStart, body.indexOf("@media (prefers-color-scheme: dark)"))) };
  const mediaStart = body.indexOf("@media (prefers-color-scheme: dark)");
  const densityStart = body.indexOf(":root[data-density"); // a theme file has no density block: its token block ends at the marker
  const dark2 = { ...light, ...decls(body.slice(mediaStart, densityStart > mediaStart ? densityStart : undefined)) };
  return { light, dark, osDark: dark2 };
}

const hex = (v) => { const m = /^#([0-9a-f]{6})$/i.exec(v); if (!m) throw new Error("not a 6 digit hex colour: " + v); return [0, 2, 4].map((i) => parseInt(m[1].slice(i, i + 2), 16) / 255); };
const lin = (c) => (c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4);
const lum = (v) => { const [r, g, b] = hex(v).map(lin); return 0.2126 * r + 0.7152 * g + 0.0722 * b; };
export const ratio = (a, b) => { const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p); return (x + 0.05) / (y + 0.05); };

const SURFACES = ["--nb-bg", "--nb-card", "--nb-sidebar", "--nb-muted", "--nb-hover"];
/** [foreground, background, minimum ratio, what] */
export const PAIRS = [
  ...SURFACES.map((s) => ["--nb-fg", s, 4.5, "body text"]),
  ...SURFACES.map((s) => ["--nb-muted-fg", s, 4.5, "secondary text"]),
  ["--nb-link", "--nb-bg", 4.5, "link on page"], ["--nb-link", "--nb-card", 4.5, "link on card"],
  ["--nb-primary-fg", "--nb-primary", 4.5, "primary button label"],
  ["--nb-primary-fg", "--nb-primary-hover", 4.5, "primary button label (hover)"],
  ["--nb-accent-fg", "--nb-accent", 4.5, "selected item / primary badge"],
  ["--nb-danger-fg", "--nb-danger-solid", 4.5, "danger button label"],
  ...["success", "warning", "danger", "info"].flatMap((t) => [
    [`--nb-${t}`, "--nb-bg", 4.5, `${t} text on page`], [`--nb-${t}`, "--nb-card", 4.5, `${t} text on card`], [`--nb-${t}`, `--nb-${t}-bg`, 4.5, `${t} badge / alert`],
    ["--nb-fg", `--nb-${t}-bg`, 4.5, `body text in a ${t} alert`],
  ]),
  ["--nb-input", "--nb-card", 3, "input border on card (1.4.11)"], ["--nb-input", "--nb-bg", 3, "input border on page (1.4.11)"],
  ...[1, 2, 3, 4, 5, 6, 7, 8].flatMap((n) => [[`--nb-series-${n}`, "--nb-bg", 3, "chart series on page"], [`--nb-series-${n}`, "--nb-card", 3, "chart series on card"]]),
  ["--nb-ring", "--nb-bg", 3, "focus ring on page"], ["--nb-ring", "--nb-card", 3, "focus ring on card"], ["--nb-ring", "--nb-sidebar", 3, "focus ring on sidebar"],
];

/** Every pair, for every theme: [{theme, fg, bg, min, what, ratio, ok}]. */
export function check(tokens = readTokens()) {
  const out = [];
  for (const [theme, t] of Object.entries(tokens)) for (const [fg, bg, min, what] of PAIRS) {
    const r = ratio(t[fg], t[bg]);
    out.push({ theme, fg, bg, min, what, ratio: Math.round(r * 100) / 100, ok: r >= min });
  }
  // The OS-dark block must carry exactly the same values as the explicit dark block (they are written twice in CSS).
  const drift = Object.keys(tokens.dark).filter((k) => tokens.dark[k] !== tokens.osDark[k]);
  return { rows: out, drift };
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const { rows, drift } = check();
  for (const r of rows) console.log(`${r.ok ? "ok  " : "FAIL"} ${r.theme.padEnd(6)} ${r.ratio.toFixed(2).padStart(5)} (>= ${r.min})  ${r.fg} on ${r.bg}  ${r.what}`);
  if (drift.length) console.log("FAIL dark theme blocks differ for:", drift.join(", "));
  const bad = rows.filter((r) => !r.ok).length + drift.length;
  console.log(bad ? `${bad} problem(s)` : `all ${rows.length} pairs pass`);
  process.exit(bad ? 1 : 0);
}
