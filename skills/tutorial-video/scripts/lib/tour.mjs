// Tour source format (format 1), its validator and the pure output builders (captions, transcript, story). No dependencies.
// Every problem has a stable rule code (TV0xx) so tests and CI logs can match on it; RULES says what each one means.
export const RULES = {
  TV001: "the file is not valid JSON, or not an object",
  TV002: "an unknown property (tours are strict: a typo would silently do nothing)",
  TV003: "format must be 1",
  TV004: "id must be lower case words joined by hyphens, at most 41 characters (and equal to the file name before .tour.json)",
  TV005: "title is required, 1 to 80 characters",
  TV006: "steps must be a list of 1 to 40 steps",
  TV007: "a step id must be lower case words joined by hyphens and unique in the tour",
  TV008: "caption is required, plain text of 1 to 140 characters (no angle brackets or backticks)",
  TV009: "action is not one of click, type, point, wait, goto, press, scroll",
  TV010: "this action needs a target selector",
  TV011: "a selector is not safe: 1 to 200 printable ASCII characters on one line, no javascript:, data: or vbscript: addresses",
  TV012: "type needs text (1 to 200 characters) that is not a secret (no password, token or key values)",
  TV013: "goto needs url: a path starting with / or an http(s) address (the recorder only follows the origin it was given)",
  TV014: "press needs key such as Enter, Escape, Tab, ArrowDown, Control+k",
  TV015: "scroll needs a target or by (whole pixels, -5000 to 5000)",
  TV016: "hold must be a whole number of milliseconds from 0 to 8000",
  TV017: "expect must be an object with visible, hidden (selectors), urlIncludes or text (strings up to 200 characters); wait needs a target or an expect",
  TV018: "theme has an unknown key or a value out of range (colors: hex, rgb(a), hsl(a) or a plain name)",
  TV019: "redact must be a list of up to 20 safe selectors without braces or semicolons",
  TV020: "start must be a path starting with /; ready, login, lang, timeoutMs or poster is malformed",
  TV021: "poster must be the id of a step",
};
export const ACTIONS = ["click", "type", "point", "wait", "goto", "press", "scroll"];
const NEEDS_TARGET = new Set(["click", "type", "point"]);
const TOP = new Set(["format", "id", "title", "lang", "start", "ready", "login", "redact", "theme", "timeoutMs", "poster", "steps"]);
const STEP = new Set(["id", "caption", "action", "target", "text", "url", "key", "by", "hold", "expect", "optional"]);
const ID = /^[a-z][a-z0-9-]{0,40}$/;
const KEY = /^((Control|Shift|Alt|Meta)\+)*([A-Z][A-Za-z0-9]*|[a-z0-9])$/;

