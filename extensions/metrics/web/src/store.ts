// The Metrics page's state and behaviour, separate from the view: the page, the commands (agent actions) and the tests all drive this.
// It lives as long as the extension is active, so leaving the page and coming back keeps the queries and results.
import { retryAfterOf } from "../../../_shared/src/plain";
import type { ExtensionContext } from "@nebula/sdk";
import { pivot, type Hop } from "../../../_shared/src/journey";
import { RANGE_FIELDS, registerFields, relRange, track } from "../../../_shared/src/telemetry";
import { logsLink, takePivot } from "../../../_shared/src/links";
import { createScope } from "../../../_shared/src/scope-state";
import { LABEL_RE, MAX_BY, checkBuilder, compileBuilder, defaultBuilder, describeBuilder, emptyBuilder, isAgg, isFn, isOp, parseBuilder, templatesFor, type Builder, type Filter, type Template } from "./builder";
import { findDs, listProm, loadNames, loadValues, makeCall, runPromql, type Ds } from "./api";
import { readPref } from "../../../_shared/src/prefs";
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
  status: "idle" | "running" | "ok" | "error"; error: string; /** seconds the server asked to wait before asking again (a 429), the longest of the failed queries */ retryAfter: number; errors: Record<string, string>; results: Record<string, QResult>;
  analyses: Record<string, Analysis | null>; metrics: string[]; labels: string[]; namesNote: string;
  values: { label: string; metric?: string; prefix: string; items: string[] } | null;
  saved: (Saved & { scope: "user" | "tenant" })[]; savedScope: "user" | "tenant"; notice: string; zoomStack: Range[]; runAt: number;
  /** query A as a builder (compiled into its text) or as PromQL typed by the person */
  qmode: "builder" | "promql"; builder: Builder;
  /** shared range (ctx.time) or this page's own after unlinking; `override` is a range of this page only (a link, a saved query, the one automatic widening) */
  linked: boolean; override: Range | null; widened: { from: Range } | null; bannerOpen: boolean;
}
const initial: State = {
  loading: true, ready: false, setupError: "", datasources: [], dsId: "", queries: [{ id: "A", text: "" }], active: "A", cursor: 0,
  mode: "range", range: DEFAULT_RANGE, step: "", unit: "", kind: "line", status: "idle", error: "", retryAfter: 0, errors: {}, results: {}, analyses: {}, metrics: [], labels: [], namesNote: "", values: null,
  saved: [], savedScope: "user", notice: "", zoomStack: [], runAt: 0,
  qmode: "builder", builder: emptyBuilder(), linked: true, override: null, widened: null, bannerOpen: false,
};
const validBuilder = (b: Builder): boolean => { try { checkBuilder(b); return true; } catch { return false; } };
const PREFS_KEY = "metrics.prefs";
interface Prefs { ds?: string; bannerSeen?: boolean; builders?: Record<string, Builder> }
const DAY = 864e5;

