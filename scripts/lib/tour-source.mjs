// The tour source format (X30.5): extensions/help/tours/<id>.tour.json, and its validator. Schema first: the recorder, the drift check and the
// story mode of the help page all read this one file, so the video, the captions and the walkthrough cannot drift apart.
// Every problem has a stable rule code (TOUR0xx) that tests and CI logs can match on; RULES says what each one means.
// The format (see also extensions/help/tours/tour.schema.json):
//   { "format": 1, "id": "explorer", "title": "Quick tour: Explorer", "topic": "explorer",
//     "steps": [ { "id": "open", "caption": "one plain sentence", "action": "click", "target": "[data-testid=...]", "wait": "[data-testid=...]", "hold": 600 } ] }
//   actions: click | type (text) | point | key (key) | select (value: "first" or an option value) | command (command, input?) | none
//   target: a CSS selector (Playwright syntax) into the real page; wait: a selector that must be visible after the action; hold: extra ms to stay (0 to 5000);
//   optional: true skips the step silently when its target is absent (a select that already has a value, a tile a workspace does not offer).
export const RULES = {
  TOUR001: "the file is not valid JSON, or not an object",
  TOUR002: "an unknown property (tours are strict, a typo would silently do nothing)",
  TOUR003: "format must be 1",
  TOUR004: "id must be lower case words joined by hyphens, at most 41 characters, and equal to the file name before .tour.json",
  TOUR005: "title is required, 1 to 80 characters",
  TOUR006: "topic must be the id of a help topic (lower case words joined by hyphens)",
  TOUR007: "steps must be a list of 5 to 20 steps",
  TOUR008: "a step id must be lower case words joined by hyphens and unique in the tour",
  TOUR009: "caption is required, plain text of 1 to 140 characters (no angle brackets or backticks)",
  TOUR010: "action is not one of click, type, point, key, select, command, none",
  TOUR011: "this action needs a target",
  TOUR012: "target (or wait) is not a safe selector: 1 to 200 printable characters on one line, no script or data addresses",
  TOUR013: "type needs text (1 to 200 characters) that is not a secret (no password, token or key values)",
  TOUR014: "key must be one of Enter, Escape, Tab, ArrowDown, ArrowUp, Control+k, Control+Enter",
  TOUR015: "command must be a command id (lower case, dots and hyphens) and input a small object",
  TOUR016: "hold must be a whole number of milliseconds from 0 to 5000",
  TOUR017: "select needs a value: first, or an option value of 1 to 80 characters",
  TOUR018: "the estimated length is outside 30 to 90 seconds",
  TOUR019: "the topic does not exist in the help manifest, or has no video entry for this tour",
};
export const ACTIONS = ["click", "type", "point", "key", "select", "command", "none"];
export const KEYS = ["Enter", "Escape", "Tab", "ArrowDown", "ArrowUp", "Control+k", "Control+Enter"];
const NEEDS_TARGET = new Set(["click", "type", "point", "select"]);
const TOP = new Set(["format", "id", "title", "topic", "steps"]);
const STEP = new Set(["id", "caption", "action", "target", "text", "key", "value", "command", "input", "wait", "hold", "optional"]);
const ID = /^[a-z][a-z0-9-]{0,40}$/;

/** About 14 characters of caption a second, 2.6 to 9 s: the pause that lets a person read it. The recorder holds exactly this long. */
export const readingMs = (caption) => Math.min(9000, Math.max(2600, Math.round((String(caption).length / 14) * 1000)));
export const estimateSeconds = (steps) => Math.round((steps.reduce((n, s) => n + Math.max(readingMs(s?.caption ?? ""), Number.isInteger(s?.hold) ? s.hold : 0), 0) + 1800) / 1000);

export const safeSelector = (s) => typeof s === "string" && s.length >= 1 && s.length <= 200 && /^[\x20-\x7e]+$/.test(s) && !/(javascript|data|vbscript):/i.test(s);

/**
 * Check a parsed tour. `ctx` (optional): { file } the file name, { topics } the help manifest's contributes.help (checks TOUR019).
 * Returns { ok, errors: [{ code, path, message }] }; never throws.
 */
