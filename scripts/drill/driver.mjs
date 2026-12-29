// The browser driver of the on-call drill: a server that owns one Playwright chromium page and answers a thin CLI (scripts/drill/cli.mjs).
// The player gets text and a reduced screenshot, never a way off the app: no goto, no evaluate, cross-origin requests are aborted.
// The session cookie is injected into the browser context; it is redacted from everything echoed or logged.
import { chromium } from "@playwright/test";
import { createServer } from "node:http";
import { randomBytes, timingSafeEqual } from "node:crypto";
import { mkdirSync, writeFileSync, rmSync } from "node:fs";
import { join } from "node:path";
import { chromiumPath } from "../lib/ux-env.mjs";
import { captureRoots } from "../../tests/e2e/lib.mjs";
import { appendStep, TOKEN_FILE, pointerFile } from "./steps.mjs";

const ENDED = "run ended";
const MAX_WAIT_S = 10;

// Runs in the page: interactive elements (open shadow roots included) in reading order, each with role and visible name.
const SCAN = () => {
  const out = [];
  const visible = (el) => {
    const r = el.getBoundingClientRect(), cs = getComputedStyle(el);
    return r.width > 0 && r.height > 0 && cs.visibility !== "hidden" && cs.display !== "none" && !el.closest("[hidden],[inert]");
  };
  const roleOf = (el) => {
    const a = el.getAttribute("role"); if (a) return a;
    const t = el.tagName.toLowerCase();
    if (t === "a") return "link";
    if (t === "button" || (t === "input" && /^(button|submit|reset)$/.test(el.type))) return "button";
    if (t === "select") return "combobox";
    if (t === "textarea" || (t === "input" && !/^(checkbox|radio)$/.test(el.type))) return "textbox";
    if (t === "input") return el.type;
    return t === "summary" ? "button" : "control";
  };
  const nameOf = (el) => {
    const lab = el.getAttribute("aria-label") || (el.labels && el.labels[0]?.innerText) || "";
    const t = (lab || el.innerText || el.value || el.getAttribute("title") || el.getAttribute("placeholder") || "").replace(/\s+/g, " ").trim();
    return t.slice(0, 120);
  };
  const SEL = 'a[href],button,input:not([type=hidden]),select,textarea,summary,[role=button],[role=link],[role=tab],[role=menuitem],[role=checkbox],[role=switch],[role=option],[role=combobox],[role=textbox],[tabindex]:not([tabindex="-1"])';
  const text = [], heads = [];
  const walk = (root) => {
    for (const el of root.querySelectorAll("*")) {
      if (el.shadowRoot) walk(el.shadowRoot);
    }
  };
  const all = [];
  const collect = (root) => {
    for (const el of root.querySelectorAll(SEL)) all.push(el);
    for (const el of root.querySelectorAll("*")) if (el.shadowRoot) collect(el.shadowRoot);
  };
  void walk;
  collect(document);
  all.sort((a, b) => { if (a === b) return 0; const p = a.compareDocumentPosition(b); return p & 4 ? -1 : p & 2 ? 1 : 0; });
  document.querySelectorAll("[data-drill-ref]").forEach((e) => e.removeAttribute("data-drill-ref"));
  let i = 0;
  for (const el of all) {
    if (!visible(el) || el.disabled) continue;
    i++;
    el.setAttribute("data-drill-ref", String(i));
    out.push({ ref: i, role: roleOf(el), name: nameOf(el) });
  }
  const grab = (root) => {
    for (const h of root.querySelectorAll("h1,h2,h3,[role=heading]")) if (visible(h)) heads.push(h.innerText.replace(/\s+/g, " ").trim());
    for (const el of root.querySelectorAll("*")) if (el.shadowRoot) grab(el.shadowRoot);
  };
  grab(document);
  const texts = (root, acc) => {
    for (const n of root.childNodes) {
      if (n.nodeType === 3) { const s = n.textContent.replace(/\s+/g, " ").trim(); if (s && n.parentElement && !/^(SCRIPT|STYLE|NOSCRIPT)$/.test(n.parentElement.tagName) && visible(n.parentElement)) acc.push(s); }
      else if (n.nodeType === 1) { if (n.shadowRoot) texts(n.shadowRoot, acc); texts(n, acc); }
    }
    return acc;
  };
  text.push(...texts(document.body, []));
  return { items: out, heads: heads.filter(Boolean), text: text.join(" ") };
};

// "service=a cause=bad deploy first_bad=14:07": words without a key belong to the field before them.
function parseAnswer(args) {
  const f = {}; let k = null;
  for (const x of args) {
    const m = /^(service|cause|first_bad)=(.*)$/s.exec(x);
    if (m) { k = m[1]; f[k] = m[2]; } else if (k) f[k] += " " + x;
  }
  for (const key of Object.keys(f)) f[key] = f[key].trim();
  return f;
}

