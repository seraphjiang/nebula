// Tests of conformScheduler and conformJob: a good fake passes every check, each broken variant fails the check named for it.
import { test } from "node:test";
import assert from "node:assert/strict";
import { conformScheduler, conformJob } from "../src/index.mjs";

const start = new Date("2027-01-04T10:00:30Z");

/** A well behaved fake clock: every 10 minutes, one delivery per occurrence. */
function goodProvider(over = {}) {
  let host, now = +start;
  const set = new Map(); // tenant -> Map(job -> {last})
  const p = {
    id: "fake", capabilities: () => ({ types: ["cron"] }), attach: (h) => { host = h; }, health: () => ({ state: "ok" }), close: () => {},
    async sync(tenant, entries) {
      const old = set.get(tenant) ?? new Map(), next = new Map();
      const out = [];
      for (const e of entries) {
        if (e.schedules.some((s) => s.type !== "cron")) { out.push({ jobId: e.jobId, accepted: false, reason: "unsupported" }); continue; }
        next.set(e.jobId, old.get(e.jobId) ?? { last: now });
        out.push({ jobId: e.jobId, accepted: true });
      }
      set.set(tenant, over.keepRemoved ? new Map([...old, ...next]) : next);
      return out;
    },
    async advance(to) {
      now = +to;
      for (const [tn, m] of set) for (const [id, st] of m) {
        for (let t = Math.floor(st.last / 600_000) * 600_000 + 600_000; t <= now; t += 600_000) {
          if (t > st.last) { await host.fire(tn, id, new Date(t)); if (over.twice) await host.fire(tn, id, new Date(t)); }
          st.last = t;
        }
      }
    },
  };
  return Object.assign(p, over.patch ?? {});
}
const failed = (rs) => rs.filter((r) => !r.ok).map((r) => r.check);

test("conformScheduler: a good provider passes", async () => {
  const p = goodProvider();
  const rs = await conformScheduler(p, { advance: (t) => p.advance(t), start });
  assert.deepEqual(failed(rs), [], JSON.stringify(rs));
});
test("conformScheduler: duplicate delivery and a Sync that keeps removed jobs fail", async () => {
  const p = goodProvider({ twice: true });
  assert.ok(failed(await conformScheduler(p, { advance: (t) => p.advance(t), start })).includes("scheduler-delivers-each-occurrence-once"));
  const q = goodProvider({ keepRemoved: true });
  assert.ok(failed(await conformScheduler(q, { advance: (t) => q.advance(t), start })).includes("scheduler-sync-is-idempotent-and-full-state"));
});
test("conformScheduler: accepting an unsupported entry fails", async () => {
  const p = goodProvider();
  const sync = p.sync.bind(p);
  p.sync = async (tn, es) => (await sync(tn, es)).map((r) => ({ ...r, accepted: true }));
  assert.ok(failed(await conformScheduler(p, { advance: (t) => p.advance(t), start })).includes("scheduler-refuses-what-it-cannot-do"));
});

const schema = { type: "object", additionalProperties: false, properties: { to: { type: "string", maxLength: 80 } } };
const goodKind = (over = {}) => ({
  id: "demo.send", paramsSchema: schema, idempotent: false, needs: ["mail.send"], timeoutMs: 5000, samples: [{ to: "ops" }],
  async run(ctx, p) { await ctx.effect("send", () => ctx.call("mail.send", p.to)); return { ok: true }; }, ...over,
});

test("conformJob: a good kind passes", async () => {
  assert.deepEqual(failed(await conformJob(goodKind())), []);
});
test("conformJob: each broken kind fails its check", async () => {
  const cases = [
    ["job-params-schema-is-strict", { paramsSchema: { type: "object", properties: { apiKey: { type: "string", maxLength: 5 } } } }],
    ["job-declared-needs-cover-what-it-calls", { needs: [] }],
    ["job-idempotency-claim-holds", { async run(ctx) { await ctx.call("mail.send"); ctx.log("x"); return (await ctx.effect("send", () => 1, ctx.runKey + Math.random())) ?? 1; } }],
    ["job-honours-timeout", { run: () => new Promise(() => {}) }],
    ["job-never-prints-a-secret", { async run(ctx) { await ctx.call("mail.send"); return { sent: ctx.env.SECRET_SLOT }; } }],
    ["job-kind-shape", { idempotent: undefined }],
  ];
  for (const [name, over] of cases) {
    const rs = await conformJob(goodKind(over));
    assert.ok(failed(rs).includes(name), `${name}: ${JSON.stringify(rs.filter((r) => !r.ok))}`);
  }
});
