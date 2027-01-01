// The Explorer's state and behaviour, separate from its view: the page, the commands (agent actions) and the tests all drive this.
// It lives as long as the extension is active, so leaving the page and coming back keeps the query and the result.
import { retryAfterOf, failedRequest } from "../../../_shared/src/plain";
import type { ExtensionContext, Frame } from "@nebula/sdk";
import { takePivot, tracesLink, type MetricNames } from "../../../_shared/src/links";
import { metricNames } from "../../../_shared/src/metric-names";
import { corrClient, corrFields, type CorrRow } from "../../../_shared/src/correlate";
import { pivot, type Hop } from "../../../_shared/src/journey";
import { RANGE_FIELDS, bucket, registerFields, relRange, track } from "../../../_shared/src/telemetry";
import { readPref } from "../../../_shared/src/prefs";
import {
  WIDE_RANGE, MODE_LABEL, shapeOf, autoColumns, compileSearch, validSource, fieldTypos, modeOf, parseSearch, sourceOfText, tableColumns, termText, replaceField, type Compiled, type EventCols, type Mode,
  corrRetryable, DEFAULT_RANGE, densify, intervalMs, traceLink, DEFAULT_TIME_FIELD, LANGS, SAVED_PREFIX, addFilter, bucketRows, bucketsFromStats, errMessage, fromParams, histogramQuery, intervalFor, newId, resolve, timeFieldOf, toParams,
  canModify, metricsLink, startersFor, coverageOf, orderedText, type Order, type Coverage, type Bucket, type Range, type Saved, type SavedItem,
} from "./logic";
import type { RowAction } from "./logic";

export interface Ds { id: string; name: string; type: string; default?: boolean; queryLanguages?: string[] }
export interface Diag { severity: "error" | "warning"; message: string; offset: number; line: number; column: number; length?: number }
export interface Completion { label: string; kind: string; detail?: string; insert?: string }
export interface Analysis { valid: boolean; diagnostics: Diag[]; completions: Completion[]; summary?: string }
export interface Hist { buckets: Bucket[]; from: number; to: number; interval: string; source: "query" | "rows" }
export interface Outcome { frames: Frame[]; warnings: string[]; ms: number; language: string; datasource: string; executed?: string }
export interface State {
  loading: boolean; ready: boolean; setupError: string;
  datasources: Ds[]; languages: { id: string; label: string; datasourceTypes: string[] }[];
  dsId: string; lang: string; text: string; range: Range; timeField: string; maxRows: number; order: Order;
  status: "idle" | "running" | "ok" | "error"; error: string; errorHint: string; /** seconds the server asked to wait before asking again (a 429) */ retryAfter: number; out: Outcome | null; hist: Hist | null; histNote: string;
  analysis: Analysis | null; saved: SavedItem[]; notice: string; expanded: number[]; savedScope: "user" | "tenant";
  // X24.2: what the person typed is a search, PPL or SQL (inferred, or forced from the mode label); `compiled` is what runs.
  mode: Mode; forced: Mode | null; compiled: Compiled; source: string;
  /** shared range (ctx.time) or this page's own after unlink; `override` is a range of this page only (auto-widen, a share link, a saved query). */
  linked: boolean; override: Range | null;
  view: "events" | "table"; columns: string[] | null; recent: string[]; histOpen: boolean;
  /** first-run banner (once, dismissible) and the one auto-widen note */
  bannerOpen: boolean; widened: { from: Range } | null; alt: { count: number; range: Range; label: string } | null;
  errKind: "query" | "datasource" | "denied"; typos: { field: string; suggestion: string }[]; fieldNames: string[];
}

