// State and behaviour of the Sample data page, separate from its view: the page, the commands (agent actions) and the tests all drive this.
import type { ExtensionContext } from "@nebula/sdk";
import { failedRequest, failureText } from "../../../_shared/src/plain";

export interface Ds { id: string; name: string; type: string }
export interface OptionDef { name: string; label: string; default: string; description: string }
export interface Catalog {
  datasets: { id: string; label: string; description: string }[];
  presets: { id: string; label: string }[];
  modes: { id: string; label: string; description: string }[];
  defaultSeed: number;
  sinks: { type: string; datasets: string[]; options: OptionDef[] }[];
}
export interface PlanTarget { signal: string; kind: string; name: string; state: string; action: string; rows: number; note?: string }
export interface Plan { kind: string; mode: string; seed: number; preset: string; from: string; to: string; blocked: boolean; warnings?: string[]; targets: PlanTarget[] }
export interface Install {
  id: string; datasourceId: string; datasourceName: string; type: string; state: string; datasets: string[]; preset: string; mode: string; seed: number;
  options: Record<string, string>; writeDatasourceId?: string; targets: { signal: string; kind: string; name: string }[]; rows: number; from?: string; to?: string;
  progress: { stage: string; done: number; total: number }; error?: string; signing?: string; installedBy: string; updatedAt: string;
}
export interface State {
  loading: boolean; setupError: string; setupWait: number; isAdmin: boolean; catalog: Catalog | null; datasources: Ds[]; installs: Install[];
  dsId: string; writeDsId: string; datasets: string[]; preset: string; mode: string; seed: string; options: Record<string, string>;
  plan: Plan | null; busy: "" | "plan" | "install" | "remove"; error: string; hint: string; notice: string; removing: string;
}

/** X25.p25-4: the datasets preselected for a source. The Metrics page and the metric templates read Prometheus, never OpenSearch (Amazon OpenSearch Serverless and Elasticsearch included), so an OpenSearch source starts with logs and traces; the metrics box can still be ticked. */
export const pick = (type: string, can: string[], have: string[]): string[] => {
  const c = type === "opensearch" ? can.filter((x) => x !== "metrics") : can, k = have.filter((x) => c.includes(x));
  return k.length ? k : c;
};
export const SUPPORTED = ["opensearch", "clickhouse", "prometheus"];
type Json = Record<string, unknown>;
const initial: State = {
  loading: true, setupError: "", setupWait: 0, isAdmin: false, catalog: null, datasources: [], installs: [], dsId: "", writeDsId: "", datasets: ["logs", "traces", "metrics"],
  preset: "small", mode: "deterministic", seed: "", options: {}, plan: null, busy: "", error: "", hint: "", notice: "", removing: "",
};

