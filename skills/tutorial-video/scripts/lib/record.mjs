// The recorder: drives a real Chromium through a validated tour and writes the video (webm), captions (vtt), transcript, story JSON and a poster.
// Deterministic: every step waits for its target and its expected result (no fixed sleeps except the deliberate pacing: reading time and pointer glide).
// Secrets: never in the tour. Sign-in uses a storage state file or TUTORIAL_USER and TUTORIAL_PASSWORD with the selectors of tour.login.
import { realpathSync, mkdirSync, mkdtempSync, readdirSync, renameSync, rmSync, writeFileSync, existsSync, statSync, readFileSync } from "node:fs";
import { createServer } from "node:http";
import { join, resolve, extname, normalize, sep } from "node:path";
import { tmpdir } from "node:os";
import { mergeTheme, readingMs, vtt, transcript, story, storyUrl, validateTour } from "./tour.mjs";
import { overlayScript } from "./overlay.mjs";

export const VIEWPORTS = { desktop: { width: 1280, height: 720 }, phone: { width: 390, height: 844, mobile: true } };
export function parseViewport(v = "desktop") {
  if (VIEWPORTS[v]) return { name: v, ...VIEWPORTS[v] };
  const m = /^(\d{3,4})x(\d{3,4})$/.exec(v);
  if (!m) throw new Error(`--viewport must be desktop, phone or WIDTHxHEIGHT, got "${v}"`);
  return { name: v, width: +m[1], height: +m[2] };
}