type Json = Record<string, unknown>;
const initial: State = {
  loading: true, ready: false, setupError: "", datasources: [], languages: [], dsId: "", lang: "ppl", text: "", range: DEFAULT_RANGE, timeField: DEFAULT_TIME_FIELD, maxRows: 500, order: "newest",
  status: "idle", error: "", errorHint: "", retryAfter: 0, out: null, hist: null, histNote: "", analysis: null, saved: [], notice: "", expanded: [], savedScope: "user",
  mode: "search", forced: null, compiled: { text: "", lang: "ppl", notes: [] }, source: "", linked: true, override: null,
  view: "events", columns: null, recent: [], histOpen: true, bannerOpen: false, widened: null, alt: null, errKind: "query", typos: [], fieldNames: [],
};
const PREFS_KEY = "explorer.prefs";
interface Prefs { ds?: string; view?: "events" | "table"; columns?: Record<string, string[]>; sources?: Record<string, string>; recent?: string[]; bannerSeen?: boolean; histOpen?: boolean }
const DAY = 864e5;
/** A datasource that cannot be reached, as opposed to a query it refused. */
const downError = (e: { code?: string; message?: string }) => /^(datasource_unreachable|upstream_unreachable|upstream_timeout|http_50[34])$/.test(e.code ?? "") || /unreachable|connection refused|connection was refused|timed? ?out|did not answer in time|no route to host|name could not be found|secure connection could not be set up|connection failed/i.test(e.message ?? "");

