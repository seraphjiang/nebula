// Test doubles for "an AI drives the UI". The fake model sees ONLY what a real model would get through the page:
// the result of window.nebula.page.describe() (route, visible data, available commands with schemas) and the results of the
// commands it ran. It cannot touch selectors, the DOM or the API. Every decision is checked against the commands the page offered.
import { captureRoots } from "../e2e/lib.mjs";
import { httpLogin } from "./auth.mjs";
import { axePath } from "./a11y.mjs";

export const describe = (page) => page.evaluate(() => window.nebula.page.describe());

/** Run one command the way a tool call would: resolves { ok, result } or { ok:false, code, message }. */
export const runCommand = (page, id, input, opts) => page.evaluate(async ([i, inp, o]) => {
  try { return { ok: true, result: await window.nebula.commands.run(i, inp, o) }; }
  catch (e) { return { ok: false, code: e.code ?? "error", message: String(e.message ?? e) }; }
}, [id, input, opts]);

/**
 * Run a destructive command and answer the shell's confirmation dialog the way a person would, with a real click.
 * `decision` is "allow" or "cancel". Resolves like runCommand.
 */
export async function runWithPerson(page, id, input, decision = "allow") {
  const pending = runCommand(page, id, input);
  const btn = page.getByTestId(decision === "allow" ? "automation-confirm-allow" : "automation-confirm-cancel");
  await btn.waitFor();
  await page.waitForTimeout(450); // a person reads the dialog first; the shell ignores an Allow click in the first 300 ms (R37-01)
  await btn.click(); // a trusted click: this is the person
  return pending;
}

/**
 * The loop of a browser-MCP style agent: describe -> pick a command -> run -> observe, until the policy says done.
 * `policy(ctx, memory)` returns { command, input?, confirm? } or { done: true, answer? }. Returns { answer, steps, trace }.
 */
export async function runAgent(page, policy, { maxSteps = 25, tree = false } = {}) {
  const memory = { results: {}, last: null };
  const trace = [];
  for (let step = 0; step < maxSteps; step++) {
    const ctx = await describe(page);
    memory.tree = tree ? await page.locator("body").ariaSnapshot() : undefined; // the accessibility tree, as a browser MCP server would return it
    const d = await policy(ctx, memory);
    if (d.done) return { answer: d.answer, steps: step, trace };
    const offered = ctx.commands.map((c) => c.id);
    if (!offered.includes(d.command)) throw new Error(`the model chose ${d.command}, which the page did not offer (offered: ${offered.join(", ")})`);
    const r = await runCommand(page, d.command, d.input ?? {}, d.confirm ? { confirm: true } : undefined);
    memory.last = { command: d.command, ...r };
    if (r.ok) memory.results[d.command] = r.result;
    trace.push({ command: d.command, ok: r.ok, code: r.code });
  }
  throw new Error("the model did not finish in " + maxSteps + " steps: " + JSON.stringify(trace));
}

/** A page signed in on any server (not only the harness one), with extension roots visible to locators. */
export async function openOn(browser, url, role = "admin", tenant = "acme", path = "/", before = null) {
  const { storageState, token } = await httpLogin(url, role, tenant);
  const context = await browser.newContext({ baseURL: url, storageState, viewport: { width: 1280, height: 800 } });
  if (token) await context.addInitScript((t) => { try { sessionStorage.setItem("nebula.token", t); } catch { /* blocked */ } }, token);
  await context.addInitScript({ path: axePath }); // before shell/boot.js freezes the built-ins, so a11y(page) works on these pages too
  await captureRoots(context, { forceOpen: true });
  const page = await context.newPage();
  if (before) before(page); // a spec that counts requests must listen before the first one
  await page.goto(url + path);
  await page.waitForSelector("html[data-ready]");
  return { page, context };
}