export function createMetrics(ctx: ExtensionContext, opts: { analyzeDelayMs?: number; autoRun?: boolean; prefsDelayMs?: number } = {}) {
  let s: State = { ...initial };
  const subs = new Set<() => void>();
  const set = (p: Partial<State>) => { s = { ...s, ...p }; for (const f of [...subs]) f(); };
  const call = makeCall(ctx);
  let runAbort: AbortController | null = null, namesAbort: AbortController | null = null, timer: ReturnType<typeof setTimeout> | undefined, seq = 0, vseq = 0;
  let runPending = false, armWiden = false, prefs: Prefs = {}, prefsTimer: ReturnType<typeof setTimeout> | undefined, buildTimer: ReturnType<typeof setTimeout> | undefined;
  /** A range change from outside (another page, the picker) runs the queries again when there is something on screen to refresh. */
  const scheduleRun = () => {
    if (runPending || s.status === "idle" || !s.dsId) return;
    runPending = true;
    queueMicrotask(() => { if (runPending) void api.run(); });
  };
  const scope = createScope(ctx, DEFAULT_RANGE, { onTime: scheduleRun, notify: () => { const c = scope.get(); set({ range: c.range, linked: c.linked, override: c.override, widened: c.widened }); } });
  const remember = (p: Partial<Prefs>) => { prefs = { ...prefs, ...p }; clearTimeout(prefsTimer); prefsTimer = setTimeout(() => { void ctx.storage.set("user", PREFS_KEY, prefs).catch(() => undefined); }, opts.prefsDelayMs ?? 400); };
  const valueCache = new Map<string, string[]>();
  const ds = () => s.datasources.find((d) => d.id === s.dsId);
  const ids = () => s.queries.map((q) => q.id);

  const api = {
    ctx,
    get: () => s,
    subscribe(f: () => void) { subs.add(f); return () => void subs.delete(f); },
    ds,

    async init(params?: URLSearchParams) {
      const pivot = params ? takePivot("metrics", params) : false; // every arrival with an address consumes the mark
      try {
        const [list, saved] = await Promise.all([listProm(ctx), (async () => { try { return (await readPref<Prefs>(ctx, PREFS_KEY)) ?? {}; } catch { return {}; } })()]);
        prefs = saved && typeof saved === "object" ? saved : {};
        scope.init(); scope.useDefault();
        set({ datasources: list, ready: true, loading: false, setupError: "" });
        const want = params ? fromParams(params) : {};
        const first = findDs(list, want.datasourceId ?? (s.dsId || undefined) ?? prefs.ds);
        if (first && first.id !== s.dsId) await api.setDatasource(first.id);
        const p: Partial<State> = {};
        if (want.mode) p.mode = want.mode;
        if (want.step !== undefined) p.step = want.step;
        if (want.unit !== undefined) p.unit = want.unit;
        if (want.kind) p.kind = want.kind;
        if (Object.keys(p).length) set(p);
        // a range in a link belongs to this page only, unless it is the one already in force
        if (want.range) { const cur = scope.range(); if (want.range.from !== cur.from || want.range.to !== cur.to) scope.override(want.range); }
        if (want.queries) { api.loadTexts(want.queries); armWiden = false; }
        void api.loadSaved();
        if (want.queries) { api.analyzeSoon(0); if (opts.autoRun && s.dsId && pivot) void api.run(); } // only a pivot made inside the app runs; a pasted link just fills the form
        else if (opts.autoRun && s.dsId && s.status === "idle" && !Object.keys(s.results).length) {
          // zero input: the person's last builder for this data source, else a template from the metric names; the page opens on a chart
          const mine = prefs.builders?.[s.dsId];
          const fresh = !mine && !s.queries.some((q) => q.text.trim());
          if (s.qmode === "builder" && !s.queries.some((q) => q.text.trim())) api.setBuilder(mine && validBuilder(mine) ? mine : defaultBuilder(s.metrics, s.labels), { quiet: true });
          if (fresh && !prefs.bannerSeen) { set({ bannerOpen: true }); remember({ bannerSeen: true }); }
          armWiden = !want.range;
          void api.run();
        }
      } catch (e) { set({ loading: false, ready: false, setupError: errMessage(e) }); }
    },

    async setDatasource(id: string) {
      const d = s.datasources.find((x) => x.id === id);
      if (!d) throw new Error(`unknown datasource ${id}`);
      namesAbort?.abort(); valueCache.clear();
      remember({ ds: id });
      set({ dsId: id, results: {}, errors: {}, status: "idle", error: "", analyses: {}, metrics: [], labels: [], values: null, namesNote: "", zoomStack: [], widened: null });
      const ac = (namesAbort = new AbortController());
      const n = await loadNames(ctx, id, ac.signal).catch(() => null);
      if (n && !ac.signal.aborted && s.dsId === id) { set({ metrics: n.metrics, labels: n.labels, namesNote: n.note }); api.analyzeSoon(0); }
    },

    // ---- the builder ----
    /** Replace the builder (validated); query A becomes its PromQL. `quiet`: do not run (the first open runs by itself). Otherwise the chart follows the change. */
    setBuilder(b: Builder, o: { quiet?: boolean } = {}) {
      const c = checkBuilder(b);
      set({ builder: c, qmode: "builder", queries: s.queries.map((q, i) => (i === 0 ? { ...q, text: compileBuilder(c) } : q)), active: "A", cursor: compileBuilder(c).length, results: {}, errors: {}, status: !o.quiet && s.dsId ? "running" : "idle", error: "", analyses: {}, zoomStack: [], widened: null, bannerOpen: o.quiet ? s.bannerOpen : false });
      if (s.dsId) remember({ builders: { ...(prefs.builders ?? {}), [s.dsId]: c } });
      api.analyzeSoon(0);
      if (!o.quiet) { clearTimeout(buildTimer); buildTimer = setTimeout(() => { if (s.dsId) void api.run(); }, 120); }
    },
    /** Change parts of the builder. `by` only when an aggregation is chosen; percentiles need a _bucket metric (asked plainly). */
    patchBuilder(p: Partial<Builder>) {
      const next: Builder = { ...s.builder, ...p };
      if (p.metric !== undefined && p.metric !== s.builder.metric) {
        if (/_bucket$/.test(p.metric) && !/_bucket$/.test(s.builder.metric) && s.builder.fn === "value") { next.fn = "p95"; next.agg = "sum"; }
        else if (!/_bucket$/.test(p.metric) && /^p\d+$/.test(next.fn)) { next.fn = "rate"; }
      }
      if (next.fn !== s.builder.fn && /^p\d+$/.test(next.fn)) next.agg = "sum";
      api.setBuilder(next);
    },
    toggleBy(label: string) {
      if (!LABEL_RE.test(label)) throw new Error(`"${label}" is not a label name`);
      const by = s.builder.by.includes(label) ? s.builder.by.filter((x) => x !== label) : [...s.builder.by, label];
      if (by.length > MAX_BY) throw new Error(`Group by at most ${MAX_BY} labels`);
      api.patchBuilder({ by, agg: s.builder.agg || "sum" });
    },
    addFilter(f: Filter) { api.patchBuilder({ filters: [...s.builder.filters.filter((x) => !(x.label === f.label && x.op === f.op && x.value === f.value)), f] }); },
    removeFilter(i: number) { if (!s.builder.filters[i]) throw new Error(`no filter ${i}`); api.patchBuilder({ filters: s.builder.filters.filter((_x, k) => k !== i) }); },
    /** Builder or PromQL for query A. Going to the builder only works when the PromQL has the shape the builder writes. */
    setQueryMode(m: "builder" | "promql") {
      if (m === "promql") { set({ qmode: "promql" }); return; }
      const b = parseBuilder(s.queries[0]!.text);
      if (!b) throw new Error("This PromQL cannot be shown in the builder. Keep editing it as PromQL.");
      set({ qmode: "builder", builder: b });
    },
    canBuild(): boolean { return !!parseBuilder(s.queries[0]!.text); },
    templates(): Template[] { return templatesFor(s.metrics, s.labels); },
    /** Values of a label (for the metric of the builder), for the filter value suggestions. */
    async labelValues(label: string): Promise<string[]> {
      if (!s.dsId || !LABEL_RE.test(label)) return [];
      const key = `${s.dsId}|${label}|${s.builder.metric}`;
      let items = valueCache.get(key);
      if (!items) { try { items = await loadValues(ctx, s.dsId, label, /^[A-Za-z_:][\w:]*$/.test(s.builder.metric) ? s.builder.metric : undefined); valueCache.set(key, items); } catch { items = []; } }
      return items;
    },
    /** Fill the queries from texts (a link, a saved query): A as the builder when it has that shape, else as PromQL. */
    loadTexts(texts: string[]) {
      const [a = "", ...rest] = texts, b = parseBuilder(a);
      set({ queries: [a, ...rest].slice(0, MAX_QUERIES).map((text, i) => ({ id: queryId(i), text })), active: "A", results: {}, errors: {}, status: "idle", qmode: b ? "builder" : "promql", builder: b ?? s.builder, bannerOpen: false, widened: null });
    },
    /** A metric chosen from the browser: into the builder, or at the cursor of the PromQL being edited. */
    pickMetric(name: string) { if (s.qmode === "builder") api.patchBuilder({ metric: name }); else api.complete(name); },
    dismissBanner() { set({ bannerOpen: false }); },
    undoWiden() { scope.undoWiden(); },
    setLinked(linked: boolean) { scope.setLinked(linked); },

    // ---- queries ----
    setText(id: string, text: string, cursor = text.length) {
      if (!s.queries.some((q) => q.id === id)) throw new Error(`no query ${id}`);
      // query A in the builder follows the text while it stays in the builder's shape; anything else becomes PromQL
      let qm: Partial<State> = {};
      if (id === "A" && s.qmode === "builder") { const b = parseBuilder(text); qm = b ? { builder: b } : { qmode: "promql" }; }
      set({ queries: s.queries.map((q) => (q.id === id ? { ...q, text } : q)), active: id, cursor, ...qm });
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
      const b = parseBuilder(rest[0]!.text);
      set({ queries: rest, active: "A", results: {}, errors: {}, analyses: {}, status: "idle", cursor: rest[0]!.text.length, qmode: b && s.qmode === "builder" ? "builder" : "promql", builder: b ?? s.builder });
      api.analyzeSoon(0);
    },
    setMode(mode: Mode) { if (mode !== "range" && mode !== "instant") throw new Error("mode is range or instant"); set({ mode, results: {}, errors: {}, status: "idle" }); },
    /** Choose a time range: the shared one (ctx.time) while this page is linked, its own after unlinking. Runs again when there is a result. */
    setRange(r: Range) { if (!rangeMs(r)) throw new Error("invalid time range: use now-1h style times or RFC 3339, from before to"); scope.set(r); },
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
    async run(): Promise<void> {
      const d = ds();
      if (!d) { set({ status: "error", error: "Pick a Prometheus datasource first." }); return; }
      // `up` exists on every Prometheus, so an empty editor still shows something real.
      if (!s.queries.some((q) => q.text.trim())) set({ queries: s.queries.map((q, i) => (i === 0 ? { ...q, text: "up" } : q)) });
      const todo = s.queries.filter((q) => q.text.trim());
      const range = scope.range();
      if (!rangeMs(range)) { set({ status: "error", error: "The time range is not valid." }); return; }
      runPending = false; clearTimeout(buildTimer);
      const widenNow = armWiden; armWiden = false;
      runAbort?.abort();
      const ac = (runAbort = new AbortController());
      set({ status: "running", error: "", errors: {}, notice: "" });
      const multi = s.queries.length > 1;
      const settled = await Promise.all(todo.map(async (q) => {
        try {
          const r = await runPromql(ctx, { datasource: d.id, expr: q.text, mode: s.mode, range, step: s.step, signal: ac.signal });
          return { id: q.id, ok: true as const, res: { series: seriesOf(q.id, r.frames, multi), ms: r.ms, warnings: r.warnings, executed: r.executed, truncated: r.truncated } };
        } catch (e) { return { id: q.id, ok: false as const, err: errMessage(e), ra: retryAfterOf(e) }; }
      }));
      if (ac.signal.aborted) return;
      const results: Record<string, QResult> = {}, errors: Record<string, string> = {};
      for (const r of settled) { if (r.ok) results[r.id] = r.res; else errors[r.id] = r.err; }
      const failed = Object.entries(errors);
      set({ results, errors, retryAfter: Math.max(0, ...settled.map((r) => (r.ok ? 0 : r.ra))), status: failed.length === settled.length ? "error" : "ok", error: failed.map(([id, m]) => (multi ? `${id}: ${m}` : m)).join(" | "), runAt: Date.now() });
      // an empty first result on a short range: widen once to 24 hours, say so, and keep the way back
      const rr = rangeMs(range);
      if (widenNow && !failed.length && !api.allSeries().length && !s.override && rr && rr.to - rr.from < DAY) { scope.widen(range); return api.run(); }
    },
    /** All series of all queries, names made unique. */
    allSeries(): Ser[] { return uniqueNames(s.queries.flatMap((q) => s.results[q.id]?.series ?? [])); },

    /** Zoom to a time range (a drag on the chart, or the command): the range becomes absolute and the queries run again. */
    async zoom(r: { from: number; to: number }) {
      if (!(r.to > r.from)) throw new Error("zoom needs from before to");
      const prev = scope.range();
      scope.set(isoRange(r.from, r.to));
      set({ zoomStack: [...s.zoomStack, prev] });
      await api.run();
    },
    async resetZoom() {
      const prev = s.zoomStack[s.zoomStack.length - 1];
      if (!prev) return;
      scope.set(prev);
      set({ zoomStack: s.zoomStack.slice(0, -1) });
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
      api.loadTexts(q.queries.slice(0, MAX_QUERIES));
      scope.override(q.range);
      set({ mode: q.mode, step: q.step, unit: q.unit, kind: q.kind, notice: `Loaded "${q.name}".`, zoomStack: [] });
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
    /** Traces for a service. The range travels in the link only when this page's range is not the shared one. */
    tracesLinkFor(service: string): string { return tracesLink(service, s.linked && !s.override ? undefined : s.range); },
    /** Where the person is, as a trail entry for the next page's Back chip (the exact query as a link). */
    hop(service?: string): Hop { return { signal: "metrics", label: service ? `metrics for ${service}` : "metrics", href: api.shareLink() }; },
    openTraces(service: string) { const link = api.tracesLinkFor(service); pivot(api.hop(service), link); ctx.ui.navigate(link); },
    logsHref: (service: string) => logsLink(service, s.range),
    openLogs(service: string) { const link = logsLink(service, s.range); pivot(api.hop(service), link); ctx.ui.navigate(link); },
    summary() {
      const res = Object.fromEntries(s.queries.map((q) => [q.id, s.results[q.id] ? { series: s.results[q.id]!.series.length, ms: s.results[q.id]!.ms, warnings: s.results[q.id]!.warnings, truncated: s.results[q.id]!.truncated } : null]));
      return { datasourceId: s.dsId, datasourceName: ds()?.name, queries: s.queries.map((q) => ({ id: q.id, text: q.text, valid: s.analyses[q.id]?.valid ?? null, errors: (s.analyses[q.id]?.diagnostics ?? []).filter((d) => d.severity === "error").map((d) => d.message) })),
        mode: s.mode, range: s.range, rangeLinked: s.linked, widened: s.widened ? { from: s.widened.from } : undefined, queryMode: s.qmode, builder: s.qmode === "builder" ? { ...s.builder, plain: describeBuilder(s.builder) } : undefined, step: s.step || "auto", unit: s.unit || "auto", kind: s.kind, status: s.status, error: s.error || undefined, results: res,
        series: statsOf(api.allSeries(), 12), zoomLevel: s.zoomStack.length };
    },
    dispose() { clearTimeout(timer); clearTimeout(buildTimer); clearTimeout(prefsTimer); runAbort?.abort(); namesAbort?.abort(); scope.dispose(); subs.clear(); },
  };
  // Journey telemetry (X33.2e, docs/TRACE.md): running queries and choosing a range. PromQL text and series names are never recorded.
  registerFields(ctx, { "/metrics": RANGE_FIELDS });
  api.run = track(ctx, { kind: "submit", target: "run-query", expect: { kind: "state", target: "chart", value: "drawn" } }, api.run,
    () => (s.status === "error" ? { error: "query.failed" } : { observed: { kind: "state", target: "chart", value: api.allSeries().length ? "drawn" : "empty" } }));
  api.setRange = track(ctx, { kind: "select", target: "time-range", enumValue: relRange }, api.setRange);
  return api;
}
export type Metrics = ReturnType<typeof createMetrics>;
