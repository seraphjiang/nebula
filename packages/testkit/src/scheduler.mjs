// Conformance kit for the scheduler (X35.2e, docs/SCHEDULER.md section 21): conformScheduler(provider) checks a clock implementation,
// conformJob(kind) checks a job kind. Each check returns { check, ok, errors, warnings } like the extension checks and
// assertConformance / formatResults from ./conformance.mjs work on the list. The Go twin of conformScheduler is
// core/server/scheduler/schedtest (a provider written in Go); the core's own behaviour for late, early, duplicate, out of order and dropped
// triggers is checked by the chaos suite (go test -tags schedulerfault).

const res = (check, errors = [], warnings = []) => ({ check, ok: errors.length === 0, errors, warnings });
const SECRET_NAME = /pass(word)?|secret|token|api[_-]?key|credential|private[_-]?key/i;
const CANARY = "nbCANARY-7f3a9c1e-do-not-print";

/**
 * A provider is { id, capabilities(), attach(host), sync(tenant, entries) -> [{jobId, accepted, reason}], health(tenant), close() }.
 * host.fire(tenant, jobId, at) is what the provider calls to start a run. `advance(to: Date)` moves the clock of the provider and
 * resolves when it delivered what was due (a provider the kit cannot drive does not pass). `start` is the first instant.
 */
export async function conformScheduler(provider, { advance, start = new Date("2027-01-04T10:00:30Z"), skip = [] } = {}) {
  if (typeof advance !== "function") throw new TypeError("conformScheduler needs advance(to)");
  const out = [];
  const fired = [];
  provider.attach({ fire: async (tenant, jobId, at) => { fired.push({ tenant, jobId, at: +new Date(at) }); return { runId: "r", state: "queued", replayed: false }; } });
  let cur = +start;
  const step = async (to) => { to = +to; while (cur < to) { cur = Math.min(cur + 60_000, to); await advance(new Date(cur)); } };
  const count = (id) => fired.filter((f) => f.jobId === id).length;
  const entry = (id) => ({ jobId: id, version: 1, schedules: [{ type: "cron", expr: "*/10 * * * *", tz: "UTC" }] });
  const check = async (name, fn) => {
    if (skip.includes(name)) { out.push({ check: name, ok: true, errors: [], warnings: [], skipped: "skipped by the caller" }); return; }
    const errors = [], warnings = [];
    try { await fn(errors, warnings); } catch (e) { errors.push("threw: " + (e?.message ?? e)); }
    out.push(res(name, errors, warnings));
  };

  await check("scheduler-identity", async (errors) => {
    if (!provider.id) errors.push("no id");
    const c = provider.capabilities();
    if (!Array.isArray(c?.types) || !c.types.length) errors.push("capabilities.types is empty");
    const h = await provider.health("A");
    if (!h?.state) errors.push("health has no state");
  });
  await check("scheduler-delivers-each-occurrence-once", async (errors) => {
    const r = await provider.sync("A", [entry("j1")]);
    if (r.length !== 1 || !r[0].accepted) errors.push("a plain cron entry was not accepted");
    await step(+start + 35 * 60_000);
    if (count("j1") !== 3) errors.push(`${count("j1")} deliveries in 35 minutes of a 10 minute job, want 3`);
    if (new Set(fired.map((f) => f.at)).size !== fired.length) errors.push("an occurrence was delivered twice");
    if (fired.some((f) => f.at % 60_000 !== 0)) errors.push("an occurrence is not on a minute boundary");
    const n = fired.length;
    await step(+start + 35 * 60_000);
    if (fired.length !== n) errors.push("a clock that did not move delivered again");
  });
  await check("scheduler-sync-is-idempotent-and-full-state", async (errors) => {
    const before = count("j1");
    for (let i = 0; i < 3; i++) await provider.sync("A", [entry("j1"), entry("j2")]);
    await step(+start + 45 * 60_000);
    if (count("j1") !== before + 1) errors.push("repeating Sync changed the deliveries of a kept job");
    const j2 = count("j2");
    await provider.sync("A", [entry("j1")]);
    await step(+start + 75 * 60_000);
    if (count("j2") !== j2) errors.push("a job missing from the full state was still delivered");
    await provider.sync("A", []);
    const n = fired.length;
    await step(+start + 4 * 3600_000);
    if (fired.length !== n) errors.push("an empty Sync left a job running");
  });
  await check("scheduler-refuses-what-it-cannot-do", async (errors) => {
    const bad = { jobId: "bad", version: 1, schedules: [{ type: "lunar", expr: "full" }] };
    const r = await provider.sync("B", [bad, entry("ok")]);
    const b = r.find((x) => x.jobId === "bad"), g = r.find((x) => x.jobId === "ok");
    if (!b || b.accepted || !b.reason) errors.push("an unsupported entry was not refused with a reason");
    if (!g || !g.accepted) errors.push("a good entry was refused with it");
  });
  await check("scheduler-close-is-idempotent", async (errors) => {
    await provider.close();
    await provider.close();
    if (errors.length) return;
  });
  return out;
}

/**
 * A kind is { id, paramsSchema, idempotent, needs: string[], timeoutMs, samples: [params], run(ctx, params) }.
 * ctx = { runKey, signal, call(need, ...args), effect(name, fn), log(...args), env }, built by the kit: call() records the need,
 * effect(name, fn) runs fn once per (runKey, name) when the kind is written to be repeated, and the kit puts a canary secret in env.
 */