/**
 * Start the driver.
 * @param {{ baseUrl: string, cookie: { name: string, value: string }, outDir: string, capActions?: number, capMs?: number }} o
 * @returns {Promise<{ port: number, stop: () => Promise<void> }>}
 */
export async function startDriver({ baseUrl, cookie, outDir, capActions = 60, capMs = 1_800_000 }) {
  mkdirSync(outDir, { recursive: true });
  const origin = new URL(baseUrl).origin;
  const token = randomBytes(24).toString("hex");
  writeFileSync(join(outDir, TOKEN_FILE), token, { mode: 0o600 });
  const redact = (s) => (cookie?.value ? String(s).split(cookie.value).join("[redacted]") : String(s));

  const browser = await chromium.launch({ executablePath: chromiumPath() });
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 800 }, deviceScaleFactor: 1, recordVideo: { dir: outDir, size: { width: 640, height: 400 } } });
  await captureRoots(ctx, { forceOpen: true });
  await ctx.addCookies([{ name: cookie.name, value: cookie.value, url: origin, httpOnly: true }]);
  await ctx.route("**/*", (route) => {
    const u = route.request().url();
    if (/^(data|blob|about):/.test(u)) return route.continue();
    let o; try { o = new URL(u).origin; } catch { return route.abort(); }
    return o === origin ? route.continue() : route.abort();
  });
  const page = await ctx.newPage();
  ctx.on("page", (p) => { if (p !== page) p.close().catch(() => {}); });
  await page.goto(baseUrl);

  const t0 = Date.now();
  let n = 0, shots = 0, ended = false, final = null, lastRefs = new Map(), chain = Promise.resolve();
  const urlPath = () => { try { const u = new URL(page.url()); return u.pathname + u.search + u.hash; } catch { return ""; } };
  const log = (action, target, expected, saw, extra = {}) => appendStep(outDir, { n, action, target: redact(target), expected: redact(expected ?? ""), saw: redact(saw), url: redact(urlPath()), shot: "", ...extra });
  const endRun = (why) => {
    if (ended) return;
    ended = true;
    log("dead_end", "", "", `run ended: ${why}`, { wrong: true });
  };

  async function scan() {
    const r = await page.evaluate(SCAN);
    lastRefs = new Map(r.items.map((i) => [i.ref, i]));
    return r;
  }
  const settle = () => page.waitForLoadState("domcontentloaded", { timeout: 3000 }).then(() => page.waitForTimeout(250)).catch(() => {});
  const fmtItems = (items) => items.map((i) => `${i.ref}. [${i.role}] ${i.name || "(no name)"}`).join("\n");

  async function look(expected) {
    const r = await scan();
    const file = `shot-${String(++shots).padStart(3, "0")}.jpg`;
    await page.screenshot({ path: join(outDir, file), type: "jpeg", quality: 40 });
    const text = r.text.length > 1500 ? r.text.slice(0, 1500) + " ..." : r.text;
    const out = redact([`title: ${await page.title()}`, `path: ${urlPath()}`, `headings: ${r.heads.slice(0, 12).join(" | ") || "(none)"}`, `text: ${text || "(none)"}`, "controls:", fmtItems(r.items) || "(none)"].join("\n"));
    log("look", "", expected, out.slice(0, 2500), { shot: file });
    return out;
  }

  async function resolve(target) {
    if (/^\d+$/.test(target)) {
      if (!lastRefs.size) throw new Error("no numbered list yet: run `look` first");
      const ref = Number(target);
      if (!lastRefs.has(ref)) throw new Error(`ref ${ref} is not in the list from the last look`);
      return page.locator(`[data-drill-ref="${ref}"]`).first();
    }
    const r = await scan();
    const q = target.trim().toLowerCase();
    const exact = r.items.filter((i) => i.name.toLowerCase() === q);
    const part = r.items.filter((i) => i.name.toLowerCase().includes(q));
    const hit = exact.length ? exact : part;
    if (!hit.length) throw new Error(`nothing clickable shows the text "${target}"`);
    if (hit.length > 1) throw new Error(`"${target}" matches ${hit.length} controls (${hit.slice(0, 5).map((i) => `${i.ref}. ${i.name}`).join("; ")}); click by number after a look`);
    return page.locator(`[data-drill-ref="${hit[0].ref}"]`).first();
  }

  async function run(cmd, args, expected) {
    const a = args.join(" ");
    if (ended) return ENDED;
    if (cmd === "answer") {
      const f = parseAnswer(args);
      const missing = ["service", "cause", "first_bad"].filter((k) => !f[k]?.trim());
      if (missing.length) return `answer refused (not final): missing ${missing.join(", ")}. Use: answer service=<name> cause=<text> first_bad=<HH:MM>`;
      if (!/^([01]?\d|2[0-3]):[0-5]\d$/.test(f.first_bad.trim())) return "answer refused (not final): first_bad must look like HH:MM, for example 14:07";
    }
    if (cmd === "say") { log("say", "", "", a); return "noted"; }
    if (!["look", "click", "type", "key", "back", "wait", "answer"].includes(cmd)) return `unknown command "${cmd}". Commands: look, click, type, key, back, wait, say, answer`;
    n++;
    if (n > capActions || Date.now() - t0 > capMs) { endRun(n > capActions ? `action cap ${capActions}` : "time cap"); return ENDED; }
    try {
      switch (cmd) {
        case "look": return await look(expected);
        case "click": {
          if (!a) throw new Error("click needs a number or visible text");
          const loc = await resolve(a);
          await loc.click({ timeout: 4000 });
          await settle();
          log("click", a, expected, `clicked; now at ${urlPath()}`);
          return `clicked. now at ${redact(urlPath())}. Use look to see the page.`;
        }
        case "type": {
          const ref = args[0], text = args.slice(1).join(" ");
          if (!/^\d+$/.test(ref ?? "") || !text) throw new Error("type needs a control number and the text");
          const loc = await resolve(ref);
          await loc.fill(text, { timeout: 4000 });
          await settle();
          log("type", `${ref} ${text}`, expected, `typed into ${ref}`);
          return `typed into ${ref}.`;
        }
        case "key": {
          if (!a) throw new Error("key needs a key name, for example Enter");
          await page.keyboard.press(a);
          await settle();
          log("key", a, expected, `pressed ${a}; now at ${urlPath()}`);
          return `pressed ${a}. now at ${redact(urlPath())}.`;
        }
        case "back": {
          const r = await page.goBack({ timeout: 4000 });
          await settle();
          if (!r) { log("back", "", expected, "no earlier page", { wrong: true }); return "no earlier page to go back to."; }
          log("back", "", expected, `now at ${urlPath()}`);
          return `went back. now at ${redact(urlPath())}.`;
        }
        case "wait": {
          const s = Number(args[0]);
          if (!(s >= 0)) throw new Error("wait needs a number of seconds");
          const d = Math.min(s, MAX_WAIT_S);
          await page.waitForTimeout(d * 1000);
          log("wait", String(d), expected, `waited ${d}s${s > d ? ` (capped from ${s})` : ""}`);
          return `waited ${d}s${s > d ? ` (limit is ${MAX_WAIT_S}s per call)` : ""}.`;
        }
        case "answer": {
          const f = parseAnswer(args);
          final = { service: f.service.trim(), cause: f.cause.trim(), first_bad: f.first_bad.trim(), at: new Date().toISOString(), actions: n, ms: Date.now() - t0 };
          writeFileSync(join(outDir, "answer.json"), JSON.stringify(final, null, 2));
          log("answer", redact(a), expected, "answer accepted; run ended");
          ended = true;
          return "answer recorded. The run is over.";
        }
      }
    } catch (e) {
      const msg = redact(String(e.message ?? e).split("\n")[0]);
      log(cmd, a, expected, `ERROR: ${msg}`, { wrong: true });
      return `error: ${msg}`;
    }
  }

  const server = createServer((req, res) => {
    const deny = (c) => { res.writeHead(c); res.end(); };
    const got = Buffer.from(String(req.headers["x-drill-token"] ?? ""));
    const want = Buffer.from(token);
    if (got.length !== want.length || !timingSafeEqual(got, want)) { req.resume(); return deny(401); }
    if (req.method !== "POST" || req.url !== "/cmd") { req.resume(); return deny(404); }
    let body = "";
    req.on("data", (c) => { body += c; if (body.length > 20000) req.destroy(); });
    req.on("end", () => {
      let m; try { m = JSON.parse(body); } catch { return deny(400); }
      if (typeof m.cmd !== "string" || !Array.isArray(m.args)) return deny(400);
      chain = chain.then(() => run(m.cmd, m.args.map(String), typeof m.expected === "string" ? m.expected : "")).catch((e) => `error: ${redact(e.message)}`).then((out) => {
        res.writeHead(200, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ out }));
      });
    });
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  const port = server.address().port;
  writeFileSync(pointerFile(port), outDir, { mode: 0o600 });
  let stopped = null;
  return { port, stop: () => (stopped ??= (async () => {
    rmSync(pointerFile(port), { force: true });
    await new Promise((r) => { server.close(r); server.closeAllConnections?.(); });
    await chain.catch(() => {});
    await ctx.close().catch(() => {}); // flushes the video
    await browser.close().catch(() => {});
  })()) };
}
