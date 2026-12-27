// The Metrics page's state and behaviour, separate from the view: the page, the commands (agent actions) and the tests all drive this.
// It lives as long as the extension is active, so leaving the page and coming back keeps the queries and results.
import type { ExtensionContext } from "@nebula/sdk";
import { markPivot, takePivot } from "../../../_shared/src/links";
import { findDs, listProm, loadNames, loadValues, makeCall, runPromql, type Ds } from "./api";
import {
  DEFAULT_RANGE, MAX_QUERIES, SAVED_PREFIX, UNIT_IDS, autoStep, contextAt, errMessage, fromParams, insertAt, isoRange, newId, queryId, rangeMs, seriesOf, shareLink, tracesLink, statsOf, stepOk, suggest, uniqueNames,
  type Kind, type Mode, type Range, type Saved, type Ser, type Shareable,
} from "./logic";

export interface Diag { severity: "error" | "warning"; message: string; line: number; column: number }
export interface Completion { label: string; kind: string; detail?: string; insert?: string }
export interface Analysis { valid: boolean; diagnostics: Diag[]; completions: Completion[]; summary?: string }
export interface QResult { series: Ser[]; ms: number; warnings: string[]; executed?: string; truncated: boolean }
export interface Q { id: string; text: string }
export interface State {
  loading: boolean; ready: boolean; setupError: string;
  datasources: Ds[]; dsId: string; queries: Q[]; active: string; cursor: number;
  mode: Mode; range: Range; step: string; unit: string; kind: Kind;
  status: "idle" | "running" | "ok" | "error"; error: string; errors: Record<string, string>; results: Record<string, QResult>;
  analyses: Record<string, Analysis | null>; metrics: string[]; labels: string[]; namesNote: string;
  values: { label: string; metric?: string; prefix: string; items: string[] } | null;
  saved: (Saved & { scope: "user" | "tenant" })[]; savedScope: "user" | "tenant"; notice: string; zoomStack: Range[]; runAt: number;
}
const initial: State = {
  loading: true, ready: false, setupError: "", datasources: [], dsId: "", queries: [{ id: "A", text: "" }], active: "A", cursor: 0,
  mode: "range", range: DEFAULT_RANGE, step: "", unit: "", kind: "line", status: "idle", error: "", errors: {}, results: {}, analyses: {}, metrics: [], labels: [], namesNote: "", values: null,
  saved: [], savedScope: "user", notice: "", zoomStack: [], runAt: 0,
};