export function createStore(ctx: ExtensionContext, opts: { pollMs?: number } = {}) {
  let s: State = { ...initial, isAdmin: ctx.user.roles.includes("admin") };
  const subs = new Set<() => void>();
  // A failing subscriber (the page context publisher may not be ready yet) must never stop the state from advancing.
  const set = (p: Partial<State>) => { s = { ...s, ...p }; for (const f of [...subs]) { try { f(); } catch (e) { ctx.log.warn("sample-data subscriber failed", { error: String((e as Error)?.message ?? e) }); } } };
  let timer: ReturnType<typeof setTimeout> | undefined, gone = false;

  const call = async <T,>(method: string, path: string, body?: unknown): Promise<T> => {
    const r = await ctx.api.fetch(path, { method, headers: body === undefined ? {} : { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() }, body: body === undefined ? undefined : JSON.stringify(body) });
    let j: Json | undefined;
    try { j = (await r.json()) as Json; } catch { /* not json */ }
    if (!r.ok) throw failedRequest(r, j);
    return j as T;
  };
  const fail = (e: unknown) => { const x = e as Error & { hint?: string }; set({ busy: "", error: failureText(e).text, hint: x.hint ?? "" }); };
  const ds = () => s.datasources.find((d) => d.id === s.dsId);
  const sink = () => s.catalog?.sinks.find((k) => k.type === ds()?.type);
  const existing = () => s.installs.find((i) => i.datasourceId === s.dsId);
  const defaultsFor = (type: string) => Object.fromEntries((s.catalog?.sinks.find((k) => k.type === type)?.options ?? []).map((o) => [o.name, o.default]));

  const body = (confirm?: boolean): Json => ({
    datasourceId: s.dsId, datasets: s.datasets, preset: s.preset, mode: s.mode, ...(s.seed.trim() ? { seed: Number(s.seed) } : {}),
    options: s.options, ...(s.writeDsId ? { writeDatasourceId: s.writeDsId } : {}), ...(confirm ? { confirm: true } : {}),
  });
  const validate = (): string => {
    if (!s.dsId) return "Choose a datasource first.";
    if (!s.datasets.length) return "Select at least one dataset.";
    if (s.seed.trim() && !/^\d{1,18}$/.test(s.seed.trim())) return "The seed must be a whole number.";
    return "";
  };

  const removals = new Map<string, number>(); // install id -> how many objects its removal deletes, until the install is gone
  const poll = () => {
    clearTimeout(timer);
    if (gone || !s.installs.some((i) => i.state === "installing" || i.state === "removing")) return;
    timer = setTimeout(() => void api.refreshStatus().then(poll, poll), opts.pollMs ?? 1000);
  };

  const api = {
    get: () => s,
    subscribe(f: () => void) { subs.add(f); return () => void subs.delete(f); },
    ds, sink, existing,
    go: (path: string) => ctx.ui.navigate(path),
    dispose() { gone = true; clearTimeout(timer); subs.clear(); },

    async init() {
      if (s.setupError || !s.loading) set({ loading: true, setupError: "", setupWait: 0 });
      if (!s.isAdmin) { set({ loading: false }); return; }
      try {
        const [catalog, list] = await Promise.all([call<Catalog>("GET", "/v1/sampledata/datasets"), ctx.data.listDatasources()]);
        const datasources = (list as Ds[]).filter((d) => SUPPORTED.includes(d.type) && catalog.sinks.some((k) => k.type === d.type));
        s = { ...s, catalog, datasources };
        await api.refreshStatus();
        if (!s.dsId && datasources[0]) api.select(datasources[0].id);
        set({ loading: false, setupError: "" });
        poll();
      } catch (e) { const f = failureText(e); set({ loading: false, setupError: f.text, setupWait: f.retryAfter }); }
    },
    async refreshStatus() {
      try {
        const r = await call<{ items: Install[] }>("GET", "/v1/sampledata/status");
        // X25.p27-3: a removal this page started is finished when its install is gone from the status: say so (the line otherwise stays on "Removal started."); the page selection is not touched
        const done = [...removals].filter(([id]) => !r.items.some((i) => i.id === id));
        done.forEach(([id]) => removals.delete(id));
        const n = done.reduce((a, [, c]) => a + c, 0);
        set({ installs: r.items, ...(done.length ? { notice: `Removed ${n} ${n === 1 ? "object" : "objects"}.` } : {}) });
      } catch (e) { fail(e); }
    },
    select(id: string) {
      const d = s.datasources.find((x) => x.id === id || x.name === id);
      if (!d) throw new Error(`unknown datasource ${id}`);
      const can = s.catalog?.sinks.find((k) => k.type === d.type)?.datasets ?? [];
      set({ dsId: d.id, writeDsId: "", plan: null, error: "", hint: "", notice: "", options: defaultsFor(d.type), datasets: pick(d.type, can, s.datasets) });
    },
    setDatasets(v: string[]) { set({ datasets: v, plan: null, error: "" }); },
    toggleDataset(id: string) { api.setDatasets(s.datasets.includes(id) ? s.datasets.filter((x) => x !== id) : [...s.datasets, id]); },
    setPreset(v: string) { set({ preset: v, plan: null }); },
    setMode(v: string) { set({ mode: v, plan: null }); },
    setSeed(v: string) { set({ seed: v, plan: null }); },
    setOption(k: string, v: string) { set({ options: { ...s.options, [k]: v }, plan: null }); },
    setWrite(id: string) { set({ writeDsId: id, plan: null }); },

    async preview() {
      const bad = validate(); if (bad) { set({ error: bad, hint: "" }); throw new Error(bad); }
      set({ busy: "plan", error: "", hint: "", notice: "" });
      try { const plan = await call<Plan>("POST", "/v1/sampledata/plan", body()); set({ plan, busy: "" }); return plan; } catch (e) { fail(e); throw e; }
    },
    async install() {
      const bad = validate(); if (bad) { set({ error: bad, hint: "" }); throw new Error(bad); }
      const refresh = !!existing();
      set({ busy: "install", error: "", hint: "", notice: "" });
      try {
        const r = await call<Install>("POST", "/v1/sampledata/install", body(true));
        set({ busy: "", plan: null, notice: refresh ? "Refresh started." : "Install started." });
        await api.refreshStatus(); poll();
        return r;
      } catch (e) { fail(e); throw e; }
    },
    /** Install `datasets` into one datasource without touching the page selection, and wait until the job ends (the Dashboards template dialog, X25.47). An existing install keeps its datasets. */
    async installInto(datasourceId: string, datasets: string[], timeoutMs = 120000) {
      const have = s.installs.find((i) => i.datasourceId === datasourceId);
      const r = await call<Install>("POST", "/v1/sampledata/install", { datasourceId, datasets: [...new Set([...(have?.datasets ?? []), ...datasets])], preset: have?.preset ?? "small", mode: have?.mode ?? "deterministic", options: have?.options ?? defaultsFor(s.datasources.find((x) => x.id === datasourceId)?.type ?? ""), confirm: true });
      const end = Date.now() + timeoutMs;
      for (;;) {
        await api.refreshStatus();
        const i = s.installs.find((x) => x.id === r.id) ?? s.installs.find((x) => x.datasourceId === datasourceId);
        if (i?.state === "installed") return;
        if (i?.state === "failed") throw new Error(i.error || "The install failed.");
        if (gone || Date.now() > end) throw new Error("The install did not finish in time. It keeps running; check the Sample data page.");
        await new Promise((res) => setTimeout(res, opts.pollMs ?? 500));
      }
    },
    askRemove(id: string) { set({ removing: id }); },
    cancelRemove() { set({ removing: "" }); },
    async remove(datasourceId: string, forget = false) {
      set({ busy: "remove", error: "", hint: "", notice: "" });
      try {
        const had = s.installs.find((i) => i.datasourceId === datasourceId);
        const r = await call<Install>("POST", "/v1/sampledata/remove", { datasourceId, confirm: true, ...(forget ? { forget: true } : {}) });
        if (had && !forget) removals.set(had.id, had.targets.length);
        set({ busy: "", removing: "", notice: forget ? "Stopped tracking the sample data." : "Removal started." });
        await api.refreshStatus(); poll();
        return r;
      } catch (e) { fail(e); throw e; }
    },
    async download() {
      const q = new URLSearchParams({ preset: "small", mode: s.mode, ...(s.seed.trim() ? { seed: s.seed.trim() } : {}) });
      const r = await call<{ filename: string; mediaType: string; content: string; note: string }>("GET", "/v1/sampledata/export?" + q);
      const url = URL.createObjectURL(new Blob([r.content], { type: r.mediaType }));
      const a = document.createElement("a"); a.href = url; a.download = r.filename; a.click(); setTimeout(() => URL.revokeObjectURL(url), 1000);
      set({ notice: r.note });
      return { filename: r.filename, bytes: r.content.length };
    },

    /** What the agent and the commands see: never credentials, only names, counts and states. */
    summary() {
      return {
        route: "/sample-data", admin: s.isAdmin, loading: s.loading, error: s.error || undefined, notice: s.notice || undefined, busy: s.busy || undefined,
        datasource: ds() ? { id: s.dsId, name: ds()!.name, type: ds()!.type } : null, datasets: s.datasets, preset: s.preset, mode: s.mode, seed: s.seed || null, options: s.options,
        writeDatasource: s.writeDsId || null,
        plan: s.plan ? { blocked: s.plan.blocked, seed: s.plan.seed, warnings: s.plan.warnings ?? [], targets: s.plan.targets.map((t) => ({ name: t.name, action: t.action, rows: t.rows })) } : null,
        installs: s.installs.map((i) => ({ datasource: i.datasourceName, datasourceId: i.datasourceId, state: i.state, mode: i.mode, seed: i.seed, preset: i.preset, rows: i.rows,
          window: i.from && i.to ? `${i.from} to ${i.to}` : undefined, targets: i.targets.map((t) => t.name), progress: i.progress, error: i.error || undefined })),
      };
    },
  };
  return api;
}
export type Store = ReturnType<typeof createStore>;
