// State and behaviour of the Migration page, separate from its view: the page, the commands (agent actions) and the tests all drive this.
// Credentials typed into the page live only in the form state until the job is created, are sent once to the server (which keeps them in the
// vault) and are never part of summary(), the page context or any command input.
import type { ExtensionContext } from "@nebula/sdk";
import { failedRequest, failureText } from "../../../_shared/src/plain";

export interface Ds { id: string; name: string; type: string }
export interface Desc { id: string; label: string; owner: string; signals: string[]; queryLanguage?: string; configSchema?: Schema; credentialSchema?: Schema }
export interface Schema { required?: string[]; properties?: Record<string, { type?: string; description?: string; default?: unknown }> }
export interface Types { sources: Desc[]; sinks: Desc[]; translators: { id: string; label?: string; from: string; to: string }[]; importers: { id: string; label?: string; format: string }[]; datasourceTypes: string[] }
export interface Endpoint { datasourceId?: string; type?: string; config?: Record<string, unknown>; credentialRef?: string; datasourceName?: string }
export interface Spec { name: string; scope: { data: boolean; queries: boolean; dashboards: boolean }; source: Endpoint; sink: Endpoint; selection: { from?: string; to?: string; names?: string[] }; run: { window?: string } }
export interface PlanStream { stream: { signal: string; name: string; est: number }; from: string; to: string; windows: number }
export interface Plan { streams: PlanStream[]; tasks: number; estimatedRecords: number; estimatedBySignal: Record<string, number>; warnings?: string[] }
export interface Progress { tasks: number; done: number; skipped: number; failed: number; records: Record<string, number> }
export interface VerifyReport { counts: { signal: string; name?: string; source: number; sink: number; ok: boolean }[]; samples: { stream: string; checked: number; missing: number; nDiffs: number; diffs?: string[]; skipped?: string }[]; ok: boolean }
export interface Job {
  id: string; name: string; state: string; spec: Spec; plan?: Plan; progress?: Progress; result?: { tasks: number; done: number; failed: number; errors?: string[]; records: Record<string, number> };
  verify?: { state: string; report?: VerifyReport; error?: string; sample?: number };
  artifacts: { queries: { from: string; to: string; status: string }[]; dashboards: { title: string; saved: boolean; status: string; panels: number }[] };
  error?: string; createdBy: string; createdAt: string; updatedAt: string;
}
export interface ReportItem { path?: string; status: string; message?: string }
export interface ImportPreview { dashboards: { id: string; name: string; panels: number; skipped?: { title: string; reason: string }[]; placeholders?: { name: string; kind: string; source: string }[]; saved: boolean; savedId?: string; open?: string }[]; report: { items?: ReportItem[] }; status: string; unbound?: string[] }
export interface Translated { text: string; status: string; report: { items?: ReportItem[] } }

export type Mode = "datasource" | "new";
export interface Side { type: string; mode: Mode; datasourceId: string; config: Record<string, string>; creds: Record<string, string> }
export interface Form {
  name: string; scope: { data: boolean; queries: boolean; dashboards: boolean }; source: Side; sink: Side;
  range: "24h" | "7d" | "30d" | "all" | "custom"; from: string; to: string; names: string; window: string;
}
export interface State {
  loading: boolean; setupError: string; setupWait: number; isAdmin: boolean; types: Types | null; datasources: Ds[]; jobs: Job[];
  view: "list" | "wizard"; step: number; job: Job | null; form: Form;
  busy: "" | "create" | "plan" | "run" | "pause" | "cancel" | "verify" | "translate" | "import" | "save" | "delete"; error: string; hint: string; notice: string;
  confirm: "" | "run" | "cancel" | "delete";
  tool: "" | "queries" | "dashboards";
  tq: { from: string; to: string; text: string; result: Translated | null };
  di: { importer: string; fileName: string; content: string; result: ImportPreview | null; bindings: Record<string, string> };
}

const side = (): Side => ({ type: "", mode: "datasource", datasourceId: "", config: {}, creds: {} });
const blankForm = (): Form => ({ name: "", scope: { data: true, queries: false, dashboards: false }, source: side(), sink: side(), range: "24h", from: "", to: "", names: "", window: "1h" });
const initial = (isAdmin: boolean): State => ({
  loading: true, setupError: "", setupWait: 0, isAdmin, types: null, datasources: [], jobs: [], view: "list", step: 1, job: null, form: blankForm(), busy: "", error: "", hint: "", notice: "", confirm: "", tool: "",
  tq: { from: "spl", to: "ppl", text: "", result: null }, di: { importer: "", fileName: "", content: "", result: null, bindings: {} },
});