export function createMetrics(ctx: ExtensionContext, opts: { analyzeDelayMs?: number; autoRun?: boolean } = {}) {
  let s: State = { ...initial };
  const subs = new Set<() => void>();
  const set = (p: Partial<State>) => { s = { ...s, ...p }; for (const f of [...subs]) f(); };
  const call = makeCall(ctx);
  let runAbort: AbortController | null = null, namesAbort: AbortController | null = null, timer: ReturnType<typeof setTimeout> | undefined, seq = 0, vseq = 0;
  const valueCache = new Map<string, string[]>();
  const ds = () => s.datasources.find((d) => d.id === s.dsId);
  const ids = () => s.queries.map((q) => q.id);

  const api = {
    get: () => s,
    subscribe(f: () => void) { subs.add(f); return () => void subs.delete(f); },
    ds,

    async init(params?: URLSearchParams) {
      const pivot = params ? takePivot("metrics", params) : false; // every arrival with an address consumes the mark
      try {
        const list = await listProm(ctx);
        set({ datasources: list, ready: true, loading: false, setupError: "" });
        const want = params ? fromParams(params) : {};
        const first = findDs(list, want.datasourceId ?? (s.dsId || undefined));
        if (first && first.id !== s.dsId) await api.setDatasource(first.id);
        if (want.queries) set({ queries: want.queries.map((text, i) => ({ id: queryId(i), text })), active: "A", results: {}, errors: {}, status: "idle" });
        const p: Partial<State> = {};
        if (want.mode) p.mode = want.mode;
        if (want.range) p.range = want.range;
        if (want.step !== undefined) p.step = want.step;
        if (want.unit !== undefined) p.unit = want.unit;
        if (want.kind) p.kind = want.kind;
        if (Object.keys(p).length) set(p);
        void api.loadSaved();
        if (want.queries) { api.analyzeSoon(0); if (opts.autoRun && s.dsId && pivot) void api.run(); } // only a pivot made inside the app runs; a pasted link just fills the form
        else if (opts.autoRun && s.dsId && s.status === "idle" && !Object.keys(s.results).length) void api.run();
      } catch (e) { set({ loading: false, ready: false, setupError: errMessage(e) }); }
    },

    async setDatasource(id: string) {
      const d = s.datasources.find((x) => x.id === id);
      if (!d) throw new Error(`unknown datasource ${id}`);
      namesAbort?.abort(); valueCache.clear();
      set({ dsId: id, results: {}, errors: {}, status: "idle", error: "", analyses: {}, metrics: [], labels: [], values: null, namesNote: "", zoomStack: [] });
      const ac = (namesAbort = new AbortController());
      const n = await loadNames(ctx, id, ac.signal).catch(() => null);
      if (n && !ac.signal.aborted && s.dsId === id) { set({ metrics: n.metrics, labels: n.labels, namesNote: n.note }); api.analyzeSoon(0); }
    },

    // ---- queries ----
    setText(id: string, text: string, cursor = text.length) {
      if (!s.queries.some((q) => q.id === id)) throw new Error(`no query ${id}`);
      set({ queries: s.queries.map((q) => (q.id === id ? { ...q, text } : q)), active: id, cursor });
      api.analyzeSoon(); void api.valuesAt();
    },
    setCursor(id: string, cursor: number) { if (id !== s.active || cursor !== s.cursor) { set({ active: id, cursor }); void api.valuesAt(); api.analyzeSoon(); } },
    addQuery(text = "") {
      if (s.queries.length >= MAX_QUERIES) throw new Error(`at most ${MAX_QUERIES} queries`);
      const id = queryId(s.queries.length);
      set({ queries: [...s.queries, { id, text }], active: id, cursor: text.length });
      return id;
    },
    removeQuery(id: string) {
      if (s.queries.length < 2) throw new Error("keep at least one query");
      if (!s.queries.some((q) => q.id === id)) throw new Error(`no query ${id}`);
      // ids stay A, B, C in order, so the legend keeps its meaning: later queries are renamed
      const rest = s.queries.filter((q) => q.id !== id).map((q, i) => ({ ...q, id: queryId(i) }));
      set({ queries: rest, active: "A", results: {}, errors: {}, analyses: {}, status: "idle", cursor: rest[0]!.text.length });
      api.analyzeSoon(0);
    },
    setMode(mode: Mode) { if (mode !== "range" && mode !== "instant") throw new Error("mode is range or instant"); set({ mode, results: {}, errors: {}, status: "idle" }); },
    setRange(r: Range) { if (!rangeMs(r)) throw new Error("invalid time range: use now-1h style times or RFC 3339, from before to"); set({ range: r }); },
    setStep(step: string) { if (!stepOk(step)) throw new Error("invalid step: use 30s, 1m, 5m or empty for automatic"); set({ step }); },
    setUnit(unit: string) { if (!UNIT_IDS.includes(unit)) throw new Error("unknown unit: " + unit); set({ unit }); },
    setKind(kind: Kind) { set({ kind }); },
    setSavedScope(v: "user" | "tenant") { set({ savedScope: v }); },
    setNotice(n: string) { set({ notice: n }); },
    /** The step the server will most likely use, for the "auto" label. */
    autoStepLabel() { const r = rangeMs(s.range); return r ? autoStep(r.to - r.from) : ""; },

    /** Apply a completion chosen from the list to the active query. */
    complete(item: string, inString = false) {
      const q = s.queries.find((x) => x.id === s.active); if (!q) return;
      const r = insertAt(q.text, s.cursor, item, inString);
      api.setText(q.id, r.text, r.cursor);
    },

    // ---- diagnostics, completions, label values ----
    analyzeSoon(delay = opts.analyzeDelayMs ?? 250) {
      clearTimeout(timer);
      const my = ++seq;
      timer = setTimeout(async () => {
        const q = s.queries.find((x) => x.id === s.active);
        const todo = s.queries.filter((x) => x.text.trim());
        const next: State["analyses"] = {};
        await Promise.all(todo.map(async (x) => {
          try {
            const r = await call<{ valid: boolean; diagnostics: { severity: "error" | "warning"; message: string; pos: { line: number; column: number } }[]; completions: Completion[]; explanation?: { summary?: string } }>(
              "POST", "/v1/query/analyze", { language: "promql", text: x.text, cursor: x.id === q?.id ? Math.min(s.cursor, x.text.length) : x.text.length, context: { metrics: s.metrics.slice(0, 2000), labels: s.labels.slice(0, 200) } });
            next[x.id] = { valid: r.valid, diagnostics: r.diagnostics.map((d) => ({ severity: d.severity, message: d.message, line: d.pos.line, column: d.pos.column })), completions: r.completions.slice(0, 30), summary: r.explanation?.summary };
          } catch { next[x.id] = null; } // diagnostics are a help, never a blocker
        }));
        if (my === seq) set({ analyses: next });
      }, delay);
    },
    /** When the cursor is inside a label value string, fetch the values of that label (narrowed by the metric before the brace). */
    async valuesAt() {
      const q = s.queries.find((x) => x.id === s.active);
      const c = q ? contextAt(q.text, s.cursor) : ({ kind: "other" } as const);
      if (c.kind !== "labelValue" || !s.dsId) { if (s.values) set({ values: null }); return; }
      const key = `${s.dsId}|${c.label}|${c.metric ?? ""}`, my = ++vseq;
      let items = valueCache.get(key);
      if (!items) { try { items = await loadValues(ctx, s.dsId, c.label, c.metric); valueCache.set(key, items); } catch { items = []; } }
      if (my === vseq) set({ values: { label: c.label, metric: c.metric, prefix: c.prefix, items: suggest(items, c.prefix, 12) } });
    },

    // ---- running ----
    async run() {
      const d = ds();
      if (!d) { set({ status: "error", error: "Pick a Prometheus datasource first." }); return; }
      // `up` exists on every Prometheus, so an empty editor still shows something real.
      if (!s.queries.some((q) => q.text.trim())) set({ queries: s.queries.map((q, i) => (i === 0 ? { ...q, text: "up" } : q)) });
      const todo = s.queries.filter((q) => q.text.trim());
      if (!rangeMs(s.range)) { set({ status: "error", error: "The time range is not valid." }); return; }
      runAbort?.abort();
      const ac = (runAbort = new AbortController());
      set({ status: "running", error: "", errors: {}, notice: "" });
      const multi = s.queries.length > 1;
      const settled = await Promise.all(todo.map(async (q) => {
        try {
          const r = await runPromql(ctx, { datasource: d.id, expr: q.text, mode: s.mode, range: s.range, step: s.step, signal: ac.signal });
          return { id: q.id, ok: true as const, res: { series: seriesOf(q.id, r.frames, multi), ms: r.ms, warnings: r.warnings, executed: r.executed, truncated: r.truncated } };
        } catch (e) { return { id: q.id, ok: false as const, err: errMessage(e) }; }
      }));
      if (ac.signal.aborted) return;
      const results: Record<string, QResult> = {}, errors: Record<string, string> = {};
      for (const r of settled) { if (r.ok) results[r.id] = r.res; else errors[r.id] = r.err; }
      const failed = Object.entries(errors);
      set({ results, errors, status: failed.length === settled.length ? "error" : "ok", error: failed.map(([id, m]) => (multi ? `${id}: ${m}` : m)).join(" | "), runAt: Date.now() });
    },
    /** All series of all queries, names made unique. */
    allSeries(): Ser[] { return uniqueNames(s.queries.flatMap((q) => s.results[q.id]?.series ?? [])); },

    /** Zoom to a time range (a drag on the chart, or the command): the range becomes absolute and the queries run again. */
    async zoom(r: { from: number; to: number }) {
      if (!(r.to > r.from)) throw new Error("zoom needs from before to");
      set({ zoomStack: [...s.zoomStack, s.range], range: isoRange(r.from, r.to) });
      await api.run();
    },
    async resetZoom() {
      const prev = s.zoomStack[s.zoomStack.length - 1];
      if (!prev) return;
      set({ range: prev, zoomStack: s.zoomStack.slice(0, -1) });
      await api.run();
    },

    // ---- saved and shared ----
    async loadSaved() {
      try {
        const get = (scope: "user" | "tenant") => ctx.storage.list<Saved>(scope, SAVED_PREFIX).catch(() => []);
        const [u, t] = await Promise.all([get("user"), get("tenant")]);
        const mark = (l: { value: Saved }[], scope: "user" | "tenant") => l.map((e) => ({ ...e.value, scope }));
        set({ saved: [...mark(u, "user"), ...mark(t, "tenant")].sort((a, b) => a.name.localeCompare(b.name)) });
      } catch (e) { set({ notice: "Could not load saved queries: " + errMessage(e) }); }
    },
    async save(name: string, scope: "user" | "tenant" = "user") {
      const nm = name.trim();
      if (!nm) throw new Error("name the query first");
      const texts = s.queries.map((q) => q.text).filter((t) => t.trim());
      if (!s.dsId || !texts.length) throw new Error("nothing to save yet");
      const prev = s.saved.find((x) => x.name === nm && x.scope === scope);
      const q: Saved = { id: prev?.id ?? newId(nm), name: nm, datasourceId: s.dsId, queries: texts, mode: s.mode, range: s.range, step: s.step, unit: s.unit, kind: s.kind, owner: prev?.owner ?? ctx.user.id, updatedAt: new Date().toISOString() };
      await ctx.storage.set(scope, SAVED_PREFIX + q.id, q);
      await api.loadSaved();
      set({ notice: `Saved "${nm}"${scope === "tenant" ? " for everyone in the workspace" : ""}.` });
      return q;
    },
    async openSaved(id: string) {
      const q = s.saved.find((x) => x.id === id || x.name === id);
      if (!q) throw new Error(`no saved query ${id}`);
      if (s.datasources.some((d) => d.id === q.datasourceId) && q.datasourceId !== s.dsId) await api.setDatasource(q.datasourceId);
      set({ queries: q.queries.slice(0, MAX_QUERIES).map((text, i) => ({ id: queryId(i), text })), active: "A", mode: q.mode, range: q.range, step: q.step, unit: q.unit, kind: q.kind, results: {}, errors: {}, status: "idle", notice: `Loaded "${q.name}".`, zoomStack: [] });
      api.analyzeSoon(0);
    },
    async deleteSaved(id: string) {
      const q = s.saved.find((x) => x.id === id || x.name === id);
      if (!q) return;
      await ctx.storage.delete(q.scope, SAVED_PREFIX + q.id);
      await api.loadSaved();
      set({ notice: `Deleted "${q.name}".` });
    },
    shareable(): Shareable { return { datasourceId: s.dsId, queries: s.queries.map((q) => q.text).filter((t) => t.trim()), mode: s.mode, range: s.range, step: s.step, unit: s.unit, kind: s.kind }; },
    shareLink(): string { return shareLink(api.shareable()); },
    /** The PromQL of one query (the active one by default) for copying into other tools. */
    promql(id?: string): string { return (s.queries.find((q) => q.id === (id ?? s.active)) ?? s.queries[0]!).text; },

    /** What the agent and tests see: small, never whole series. */
    /** Replace query A with `text` and run it (starter chips). */
    async runStarter(text: string) { api.setText("A", text); await api.run(); },
    openTraces(service: string) { const link = tracesLink(service); markPivot(link); ctx.ui.navigate(link); },
    summary() {
      const res = Object.fromEntries(s.queries.map((q) => [q.id, s.results[q.id] ? { series: s.results[q.id]!.series.length, ms: s.results[q.id]!.ms, warnings: s.results[q.id]!.warnings, truncated: s.results[q.id]!.truncated } : null]));
      return { datasourceId: s.dsId, datasourceName: ds()?.name, queries: s.queries.map((q) => ({ id: q.id, text: q.text, valid: s.analyses[q.id]?.valid ?? null, errors: (s.analyses[q.id]?.diagnostics ?? []).filter((d) => d.severity === "error").map((d) => d.message) })),
        mode: s.mode, range: s.range, step: s.step || "auto", unit: s.unit || "auto", kind: s.kind, status: s.status, error: s.error || undefined, results: res,
        series: statsOf(api.allSeries(), 12), zoomLevel: s.zoomStack.length };
    },
    dispose() { clearTimeout(timer); runAbort?.abort(); namesAbort?.abort(); subs.clear(); },
  };
  return api;
}
export type Metrics = ReturnType<typeof createMetrics>;