/** Load Playwright from the project that uses the skill; the message says exactly what to install. */
export async function loadPlaywright() {
  const loaders = [() => import("playwright"), () => import("playwright-core"), () => import("@playwright/test")];
  for (const load of loaders) { try { const m = await load(); const c = m.chromium ?? m.default?.chromium; if (c) return c; } catch {} }
  throw new Error("Playwright is not installed. Run: npm install --save-dev playwright@1.66.1 && npx playwright install chromium");
}
/** A launched browser, or an Error whose message says how to install it (tests use this to skip). */
export async function launch({ headless = true } = {}) {
  const chromium = await loadPlaywright();
  try { return await chromium.launch({ headless }); }
  catch (e) {
    const msg = String(e.message || e);
    throw new Error(/Executable doesn't exist|install/i.test(msg) ? "Chromium for Playwright is not installed. Run: npx playwright install chromium (on Linux add --with-deps for the system libraries)" : `could not start Chromium: ${msg.split("\n")[0]}`);
  }
}

const MIME = { ".html": "text/html; charset=utf-8", ".js": "text/javascript", ".mjs": "text/javascript", ".css": "text/css", ".json": "application/json", ".svg": "image/svg+xml", ".png": "image/png", ".txt": "text/plain" };
/** Serve a directory on a free 127.0.0.1 port (for demo pages and static builds). Returns { url, close }. Read only, no directory listings, no path escape. */
export function serveDir(dir) {
  const root = realpathSync(resolve(dir));
  let hostOK = () => false;
  const srv = createServer((req, res) => {
    if (!hostOK(req.headers.host)) { res.writeHead(403).end(); return; } // DNS rebinding: only the literal loopback address and port (R49-05b)
    let p; try { p = decodeURIComponent(new URL(req.url, "http://x").pathname); } catch { res.writeHead(400).end(); return; }
    let f = normalize(join(root, p));
    if (f !== root && !f.startsWith(root + sep)) { res.writeHead(403).end(); return; }
    if (existsSync(f) && statSync(f).isDirectory()) f = join(f, "index.html");
    if (!existsSync(f)) { res.writeHead(404).end("not found"); return; }
    try { const real = realpathSync(f); if (real !== root && !real.startsWith(root + sep)) { res.writeHead(403).end(); return; } } catch { res.writeHead(404).end(); return; } // a symlink must not leave the root (R49-05c)
    res.writeHead(200, { "content-type": MIME[extname(f)] ?? "application/octet-stream", "cache-control": "no-store" }).end(readFileSync(f));
  });
  return new Promise((ok) => srv.listen(0, "127.0.0.1", () => { hostOK = (h) => h === `127.0.0.1:${srv.address().port}`; ok({ url: `http://127.0.0.1:${srv.address().port}`, close: () => new Promise((r) => srv.close(r)) }); }));
}

const pathOf = (u) => storyUrl(u); // path and query keys only (R49-04): values and the fragment may hold tokens
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function waitCondition(page, c, timeout) {
  if (c.visible) await page.locator(c.visible).first().waitFor({ state: "visible", timeout });
  if (c.hidden) await page.locator(c.hidden).first().waitFor({ state: "hidden", timeout });
  if (c.urlIncludes) await page.waitForURL((u) => u.href.includes(c.urlIncludes), { timeout });
  if (c.text) await page.waitForFunction((t) => document.body?.innerText.includes(t), c.text, { timeout });
}
async function settleScroll(page) { // resolves when the scroll position has not changed for 3 frames
  await page.evaluate(() => new Promise((res) => { let last = -1, same = 0; const f = () => { const y = scrollY + "," + scrollX; same = y === last ? same + 1 : 0; last = y; same >= 3 ? res() : requestAnimationFrame(f); }; f(); }));
}

/**
 * Record (or with check:true only run) one tour.
 * opts: { tour, baseUrl, outDir, viewport, scheme, captions: "burn"|"none", theme, storageState, check, headed, pace }
 * Returns { files, seconds, cues }. Throws with the step id and caption when a step cannot complete; nothing is written then.
 */
export async function record(opts) {
  const { tour, baseUrl, outDir, viewport = parseViewport("desktop"), scheme = "light", captions = "burn", check = false, headed = false, pace = 1 } = opts;
  const v = validateTour(tour);
  if (!v.ok) throw Object.assign(new Error("tour is invalid:\n" + v.errors.map((e) => `${e.code} ${e.path}: ${e.message}`).join("\n")), { issues: v.errors });
  if (!/^https?:\/\//.test(baseUrl)) throw new Error("--url must be an http(s) address");
  const base = new URL(baseUrl), theme = mergeTheme(tour.theme, opts.theme);
  const timeout = tour.timeoutMs ?? 10000, slow = !check;
  const browser = await launch({ headless: !headed });
  const scratch = mkdtempSync(join(tmpdir(), `tutorial-${tour.id}-`));
  try {
    let storageState = opts.storageState;
    if (!storageState && tour.login) storageState = await signIn(browser, base, tour.login, timeout);
    const ctx = await browser.newContext({
      viewport: { width: viewport.width, height: viewport.height }, colorScheme: scheme, deviceScaleFactor: 1, isMobile: !!viewport.mobile, hasTouch: !!viewport.mobile,
      locale: tour.lang ?? "en-US", storageState, ...(slow ? { recordVideo: { dir: scratch, size: { width: viewport.width, height: viewport.height } } } : {}),
    });
    ctx.setDefaultTimeout(timeout);
    await ctx.addInitScript(overlayScript, { theme, redact: tour.redact ?? [], showCaptions: captions === "burn", vw: viewport.width });
    const t0 = Date.now();
    const page = await ctx.newPage();
    await page.goto(new URL(tour.start ?? "/", base).href);
    if (tour.ready) await waitCondition(page, tour.ready, timeout);
    await page.evaluate(() => document.fonts?.ready); // fonts loaded: no reflow in the first frame
    if (slow) await sleep(700); // pacing: a short still opening
    let poster = tour.poster === undefined ? await shoot(page, scratch) : undefined;
    const cues = [], sec = () => (Date.now() - t0) / 1000;
    for (const [i, s] of tour.steps.entries()) {
      const start = sec(), began = Date.now();
      try {
        await page.evaluate((t) => window.__tutorial?.caption(t), s.caption);
        await act(page, s, base, timeout, slow);
        if (s.expect) await waitCondition(page, s.expect, timeout);
      } catch (e) {
        if (s.optional && /Timeout/.test(String(e.message))) { /* optional step whose target is absent: skip quietly */ }
        else throw Object.assign(new Error(`tour ${tour.id}, step ${i + 1} "${s.id}" ("${s.caption}"): ${String(e.message).split("\n")[0]}`), { cause: e });
      }
      if (slow) await sleep(Math.max(s.hold ?? 0, readingMs(s.caption, pace) - (Date.now() - began)));
      if (tour.poster === s.id) poster = await shoot(page, scratch);
      cues.push({ id: s.id, start, end: sec(), text: s.caption, action: s.action ?? "point", target: s.target, url: pathOf(page.url()), expect: s.expect });
    }
    if (slow) { await sleep(600); await page.evaluate(() => window.__tutorial?.caption("")); await sleep(400); }
    const seconds = sec();
    await page.close();
    await ctx.close();
    if (check) return { files: [], seconds, cues };
    const raw = join(scratch, readdirSync(scratch).find((x) => x.endsWith(".webm")));
    const stem = tour.id + (viewport.name !== "desktop" ? `-${viewport.name.replace(/[^a-z0-9]+/g, "")}` : "") + (scheme === "dark" ? "-dark" : "");
    const staged = join(scratch, "staged");
    mkdirSync(staged);
    const put = (name, data) => writeFileSync(join(staged, `${stem}${name}`), data);
    renameSync(raw, join(staged, `${stem}.webm`));
    put(".vtt", vtt(cues));
    put(".txt", transcript(tour.title, cues));
    put(".story.json", JSON.stringify(story(tour, cues, seconds, { viewport: viewport.name, scheme, captions }), null, 1) + "\n");
    if (poster) renameSync(poster, join(staged, `${stem}.poster.png`));
    for (const f of readdirSync(staged)) if (!statSync(join(staged, f)).size) throw new Error(`${f} is empty`);
    mkdirSync(outDir, { recursive: true });
    const files = readdirSync(staged).map((f) => { renameSync(join(staged, f), join(outDir, f)); return join(outDir, f); }); // only now are older files replaced
    return { files, seconds, cues };
  } finally { await browser.close(); rmSync(scratch, { recursive: true, force: true }); }
}

async function shoot(page, dir) { // poster without the overlay, after the page is ready
  const f = join(dir, "poster.png");
  await page.evaluate(() => window.__tutorial?.hide(true));
  await page.screenshot({ path: f });
  await page.evaluate(() => window.__tutorial?.hide(false));
  return f;
}

async function signIn(browser, base, login, timeout) {
  const user = process.env.TUTORIAL_USER, pass = process.env.TUTORIAL_PASSWORD;
  if (!user || !pass) throw new Error("this tour has a login block: set TUTORIAL_USER and TUTORIAL_PASSWORD (or pass --storage-state=file). Credentials are never read from the tour file.");
  const c = await browser.newContext(); // a separate context: the sign-in is not recorded
  try {
    const p = await c.newPage();
    p.setDefaultTimeout(timeout);
    await p.goto(new URL(login.url, base).href);
    await p.locator(login.user).first().fill(user);
    await p.locator(login.password).first().fill(pass);
    await p.locator(login.submit).first().click();
    await p.locator(login.after).first().waitFor({ state: "visible" });
    return await c.storageState();
  } finally { await c.close(); }
}

async function act(page, s, base, timeout, slow) {
  const a = s.action ?? "point", at = () => page.locator(s.target).first();
  const glide = async (loc) => {
    await loc.waitFor({ state: "visible", timeout });
    await loc.scrollIntoViewIfNeeded();
    const b = await loc.boundingBox();
    if (!b) throw new Error("target has no box");
    await page.mouse.move(Math.round(b.x + Math.min(b.width / 2, 120)), Math.round(b.y + b.height / 2));
    if (slow) await page.evaluate(() => window.__tutorial?.arrived());
  };
  switch (a) {
    case "click": { if (s.optional && !(await page.locator(s.target).count())) return; const l = at(); await glide(l); await l.click({ timeout }); break; }
    case "type": {
      const l = at(); await glide(l);
      if (await l.evaluate((el) => el instanceof HTMLInputElement && el.type === "password")) throw new Error("refusing to type into a password field: use login (TUTORIAL_USER, TUTORIAL_PASSWORD) or a storage state");
      await l.click(); await l.pressSequentially(s.text, { delay: slow ? 45 : 0 }); break;
    }
    case "point": await glide(at()); break;
    case "wait": if (s.target) await at().waitFor({ state: "visible", timeout }); break;
    case "goto": { const u = new URL(s.url, base); if (u.origin !== base.origin) throw new Error(`goto leaves the recorded origin (${u.origin})`); await page.goto(u.href); break; }
    case "press": if (s.target) await at().focus(); await page.keyboard.press(s.key); break;
    case "scroll":
      if (s.target) await at().evaluate((el) => el.scrollIntoView({ behavior: "smooth", block: "center" }));
      else await page.evaluate((by) => scrollBy({ top: by, behavior: "smooth" }), s.by);
      await settleScroll(page);
      break;
  }
}
