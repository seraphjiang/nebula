// X25.30: what the runner records when a step times out, so an intermittent timeout (correlate:metrics-to-traces failed once at 1440 in
// pass 3 and passed 8 of 8 in isolation) can be told apart: product (the page shows an error, a spinner, the wrong route) or runner
// (the page is fine and the wait was too short). Never throws: the page may already be closed.
import { mkdirSync } from "node:fs";
import { join } from "node:path";

const clip = (s, n) => (s.length > n ? s.slice(0, n - 1) + "…" : s);

/** Page URL, a short snippet of the visible text and the path of a screenshot (empty string when it could not be taken). */
export async function diagnose(page, { dir = "", name = "step", maxText = 300 } = {}) {
  const out = { url: "", text: "", screenshot: "" };
  try { out.url = String(page.url()); } catch { /* closed */ }
  try { out.text = clip(String(await page.evaluate(() => document.body?.innerText ?? "")).replace(/\s+/g, " ").trim(), maxText); } catch { /* closed or navigating */ }
  if (dir) {
    try {
      mkdirSync(dir, { recursive: true });
      const file = join(dir, `${name.replace(/[^A-Za-z0-9._-]+/g, "_")}.png`);
      await page.screenshot({ path: file, timeout: 3000 });
      out.screenshot = file;
    } catch { /* no screenshot: the URL and text still help */ }
  }
  return out;
}

/** One line for the log and metrics.md. */
export const diagLine = (d) => d ? `url ${d.url || "?"}; text "${d.text}"${d.screenshot ? `; screenshot ${d.screenshot}` : ""}` : "";
