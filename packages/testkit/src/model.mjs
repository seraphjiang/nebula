// A scripted stand-in for "an AI drives the UI". It sees ONLY what a real model would: the result of
// window.nebula.page.describe() and the results of the commands it ran. It cannot use selectors, the DOM or the API,
// and every choice is checked against the commands the page offered.

export const describe = (page) => page.evaluate(() => window.nebula.page.describe());

/** Run one command like a tool call: resolves { ok, result } or { ok: false, code, message }. */
export const runCommand = (page, id, input, opts) => page.evaluate(async ([i, inp, o]) => {
  try { return { ok: true, result: await window.nebula.commands.run(i, inp, o) }; }
  catch (e) { return { ok: false, code: e.code ?? String(e.message ?? e).split(":")[0], message: String(e.message ?? e) }; }
}, [id, input, opts]);

/** The commands the page offers right now: [{ id, description, input, scope, destructive, ... }]. */
export const listCommands = (page, all = false) => page.evaluate((all) => (all ? window.nebula.commands.listAll() : window.nebula.commands.list()), all);

/**
 * describe -> choose -> run -> observe until the policy says done.
 * policy(ctx, memory) returns { command, input?, confirm? } or { done: true, answer? }.
 * Resolves { answer, steps, trace }; rejects when the model picks a command the page did not offer or runs out of steps.
 */
export async function runAgent(page, policy, { maxSteps = 25 } = {}) {
  const memory = { results: {}, last: null };
  const trace = [];
  for (let step = 0; step < maxSteps; step++) {
    const ctx = await describe(page);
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

/**
 * A fixed script as a policy: steps are { command, input?, confirm?, then?(result, memory) } run in order, then done with
 * the list of results as the answer.
 */
export function script(steps) {
  let i = 0;
  const results = [];
  return (_ctx, memory) => {
    if (i > 0 && steps[i - 1].then) steps[i - 1].then(memory.last, memory);
    if (i > 0) results.push(memory.last);
    if (i >= steps.length) return { done: true, answer: results };
    const { command, input, confirm } = steps[i++];
    return { command, input, confirm };
  };
}