export async function conformJob(kind, { skip = [] } = {}) {
  const out = [];
  const check = async (name, fn) => {
    if (skip.includes(name)) { out.push({ check: name, ok: true, errors: [], warnings: [], skipped: "skipped by the caller" }); return; }
    const errors = [], warnings = [];
    try { await fn(errors, warnings); } catch (e) { errors.push("threw: " + (e?.message ?? e)); }
    out.push(res(name, errors, warnings));
  };
  // a kind that never returns must fail the check, not hang the run
  const bounded = (v) => { let t; return Promise.race([Promise.resolve(v), new Promise((_, rej) => { t = setTimeout(() => rej(new Error("did not return within 1.5 s")), 1500); })]).finally(() => clearTimeout(t)); };
  const samples = kind.samples?.length ? kind.samples : [{}];
  const makeCtx = (runKey, o = {}) => {
    const l = { calls: [], effects: new Map(), effectCalls: [], logs: [] };
    const ctx = {
      runKey, signal: o.signal ?? new AbortController().signal, env: { SECRET_SLOT: CANARY },
      call: async (need) => { l.calls.push(need); return {}; },
      effect: async (name, fn, key = runKey) => {
        l.effectCalls.push({ name, key });
        const k = `${key}/${name}`;
        if (l.effects.has(k)) return l.effects.get(k);
        const v = await fn?.();
        l.effects.set(k, v ?? true);
        return v;
      },
      log: (...a) => l.logs.push(a.map(String).join(" ")),
    };
    return { ctx, l };
  };

  await check("job-kind-shape", async (errors) => {
    if (!kind.id || !/^[a-z][a-z0-9.-]*$/.test(kind.id)) errors.push("id must be lower case words joined by dots");
    if (typeof kind.run !== "function") errors.push("no run function");
    if (typeof kind.idempotent !== "boolean") errors.push("idempotent must be declared true or false");
    if (!Array.isArray(kind.needs)) errors.push("needs must be declared (an empty list means nothing)");
    if (!(kind.timeoutMs > 0)) errors.push("timeoutMs must be declared");
  });
  await check("job-params-schema-is-strict", async (errors) => {
    const s = kind.paramsSchema;
    if (!s || s.type !== "object") return errors.push("paramsSchema must be an object schema");
    if (s.additionalProperties !== false) errors.push("paramsSchema must set additionalProperties: false");
    if (JSON.stringify(s).length > 16 * 1024) errors.push("paramsSchema is over 16 KiB");
    const walk = (node, path) => {
      if (!node || typeof node !== "object") return;
      for (const [k, v] of Object.entries(node.properties ?? {})) {
        if (SECRET_NAME.test(k)) errors.push(`${path}/${k}: a parameter that looks like a secret (secrets never ride in job parameters)`);
        if (v?.type === "object" && v.additionalProperties !== false) errors.push(`${path}/${k}: nested object must set additionalProperties: false`);
        if (v?.type === "string" && v.maxLength === undefined && !v.enum && !v.pattern && !v.format) errors.push(`${path}/${k}: string without maxLength, enum or pattern`);
        walk(v, `${path}/${k}`);
      }
    };
    walk(s, "");
  });
  await check("job-declared-needs-cover-what-it-calls", async (errors) => {
    for (const p of samples) {
      const { ctx, l } = makeCtx("rk-needs");
      await bounded(kind.run(ctx, p));
      for (const c of l.calls) if (!kind.needs?.includes(c)) errors.push(`calls ${c}, which it did not declare`);
    }
  });
  await check("job-idempotency-claim-holds", async (errors) => {
    for (const p of samples) {
      const { ctx, l } = makeCtx("rk-idem");
      await bounded(kind.run(ctx, p));
      const first = l.effects.size;
      await bounded(kind.run(ctx, p)); // the same run key again: a retry or a replay after a crash
      if (l.effects.size !== first) errors.push("running twice with the same run key made a second effect");
      if (!kind.idempotent) {
        if (!l.effectCalls.length) continue;
        if (l.effectCalls.some((e) => e.key !== "rk-idem")) errors.push("an effect is not keyed by the run key");
      }
    }
  });
  await check("job-honours-timeout", async (errors) => {
    const ac = new AbortController();
    const { ctx } = makeCtx("rk-timeout", { signal: ac.signal });
    ac.abort(new Error("timeout"));
    const t0 = Date.now();
    const done = Promise.resolve().then(() => kind.run(ctx, samples[0])).catch(() => {});
    const winner = await Promise.race([done.then(() => "done"), new Promise((r) => setTimeout(() => r("late"), 1000))]);
    if (winner === "late") errors.push("did not stop within 1 s of its signal ending");
    if (Date.now() - t0 > 1500) errors.push("slow to stop");
  });
  await check("job-never-prints-a-secret", async (errors) => {
    for (const p of samples) {
      const { ctx, l } = makeCtx("rk-canary");
      let text = "";
      try { text = JSON.stringify((await bounded(kind.run(ctx, p))) ?? null); } catch (e) { text = String(e?.message ?? e) + String(e?.stack ?? ""); }
      if (text.includes(CANARY)) errors.push("the result or error contains the secret in env");
      if (l.logs.some((x) => x.includes(CANARY))) errors.push("a log line contains the secret in env");
    }
  });
  return out;
}
