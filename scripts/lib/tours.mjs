// Quick tour definitions (X30.3) and the runner shared by scripts/record-tours.mjs and tests/ui/help-tours.spec.mjs.
// A tour is a list of steps on the real UI with fake data: each step says one sentence (the caption, the transcript and the pause that lets
// it be read), then acts. The same steps are used to record the video and to check that the UI has not drifted away from the tour.
//   step = { say, act(page, t), hold? }   say: plain sentence (no jargon, under 110 characters is best); act: Playwright actions; hold: extra ms to stay
// The runner never types a secret and never touches another page than the tour names. Loopback only.
import { ready } from "./ux-env.mjs";

const reading = (s) => Math.min(9000, Math.max(2600, Math.round((s.length / 14) * 1000))); // about 14 characters a second, 2.6 to 9 s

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
  async click(sel) { const l = this.page.locator(sel).first(); await l.waitFor({ state: "visible", timeout: 12000 }); await this.#point(l, false); await this.#point(l, true); await l.click({ timeout: 6000 }); }
  async type(sel, text) { const l = this.page.locator(sel).first(); await l.waitFor({ state: "visible", timeout: 12000 }); await this.#point(l, true); await l.click(); await l.pressSequentially(text, { delay: this.pace ? 55 : 0 }); }
  async see(sel, timeout = 12000) { await this.page.locator(sel).first().waitFor({ state: "visible", timeout }); }
  async point(sel) { const l = this.page.locator(sel).first(); await l.waitFor({ state: "visible", timeout: 12000 }); await this.#point(l, false); }
  async nav(id) { await this.click(`[data-testid=nav-${id}]`); }
  async key(k) { await this.page.keyboard.press(k); }
}

const H1 = (t) => `h1:text-is("${t}")`;

export const TOURS = {
  explorer: {
    title: "Quick tour: Explorer", route: "/explorer", topic: "explorer",
    steps: [
      { say: "Explorer is where you search your logs. Open it from the menu.", act: (h) => h.nav("explorer").then(() => h.see("[data-testid=event-row]")) },
      { say: "The latest events from your logs appear at once, with a chart of how many arrived and when.", act: (h) => h.point("[data-testid=histogram-panel]") },
      { say: "Choose how far back to look. One hour is a good start.", act: async (h) => { await h.click("[data-testid=range-1h]"); await h.see("[data-testid=event-row]"); } },
      { say: "Type a word or a field and its value, like severity text equals ERROR, to narrow the events.", act: (h) => h.type("[data-testid=query-text]", "severity_text:ERROR") },
      { say: "Press Run. Only the errors are left.", act: async (h) => { await h.click("[data-testid=run]"); await h.see("[data-testid=event-row]"); } },
      { say: "Open a row to read every field of that event.", act: async (h) => { await h.click("[data-testid=row-toggle-0]"); await h.page.waitForTimeout(600); } },
      { say: "Each row links to the trace and the metrics of the same service. Choose Trace.", act: async (h) => { await h.point("[data-testid=row-related-trace-0]"); await h.click("[data-testid=row-related-trace-0]"); await h.see("svg[role=tree]"); } },
      { say: "You land on that request in Traces. Use the Back chip to return to your search.", act: async (h) => { await h.click("[data-testid=back-chip]"); await h.see("[data-testid=event-row]"); } },
      { say: "That is Explorer. The Help link on every page opens this guide.", act: (h) => h.point("[data-testid=help-link]"), hold: 1500 },
    ],
  },
  metrics: {
    title: "Quick tour: Metrics", route: "/metrics", topic: "metrics",
    steps: [
      { say: "Metrics draws charts from Prometheus. Open it from the menu.", act: (h) => h.nav("metrics").then(() => h.see('svg[aria-label^="Metrics:"]')) },
      { say: "A chart of the request rate is already drawn. Hover it to read the value of each line.", act: (h) => h.point("[data-testid=plot]") },
      { say: "The builder writes the query for you. Pick a template, such as the CPU one.", act: async (h) => { await h.click("[data-testid=template-cpu]"); await h.page.waitForTimeout(500); } },
      { say: "Press Run to draw it.", act: async (h) => { await h.click("[data-testid=run]"); await h.see('svg[aria-label^="Metrics:"]'); } },
      { say: "You can group the lines by a label, for example by service.", act: async (h) => { await h.click("[data-testid=group-service]"); await h.page.waitForTimeout(500); } },
      { say: "The query behind the chart is shown here, and you can edit it by hand.", act: (h) => h.point("[data-testid=compiled]") },
      { say: "Open Options to change the step, the unit or the chart type.", act: async (h) => { await h.click("[data-testid=options]"); await h.page.waitForTimeout(800); } },
      { say: "The Related strip opens the logs and traces of the same service, over the same time range.", act: (h) => h.point("[data-testid=related]") },
      { say: "That is Metrics. The Help link has the full guide.", act: (h) => h.point("[data-testid=help-link]"), hold: 1500 },
    ],
  },
  traces: {
    title: "Quick tour: Traces", route: "/traces", topic: "traces",
    steps: [
      { say: "Traces follows one request through all your services. Open it from the menu.", act: (h) => h.nav("traces").then(() => h.see("[data-testid=search]")) },
      { say: "Choose a time range, then press Search.", act: async (h) => { await h.click("[data-testid=range-1h]"); await h.click("[data-testid=search]"); await h.see("[data-testid=trace-results]"); } },
      { say: "Each row is one request: what it did, how long it took, how many steps and whether any failed.", act: (h) => h.point("[data-testid=trace-row-0]") },
      { say: "Filters narrow the search by operation, duration or tags.", act: async (h) => { await h.click("[data-testid=filters-toggle]"); await h.page.waitForTimeout(700); } },
      { say: "Open a trace to see its waterfall.", act: async (h) => { await h.click("[data-testid=trace-open-0]"); await h.see("svg[role=tree]"); } },
      { say: "Every bar is one step. The longer the bar, the more time it took.", act: (h) => h.point("svg[role=tree]"), hold: 1500 },
      { say: "From a trace you can jump to the logs or the metrics of the same service.", act: (h) => h.point("[data-testid=journey]") },
      { say: "That is Traces. The Help link has the full guide.", act: (h) => h.point("[data-testid=help-link]"), hold: 1500 },
    ],
  },
  migrate: {
    title: "Quick tour: Migration", route: "/migrate", topic: "migrate",
    steps: [
      { say: "Migration moves your data from another system into OpenTelemetry. Open it from the menu.", act: (h) => h.nav("migrate").then(() => h.see("[data-testid=new-migration]")) },
      { say: "On the right are the systems it can read from. Choose Prometheus to start.", act: async (h) => { await h.point("[data-testid=mg-supported]"); await h.click("[data-testid=start-source-prometheus]"); await h.see("[data-testid=next-1]"); } },
      { say: "The wizard has five steps. The name and the target are already filled in.", act: (h) => h.point(".mg-steps"), hold: 800 },
      { say: "Choose the data source to read from, then continue.", act: async (h) => { const s = h.page.locator("[data-testid=source-ds]"); if ((await s.count()) && (await s.evaluate((e) => !e.value))) await s.selectOption({ index: 1 }); await h.click("[data-testid=next-1]"); await h.see("[data-testid=step-scope]"); } },
      { say: "Say what to move. Nothing is contacted yet, and nothing is written until you confirm.", act: (h) => h.point("[data-testid=step-scope]"), hold: 1200 },
      { say: "Save to reach the plan. The plan previews what would move before anything runs.", act: async (h) => { const s = h.page.locator("[data-testid=sink-ds]"); if ((await s.count()) && (await s.evaluate((e) => !e.value))) await s.selectOption({ index: 1 }); await h.click("[data-testid=create]"); await h.see("[data-testid=plan-run]"); } },
      { say: "Back on the first page, the tools convert queries and dashboards from other products.", act: async (h) => { await h.click("nav[aria-label=Breadcrumb] a"); await h.see("[data-testid=open-queries]"); await h.point("[data-testid=open-queries]"); } },
      { say: "That is Migration. The Help link has the full guide.", act: (h) => h.point("[data-testid=help-link]"), hold: 1500 },
    ],
  },
};

/**
 * Run one tour on a fresh signed-in page of `env` (scripts/lib/ux-env.mjs). Returns the cues: [{ start, end, text }] in seconds since the first step began.
 * opts.slow false skips the pauses (the drift check): the steps still wait for every target, so a changed page fails with the sentence of the step.
 */
export async function runTour(env, name, { slow = true, video, theme = "light", width = 1280, height = 720 } = {}) {
  const tour = TOURS[name];
  if (!tour) throw new Error("no tour called " + name);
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
      try { await s.act(hands); } catch (e) { throw Object.assign(new Error(`tour ${name}, step ${i + 1} ("${s.say}"): ${String(e.message).split("\n")[0]}`), { cause: e }); }
      if (slow) { const spent = Date.now() - origin - start * 1000; await page.waitForTimeout(Math.max(s.hold ?? 0, reading(s.say) - spent)); }
      cues.push({ start, end: (Date.now() - origin) / 1000, text: s.say });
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
