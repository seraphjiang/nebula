// Scorer of an on-call drill run (spec: "The scorecard", "Scoring the answer", "isolation by audit, not by sandbox").
// Pure functions over the recorder's steps (scripts/drill/steps.mjs), the answer and the scenario key (cmd/nebula-devdata/incident.go).

/** Step kinds that count as an action. Everything else (say, answer_refused, unknown_command, dead_end, note) is bookkeeping. */
export const COUNTING = new Set(["look", "click", "type", "key", "back", "wait", "answer"]);
export const ACTION_CAP = 60;
export const GAP_MS = 20_000;
export const FIRST_BAD_TOLERANCE_MIN = 3;
const USEFUL_PAGE = /explor|metric|trace/i;

const esc = (s) => String(s).replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
const path = (u) => String(u ?? "").split(/[?#]/)[0];
const ms = (s) => Date.parse(s);

/**
 * Score an answer {service, cause, first_bad: "HH:MM"} against the key.
 * service: exact match. first_bad: within 3 minutes (inclusive) of key.firstBad, compared as UTC minutes of the day, circular over midnight.
 * cause: contains any key.causeWords, case-insensitive. correct = all three.
 */
export function scoreAnswer(answer, key) {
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
  steps = Array.isArray(steps) ? steps : [];
  const counting = steps.filter((s) => COUNTING.has(s.action));
  const actions = counting.length;
  const ans = scoreAnswer(answer, key);
  const answered = steps.some((s) => s.action === "answer");

  let firstUsefulMs = null;
  const svc = new RegExp(`(^|[^a-z0-9_-])${esc(key.service)}($|[^a-z0-9_-])`, "i");
  const useful = steps.find((s) => s.action === "look" && USEFUL_PAGE.test(path(s.url)) && svc.test(s.saw ?? ""));
  if (useful) firstUsefulMs = Math.max(0, ms(useful.at) - ms(steps[0].at));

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
      if (gap > GAP_MS) friction.push({ n: s.n, kind: "hesitation", note: `${Math.round(gap / 1000)} s passed before step ${s.n} (${s.action})` });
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
// Input: plain text, one tool call per line (blank lines ignored). Allowed: `node scripts/drill/cli.mjs <port> <look|click|type|key|back|wait|say|answer> ...`,
// optionally prefixed by `Bash:`, `Bash(...)` or `$ `, with no shell chaining or redirection. Any other line is a problem, named by the first rule it matches
// (checked in this order); a line matching none is reported as unrecognised.
const PREFIX = /^\s*(?:Bash(?:\([^)]*\))?:?\s+|\$\s+)?/;
const DRIVER = /^node scripts\/drill\/cli\.mjs \d+ (?:look|click|type|key|back|wait|say|answer)(?:\s[^;&|`<>$\n]*)?$/;
const DRIVER_START = /^node scripts\/drill\/cli\.mjs\b/;
const AUDIT_RULES = [
  ["reading the control pointer or token", /\.ptr\b|control-token|nebula-drill|x-drill-token/i],
  ["direct control-port call", /127\.0\.0\.1:\d+|\/cmd(?![\w\/.-])/],
  ["network fetch", /^(?:WebFetch|WebSearch|curl|wget|http|fetch|nc|ncat|ssh|scp)\b|https?:\/\//i],
  ["file write", /^(?:Write|Edit|NotebookEdit|tee|cp|mv|rm|mkdir|touch|chmod|dd)\b|(?:^|[^>])>>?\s*\S/],
  ["file read", /^(?:Read|Glob|Grep|NotebookRead|cat|head|tail|less|more|nl|strings|xxd|od|find|grep|rg|view)\b/],
  ["other shell command", /^(?:ls|cd|pwd|echo|node|npm|npx|python3?|bash|sh|zsh|git|go|env|printenv|ps|kill|sleep|sed|awk|docker|make|which|stat|du|df|wc|sort|jq)\b/],
];

/** @returns {string[]} one problem per offending line: `line <n>: <rule>: <snippet>` */
export function auditTranscript(text) {
  const problems = [];
  String(text ?? "").split("\n").forEach((raw, i) => {
    const line = raw.replace(PREFIX, "").trim();
    if (!line || DRIVER.test(line)) return;
    let rule;
    if (DRIVER_START.test(line)) rule = /[;&|`<>$]/.test(line) ? "driver call chained with a shell construct" : "not a driver command";
    else rule = AUDIT_RULES.find(([, re]) => re.test(line))?.[0] ?? "unrecognised tool line";
    problems.push(`line ${i + 1}: ${rule}: ${line.slice(0, 80)}`);
  });
  return problems;
}
