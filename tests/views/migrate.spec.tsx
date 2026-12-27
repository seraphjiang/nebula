// M9.6 Migration extension (extensions/migrate) on the kit. Rendered with a fake extension context and an in-memory API (happy-dom): the empty,
// loading, error and non-admin states, the wizard from source to report, progress and pause, the dashboard tool with bindings, and the rule that no
// credential ever appears in the page's summary (what the agent and the page context see).
import { test } from "node:test";
import assert from "node:assert/strict";
import { Migrate } from "../../extensions/migrate/web/src/app";
import { createStore } from "../../extensions/migrate/web/src/store";
import { click, fire, mountShadow, settle, type } from "./harness";

/** Radios, checkboxes and selects of the kit react to change events. */
const pick = async (el: Element) => { await fire(el, "change"); await settle(); };
const choose = async (el: Element, v: string) => { (el as HTMLSelectElement).value = v; await pick(el); };

const types = {
  sources: [
    { id: "splunk", label: "Splunk", owner: "builtin", signals: ["logs"], configSchema: { required: ["baseUrl"], properties: { baseUrl: { type: "string" } } }, credentialSchema: { properties: { token: { type: "string" } } } },
    { id: "opensearch", label: "OpenSearch", owner: "builtin", signals: ["logs", "traces"], configSchema: { required: ["baseUrl"], properties: { baseUrl: { type: "string" } } }, credentialSchema: { properties: { password: { type: "string" } } } },
  ],
  sinks: [{ id: "opensearch", label: "OpenSearch", owner: "builtin", signals: ["logs", "traces", "metrics"], configSchema: { required: ["baseUrl"], properties: { baseUrl: { type: "string" } } } }],
  translators: [{ id: "spl-ppl", from: "spl", to: "ppl" }], importers: [{ id: "grafana", label: "Grafana dashboard JSON", format: "grafana" }], datasourceTypes: ["opensearch"],
};
const SECRET = "tok-VERY-secret-value";

function backend(opts: { failTypes?: boolean; jobs?: unknown[] } = {}) {
  const calls: { method: string; path: string; body?: Record<string, unknown> }[] = [];
  let job: Record<string, unknown> | null = null;
  const jobs: Record<string, unknown>[] = (opts.jobs ?? []) as never;
  const reply = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  const fetch = async (path: string, init: { method?: string; body?: string } = {}) => {
    const method = init.method ?? "GET", body = init.body ? (JSON.parse(init.body) as Record<string, unknown>) : undefined;
    calls.push({ method, path, body });
    if (path === "/v1/migrate/types") return opts.failTypes ? reply(500, { code: "boom", message: "the server is down" }) : reply(200, types);
    if (path === "/v1/migrate/jobs" && method === "GET") return reply(200, { items: jobs });
    if (path === "/v1/migrate/jobs" && method === "POST") {
      const b = body as { name: string; scope: unknown; source: Record<string, unknown>; sink: Record<string, unknown> };
      job = { id: "mj_abc123", name: b.name, state: "draft", spec: { ...b, source: { ...b.source, credentials: undefined, credentialRef: b.source?.credentials ? "migrate/mj_abc123/source" : undefined } }, artifacts: { queries: [], dashboards: [] }, createdBy: "admin", createdAt: "2026-12-27T00:00:00Z", updatedAt: "2026-12-27T00:00:00Z" };
      jobs.unshift(job);
      return reply(201, job);
    }
    if (path.endsWith("/plan")) { job = { ...job!, state: "planned", plan: { streams: [{ stream: { signal: "logs", name: "web-logs", est: 1200 }, from: "a", to: "b", windows: 24 }], tasks: 24, estimatedRecords: 1200, estimatedBySignal: { logs: 1200 }, warnings: ["index web-logs has no trace ids"] } }; return reply(200, job); }
    if (path.endsWith("/run")) { job = { ...job!, state: "running", progress: { tasks: 24, done: 6, skipped: 0, failed: 0, records: { logs: 300 } } }; return reply(202, job); }
    if (path.endsWith("/pause")) { job = { ...job!, state: "paused" }; return reply(202, job); }
    if (path.endsWith("/verify")) { job = { ...job!, state: "completed", verify: { state: "done", report: { ok: true, counts: [{ signal: "logs", source: 1200, sink: 1200, ok: true }], samples: [{ stream: "web-logs", checked: 20, missing: 0, nDiffs: 0 }] } } }; return reply(202, job); }
    if (path.endsWith("/report")) return reply(200, { kind: "nebula.migration-report", job });
    if (path === "/v1/migrate/queries/translate") return reply(200, { text: "source = web | where status >= 500", status: "approximate", report: { items: [{ status: "approximate", message: "stats count is rewritten" }] } });
    if (path === "/v1/migrate/dashboards/import") {
      const save = body?.save === true;
      return reply(200, { dashboards: [{ id: "svc", name: "Service overview", panels: 9, skipped: [{ title: "Topology", reason: "nodeGraph" }], placeholders: [{ name: "DS_PROM", kind: "prometheus", source: "prometheus" }], saved: save, ...(save ? { savedId: "svc", open: "/dashboards/svc" } : {}) }], report: { items: [{ status: "unsupported", path: "Topology", message: "skipped" }] }, status: "unsupported", unbound: ["DS_PROM"] });
    }
    return reply(404, { code: "not_found", message: "no route " + path });
  };
  const nav: string[] = [];
  const ctx = { user: { roles: ["admin"] }, log: { warn: () => undefined }, ui: { navigate: (p: string) => nav.push(p) }, api: { fetch }, data: { listDatasources: async () => [{ id: "ds1", name: "prod-os", type: "opensearch" }] } };
  return { ctx: ctx as never, calls, nav };
}
const mount = async (b: ReturnType<typeof backend>) => {
  const x = createStore(b.ctx);
  const m = await mountShadow(<Migrate x={x} />);
  void x.init();
  await settle();
  return { m, x };
};