/** The look of the dot, the ripple, the cursor and the caption bar. A tour (or --theme=file.json) overrides any of these. */
export const DEFAULT_THEME = {
  cursor: "dot",            // "dot" or "arrow"
  dotColor: "#4f46e5", dotSize: 22, rippleColor: "#4f46e5", glideMs: 550,
  captionColor: "#ffffff", captionBackground: "rgba(0,0,0,0.78)",
  fontFamily: "system-ui, 'Noto Sans CJK SC', 'Noto Sans', sans-serif",
  fontSize: "auto",          // "auto" = about 2.2% of the width (4.5% on a phone), never below 18 px; or a number of px
  captionPosition: "bottom", // "bottom" or "top"
  safeAreaPct: 6,            // distance of the caption bar from the edge, % of the height (keeps it out of player controls)
};
const THEME_TYPES = {
  cursor: (v) => v === "dot" || v === "arrow",
  dotColor: color, rippleColor: color, captionColor: color, captionBackground: color,
  dotSize: (v) => Number.isFinite(v) && v >= 8 && v <= 80,
  glideMs: (v) => Number.isInteger(v) && v >= 0 && v <= 3000,
  fontFamily: (v) => typeof v === "string" && v.length <= 200 && /^[\w ,'"-]+$/.test(v),
  fontSize: (v) => v === "auto" || (Number.isFinite(v) && v >= 12 && v <= 72),
  captionPosition: (v) => v === "bottom" || v === "top",
  safeAreaPct: (v) => Number.isFinite(v) && v >= 0 && v <= 25,
};
function color(v) { return typeof v === "string" && v.length <= 60 && /^(#[0-9a-fA-F]{3,8}|(rgb|hsl)a?\([0-9.,%\s/]+\)|[a-zA-Z]+)$/.test(v); }
/** Valid theme keys only; returns the merged theme or throws on a bad one. */
export function mergeTheme(...layers) {
  const out = { ...DEFAULT_THEME };
  for (const l of layers) for (const [k, v] of Object.entries(l ?? {})) { if (!THEME_TYPES[k]?.(v)) throw new Error(`theme: bad key or value "${k}"`); out[k] = v; }
  return out;
}

export const safeSelector = (s) => typeof s === "string" && s.length >= 1 && s.length <= 200 && /^[\x20-\x7e]+$/.test(s) && !/(javascript|data|vbscript):/i.test(s);
const text200 = (s) => typeof s === "string" && s.length >= 1 && s.length <= 200;
// CJK and other wide letters take longer to read per character than Latin ones.
const wide = /[\u2e80-\u9fff\uac00-\ud7af\uff00-\uffef]/g;
/** How long a person needs to read a caption: about 14 Latin characters a second (a wide character counts 2.3), between 2.6 and 9 s. */
export function readingMs(caption, pace = 1) {
  const s = String(caption), w = (s.match(wide) || []).length, units = s.length - w + w * 2.3;
  return Math.round(Math.min(9000, Math.max(2600, (units / 14) * 1000)) * pace);
}
export const estimateSeconds = (steps, pace = 1) => Math.round((steps.reduce((n, s) => n + Math.max(readingMs(s?.caption ?? "", pace), Number.isInteger(s?.hold) ? s.hold : 0), 0) + 2000) / 1000);

function checkExpect(e, bad, p) {
  if (!e || typeof e !== "object" || Array.isArray(e)) return bad("TV017", p);
  for (const [k, v] of Object.entries(e)) {
    if (k === "visible" || k === "hidden") { if (!safeSelector(v)) bad("TV011", `${p}.${k}`); }
    else if (k === "urlIncludes" || k === "text") { if (!text200(v)) bad("TV017", `${p}.${k}`); }
    else bad("TV017", `${p}.${k}`);
  }
  if (!Object.keys(e).length) bad("TV017", p);
}

/**
 * Check a parsed tour. ctx: { file } the file name. Returns { ok, errors, warnings } and never throws.
 * Warnings (not errors): a clip shorter than 5 s or longer than 90 s, a click or type with no expect and no later step that proves it worked.
 */
export function validateTour(tour, ctx = {}) {
  const errors = [], warnings = [];
  const bad = (code, path, extra = "") => errors.push({ code, path, message: RULES[code] + (extra ? ` (${extra})` : "") });
  if (!tour || typeof tour !== "object" || Array.isArray(tour)) { bad("TV001", "$"); return { ok: false, errors, warnings }; }
  for (const k of Object.keys(tour)) if (!TOP.has(k)) bad("TV002", `$.${k}`);
  if (tour.format !== 1) bad("TV003", "$.format");
  if (typeof tour.id !== "string" || !ID.test(tour.id) || (ctx.file && ctx.file !== `${tour.id}.tour.json`)) bad("TV004", "$.id", ctx.file ? `file ${ctx.file}` : "");
  if (typeof tour.title !== "string" || !tour.title.trim() || tour.title.length > 80) bad("TV005", "$.title");
  if (tour.lang !== undefined && !(typeof tour.lang === "string" && /^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$/.test(tour.lang))) bad("TV020", "$.lang");
  if (tour.start !== undefined && !(typeof tour.start === "string" && /^\/[\x21-\x7e]*$/.test(tour.start))) bad("TV020", "$.start");
  if (tour.timeoutMs !== undefined && !(Number.isInteger(tour.timeoutMs) && tour.timeoutMs >= 1000 && tour.timeoutMs <= 60000)) bad("TV020", "$.timeoutMs");
  if (tour.ready !== undefined) {
    if (!tour.ready || typeof tour.ready !== "object" || Array.isArray(tour.ready)) bad("TV020", "$.ready");
    else for (const [k, v] of Object.entries(tour.ready)) { if (k !== "visible" && k !== "hidden") bad("TV002", `$.ready.${k}`); else if (!safeSelector(v)) bad("TV011", `$.ready.${k}`); }
  }
  if (tour.login !== undefined) {
    const l = tour.login;
    if (!l || typeof l !== "object" || Array.isArray(l)) bad("TV020", "$.login");
    else {
      for (const k of Object.keys(l)) if (!["url", "user", "password", "submit", "after"].includes(k)) bad("TV002", `$.login.${k}`); // selectors only: the values come from TUTORIAL_USER and TUTORIAL_PASSWORD
      for (const k of ["user", "password", "submit", "after"]) if (!safeSelector(l[k])) bad("TV011", `$.login.${k}`);
      if (!(typeof l.url === "string" && /^\/[\x21-\x7e]*$/.test(l.url))) bad("TV020", "$.login.url");
    }
  }
  if (tour.redact !== undefined && !(Array.isArray(tour.redact) && tour.redact.length <= 20 && tour.redact.every((s) => safeSelector(s) && !/[{};]/.test(s)))) bad("TV019", "$.redact");
  if (tour.theme !== undefined) {
    if (!tour.theme || typeof tour.theme !== "object" || Array.isArray(tour.theme)) bad("TV018", "$.theme");
    else try { mergeTheme(tour.theme); } catch (e) { bad("TV018", "$.theme", e.message); }
  }
  if (!Array.isArray(tour.steps) || tour.steps.length < 1 || tour.steps.length > 40) { bad("TV006", "$.steps"); return { ok: false, errors, warnings }; }
  const seen = new Set();
  tour.steps.forEach((s, i) => {
    const p = `$.steps[${i}]`;
    if (!s || typeof s !== "object" || Array.isArray(s)) { bad("TV001", p); return; }
    for (const k of Object.keys(s)) if (!STEP.has(k)) bad("TV002", `${p}.${k}`);
    if (typeof s.id !== "string" || !ID.test(s.id) || seen.has(s.id)) bad("TV007", `${p}.id`); else seen.add(s.id);
    if (typeof s.caption !== "string" || !s.caption.trim() || s.caption.length > 140 || /[<>`]/.test(s.caption)) bad("TV008", `${p}.caption`);
    const a = s.action ?? "point";
    if (!ACTIONS.includes(a)) { bad("TV009", `${p}.action`); return; }
    if (NEEDS_TARGET.has(a) && s.target === undefined) bad("TV010", `${p}.target`, a);
    if (s.target !== undefined && !safeSelector(s.target)) bad("TV011", `${p}.target`);
    if (a === "type" && (!text200(s.text) || looksSecret(s.text))) bad("TV012", `${p}.text`);
    if (a === "goto" && !(typeof s.url === "string" && s.url.length <= 500 && /^(\/(?!\/)|https?:\/\/)[\x21-\x7e]*$/.test(s.url))) bad("TV013", `${p}.url`);
    if (a === "press" && !(typeof s.key === "string" && KEY.test(s.key) || /^(Enter|Escape|Tab|Space|Backspace|Delete|Home|End|PageUp|PageDown|Arrow(Up|Down|Left|Right))$/.test(s.key ?? ""))) bad("TV014", `${p}.key`);
    if (a === "scroll" && s.target === undefined && !(Number.isInteger(s.by) && Math.abs(s.by) <= 5000)) bad("TV015", `${p}.by`);
    if (s.hold !== undefined && !(Number.isInteger(s.hold) && s.hold >= 0 && s.hold <= 8000)) bad("TV016", `${p}.hold`);
    if (s.expect !== undefined) checkExpect(s.expect, bad, `${p}.expect`);
    if (a === "wait" && s.target === undefined && s.expect === undefined) bad("TV017", `${p}`);
    if (s.optional !== undefined && typeof s.optional !== "boolean") bad("TV002", `${p}.optional`);
  });
  if (tour.poster !== undefined && !tour.steps.some((s) => s?.id === tour.poster)) bad("TV021", "$.poster");
  if (!errors.length) {
    const sec = estimateSeconds(tour.steps);
    if (sec < 5) warnings.push({ code: "TV-W1", path: "$.steps", message: `estimated ${sec} s: very short` });
    if (sec > 90) warnings.push({ code: "TV-W2", path: "$.steps", message: `estimated ${sec} s: long, prefer 5 to 20 s clips and split the tour` });
    tour.steps.forEach((s, i) => { if ((s.action === "click" || s.action === "type") && !s.expect && !tour.steps[i + 1]?.expect && !s.optional) warnings.push({ code: "TV-W3", path: `$.steps[${i}]`, message: "no expected result here or on the next step: a silent failure would be recorded as a success" }); });
  }
  return { ok: errors.length === 0, errors, warnings };
}

/** Read and validate JSON text. Returns { tour, errors, warnings } (tour is undefined when the text cannot be parsed). */
export function parseTour(text, file) {
  let tour;
  try { tour = JSON.parse(text); } catch { return { tour: undefined, errors: [{ code: "TV001", path: "$", message: RULES.TV001 }], warnings: [] }; }
  return { tour, ...validateTour(tour, { file }) };
}
export const formatIssues = (file, issues) => issues.map((e) => `${file}: ${e.code} ${e.path}: ${e.message}`).join("\n");

const ts = (s) => { const ms = Math.round(s * 1000), p = (n, w = 2) => String(n).padStart(w, "0"); return `${p(Math.floor(ms / 3600000))}:${p(Math.floor(ms / 60000) % 60)}:${p(Math.floor(ms / 1000) % 60)}.${p(ms % 1000, 3)}`; };
/** WebVTT for the cues; each cue ends where the next begins (minus a hair) so captions never overlap. */
export const vtt = (cues) => "WEBVTT\n\n" + cues.map((c, i) => `${i + 1}\n${ts(c.start)} --> ${ts(Math.max(c.start + 0.5, (cues[i + 1]?.start ?? c.end) - 0.05))}\n${c.text}\n`).join("\n");
/** Plain transcript: the title, then the captions as paragraphs. */
export const transcript = (title, cues) => `${title}\n\n${cues.map((c) => c.text).join("\n\n")}\n`;
/** Story JSON: the steps with measured times, the page address (path and query) after each step and the expected result. Plain data, safe to render as text. */
export const story = (tour, cues, seconds, extra = {}) => ({
  format: 1, id: tour.id, title: tour.title, lang: tour.lang ?? "en", seconds: Math.round(seconds), ...extra,
  steps: cues.map((c) => ({ id: c.id, caption: c.text, action: c.action, ...(c.target ? { target: c.target } : {}), ...(c.url ? { url: storyUrl(c.url) } : {}), ...(c.expect ? { expect: c.expect } : {}), start: Math.round(c.start * 10) / 10, end: Math.round(c.end * 10) / 10 })),
});

/** What the story file may keep of a page address (R49-04): the path and the query KEYS only. Values and the fragment can hold OIDC code and state,
 *  access tokens or share tokens, and the file is published next to the video. Takes a full URL or a path, returns undefined when it cannot be read. */
export function storyUrl(u) {
  try {
    const x = new URL(u, "http://x.invalid");
    const keys = [...new Set([...x.searchParams.keys()])].map((k) => k.slice(0, 40).replace(/[^\w.\-\[\]]/g, "_"));
    return x.pathname + (keys.length ? "?" + keys.join("&") : "");
  } catch { return undefined; }
}

// Typed text is published in the transcript and story, so it must not look like a credential (R49-05a). Same shapes as core/server/journey/redact.go.
const SECRET_SHAPES = [/(pass(word|wd)?|secret|token|api[_-]?key|bearer)\b\s*[:=]/i, /bearer\s+[a-z0-9._~+/=-]{8,}/i, /eyJ[a-zA-Z0-9_-]{8,}\.[a-zA-Z0-9_-]{8,}\.[a-zA-Z0-9_-]*/,
  /\b(?:AKIA|ASIA)[0-9A-Z]{16}\b/, /[A-Za-z0-9+/_=-]{33,}/, /[0-9a-f]{32,}/i, /(nbl_[a-z0-9]{8,}|-----BEGIN [A-Z ]*PRIVATE KEY-----|\b(?:sk|pk|ghp|gho|xox[bap])[-_][A-Za-z0-9_-]{16,})/i];
export const looksSecret = (t) => typeof t === "string" && SECRET_SHAPES.some((re) => re.test(t));
