// Quick tour runner (X30.3, X30.5) shared by scripts/record-tours.mjs and tests/ui/help-tours.spec.mjs. The tours themselves are data:
// extensions/help/tours/<id>.tour.json (format and rules in scripts/lib/tour-source.mjs). This file turns one into actions on the real UI with fake data:
// each step says one sentence (the caption, the transcript line, the story step, and the pause that lets it be read), then acts.
// The runner never types a secret (the validator refuses them) and only touches the page the tour names. Loopback only.
import { readdirSync, readFileSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { ready } from "./ux-env.mjs";
import { parseTourFile, formatErrors, readingMs } from "./tour-source.mjs";

export const TOURS_DIR = join(dirname(fileURLToPath(import.meta.url)), "../../extensions/help/tours");

/** Every tour in extensions/help/tours, validated. Throws one error listing every rule code that failed (a broken tour is never run). */
export function loadTours(dir = TOURS_DIR, ctx = {}) {
  const out = {}, problems = [];
  for (const f of readdirSync(dir).filter((x) => x.endsWith(".tour.json")).sort()) {
    const { tour, errors } = parseTourFile(readFileSync(join(dir, f), "utf8"), f, ctx);
    if (errors.length) problems.push(formatErrors(f, errors)); else out[tour.id] = tour;
  }
  if (problems.length) throw Object.assign(new Error("tour source is invalid:\n" + problems.join("\n")), { problems });
  return out;
}
/** The tours of this repository, with the topic and video of each checked against extensions/help/nebula.json (TOUR019). */
export function loadShippedTours(dir = TOURS_DIR) {
  const man = JSON.parse(readFileSync(join(TOURS_DIR, "../nebula.json"), "utf8"));
  return loadTours(dir, { topics: man.contributes.help });
}

/** A visible pointer for the video (the page itself has none in a recording): a dot that glides to the target and pulses on a click. Added by the tour runner only. */
export const POINTER_SCRIPT = () => {
  const mk = () => {
    if (document.getElementById("tour-pointer") || !document.body) return;
    const d = document.createElement("div");
    d.id = "tour-pointer";
    d.style.cssText = "position:fixed;z-index:2147483647;left:-40px;top:-40px;width:22px;height:22px;margin:-11px 0 0 -11px;border-radius:50%;background:rgba(79,70,229,.35);border:2px solid #4f46e5;pointer-events:none;transition:left .45s ease,top .45s ease,transform .15s ease";
    document.body.append(d);
  };
  addEventListener("DOMContentLoaded", mk); mk();
  document.addEventListener("tour-point", (e) => { mk(); const d = document.getElementById("tour-pointer"); if (!d) return; d.style.left = e.detail.x + "px"; d.style.top = e.detail.y + "px"; if (e.detail.click) { d.style.transform = "scale(1.6)"; setTimeout(() => { d.style.transform = ""; }, 180); } });
};

/** Helpers a step uses; every one waits for its target so a drifting UI fails with the step's sentence. */
export class Hands {
  constructor(page, { pointer = true, pace = 1 } = {}) { this.page = page; this.pointer = pointer; this.pace = pace; }
  async #point(loc, click) {
    if (!this.pointer) return;
    const b = await loc.boundingBox();
    if (b) { await this.page.evaluate((d) => document.dispatchEvent(new CustomEvent("tour-point", { detail: d })), { x: Math.round(b.x + Math.min(b.width / 2, 80)), y: Math.round(b.y + b.height / 2), click }); await this.page.waitForTimeout(500 * this.pace); }
  }
  async #find(sel) { const l = this.page.locator(sel).first(); await l.waitFor({ state: "visible", timeout: 12000 }); return l; }
  async click(sel) { const l = await this.#find(sel); await this.#point(l, false); await this.#point(l, true); await l.click({ timeout: 6000 }); }
  async type(sel, text) { const l = await this.#find(sel); await this.#point(l, true); await l.click(); await l.pressSequentially(text, { delay: this.pace ? 55 : 0 }); }
  async see(sel, timeout = 12000) { await this.page.locator(sel).first().waitFor({ state: "visible", timeout }); }
  async point(sel) { await this.#point(await this.#find(sel), false); }
  async key(k) { await this.page.keyboard.press(k); }
  /** value "first": the first real option, only when nothing is chosen yet. Returns false when there was nothing to do. */
  async select(sel, value, optional) {
    const l = this.page.locator(sel).first();
    if (optional && !(await l.count())) return false;
    await l.waitFor({ state: "visible", timeout: 12000 });
    if (value === "first") {
      if (await l.inputValue()) return false;
      await this.#point(l, true);
      await l.selectOption({ index: 1 });
    } else { await this.#point(l, true); await l.selectOption(value); }
    return true;
  }
  async command(id, input) { const r = await this.page.evaluate(([i, inp]) => window.nebula.commands.run(i, inp), [id, input]); return r; }
}

/** Run one step of a tour source. */
async function act(h, s) {
  switch (s.action ?? "none") {
    case "click": if (s.optional && !(await h.page.locator(s.target).count())) break; await h.click(s.target); break;
    case "type": await h.type(s.target, s.text); break;
    case "point": await h.point(s.target); break;
    case "key": await h.key(s.key); break;
    case "select": await h.select(s.target, s.value, s.optional === true); break;
    case "command": await h.command(s.command, s.input); break;
    default: break;
  }
  if (s.wait) await h.see(s.wait);
}

/**
 * Run one tour on a fresh signed-in page of `env` (scripts/lib/ux-env.mjs). Returns the cues: [{ start, end, text }] in seconds since the first step began.
 * opts.slow false skips the pauses (the drift check): the steps still wait for every target, so a changed page fails with the sentence of the step.
 */
export async function runTour(env, tour, { slow = true, video, theme = "light", width = 1280, height = 720 } = {}) {
  const name = tour.id;
  const { ctx, url } = await env.context({ width, height, theme, video });
  try {
    await ctx.addInitScript(POINTER_SCRIPT);
    const page = await ctx.newPage();
    const t0 = Date.now();
    await page.goto(url + "/");
    await ready(page);
    await page.locator("h1").first().waitFor();
    await page.waitForTimeout(slow ? 1000 : 0);
    const origin = Date.now();
    const offset = (origin - t0) / 1000;
    const hands = new Hands(page, { pointer: slow, pace: slow ? 1 : 0 });
    const cues = [];
    for (const [i, s] of tour.steps.entries()) {
      const start = (Date.now() - origin) / 1000;
      try { await act(hands, s); } catch (e) { throw Object.assign(new Error(`tour ${name}, step ${i + 1} "${s.id}" ("${s.caption}"): ${String(e.message).split("\n")[0]}`), { cause: e }); }
      if (slow) { const spent = Date.now() - origin - start * 1000; await page.waitForTimeout(Math.max(s.hold ?? 0, readingMs(s.caption) - spent)); }
      cues.push({ id: s.id, start, end: (Date.now() - origin) / 1000, text: s.caption });
    }
    if (slow) await page.waitForTimeout(800);
    return { cues, offset, page, close: () => ctx.close() };
  } catch (e) { await ctx.close().catch(() => {}); throw e; }
}

const ts = (s) => { const ms = Math.round(s * 1000); const p = (n, w = 2) => String(n).padStart(w, "0"); return `${p(Math.floor(ms / 3600000))}:${p(Math.floor(ms / 60000) % 60)}:${p(Math.floor(ms / 1000) % 60)}.${p(ms % 1000, 3)}`; };
/** WebVTT for the cues; each cue ends where the next begins (minus a hair) so captions never overlap. */
export function vtt(cues) {
  return "WEBVTT\n\n" + cues.map((c, i) => `${i + 1}\n${ts(c.start)} --> ${ts(Math.max(c.start + 0.5, (cues[i + 1]?.start ?? c.end) - 0.05))}\n${c.text}\n`).join("\n");
}
/** The transcript: the same sentences as paragraphs, headed by the title. */
export const transcript = (title, cues) => `${title}\n\n${cues.map((c) => c.text).join("\n\n")}\n`;

/** The story of a tour for the help page (X30.5): the same steps and the measured times, as plain data (captions are text, nothing else). */
export const story = (tour, cues, seconds) => ({ format: 1, id: tour.id, title: tour.title, seconds: Math.round(seconds), steps: cues.map((c) => ({ id: c.id, caption: c.text, start: Math.round(c.start * 10) / 10, end: Math.round(c.end * 10) / 10 })) });
