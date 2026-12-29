// The step log of a drill run: one JSON line per step in <dir>/steps.jsonl (spec: "The recorder").
import { appendFileSync, readFileSync, existsSync } from "node:fs";
import { join } from "node:path";
import { tmpdir } from "node:os";

export const TOKEN_FILE = ".control-token";
export const pointerFile = (port) => join(tmpdir(), `nebula-drill-${port}.ptr`);

/** @typedef {{ n: number, at: string, action: string, target: string, expected: string, saw: string, url: string, shot: string, wrong?: boolean }} Step */

/** Append one step. Callers redact secrets before this point; the log itself never receives the session cookie. */
export function appendStep(outDir, step) {
  const s = { n: 0, at: new Date().toISOString(), action: "", target: "", expected: "", saw: "", url: "", shot: "", ...step };
  appendFileSync(join(outDir, "steps.jsonl"), JSON.stringify(s) + "\n");
  return s;
}

/** Read every step of a run folder (empty list when there is no log yet). */
export function readSteps(dir) {
  const f = join(dir, "steps.jsonl");
  if (!existsSync(f)) return [];
  return readFileSync(f, "utf8").split("\n").filter(Boolean).map((l) => JSON.parse(l));
}