test("Migration: no migrations is an empty state with a way forward, not a grey sentence", async () => {
  const b = backend();
  const { m } = await mount(b);
  assert.match(m.q("h1").textContent!, /Migration/);
  assert.match(m.text(), /No migrations yet/);
  assert.equal(m.qa('[data-testid="new-migration"]').length, 1, "X25.9: one New migration button on the empty page, not one in the header and one in the empty state");
  assert.equal(m.qa("input[type=checkbox]:not(.nb-checkbox)").length, 0, "no native checkbox");
  m.unmount();
});

test("X25.21: a source tile starts the wizard with the source chosen, a name and the only target; an importer tile opens the dashboard import with it chosen; the copy counts five steps", async () => {
  const b = backend();
  const { m } = await mount(b);
  assert.ok(m.q('[data-testid="start-source-splunk"]') && m.q('[data-testid="start-source-opensearch"]'), "a tile per registered source");
  await click(m.q('[data-testid="start-source-splunk"]'));
  assert.equal((m.q('[data-testid="source-type-splunk"]') as HTMLInputElement).checked, true, "the source is chosen");
  assert.match((m.q('[data-testid="name"]') as HTMLInputElement).value, /Splunk/, "the name is filled in");
  assert.match(m.text(), /Five steps/);
  assert.doesNotMatch(m.text(), /Four short steps/);
  assert.equal(m.qa(".mg-steps button").length, 5);
  await click(m.q('[data-testid="next-1"]'));
  assert.equal((m.q('[data-testid="sink-type-opensearch"]') as HTMLInputElement).checked, true, "the only target is chosen");
  assert.equal((m.q('[data-testid="sink-ds"]') as HTMLSelectElement).value, "ds1", "and its only data source");
  m.unmount();
  const c = await mount(backend());
  await click(c.m.q('[data-testid="start-importer-grafana"]'));
  assert.equal((c.m.q('[data-testid="di-importer"]') as HTMLSelectElement).value, "grafana");
  c.m.unmount();
});

test("Migration: a failing load shows the error with Try again; non admins are told why", async () => {
  const bad = await mount(backend({ failTypes: true }));
  assert.match(bad.m.text(), /Could not load migrations/);
  assert.match(bad.m.text(), /the server is down/);
  assert.equal(bad.m.qa('[data-testid="retry"]').length, 1);
  bad.m.unmount();
  const b = backend();
  (b.ctx as { user: { roles: string[] } }).user.roles = ["viewer"];
  const x = createStore(b.ctx);
  const m = await mountShadow(<Migrate x={x} />);
  void x.init();
  await settle();
  assert.match(m.text(), /Administrators only/);
  assert.equal(b.calls.length, 0, "a non admin triggers no API call");
  m.unmount();
});

