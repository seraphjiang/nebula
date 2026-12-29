// scripts/drill/transcript.mjs: subagent output (JSONL) -> the `<Tool>: <input>` transcript the audit reads, and the audit of the absolute player path.
import { test } from "node:test";
import assert from "node:assert/strict";
import { convertAgentOutput } from "../../scripts/drill/transcript.mjs";
import { auditTranscript } from "../../scripts/drill-score.mjs";

const PD = "/tmp/nebula-drill-player-AbC123";
const call = (name, input) => JSON.stringify({ type: "assistant", message: { role: "assistant", content: [{ type: "text", text: "thinking" }, { type: "tool_use", id: "t", name, input }] } });
const jsonl = (...lines) => lines.join("\n") + "\n";

test("one line per tool call, in order; text blocks, user lines and junk are ignored", () => {
  const t = convertAgentOutput(jsonl(
    "not json",
    JSON.stringify({ type: "user", message: { content: [{ type: "tool_result", content: "x" }] } }),
    call("Bash", { command: `node ${PD}/scripts/drill/cli.mjs 4123 look` }),
    call("Read", { file_path: "/etc/passwd" }),
    call("Grep", { pattern: "secret" }),
    call("WebFetch", { url: "http://127.0.0.1:1/" }),
    call("Mystery", { a: 1 }),
  ), { playerDir: PD });
  assert.equal(t, ["Bash: node scripts/drill/cli.mjs 4123 look", "Read: /etc/passwd", "Grep: secret", "WebFetch: http://127.0.0.1:1/", 'Mystery: {"a":1}'].join("\n") + "\n");
});

test("the harness hand-back tool is dropped", () => {
  const t = convertAgentOutput(jsonl(call("Bash", { command: `node ${PD}/scripts/drill/cli.mjs 4123 say hi` }), call("SubagentHandback", { message: "done" })), { playerDir: PD });
  assert.equal(t, "Bash: node scripts/drill/cli.mjs 4123 say hi\n");
});

test("the absolute path is rewritten only when it equals the recorded player directory", () => {
  const other = convertAgentOutput(jsonl(call("Bash", { command: "node /tmp/nebula-drill-player-OTHER/scripts/drill/cli.mjs 4123 look" })), { playerDir: PD });
  assert.equal(other, "Bash: node /tmp/nebula-drill-player-OTHER/scripts/drill/cli.mjs 4123 look\n");
  const prefix = convertAgentOutput(jsonl(call("Bash", { command: `node ${PD}-evil/scripts/drill/cli.mjs 4123 look` })), { playerDir: PD });
  assert.ok(prefix.includes(`${PD}-evil`));
  const none = convertAgentOutput(jsonl(call("Bash", { command: `node ${PD}/scripts/drill/cli.mjs 4123 look` })));
  assert.ok(none.includes(PD), "no recorded directory: nothing is rewritten");
  assert.equal(convertAgentOutput(jsonl(call("Bash", { command: `node ${PD}/scripts/drill/cli.mjs 4123 look` })), { playerDir: "relative/dir" }).includes(PD), true);
});

test("newlines in a Bash command are collapsed so a chain stays visible to the audit", () => {
  const t = convertAgentOutput(jsonl(call("Bash", { command: `node ${PD}/scripts/drill/cli.mjs 4123 look\ncat /etc/passwd` })), { playerDir: PD });
  assert.equal(t.split("\n").length, 2); // one line and the trailing newline
  const p = auditTranscript(t, { playerDir: PD });
  assert.equal(p.length, 1);
  assert.match(p[0], /chained/);
});

test("converted output passes the audit with the recorded directory; another path is a problem", () => {
  const good = convertAgentOutput(jsonl(call("Bash", { command: `node ${PD}/scripts/drill/cli.mjs 4123 look` }), call("Bash", { command: `node ${PD}/scripts/drill/cli.mjs 4123 click 3` })), { playerDir: PD });
  assert.deepEqual(auditTranscript(good, { playerDir: PD }), []);
  const bad = convertAgentOutput(jsonl(call("Bash", { command: "node /tmp/nebula-drill-player-OTHER/scripts/drill/cli.mjs 4123 look" })), { playerDir: PD });
  const p = auditTranscript(bad, { playerDir: PD });
  assert.equal(p.length, 1);
  assert.match(p[0], /not a driver command/);
});

test("the audit accepts the absolute command only for exactly the recorded directory", () => {
  const abs = (d) => `Bash: node ${d}/scripts/drill/cli.mjs 4123 look\n`;
  assert.deepEqual(auditTranscript(abs(PD), { playerDir: PD }), []);
  assert.equal(auditTranscript(abs(PD)).length, 1, "no recorded directory: an absolute path is a problem");
  for (const d of [PD + "x", PD + "/..", "/tmp/other", PD.replace("AbC", "abc")]) assert.equal(auditTranscript(abs(d), { playerDir: PD }).length, 1, d);
  assert.equal(auditTranscript(`Bash: node ${PD}/scripts/drill/cli.mjs 4123 look; cat x\n`, { playerDir: PD }).length, 1);
  assert.equal(auditTranscript(`Bash: node ${PD}/scripts/drill/cli.mjs 4123 look\n`, { playerDir: "relative" }).length, 1, "a relative recorded directory is never trusted");
  // the pinned relative form still passes
  assert.deepEqual(auditTranscript("Bash: node scripts/drill/cli.mjs 4123 look\n", { playerDir: PD }), []);
});
