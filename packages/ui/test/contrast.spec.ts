import { test } from "node:test";
import assert from "node:assert/strict";
// @ts-expect-error plain .mjs script shared with `node packages/ui/scripts/contrast.mjs`
import { check, readTokens, ratio } from "../scripts/contrast.mjs";

test("contrast: every token pair used by the stylesheet meets WCAG AA in light and dark", () => {
  const { rows, drift } = check();
  const failing = rows.filter((r: { ok: boolean }) => !r.ok).map((r: { theme: string; ratio: number; min: number; fg: string; bg: string }) => `${r.theme} ${r.ratio} < ${r.min}: ${r.fg} on ${r.bg}`);
  assert.deepEqual(failing, []);
  assert.deepEqual(drift, [], "the OS-dark token block must equal the explicit dark block");
  assert.ok(rows.length > 100);
});

test("contrast maths: black on white is 21:1, and the checker can fail", () => {
  assert.equal(Math.round(ratio("#000000", "#ffffff")), 21);
  const t = readTokens();
  t.light["--nb-muted-fg"] = "#c0c0c0";
  assert.ok(check(t).rows.some((r: { ok: boolean }) => !r.ok), "a washed-out secondary text colour must be reported");
});
