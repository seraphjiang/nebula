// Converts the output of a Claude subagent (a JSONL file: one JSON object per line, assistant messages carry `tool_use` blocks with a name and an input)
// into the transcript the audit reads: one `<Tool>: <input>` line per tool call, in order (docs/DRILL.md, "Transcript format").
//   - Bash commands: newlines become " ; " so a chained command stays visibly chained (the audit rejects it) instead of looking like several clean lines.
//   - The player's absolute command `node <player dir>/scripts/drill/cli.mjs` is rewritten to the pinned `node scripts/drill/cli.mjs`, and ONLY when the
//     directory equals the player directory recorded in the private handoff (`playerDir`). Any other path stays as it is and the audit flags it.
//   - The harness's own final hand-back tool (SubagentHandback) is not the player's action and is dropped.
// Lines that are not JSON, and anything that is not an assistant message with a content list, are ignored.
import { isAbsolute, resolve } from "node:path";

/** Tools that belong to the harness, not to the player. */
export const HARNESS_TOOLS = new Set(["SubagentHandback"]);

const oneLine = (v) => String(v ?? "").replace(/\r?\n/g, " ; ");

/**
 * @param {string} jsonl  the subagent output file
 * @param {{ playerDir?: string }} [o]  the player directory from the private handoff; with none, no path is rewritten
 * @returns {string} the transcript text (one line per call, trailing newline when there are any)
 */
export function convertAgentOutput(jsonl, { playerDir } = {}) {
  const out = [];
  const prefix = playerDir && isAbsolute(playerDir) && resolve(playerDir) === playerDir ? `node ${playerDir}/scripts/drill/cli.mjs` : null;
  for (const raw of String(jsonl ?? "").split("\n")) {
    let o;
    try { o = JSON.parse(raw); } catch { continue; }
    const content = o?.type === "assistant" ? o?.message?.content : null;
    if (!Array.isArray(content)) continue;
    for (const b of content) {
      if (!b || b.type !== "tool_use" || typeof b.name !== "string" || HARNESS_TOOLS.has(b.name)) continue;
      const input = b.input && typeof b.input === "object" ? b.input : {};
      if (b.name === "Bash") {
        let cmd = oneLine(input.command);
        if (prefix && (cmd === prefix || cmd.startsWith(prefix + " "))) cmd = "node scripts/drill/cli.mjs" + cmd.slice(prefix.length);
        out.push("Bash: " + cmd);
      } else {
        const v = input.file_path ?? input.path ?? input.pattern ?? input.url ?? JSON.stringify(input);
        out.push(`${b.name.replace(/[^A-Za-z0-9_]/g, "_")}: ${oneLine(v)}`);
      }
    }
  }
  return out.length ? out.join("\n") + "\n" : "";
}