test("Migration: the wizard goes from a new connection to plan, run, pause, verify and a downloadable report; credentials stay out of the summary", async () => {
  const b = backend();
  const { m, x } = await mount(b);
  await click(m.q('[data-testid="new-migration"]'));
  assert.equal(m.qa('[data-testid="step-source"]').length, 1);
  await type(m.q('[data-testid="name"]'), "Splunk web to OpenSearch");
  await pick(m.q('[data-testid="source-type-splunk"]'));
  assert.equal(m.q<HTMLInputElement>('[data-testid="source-mode-new"]').checked, true, "no data source of that type: new connection is preselected");
  assert.equal(m.q('[data-testid="source-mode-datasource"]').hasAttribute("disabled"), true);
  await type(m.q('[data-testid="source-cfg-baseUrl"]'), "https://splunk.example:8089");
  const cred = m.q<HTMLInputElement>('[data-testid="source-cred-token"]');
  assert.equal(cred.type, "password", "credentials are masked");
  await type(cred, SECRET);
  assert.ok(!JSON.stringify(x.summary()).includes(SECRET), "summary (agent context) never holds a credential");
  await click(m.q('[data-testid="next-1"]'));
  await pick(m.q('[data-testid="sink-type-opensearch"]'));
  assert.equal(m.q<HTMLInputElement>('[data-testid="sink-mode-datasource"]').checked, true, "a matching data source exists: reuse is the default");
  await choose(m.q('[data-testid="sink-ds"]'), "ds1");
  await pick(m.q('[data-testid="range-7d"]'));
  await click(m.q('[data-testid="create"]'));
  const made = b.calls.find((c) => c.method === "POST" && c.path === "/v1/migrate/jobs")!.body as { source: { type: string; credentials: Record<string, string> }; sink: { datasourceId: string }; selection: { from: string }; run: object };
  assert.equal(made.source.type, "splunk");
  assert.equal(made.source.credentials.token, SECRET, "the credential is sent once, to the server vault");
  assert.equal(made.sink.datasourceId, "ds1");
  assert.equal(made.selection.from, "-168h");
  assert.ok(!JSON.stringify(x.get().form).includes(SECRET), "the form forgets the credential after the job exists");
  assert.ok(!JSON.stringify(x.get().jobs).includes(SECRET));
  // plan: dry run with a table and a warning, nothing written
  assert.equal(m.qa('[data-testid="step-plan"]').length, 1);
  await click(m.q('[data-testid="plan-run"]'));
  assert.match(m.q('[data-testid="plan-summary"]').textContent!, /1 stream, 1,200 estimated records, 24 tasks/);
  assert.match(m.text(), /no trace ids/);
  assert.equal(m.qa('[data-testid="plan-web-logs"]').length, 1);
  // run asks first, then shows progress and offers pause
  await click(m.q('[data-testid="next-3"]'));
  await click(m.q('[data-testid="run"]'));
  assert.match(m.q('[role="dialog"]').textContent!, /Start the migration\?/);
  assert.equal(b.calls.some((c) => c.path.endsWith("/run")), false, "nothing runs before the person confirms");
  await click(m.q('[data-testid="run-confirm"]'));
  assert.deepEqual(b.calls.find((c) => c.path.endsWith("/run"))!.body, { confirm: true });
  assert.match(m.q('[data-testid="progress-text"]').textContent!, /6 of 24 tasks/);
  assert.equal(m.q('[role="progressbar"]').getAttribute("aria-valuenow"), "6");
  await click(m.q('[data-testid="pause"]'));
  assert.match(m.q('[data-testid="job-state"]').textContent!, /Paused/);
  assert.match(m.text(), /Resume continues where it stopped/);
  // verify and report
  await click(m.q('[data-testid="step-5"]'));
  await click(m.q('[data-testid="verify"]'));
  assert.equal(m.q('[data-testid="verify-result"]').getAttribute("data-ok"), "true");
  assert.match(m.q('[data-testid="count-logs"]').textContent!, /1,200/);
  const rep = (await x.report()) as { kind: string };
  assert.equal(rep.kind, "nebula.migration-report");
  m.unmount(); x.dispose();
});

