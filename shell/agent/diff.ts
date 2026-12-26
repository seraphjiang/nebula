// Turns an approval's `diff` (the tool's dryRun result) into something reviewable. Pure.
export type Line = { op: "+" | "-" | " "; text: string };
export type DiffView =
  | { kind: "none" }
  | { kind: "error"; message: string }
  | { kind: "lines"; lines: Line[] }
  | { kind: "plan"; text: string };

import { maskSecrets } from "../automation/mask";
const pretty = (v: unknown) => { try { return typeof v === "string" ? v : JSON.stringify(maskSecrets(v), null, 2) ?? ""; } catch { return String(v); } };

/** Longest-common-subsequence line diff. Inputs are capped so a huge dryRun result cannot freeze the page. */
export function diffLines(a: string, b: string, cap = 400): Line[] {
  const x = a.split("\n").slice(0, cap), y = b.split("\n").slice(0, cap);
  const m = x.length, n = y.length;
  const t = Array.from({ length: m + 1 }, () => new Array<number>(n + 1).fill(0));
  for (let i = m - 1; i >= 0; i--) for (let j = n - 1; j >= 0; j--) t[i]![j] = x[i] === y[j] ? t[i + 1]![j + 1]! + 1 : Math.max(t[i + 1]![j]!, t[i]![j + 1]!);
  const out: Line[] = [];
  let i = 0, j = 0;
  while (i < m && j < n) {
    if (x[i] === y[j]) { out.push({ op: " ", text: x[i]! }); i++; j++; }
    else if (t[i + 1]![j]! >= t[i]![j + 1]!) out.push({ op: "-", text: x[i++]! });
    else out.push({ op: "+", text: y[j++]! });
  }
  while (i < m) out.push({ op: "-", text: x[i++]! });
  while (j < n) out.push({ op: "+", text: y[j++]! });
  return out;
}

export function toDiffView(diff: unknown): DiffView {
  if (diff === undefined || diff === null) return { kind: "none" };
  if (typeof diff === "object") {
    const o = diff as Record<string, unknown>;
    if ("dryRunError" in o) {
      const e = o.dryRunError as { message?: string } | undefined;
      return { kind: "error", message: e?.message ?? "The preview failed." };
    }
    if ("before" in o && "after" in o) return { kind: "lines", lines: diffLines(pretty(o.before), pretty(o.after)) };
  }
  return { kind: "plan", text: pretty(diff) };
}