type Json = Record<string, unknown>;
export const BUSY = ["running", "pausing", "cancelling"];
export const RANGE_PRESETS: Record<string, [string, string]> = { "24h": ["-24h", "now"], "7d": ["-168h", "now"], "30d": ["-720h", "now"], all: ["", ""] };

export function createStore(ctx: ExtensionContext, opts: { pollMs?: number } = {}) {
  let s: State = initial(ctx.user.roles.includes("admin"));
  const subs = new Set<() => void>();
  const set = (p: Partial<State>) => { s = { ...s, ...p }; for (const f of [...subs]) { try { f(); } catch (e) { ctx.log.warn("migrate subscriber failed", { error: String((e as Error)?.message ?? e) }); } } };
  let timer: ReturnType<typeof setTimeout> | undefined, gone = false;

  const call = async <T,>(method: string, path: string, body?: unknown): Promise<T> => {
    const r = await ctx.api.fetch(path, { method, headers: body === undefined ? {} : { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() }, body: body === undefined ? undefined : JSON.stringify(body) });
    let j: Json | undefined;
    if (r.status !== 204) { try { j = (await r.json()) as Json; } catch { /* not json */ } }
    if (!r.ok) throw failedRequest(r, j);
    return j as T;
  };
  const fail = (e: unknown) => { const x = e as Error & { hint?: string }; set({ busy: "", error: failureText(e).text, hint: x.hint ?? "" }); };
  const form = (p: Partial<Form>) => set({ form: { ...s.form, ...p }, error: "", hint: "" });
  const sideOf = (w: "source" | "sink") => s.form[w];
  const patchSide = (w: "source" | "sink", p: Partial<Side>) => form({ [w]: { ...s.form[w], ...p } } as Partial<Form>);
  const desc = (w: "source" | "sink", type = sideOf(w).type) => (w === "source" ? s.types?.sources : s.types?.sinks)?.find((d) => d.id === type);
  const dsFor = (type: string) => s.datasources.filter((d) => d.type === type);
  const lastDsType = (w: "source" | "sink") => sideOf(w).type;

  // The target needs no decision by default: the one target type there is, otherwise the first one that already has a data source (then its only data source).
  const withDefaultTarget = (f: Form): Form => {
    const sinks = s.types?.sinks ?? [];
    const d = sinks.length === 1 ? sinks[0] : sinks.find((o) => dsFor(o.id).length) ?? sinks[0];
    if (!d) return f;
    const dss = dsFor(d.id);
    return { ...f, sink: { ...f.sink, type: d.id, mode: dss.length ? "datasource" : "new", datasourceId: dss.length === 1 ? dss[0]!.id : "" } };
  };

  const poll = () => {
    clearTimeout(timer);
    const j = s.job;
    if (gone || !j || !(BUSY.includes(j.state) || j.verify?.state === "running")) return;
    timer = setTimeout(() => void api.reload().then(poll, poll), opts.pollMs ?? 1000);
  };
  const adopt = (j: Job) => { set({ job: j, jobs: s.jobs.some((x) => x.id === j.id) ? s.jobs.map((x) => (x.id === j.id ? j : x)) : [j, ...s.jobs] }); poll(); return j; };

  const endpointBody = (w: "source" | "sink") => {
    const e = s.form[w];
    if (e.mode === "datasource" && e.datasourceId) return { datasourceId: e.datasourceId };
    const config: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(e.config)) if (v.trim()) config[k] = v.trim();
    const credentials = Object.fromEntries(Object.entries(e.creds).filter(([, v]) => v));
    return { type: e.type, config, ...(Object.keys(credentials).length ? { credentials } : {}) };
  };
  const validate = (): string => {
    const f = s.form;
    if (!f.name.trim()) return "Give the migration a name.";
    if (!f.scope.data && !f.scope.queries && !f.scope.dashboards) return "Choose what to move: data, queries or dashboards.";
    if (f.scope.data) {
      for (const [w, label] of [["source", "source"], ["sink", "target"]] as const) {
        const e = f[w];
        if (!e.type) return `Choose the ${label} type.`;
        if (e.mode === "datasource" && !e.datasourceId) return `Choose a data source for the ${label}, or enter a new connection.`;
        if (e.mode === "new") for (const r of desc(w, e.type)?.configSchema?.required ?? []) if (!(e.config[r] ?? "").trim()) return `The ${label} needs "${r}".`;
      }
      if (f.range === "custom" && (!f.from.trim() || !f.to.trim())) return "Enter both ends of the time range.";
    }
    return "";
  };
  const jobBody = () => {
    const f = s.form;
    const [from, to] = f.range === "custom" ? [f.from.trim(), f.to.trim()] : RANGE_PRESETS[f.range]!;
    const names = f.names.split(",").map((x) => x.trim()).filter(Boolean);
    return {
      name: f.name.trim(), scope: f.scope,
      ...(f.scope.data ? { source: endpointBody("source"), sink: endpointBody("sink"), selection: { ...(from ? { from } : {}), ...(to ? { to } : {}), ...(names.length ? { names } : {}) }, run: { window: f.window || "1h" } } : {}),
    };
  };

  const api = {
    get: () => s,
    subscribe(f: () => void) { subs.add(f); return () => void subs.delete(f); },
    go: (path: string) => ctx.ui.navigate(path),
    desc, dsFor,
    dispose() { gone = true; clearTimeout(timer); subs.clear(); },

    async init() {
      set({ loading: true, setupError: "", setupWait: 0 });
      if (!s.isAdmin) { set({ loading: false }); return; }
      try {
        const [types, list, jobs] = await Promise.all([call<Types>("GET", "/v1/migrate/types"), ctx.data.listDatasources(), call<{ items: Job[] }>("GET", "/v1/migrate/jobs")]);
        set({ types, datasources: list as Ds[], jobs: jobs.items, loading: false, setupError: "", di: { ...s.di, importer: s.di.importer || types.importers[0]?.id || "" } });
        api.applyQuery();
      } catch (e) { const f = failureText(e); set({ loading: false, setupError: f.text, setupWait: f.retryAfter }); }
    },
    /** /migrate?tool=dashboards&importer=grafana is how the Dashboards page links in (point dashboards.importer). */
    applyQuery() {
      const q = new URLSearchParams(typeof location === "undefined" ? "" : location.search);
      if (q.get("tool") === "dashboards" && s.types) { api.openTool("dashboards"); const i = q.get("importer"); if (i && s.types.importers.some((x) => x.id === i)) api.di({ importer: i }); }
    },
    async refreshList() { try { set({ jobs: (await call<{ items: Job[] }>("GET", "/v1/migrate/jobs")).items }); } catch (e) { fail(e); } },
    async reload() { if (!s.job) return; try { adopt(await call<Job>("GET", `/v1/migrate/jobs/${s.job.id}`)); } catch (e) { fail(e); } },

    // ---- navigation
    newMigration() { set({ view: "wizard", step: 1, job: null, form: withDefaultTarget(blankForm()), error: "", hint: "", notice: "", confirm: "", tool: "" }); },
    /** X25.31: the "New migration" button opens step 1 with a source already chosen (the first type that has a data source in this workspace, else the first type) and a name, like a tile does; one click on another card changes it. */
    startBlank() {
      const types = s.types?.sources ?? [];
      const t = types.find((x) => dsFor(x.id).length > 0) ?? types[0];
      if (t) api.startFrom(t.id); else api.newMigration();
    },
    /** X25.21: a source tile starts the wizard with the source chosen (and its only data source, when there is one), a name and the target already set. */
    startFrom(type: string) {
      const d = desc("source", type);
      if (!d) throw new Error(`unknown source type ${type}`);
      api.newMigration();
      api.setName(`${d.label} to OpenTelemetry`);
      api.setType("source", type);
    },
    /** A dashboard importer tile opens the dashboard import with that export format chosen. */
    startImporter(id: string) {
      if (!s.types?.importers.some((i) => i.id === id)) throw new Error(`unknown importer ${id}`);
      set({ view: "list", job: null, tool: "dashboards", error: "", hint: "", notice: "", di: { ...s.di, importer: id, result: null, content: "", fileName: "", bindings: {} } });
    },
    openJob(id: string) {
      const j = s.jobs.find((x) => x.id === id || x.name === id);
      if (!j) throw new Error(`unknown migration ${id}`);
      const st = j.state === "draft" ? 3 : j.state === "completed" || j.state === "cancelled" ? 5 : 4;
      set({ view: "wizard", job: j, step: st, error: "", hint: "", notice: "", confirm: "", tool: "", form: { ...blankForm(), name: j.name, scope: j.spec.scope } });
      poll();
    },
    backToList() { clearTimeout(timer); set({ view: "list", job: null, confirm: "", tool: "", error: "", hint: "", notice: "" }); void api.refreshList(); },
    setStep(n: number) { set({ step: n, error: "", hint: "" }); },
    openTool(t: "queries" | "dashboards") { set({ view: s.job && s.view === "wizard" ? "wizard" : "list", tool: t, error: "", hint: "", notice: "" }); },
    closeTool() { set({ tool: "", view: s.job ? "wizard" : "list" }); },

    // ---- form
    setName(v: string) { form({ name: v }); },
    setScope(k: "data" | "queries" | "dashboards", v: boolean) { form({ scope: { ...s.form.scope, [k]: v } }); },
    setType(w: "source" | "sink", type: string) {
      const dss = dsFor(type);
      form({ [w]: { ...side(), type, mode: dss.length ? "datasource" : "new", datasourceId: dss.length === 1 ? dss[0]!.id : "" } } as Partial<Form>);
    },
    setMode(w: "source" | "sink", mode: Mode) { patchSide(w, { mode, creds: {} }); },
    setDatasource(w: "source" | "sink", id: string) { patchSide(w, { datasourceId: id }); },
    setConfig(w: "source" | "sink", k: string, v: string) { patchSide(w, { config: { ...s.form[w].config, [k]: v } }); },
    setCred(w: "source" | "sink", k: string, v: string) { patchSide(w, { creds: { ...s.form[w].creds, [k]: v } }); },
    setRange(range: Form["range"]) { form({ range }); },
    setTimes(from: string, to: string) { form({ from, to, range: "custom" }); },
    setNames(v: string) { form({ names: v }); },
    setWindow(v: string) { form({ window: v }); },
    lastDsType,

    // ---- jobs
    async create() {
      const bad = validate(); if (bad) { set({ error: bad, hint: "" }); throw new Error(bad); }
      set({ busy: "create", error: "", hint: "" });
      try {
        const j = await call<Job>("POST", "/v1/migrate/jobs", jobBody());
        // credentials leave the form for good once the server holds them
        set({ busy: "", form: { ...s.form, source: { ...s.form.source, creds: {} }, sink: { ...s.form.sink, creds: {} } }, step: 3 });
        adopt(j);
        return j;
      } catch (e) { fail(e); throw e; }
    },
    async plan() {
      if (!s.job) throw new Error("create the migration first");
      set({ busy: "plan", error: "", hint: "", notice: "" });
      try { const j = await call<Job>("POST", `/v1/migrate/jobs/${s.job.id}/plan`, {}); set({ busy: "", notice: "Plan ready. Nothing was written." }); return adopt(j); } catch (e) { fail(e); throw e; }
    },
    askConfirm(c: State["confirm"]) { set({ confirm: c }); },
    async run(restart = false) {
      if (!s.job) throw new Error("create the migration first");
      set({ busy: "run", error: "", hint: "", notice: "", confirm: "" });
      try { const j = await call<Job>("POST", `/v1/migrate/jobs/${s.job.id}/run`, { confirm: true, ...(restart ? { restart: true } : {}) }); set({ busy: "", step: 4 }); return adopt(j); } catch (e) { fail(e); throw e; }
    },
    async pause() { return act("pause", "pause"); },
    async cancel() { set({ confirm: "" }); return act("cancel", "cancel"); },
    async verify(sample = 20) {
      if (!s.job) throw new Error("create the migration first");
      set({ busy: "verify", error: "", hint: "" });
      try { const j = await call<Job>("POST", `/v1/migrate/jobs/${s.job.id}/verify`, { sample }); set({ busy: "", step: 5 }); return adopt(j); } catch (e) { fail(e); throw e; }
    },
    async remove() {
      if (!s.job) return;
      set({ busy: "delete", error: "", confirm: "" });
      try { await call("DELETE", `/v1/migrate/jobs/${s.job.id}`); set({ busy: "", job: null, view: "list", jobs: s.jobs.filter((x) => x.id !== s.job!.id), notice: "Migration deleted." }); } catch (e) { fail(e); throw e; }
    },
    async report() {
      if (!s.job) throw new Error("create the migration first");
      return call<Json>("GET", `/v1/migrate/jobs/${s.job.id}/report`);
    },
    async downloadReport() {
      const r = await api.report();
      const url = URL.createObjectURL(new Blob([JSON.stringify(r, null, 2)], { type: "application/json" }));
      const a = document.createElement("a"); a.href = url; a.download = `migration-${s.job!.id}-report.json`; a.click(); setTimeout(() => URL.revokeObjectURL(url), 1000);
      set({ notice: "Report downloaded." });
      return { filename: a.download };
    },

    // ---- queries and dashboards
    tq(p: Partial<State["tq"]>) { set({ tq: { ...s.tq, ...p, result: p.result === undefined && (p.text !== undefined || p.from || p.to) ? null : p.result ?? s.tq.result } }); },
    async translate() {
      if (!s.tq.text.trim()) { set({ error: "Enter a query to convert." }); throw new Error("empty query"); }
      set({ busy: "translate", error: "", hint: "" });
      try {
        const result = await call<Translated>("POST", "/v1/migrate/queries/translate", { from: s.tq.from, to: s.tq.to, text: s.tq.text, ...(s.job?.spec.scope.queries ? { jobId: s.job.id } : {}) });
        set({ busy: "", tq: { ...s.tq, result } });
        if (s.job?.spec.scope.queries) await api.reload();
        return result;
      } catch (e) { fail(e); throw e; }
    },
    di(p: Partial<State["di"]>) { set({ di: { ...s.di, ...p, result: p.importer || p.content !== undefined ? null : s.di.result } }); },
    async importDashboards(save: boolean) {
      if (!s.di.content.trim()) { set({ error: "Choose a file or paste the export first." }); throw new Error("no content"); }
      set({ busy: save ? "save" : "import", error: "", hint: "" });
      try {
        const result = await call<ImportPreview>("POST", "/v1/migrate/dashboards/import", {
          importer: s.di.importer, content: s.di.content, save, ...(save ? { bindings: s.di.bindings } : {}), ...(s.job?.spec.scope.dashboards ? { jobId: s.job.id } : {}),
        });
        set({ busy: "", di: { ...s.di, result }, notice: save ? `Imported ${result.dashboards.length} dashboard${result.dashboards.length === 1 ? "" : "s"}.` : "" });
        if (s.job?.spec.scope.dashboards) await api.reload();
        return result;
      } catch (e) { fail(e); throw e; }
    },
    bind(name: string, id: string) { set({ di: { ...s.di, bindings: { ...s.di.bindings, [name]: id } } }); },

    /** What the agent and the commands see: names, counts and states. Never credentials, never the pasted export. */
    summary() {
      const j = s.job;
      return {
        route: "/migrate", admin: s.isAdmin, loading: s.loading, view: s.view, step: s.view === "wizard" ? s.step : undefined, error: s.error || undefined, notice: s.notice || undefined, busy: s.busy || undefined,
        migrations: s.jobs.map((x) => ({ id: x.id, name: x.name, state: x.state, source: x.spec.source.type ?? x.spec.source.datasourceName, sink: x.spec.sink.type ?? x.spec.sink.datasourceName })),
        current: j ? { id: j.id, name: j.name, state: j.state, scope: j.spec.scope, plan: j.plan ? { streams: j.plan.streams.length, tasks: j.plan.tasks, estimatedRecords: j.plan.estimatedRecords, warnings: j.plan.warnings ?? [] } : null,
          progress: j.progress ?? null, verify: j.verify ? { state: j.verify.state, ok: j.verify.report?.ok, error: j.verify.error } : null, error: j.error || undefined } : null,
        form: { name: s.form.name, scope: s.form.scope, sourceType: s.form.source.type, sinkType: s.form.sink.type, range: s.form.range },
        sourceTypes: s.types?.sources.map((d) => d.id) ?? [], sinkTypes: s.types?.sinks.map((d) => d.id) ?? [], importers: s.types?.importers.map((d) => d.id) ?? [],
        datasources: s.datasources.map((d) => ({ id: d.id, name: d.name, type: d.type })),
      };
    },
  };
  async function act(op: "pause" | "cancel", busy: State["busy"]) {
    if (!s.job) throw new Error("no migration is open");
    set({ busy, error: "", hint: "" });
    try { const j = await call<Job>("POST", `/v1/migrate/jobs/${s.job.id}/${op}`, {}); set({ busy: "" }); return adopt(j); } catch (e) { fail(e); throw e; }
  }
  return api;
}
export type Store = ReturnType<typeof createStore>;
