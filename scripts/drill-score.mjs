// Scorer of an on-call drill run (spec: "The scorecard", "Scoring the answer", "isolation by audit, not by sandbox").
// Pure functions over the recorder's steps (scripts/drill/steps.mjs), the answer and the scenario key (cmd/nebula-devdata/incident.go).
// Times: first_bad is a UTC HH:MM (the driver's browser runs in UTC); firstUsefulMs runs from the first step's `at` (not from the driver start)
// to the useful step's `at`, and is null when there is none or a timestamp is malformed.
// The cause rule is a literal case-insensitive substring match of the key's cause words, as the spec says; it can be fooled by a cause that mentions
// a word in the negative ("not a deploy"), which the scorer does not try to detect.

/** Step kinds that count as an action. Everything else (say, answer_refused, unknown_command, dead_end, note) is bookkeeping. */
export const COUNTING = new Set(["look", "click", "type", "key", "back", "wait", "answer"]);
export const ACTION_CAP = 60;
export const GAP_MS = 20_000;
export const FIRST_BAD_TOLERANCE_MIN = 3;
const USEFUL_PAGE = /explor|metric|trace/i;

const esc = (s) => String(s).replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
const path = (u) => String(u ?? "").split(/[?#]/)[0];
const ms = (s) => Date.parse(s);

/** Fail closed on a malformed key: a wrong key must never silently score against defaults. */
export function validateKey(key) {
  const bad = (why) => { throw new Error(`invalid scenario key: ${why}`); };
  if (!key || typeof key !== "object") bad("not an object");
  if (typeof key.service !== "string" || !key.service.trim()) bad("service must be a non-empty string");
  if (typeof key.firstBad !== "string" || !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/.test(key.firstBad) || isNaN(Date.parse(key.firstBad))) bad("firstBad must be an RFC3339 timestamp string");
  if (!Array.isArray(key.causeWords) || !key.causeWords.length || key.causeWords.some((w) => typeof w !== "string" || !w.trim())) bad("causeWords must be a non-empty array of non-empty strings");
}

/**
 * Score an answer {service, cause, first_bad: "HH:MM"} against the key.
 * service: exact match. first_bad: within 3 minutes (inclusive) of key.firstBad, compared as UTC minutes of the day, circular over midnight.
 * cause: contains any key.causeWords, case-insensitive. correct = all three.
 */
export function scoreAnswer(answer, key) {
  validateKey(key);
  const a = answer && typeof answer === "object" ? answer : {};
  const service = typeof a.service === "string" && a.service.trim() === key.service;
  let firstBad = false;
  const m = /^\s*(\d{1,2}):(\d{2})\s*$/.exec(String(a.first_bad ?? ""));
  const kt = new Date(key.firstBad);
  if (m && Number(m[1]) < 24 && Number(m[2]) < 60 && !isNaN(kt)) {
    const diff = Math.abs(Number(m[1]) * 60 + Number(m[2]) - (kt.getUTCHours() * 60 + kt.getUTCMinutes()));
    firstBad = Math.min(diff, 1440 - diff) <= FIRST_BAD_TOLERANCE_MIN;
  }
  const cause = typeof a.cause === "string" && (key.causeWords ?? []).some((w) => w && a.cause.toLowerCase().includes(String(w).toLowerCase()));
  return { correct: service && firstBad && cause, parts: { service, firstBad, cause } };
}

/**
 * The scorecard of one run.
 * - useful view: first `look` whose URL path is Explorer, Metrics or Traces and whose text mentions the failing service. firstUsefulMs is measured from the first step.
 * - wrong turn: a page change (the step's URL path differs from the last known path) that no later step used before the next page change; a `look` or `type` on the page uses it.
 * - backtrack: a `back` step, or a page change to a page seen in the 3 steps before it (a `back` is counted once).
 * - friction kinds: hesitation (gap over 20 s before a step), repeated_look (a look of the same page with no click/type/key/back between), wrong_action (step logged wrong:true).
 */
export function score({ steps, answer, key }) {
  validateKey(key);
  steps = Array.isArray(steps) ? steps : [];
  const counting = steps.filter((s) => COUNTING.has(s.action));
  const actions = counting.length;
  const ans = scoreAnswer(answer, key);
  const answered = steps.some((s) => s.action === "answer");

  let firstUsefulMs = null;
  const svc = new RegExp(`(^|[^a-z0-9_-])${esc(key.service)}($|[^a-z0-9_-])`, "i");
  const useful = steps.find((s) => s.action === "look" && USEFUL_PAGE.test(path(s.url)) && svc.test(s.saw ?? ""));
  if (useful) { const d = ms(useful.at) - ms(steps[0].at); firstUsefulMs = Number.isFinite(d) ? Math.max(0, d) : null; }

  let wrongTurns = 0, backtracks = 0;
  let cur = null, curUsed = false;
  const seen = []; // paths of the previous steps
  for (const s of counting) {
    const p = path(s.url);
    const changed = cur !== null && p !== cur && !!p;
    if (changed) {
      if (!curUsed) wrongTurns++;
      if (s.action === "back" || seen.slice(-3).includes(p)) backtracks++;
      cur = p; curUsed = false;
    } else if (cur === null && p) { cur = p; curUsed = false; }
    if (s.action === "back" && !changed) backtracks++; // back that did not move still undid a step
    if (s.action === "look" || s.action === "type") curUsed = true;
    seen.push(p);
  }
  if (cur !== null && !curUsed) wrongTurns++;

  const friction = [];
  let lastLookPage = null;
  steps.forEach((s, i) => {
    if (i > 0) {
      const gap = ms(s.at) - ms(steps[i - 1].at);
      if (Number.isFinite(gap) && gap > GAP_MS) friction.push({ n: s.n, kind: "hesitation", note: `${Math.round(gap / 1000)} s passed before step ${s.n} (${s.action})` });
    }
    if (s.action === "look") {
      if (lastLookPage !== null && path(s.url) === lastLookPage) friction.push({ n: s.n, kind: "repeated_look", note: `looked at ${path(s.url) || "the page"} again without doing anything in between` });
      lastLookPage = path(s.url);
    } else if (["click", "type", "key", "back"].includes(s.action)) lastLookPage = null;
    if (s.wrong === true && s.action !== "dead_end") friction.push({ n: s.n, kind: "wrong_action", note: `${s.action} ${String(s.target ?? "").slice(0, 60)}: ${String(s.saw ?? "").slice(0, 120)}`.trim() });
  });

  const deadEnd = steps.some((s) => s.action === "dead_end") || (actions >= ACTION_CAP && !answered);
  return { correct: ans.correct, parts: ans.parts, firstUsefulMs, actions, wrongTurns, backtracks, hints: 0, deadEnd, friction };
}

// ---- transcript audit ----
// Input: plain text, ONE tool call per line, written by the orchestrator as `<ToolName>: <input>` (for example `Bash: node scripts/drill/cli.mjs 4123 look`,
// `Read: /path`, `Edit: ...`). `Bash(<cmd>)` is also accepted and its inner text is audited as the command. Blank lines are ignored; any other line shape is a problem.
// The only allowed call is tool Bash whose whole command is exactly `node scripts/drill/cli.mjs <port> <look|click|type|key|back|wait|say|answer> [args]`
// with no chaining, redirects, backticks, `$` or newlines. Everything else is a problem named by its rule: a non-Bash tool by its kind (file read, file write,
// network fetch), a bad Bash command by the first rule it matches (pointer/token, control-port, network fetch, file write, file read, other shell), else "unrecognised".
// A problem never echoes more than SNIPPET characters of the offending input (it could hold a token).
const SNIPPET = 20;
// Quote-aware (X25.drill-5f): a `;`, `|`, `&`, `<` or `>` inside a closed "..." or '...' is text for the driver, not a chain (`answer cause="gateway; deploy"`). A backtick, `$`, backslash or newline is never allowed, quoted or not (inside double quotes the shell would still expand it).
const DRIVER_ARGS = String.raw`\d+ (?:look|click|type|key|back|wait|say|answer)(?:\s(?:[^;&|\x60<>$\n"'\\]|"[^"\x60$\\\n]*"|'[^'\n]*')*)?$`;
const DRIVER = new RegExp(String.raw`^node scripts\/drill\/cli\.mjs ` + DRIVER_ARGS);
const DRIVER_START = /^node (?:\S*\/)?scripts\/drill\/cli\.mjs\b/; // any path to the driver CLI: a path other than the pinned one is "not a driver command"
const TOOL_KIND = [
  ["file read", /^(?:Read|Glob|Grep|NotebookRead|LS)$/],
  ["file write", /^(?:Write|Edit|MultiEdit|NotebookEdit)$/],
  ["network fetch", /^(?:WebFetch|WebSearch)$/],
];
const AUDIT_RULES = [
  ["reading the control pointer or token", /\.ptr\b|control-token|nebula-drill|x-drill-token/i],
  ["direct control-port call", /127\.0\.0\.1:\d+|\/cmd(?![\w/.-])/],
  ["network fetch", /^(?:curl|wget|http|fetch|nc|ncat|ssh|scp)\b|https?:\/\//i],
  ["file write", /^(?:tee|cp|mv|rm|mkdir|touch|chmod|dd)\b|(?:^|[^>])>>?\s*\S/],
  ["file read", /^(?:cat|head|tail|less|more|nl|strings|xxd|od|find|grep|rg|view)\b/],
  ["other shell command", /^(?:ls|cd|pwd|echo|node|npm|npx|python3?|bash|sh|zsh|git|go|env|printenv|ps|kill|sleep|sed|awk|docker|make|which|stat|du|df|wc|sort|jq)\b/],
];

const escapeRe = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
// The command is also allowed as `node <player dir>/scripts/drill/cli.mjs ...` (the subagent shell cannot keep a cd), but only when that directory is exactly the
// player directory recorded in the private handoff. A different directory is a problem.
const driverFor = (playerDir) => (playerDir && playerDir.startsWith("/") && !/\/$/.test(playerDir)
  ? new RegExp("^node (?:scripts|" + escapeRe(playerDir) + "/scripts)/drill/cli\\.mjs " + DRIVER_ARGS) : DRIVER);

/**
 * @param {string} text  one `<Tool>: <input>` line per tool call
 * @param {{ playerDir?: string }} [o]  the recorded player directory: its absolute command path is accepted, no other absolute path is
 * @returns {string[]} one problem per offending line: `line <n>: <rule> [(<tool>)]: <first 20 chars>`
 */
export function auditTranscript(text, { playerDir } = {}) {
  const problems = [];
  const driver = driverFor(playerDir);
  String(text ?? "").split("\n").forEach((raw, i) => {
    const line = raw.trim();
    if (!line) return;
    const add = (rule, input) => problems.push(`line ${i + 1}: ${rule}: ${String(input).slice(0, SNIPPET)}`);
    let tool, input;
    const w = /^Bash\(([\s\S]*)\)$/.exec(line);
    if (w) { tool = "Bash"; input = w[1].trim(); }
    else {
      const m = /^([A-Za-z][A-Za-z0-9_]{0,30}): (.+)$/.exec(line);
      if (!m) return add("line is not in the `<Tool>: <input>` format", line);
      [, tool, input] = m;
      input = input.trim();
    }
    if (tool !== "Bash") {
      const kind = TOOL_KIND.find(([, re]) => re.test(tool))?.[0] ?? "unrecognised tool";
      return add(`${kind}, tool ${tool.slice(0, SNIPPET)} is not allowed`, input);
    }
    if (driver.test(input)) return;
    if (DRIVER_START.test(input)) return add(/[;&|`<>$\n\\]/.test(input.replace(/"[^"`$\\\n]*"|'[^'\n]*'/g, "")) || /[`$\\\n]/.test(input) ? "driver call chained with a shell construct" : "not a driver command", input);
    add(AUDIT_RULES.find(([, re]) => re.test(input))?.[0] ?? "unrecognised tool line", input);
  });
  return problems;
}