export function validateTour(tour, ctx = {}) {
  const errors = [];
  const bad = (code, path, extra = "") => errors.push({ code, path, message: RULES[code] + (extra ? ` (${extra})` : "") });
  if (!tour || typeof tour !== "object" || Array.isArray(tour)) { bad("TOUR001", "$"); return { ok: false, errors }; }
  for (const k of Object.keys(tour)) if (!TOP.has(k)) bad("TOUR002", `$.${k}`);
  if (tour.format !== 1) bad("TOUR003", "$.format");
  if (typeof tour.id !== "string" || !ID.test(tour.id) || (ctx.file && ctx.file !== `${tour.id}.tour.json`)) bad("TOUR004", "$.id", ctx.file ? `file ${ctx.file}` : "");
  if (typeof tour.title !== "string" || !tour.title.trim() || tour.title.length > 80) bad("TOUR005", "$.title");
  if (typeof tour.topic !== "string" || !ID.test(tour.topic)) bad("TOUR006", "$.topic");
  if (!Array.isArray(tour.steps) || tour.steps.length < 5 || tour.steps.length > 20) { bad("TOUR007", "$.steps"); return { ok: false, errors }; }
  const seen = new Set();
  tour.steps.forEach((s, i) => {
    const p = `$.steps[${i}]`;
    if (!s || typeof s !== "object" || Array.isArray(s)) { bad("TOUR001", p); return; }
    for (const k of Object.keys(s)) if (!STEP.has(k)) bad("TOUR002", `${p}.${k}`);
    if (typeof s.id !== "string" || !ID.test(s.id) || seen.has(s.id)) bad("TOUR008", `${p}.id`); else seen.add(s.id);
    if (typeof s.caption !== "string" || !s.caption.trim() || s.caption.length > 140 || /[<>`]/.test(s.caption)) bad("TOUR009", `${p}.caption`);
    const a = s.action ?? "none";
    if (!ACTIONS.includes(a)) { bad("TOUR010", `${p}.action`); return; }
    if (NEEDS_TARGET.has(a) && s.target === undefined) bad("TOUR011", `${p}.target`, a);
    if (s.target !== undefined && !safeSelector(s.target)) bad("TOUR012", `${p}.target`);
    if (s.wait !== undefined && !safeSelector(s.wait)) bad("TOUR012", `${p}.wait`);
    if (a === "type" && (typeof s.text !== "string" || !s.text || s.text.length > 200 || /(pass(word|wd)?|secret|token|api[_-]?key|bearer)\b\s*[:=]/i.test(s.text))) bad("TOUR013", `${p}.text`);
    if (a === "key" && !KEYS.includes(s.key)) bad("TOUR014", `${p}.key`);
    if (a === "command" && (typeof s.command !== "string" || !/^[a-z][a-z0-9._-]{0,80}$/.test(s.command) || (s.input !== undefined && (typeof s.input !== "object" || s.input === null || Array.isArray(s.input) || JSON.stringify(s.input).length > 500)))) bad("TOUR015", `${p}.command`);
    if (a === "select" && (typeof s.value !== "string" || !s.value || s.value.length > 80)) bad("TOUR017", `${p}.value`);
    if (s.hold !== undefined && !(Number.isInteger(s.hold) && s.hold >= 0 && s.hold <= 5000)) bad("TOUR016", `${p}.hold`);
    if (s.optional !== undefined && typeof s.optional !== "boolean") bad("TOUR002", `${p}.optional`);
  });
  if (!errors.length) { const sec = estimateSeconds(tour.steps); if (sec < 30 || sec > 90) bad("TOUR018", "$.steps", `${sec} s`); }
  if (ctx.topics && typeof tour.topic === "string") {
    const t = ctx.topics.find((x) => x.id === tour.topic);
    if (!t || !(t.videos ?? []).some((v) => v.src === `web/media/${tour.id}-tour.webm`)) bad("TOUR019", "$.topic", tour.topic);
  }
  return { ok: errors.length === 0, errors };
}

/** Read and validate one file. Returns { tour, errors } (tour is undefined when the file cannot be parsed). */
export function parseTourFile(text, file, ctx = {}) {
  let tour;
  try { tour = JSON.parse(text); } catch { return { tour: undefined, errors: [{ code: "TOUR001", path: "$", message: RULES.TOUR001 }] }; }
  return { tour, errors: validateTour(tour, { ...ctx, file }).errors };
}
export const formatErrors = (file, errors) => errors.map((e) => `${file}: ${e.code} ${e.path}: ${e.message}`).join("\n");