export function createExplorer(ctx: ExtensionContext, opts: { analyzeDelayMs?: number; autoRun?: boolean; prefsDelayMs?: number } = {}) {
  let s: State = { ...initial };
  let mnames: MetricNames | undefined;
  const subs = new Set<() => void>();
  const set = (p: Partial<State>) => { s = { ...s, ...p }; for (const f of [...subs]) f(); };
  let runAbort: AbortController | null = null, analyzeTimer: ReturnType<typeof setTimeout> | undefined, analyzeSeq = 0, prefsTimer: ReturnType<typeof setTimeout> | undefined, runPending = false, armWiden = false, autoFirst = false; // autoFirst: the one run opened by the first screen keeps its banner; a later run or edit is the person's own (P8-08)
  let prefs: Prefs = {};
  const time = ctx.time;
  // G4.1: what other extensions contribute to explorer.row-actions (a manifest entry is enough); an entry goes when its extension is disabled, without a reload.
  const actions = new Map<string, RowAction>();
  let offActions: { dispose(): void } | undefined;
  try { offActions = ctx.points.provide<RowAction>("explorer.row-actions", { onContribution(c) { const k = c.extension + "#" + c.key; actions.set(k, c.data); set({}); return { dispose: () => { actions.delete(k); set({}); } }; } }); } catch { /* a host without extension points: no contributed actions */ }

  const corr = corrClient((p, i) => ctx.api.fetch(p, i));
  const call = async <T,>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
    const r = await ctx.api.fetch(path, { method, signal, headers: body === undefined ? {} : { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() }, body: body === undefined ? undefined : JSON.stringify(body) });
    let j: Json | undefined;
    try { j = (await r.json()) as Json; } catch { /* not json */ }
    if (!r.ok) throw failedRequest(r, j);
    return j as T;
  };

  const ds = () => s.datasources.find((d) => d.id === s.dsId);
  /** Languages the selected datasource accepts, in the order PPL, SQL. */
  const langsOf = (d: Ds | undefined) => {
    if (!d) return [];
    const have = new Set(d.queryLanguages ?? []);
    return LANGS.filter((l) => have.has(l) && s.languages.some((x) => x.id === l && x.datasourceTypes.includes(d.type)));
  };
  /** A query that runs as-is against the example data (and a harmless one elsewhere). Its source name is the default of a plain search. */
  const exampleFor = (lang: string, type = ds()?.type ?? "") =>
    lang === "sql"
      ? (/clickhouse/i.test(type) ? "SELECT * FROM otel.otel_logs LIMIT 100" : /opensearch|elastic/i.test(type) ? "SELECT * FROM otel-logs-demo LIMIT 100" : "SELECT 1 AS ok")
      : "source=otel-logs-demo | head 100";
  const sourceFor = (d: Ds | undefined) => (d && validSource(prefs.sources?.[d.id]) ? prefs.sources![d.id]! : "") || sourceOfText(exampleFor(langsOf(d)[0] ?? "ppl", d?.type)) || "otel-logs-demo";
  const effRange = (): Range => s.override ?? (time?.range as Range | undefined) ?? DEFAULT_RANGE;

  /** What runs: a plain search compiles to PPL (or SQL for a SQL-only datasource); PPL and SQL run as typed (a leading | continues the remembered source). */
  const planFor = (text: string, forced: Mode | null, d: Ds | undefined, known: string[]): { mode: Mode; lang: "ppl" | "sql"; compiled: Compiled; source: string } => {
    const mode = forced ?? modeOf(text), langs = langsOf(d), source = sourceFor(d);
    if (mode === "search") {
      const lang = langs.includes("ppl") ? "ppl" : "sql";
      const msg = known.find((n) => ["body", "message", "msg", "Body"].includes(n)) ?? "body";
      return { mode, lang, source, compiled: compileSearch(parseSearch(text), source, lang, msg, text) };
    }
    const t = mode === "ppl" && text.trimStart().startsWith("|") ? `source=${source} ${text.trim()}` : text;
    return { mode, lang: mode, source, compiled: { text: t, lang: mode, notes: [] } };
  };
  const derive = (p: Partial<State> = {}): Partial<State> => {
    const text = p.text ?? s.text, forced = p.forced !== undefined ? p.forced : s.forced, d = p.dsId !== undefined ? s.datasources.find((x) => x.id === p.dsId) : ds();
    const known = (p.fieldNames ?? s.fieldNames);
    const pl = planFor(text, forced, d, known);
    const typos = pl.mode === "search" ? fieldTypos(parseSearch(text), known) : [];
    return { ...p, mode: pl.mode, lang: pl.lang, compiled: pl.compiled, source: pl.source, typos };
  };
  const reset = (): Partial<State> => ({ out: null, hist: null, status: "idle", error: "", errorHint: "", analysis: null, expanded: [], notice: "", widened: null, alt: null });

  // ---- remembered choices (per user, in ctx.storage) ----
  const savePrefs = () => {
    clearTimeout(prefsTimer);
    prefsTimer = setTimeout(() => { void ctx.storage.set("user", PREFS_KEY, prefs).catch(() => undefined); }, opts.prefsDelayMs ?? 400);
  };
  const remember = (p: Partial<Prefs>) => { prefs = { ...prefs, ...p }; savePrefs(); };

  const scheduleRun = () => {
    if (runPending || !s.out) return;
    runPending = true;
    queueMicrotask(() => { runPending = false; void api.run(); });
  };
  const offTime = time?.subscribe((t) => { set({ range: t.range as Range, linked: t.linked, override: null, widened: null }); scheduleRun(); });

  const api = {
    get: () => s,
    subscribe(f: () => void) { subs.add(f); return () => void subs.delete(f); },
    ds, langsOf, exampleFor,
    /** One-click starter queries for the selected datasource and language. */
    starters: () => startersFor(s.lang, exampleFor(s.lang)),
    /** The columns of the Table view: the person's own, else the automatic ones (time, severity, service, message). */
    eventCols: (): EventCols => autoColumns(s.out?.frames.find((f) => shapeOf(f) !== "trace"), s.timeField),
    tableCols(): string[] { const f = s.out?.frames.find((x) => shapeOf(x) !== "trace"); const have = new Set(f?.fields.map((x) => x.name)); const c = (s.columns ?? tableColumns(api.eventCols())).filter((n) => !f || have.has(n)); return c.length ? c : (f?.fields.slice(0, 4).map((x) => x.name) ?? []); },
    async runText(text: string) { api.setText(text); await api.run(); },

    async init(params?: URLSearchParams) {
      const pivoted = params ? takePivot("explorer", params) : false; // every arrival with an address consumes the mark
      void api.loadMetricNames();
      try {
        const [list, langs, saved] = await Promise.all([ctx.data.listDatasources(), call<{ items: State["languages"] }>("GET", "/v1/query-languages"), (async () => { try { return (await readPref<Prefs>(ctx, PREFS_KEY)) ?? {}; } catch { return {}; } })()]);
        prefs = saved && typeof saved === "object" ? saved : {};
        time?.setDefault(DEFAULT_RANGE);
        const usable = (list as Ds[]).filter((d) => LANGS.some((l) => (d.queryLanguages ?? []).includes(l)));
        set({ datasources: usable, languages: langs.items, ready: true, loading: false, setupError: "", view: prefs.view === "table" ? "table" : "events", recent: (prefs.recent ?? []).filter((x) => typeof x === "string").slice(0, 20), histOpen: prefs.histOpen !== false, range: effRange(), linked: time?.linked ?? true });
        const want = params ? fromParams(params) : {};
        const first = usable.find((d) => d.id === (want.datasourceId ?? s.dsId)) ?? usable.find((d) => d.id === prefs.ds) ?? usable.find((d) => d.default) ?? usable[0];
        if (first && first.id !== s.dsId) await api.setDatasource(first.id);
        if (want.language && langsOf(ds()).includes(want.language as never)) set(derive({ forced: want.language as Mode }));
        if (want.text) set(derive({ text: want.text }));
        if (want.range) set({ override: want.range, range: want.range });
        if (want.timeField) set({ timeField: want.timeField });
        void api.loadSaved();
        if (want.text) { api.analyzeSoon(0); if (pivoted && opts.autoRun && s.dsId) void api.run(); } // only a pivot or a Back made inside the app runs; a pasted link just fills the form
        else if (opts.autoRun && s.dsId && !s.out && s.status === "idle") {
          if (!prefs.bannerSeen) { set({ bannerOpen: true }); remember({ bannerSeen: true }); }
          armWiden = !want.range; autoFirst = true;
          void api.run();
        }
      } catch (e) { set({ loading: false, ready: false, setupError: errMessage(e) }); }
    },

    async setDatasource(id: string, o: { keepText?: boolean } = {}) {
      const d = s.datasources.find((x) => x.id === id);
      if (!d) throw new Error(`unknown datasource ${id}`);
      remember({ ds: id });
      const cols = prefs.columns?.[id] ?? null;
      set({ dsId: id, text: o.keepText ? s.text : "", forced: null, columns: cols, fieldNames: [], ...reset() });
      set(derive());
    },
    setLanguage(lang: string) {
      if (!langsOf(ds()).includes(lang as never)) throw new Error(`${lang} is not available for this datasource`);
      set(derive({ forced: lang as Mode, analysis: null })); api.analyzeSoon();
    },
    /** Force the mode from the mode label: search, or one the datasource speaks. null goes back to inferring it. */
    setMode(m: Mode | null) {
      if (m === "search") { set(derive({ forced: "search", analysis: null })); return; }
      if (m !== null && !langsOf(ds()).includes(m as never)) throw new Error(`${MODE_LABEL[m]} is not available for this datasource`);
      set(derive({ forced: m, analysis: null })); api.analyzeSoon();
    },
    /** Modes the mode label can switch between for this datasource. */
    modesOf: (): Mode[] => ["search", ...langsOf(ds())],
    setText(text: string) { set({ ...derive({ text }), bannerOpen: false }); api.analyzeSoon(); },
    /** Choose a time range: it becomes the shared range while this page is linked (ctx.time), or this page's own range when unlinked. */
    setRange(r: Range) {
      if (!resolve(r)) throw new Error("invalid time range: use now-15m style times or RFC 3339, from before to");
      set({ override: null, widened: null });
      time ? time.set(r) : set({ range: r });
      set({ range: effRange(), linked: time?.linked ?? true });
      scheduleRun();
    },
    /** Keep this page's range (true) or follow the shared one again (false). */
    setLinked(linked: boolean) { if (!time) return; if (linked) time.link(); else time.unlink(); set({ range: effRange(), linked: time.linked, override: null }); },
    setTimeField(f: string) { set({ timeField: f.trim() || DEFAULT_TIME_FIELD }); },
    /** Which end of a capped result the rows come from (a plain search only): the cap hides the other end, so the earliest match is findable. */
    setOrder(o: Order) { if (o !== s.order) { set({ order: o }); if (s.status === "ok") void api.run(); } },
    /** The shown rows against the whole result: how many exist, when the first and last began (from the histogram over the whole range). */
    coverage(): Coverage | null {
      const f = s.out?.frames[0];
      return f && (f.meta as { shape?: string } | undefined)?.shape !== "trace" ? coverageOf(f.values[0]?.length ?? 0, !!f.meta?.truncated, s.hist) : null;
    },
    setMaxRows(n: number) { set({ maxRows: Math.max(1, Math.min(10000, Math.floor(n) || 500)) }); },
    toggleRow(i: number) { set({ expanded: s.expanded.includes(i) ? s.expanded.filter((x) => x !== i) : [...s.expanded, i] }); },
    setView(v: "events" | "table") { set({ view: v }); remember({ view: v }); },
    setHistOpen(open: boolean) { set({ histOpen: open }); remember({ histOpen: open }); },
    dismissBanner() { set({ bannerOpen: false }); },
    /** Put a column in the Table view (or take it out). Remembered per datasource. */
    addColumn(name: string) { const c = api.tableCols(); if (c.includes(name)) return; api.setColumns([...c, name]); },
    removeColumn(name: string) { api.setColumns(api.tableCols().filter((x) => x !== name)); },
    setColumns(cols: string[] | null) { set({ columns: cols }); const m = { ...(prefs.columns ?? {}) }; if (cols) m[s.dsId] = cols; else delete m[s.dsId]; remember({ columns: m }); },
    /** Undo the one automatic widening: back to the range before. */
    undoWiden() { const w = s.widened; if (w) { set({ widened: null, override: null }); api.setRange(w.from); } },
    /** Replace the text of a field name the search got wrong. */
    applySuggestion(field: string, to: string) { if (s.mode === "search") api.setText(replaceField(s.text, field, to)); },

    analyzeSoon(delay = opts.analyzeDelayMs ?? 250) {
      clearTimeout(analyzeTimer);
      if (s.mode === "search" || !s.text.trim()) { set({ analysis: null }); return; }
      const my = ++analyzeSeq;
      const lang = s.lang, text = s.compiled.text;
      analyzeTimer = setTimeout(async () => {
        try {
          const r = await call<{ valid: boolean; diagnostics: { severity: "error" | "warning"; message: string; pos: { offset: number; line: number; column: number }; length?: number }[]; completions: Completion[]; explanation?: { summary?: string } }>(
            "POST", "/v1/query/analyze", { language: lang, text, cursor: text.length });
          if (my !== analyzeSeq) return;
          set({ analysis: { valid: r.valid, diagnostics: r.diagnostics.map((d) => ({ severity: d.severity, message: d.message, ...d.pos, length: d.length })), completions: r.completions.slice(0, 30), summary: r.explanation?.summary } });
        } catch { if (my === analyzeSeq) set({ analysis: null }); } // diagnostics are a help, never a blocker
      }, delay);
    },

    async run(): Promise<void> {
      const d = ds();
      if (!d) { set({ status: "error", error: "Pick a datasource first.", errorHint: "", errKind: "query" }); return; }
      const res = resolve(effRange());
      if (!res) { set({ status: "error", error: "The time range is not valid.", errorHint: "", errKind: "query" }); return; }
      const widenNow = armWiden; armWiden = false;
      const keepBanner = autoFirst; autoFirst = false;
      runAbort?.abort();
      const ac = (runAbort = new AbortController());
      const lang = s.lang, text = s.compiled.text, tf = s.timeField, t0 = performance.now(), range = effRange(), mode = s.mode, raw = s.text;
      set({ status: "running", error: "", errorHint: "", errKind: "query", notice: "", expanded: [], alt: null, ...(keepBanner ? {} : { bannerOpen: false }) });
      const body = (q: string, extra: Json = {}) => ({ datasource: d.id, language: lang, text: q, timeRange: range, maxRows: s.maxRows, ...(lang === "ppl" ? { timeField: tf } : {}), ...extra });
      const interval = intervalFor(res.to - res.from);
      const hq = histogramQuery(lang, text, tf, interval);
      try {
        const main = call<{ frames: Frame[]; warnings?: string[]; language: string; datasource: string; text: string }>("POST", "/v1/query", body(orderedText(lang, mode, text, tf, s.order)), ac.signal);
        const histP = hq ? call<{ frames: Frame[] }>("POST", "/v1/query", body(hq, { maxRows: 2000 }), ac.signal).then((r) => r.frames[0], () => undefined) : Promise.resolve(undefined);
        const [r, hf] = await Promise.all([main, histP]);
        if (ac.signal.aborted) return;
        const frames = r.frames ?? [];
        const first = frames[0];
        let hist: Hist | null = null, histNote = "";
        const buckets = hf ? bucketsFromStats(hf) : [];
        if (buckets.length) hist = { buckets: densify(buckets, res.from, res.to, intervalMs(interval)), from: res.from, to: res.to, interval, source: "query" };
        else if (first && (first.meta as { shape?: string } | undefined)?.shape !== "trace") {
          const tfound = timeFieldOf(first, tf);
          if (tfound) { const b = bucketRows(first, tfound, res.from, res.to); if (b.some((x) => x.count)) { hist = { buckets: b, from: res.from, to: res.to, interval: "", source: "rows" }; histNote = hq ? "" : "Counted from the rows returned."; } }
        }
        const total = frames.reduce((n, f) => n + (f.values[0]?.length ?? 0), 0);
        const names = first && (first.meta as { shape?: string } | undefined)?.shape !== "trace" ? first.fields.map((f) => f.name) : s.fieldNames;
        // remembered: the source of the last PPL or SQL the person typed, and the recent list
        const src = mode !== "search" ? sourceOfText(raw) : undefined;
        if (src && src !== prefs.sources?.[d.id]) remember({ sources: { ...(prefs.sources ?? {}), [d.id]: src } });
        if (raw.trim() && total > 0) { const rec = [raw.trim(), ...s.recent.filter((x) => x !== raw.trim())].slice(0, 20); set({ recent: rec }); remember({ recent: rec }); }
        set(derive({ status: "ok", out: { frames, warnings: (r.warnings ?? []).filter((w) => !/^frame ".*" truncated to \d+ rows$/.test(w)), /* the row limit is said once, by the coverage line (X25.p13-4) */ ms: Math.round(performance.now() - t0), language: lang, datasource: d.id, executed: first?.meta?.executedQuery }, hist, histNote, fieldNames: names }));
        if (total === 0) {
          // empty: widen once on the first automatic run, otherwise say what a wider range would find
          const span = res.to - res.from;
          if (widenNow && !s.override && span < DAY) {
            set({ widened: { from: range }, override: WIDE_RANGE, range: WIDE_RANGE });
            return api.run();
          }
          if (span < DAY && hq && !ac.signal.aborted) {
            const wide = resolve(WIDE_RANGE)!;
            const hf2 = await call<{ frames: Frame[] }>("POST", "/v1/query", body(histogramQuery(lang, text, tf, "1d")!, { timeRange: WIDE_RANGE, maxRows: 2000 }), ac.signal).then((x) => x.frames[0], () => undefined);
            if (!ac.signal.aborted && hf2 && wide) { const n = bucketsFromStats(hf2).reduce((a, b) => a + b.count, 0); if (n > 0) set({ alt: { count: n, range: WIDE_RANGE, label: "24 hours" } }); }
          }
        }
      } catch (e) {
        if (ac.signal.aborted) return;
        const err = e as { code?: string; message?: string; hint?: string; retryAfter?: number };
        set({ status: "error", retryAfter: retryAfterOf(e), error: e instanceof Error ? e.message : String(e), errorHint: err.hint ?? "", errKind: err.code === "forbidden" || /^http_40[13]$/.test(err.code ?? "") ? "denied" : downError(err) ? "datasource" : "query", out: null, hist: null });
      }
    },

    /** Narrow the search to rows where field = value. A plain search gets a field:value term; PPL gets a where; SQL is edited by hand. Returns the new text or null. */
    addFilter(field: string, value: string, negate = false): string | null {
      if (s.mode === "search") { const tt = termText(field, value, negate); if (tt === null) { set({ notice: "That value contains a double quote, which the search bar cannot filter on. Use PPL or SQL for it." }); return s.text; } const t = (s.text.trim() ? s.text.trim() + " " : "") + tt; api.setText(t); set({ notice: "" }); return t; }
      const t = addFilter(s.lang, s.text, field, value, negate);
      if (t === null) { set({ notice: "Filters from the sidebar need a PPL search. Edit the SQL by hand." }); return null; }
      api.setText(t); set({ notice: "" });
      return t;
    },

    // ---- saved and shared queries ----
    async loadSaved() {
      try {
        const get = (scope: "user" | "tenant") => ctx.storage.list<Saved>(scope, SAVED_PREFIX).catch(() => []);
        const [u, t] = await Promise.all([get("user"), get("tenant")]);
        const mark = (l: { value: Saved }[], scope: "user" | "tenant"): SavedItem[] => l.map((e) => ({ ...e.value, scope }));
        const all = [...mark(u, "user"), ...mark(t, "tenant")];
        set({ saved: all.sort((a, b) => a.name.localeCompare(b.name)) });
      } catch (e) { set({ notice: "Could not load saved queries: " + errMessage(e) }); }
    },
    async save(name: string, scope: "user" | "tenant" = "user") {
      const nm = name.trim();
      if (!nm) throw new Error("name the query first");
      if (!s.dsId || !s.text.trim()) throw new Error("nothing to save yet");
      const prev = s.saved.find((x) => x.name === nm && x.scope === scope);
      if (prev && !canModify(prev, ctx.user)) throw new Error(`"${nm}" is shared by ${prev.createdBy ?? "someone else"}; only its owner or an administrator can replace it`);
      const q: Saved = { id: prev?.id ?? newId(nm), createdBy: prev?.createdBy ?? ctx.user.id, name: nm, datasourceId: s.dsId, language: s.mode, text: s.text, range: s.range, timeField: s.timeField, updatedAt: new Date().toISOString() };
      await ctx.storage.set(scope, SAVED_PREFIX + q.id, q);
      await api.loadSaved();
      set({ notice: `Saved "${nm}"${scope === "tenant" ? " for everyone in the workspace" : ""}.` });
      return q;
    },
    async openSaved(id: string) {
      const q = s.saved.find((x) => x.id === id);
      if (!q) throw new Error(`no saved query ${id}`);
      if (s.datasources.some((d) => d.id === q.datasourceId) && q.datasourceId !== s.dsId) await api.setDatasource(q.datasourceId);
      set({ ...derive({ text: q.text, forced: q.language === "ppl" || q.language === "sql" ? q.language : null }), override: q.range, range: q.range, timeField: q.timeField ?? DEFAULT_TIME_FIELD, ...reset(), notice: `Loaded "${q.name}".` });
      api.analyzeSoon();
    },
    async deleteSaved(id: string) {
      const q = s.saved.find((x) => x.id === id);
      if (!q) return;
      if (!canModify(q, ctx.user)) throw new Error(`"${q.name}" is shared by ${q.createdBy ?? "someone else"}; only its owner or an administrator can delete it`);
      await ctx.storage.delete(q.scope, SAVED_PREFIX + id);
      await api.loadSaved();
      set({ notice: `Deleted "${q.name}".` });
    },
    /** A link to this exact query (datasource, language, text, range), relative to the app root. */
    shareLink(): string {
      return "/explorer?" + toParams({ datasourceId: s.dsId, language: s.mode === "search" ? "ppl" : s.lang, text: s.compiled.text, range: s.range, timeField: s.timeField });
    },
    /** The metric and label names of the Prometheus datasource, so the Metrics pivot asks for a metric that exists there (read once, cached). */
    async loadMetricNames() { if (mnames) return; const n = await metricNames(ctx); if (n) { mnames = n; set({}); } },
    /** Where the person is, as a trail entry for the next page's Back chip. */
    hop(service?: string): Hop { return { signal: "logs", label: service ? `logs for ${service}` : "logs", href: api.shareLink() }; },
    /** G8.2: the links the correlation records make for these rows (the server expands them and refuses a value that looks like a credential). `undefined` when the call fails in a way that may pass (R181-04b: the page asks again later; a failure is never kept as "no links"). */
    async correlate(rows: Record<string, unknown>[]): Promise<CorrRow[] | undefined> {
      if (!s.dsId || !rows.length) return rows.map(() => ({ links: [] }));
      try { return await corr({ datasource: s.dsId, from: s.range.from, to: s.range.to, rows: rows.map(corrFields) }); } catch (e) { return corrRetryable(e) ? undefined : rows.map(() => ({ links: [] })); } // R182-02: a refusal the server meant (a 422) is final, so no retry
    },
    /** Open an address a correlation record made (the server built and checked it; it is always a page of the app). */
    openLink(href: string, service?: string) { if (!href.startsWith("/") || href.startsWith("//")) return; pivot(api.hop(service), href); ctx.ui.navigate(href); },
    /** Open the trace of a log line (the Trace extension, M8.8, owns the page). */
    openTrace(id: string, service?: string) { const link = traceLink(id, s.dsId); pivot(api.hop(service), link); ctx.ui.navigate(link); },
    /** The Metrics page with the request rate of a service over this range. */
    metricsHref(service: string) { return metricsLink(service, s.range, mnames); },
    openMetrics(service: string) { const link = api.metricsHref(service); pivot(api.hop(service), link); ctx.ui.navigate(link); },
    /** The Traces page for a service over this range. */
    tracesHref(service: string) { return tracesLink(service, s.range); },
    openTraces(service: string) { const link = api.tracesHref(service); pivot(api.hop(service), link); ctx.ui.navigate(link); },
    /** Go to an address built by the journey strip (an in-app address, already marked). */
    go(href: string) { ctx.ui.navigate(href); },
    /** May the current user replace or delete this saved query? (the view hides the button when not) */
    canModify: (q: SavedItem) => canModify(q, ctx.user),
    setSavedScope(v: "user" | "tenant") { set({ savedScope: v }); },
    setNotice(n: string) { set({ notice: n }); },
    /** What the agent and tests see: small, no raw rows beyond a few. */
    summary() {
      const f = s.out?.frames[0];
      return { datasourceId: s.dsId, datasourceName: ds()?.name, language: s.lang, mode: s.mode, text: s.text, compiled: s.compiled.text, range: s.range, rangeLinked: s.linked, widened: s.widened ? { from: s.widened.from } : undefined,
        status: s.status, error: s.error || undefined, view: s.view,
        rows: s.out ? s.out.frames.map((x) => ({ name: x.name, shape: (x.meta as { shape?: string } | undefined)?.shape ?? "table", rows: x.values[0]?.length ?? 0, fields: x.fields.map((y) => y.name) })) : null,
        coverage: api.coverage(), order: s.order,
        histogram: s.hist ? { buckets: s.hist.buckets.length, total: s.hist.buckets.reduce((a, b) => a + b.count, 0), source: s.hist.source } : null,
        diagnostics: s.analysis ? { valid: s.analysis.valid, errors: s.analysis.diagnostics.filter((d) => d.severity === "error").map((d) => d.message) } : null,
        expandedRows: s.expanded, firstRow: f ? Object.fromEntries(f.fields.map((x, i) => [x.name, f.values[i]?.[0] ?? null])) : null };
    },
    /** The row actions other extensions contribute, oldest first. */
    rowActions: (): RowAction[] => [...actions.values()],
    dispose() { offActions?.dispose(); clearTimeout(analyzeTimer); clearTimeout(prefsTimer); offTime?.dispose(); runAbort?.abort(); subs.clear(); },
  };
  // Journey telemetry (X33.2e, docs/TRACE.md): running a search and choosing a range. The query text is never recorded, only that one was run (its length for typed text).
  registerFields(ctx, { "/explorer": RANGE_FIELDS });
  const rows = () => (s.out?.frames ?? []).reduce((n, f) => n + (f.values[0]?.length ?? 0), 0);
  api.run = track(ctx, { kind: "submit", target: "run-query", expect: { kind: "count", target: "explorer-rows", value: "some" } }, api.run,
    () => (s.status === "error" ? { error: "query.failed" } : { observed: { kind: "count", target: "explorer-rows", value: bucket(rows()) === "none" ? "none" : "some" } }));
  api.setRange = track(ctx, { kind: "select", target: "time-range", enumValue: relRange }, api.setRange);
  return api;
}
export type Explorer = ReturnType<typeof createExplorer>;