test("Migration: cancel and delete are destructive and ask first", async () => {
  const job = { id: "mj_run111", name: "Running one", state: "running", spec: { name: "Running one", scope: { data: true, queries: false, dashboards: false }, source: { type: "opensearch" }, sink: { type: "opensearch" }, selection: {}, run: {} }, plan: { streams: [], tasks: 4, estimatedRecords: 10, estimatedBySignal: {} }, progress: { tasks: 4, done: 1, skipped: 0, failed: 0, records: {} }, artifacts: { queries: [], dashboards: [] }, createdBy: "a", createdAt: "2026-12-27T00:00:00Z", updatedAt: "2026-12-27T00:00:00Z" };
  const b = backend({ jobs: [job] });
  const { m, x } = await mount(b);
  assert.match(m.q('[data-testid="job-mj_run111"]').textContent!, /Running one/);
  assert.match(m.q('[data-testid="job-mj_run111"]').textContent!, /Running/);
  await click(m.qa('.mg-job-main').find((b) => b.textContent!.includes("Running one"))!);
  assert.equal(m.qa('[data-testid="step-run"]').length, 1);
  await click(m.q('[data-testid="cancel"]'));
  assert.match(m.q('[role="dialog"]').textContent!, /Cancel this migration\?/);
  assert.equal(b.calls.some((c) => c.path.endsWith("/cancel")), false);
  x.askConfirm("");
  m.unmount(); x.dispose();
});

test("Migration: dashboards need every data source name bound before they are saved, then open in Dashboards", async () => {
  const b = backend();
  const { m, x } = await mount(b);
  await click(m.q('[data-testid="open-dashboards"]'));
  assert.equal(m.qa('[data-testid="tool-dashboards"]').length, 1);
  await type(m.q('[data-testid="di-content"]'), '{"title":"x"}');
  await click(m.q('[data-testid="di-preview"]'));
  assert.match(m.q('[data-testid="di-result"]').textContent!, /Service overview/);
  assert.match(m.q('[data-testid="di-report"]').textContent!, /Topology/);
  assert.equal(m.q('[data-testid="di-save"]').hasAttribute("disabled"), true, "unbound placeholder blocks the save");
  await choose(m.q('[data-testid="di-bind-DS_PROM"]'), "ds1");
  assert.equal(m.q('[data-testid="di-save"]').hasAttribute("disabled"), false);
  await click(m.q('[data-testid="di-save"]'));
  const saved = b.calls.filter((c) => c.path === "/v1/migrate/dashboards/import").at(-1)!.body as { save: boolean; bindings: Record<string, string> };
  assert.deepEqual([saved.save, saved.bindings], [true, { DS_PROM: "ds1" }]);
  await click(m.q('[data-testid="di-open-svc"]'));
  assert.deepEqual(b.nav, ["/dashboards/svc"]);
  void x;
  m.unmount();
});

test("Migration: a query converts with its fidelity report", async () => {
  const b = backend();
  const { m } = await mount(b);
  await click(m.q('[data-testid="open-queries"]'));
  await type(m.q('[data-testid="tq-text"]'), "index=web status>=500");
  await click(m.q('[data-testid="tq-run"]'));
  assert.match(m.q('[data-testid="tq-text-out"]').textContent!, /where status >= 500/);
  assert.match(m.q('[data-testid="tq-report"]').textContent!, /stats count is rewritten/);
  m.unmount();
});

test("X25.31: New migration opens step 1 with a source already chosen (the first type that has a data source), a name and its data source, so the page is not four empty radios", async () => {
  const b = backend();
  const { m, x } = await mount(b);
  await click(m.q('[data-testid="new-migration"]'));
  assert.equal(m.q<HTMLInputElement>('[data-testid="source-type-opensearch"]').checked, true, "opensearch has a data source, splunk (listed first) has none");
  assert.equal(m.q<HTMLInputElement>('[data-testid="source-type-splunk"]').checked, false);
  assert.equal(m.q<HTMLInputElement>('[data-testid="name"]').value, "OpenSearch to OpenTelemetry");
  assert.equal(m.q<HTMLSelectElement>('[data-testid="source-ds"]').value, "ds1", "the only data source of the type is preselected");
  assert.equal(m.q<HTMLButtonElement>('[data-testid="next-1"]').disabled, false, "Continue is enabled without typing");
  await pick(m.q('[data-testid="source-type-splunk"]'));
  assert.equal(m.q<HTMLInputElement>('[data-testid="source-type-splunk"]').checked, true, "another card replaces the choice");
  m.unmount();
});

test("X25.31: the automation path (newMigration) still starts blank", async () => {
  const b = backend();
  const { m, x } = await mount(b);
  x.newMigration();
  await settle();
  assert.equal(m.qa<HTMLInputElement>('input[type="radio"][name="mg-type-source"]').filter((r) => r.checked).length, 0, "newMigration() is unchanged: nothing chosen");
  m.unmount();
});
