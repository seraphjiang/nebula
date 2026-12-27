// The Explorer's state and behaviour, separate from its view: the page, the commands (agent actions) and the tests all drive this.
// It lives as long as the extension is active, so leaving the page and coming back keeps the query and the result.
import type { ExtensionContext, Frame } from "@nebula/sdk";
import { markPivot } from "../../../_shared/src/links";
import {
  DEFAULT_RANGE, densify, intervalMs, traceLink, DEFAULT_TIME_FIELD, LANGS, SAVED_PREFIX, addFilter, bucketRows, bucketsFromStats, errMessage, fromParams, histogramQuery, intervalFor, newId, resolve, timeFieldOf, toParams,
  canModify, metricsLink, startersFor, type Bucket, type Range, type Saved, type SavedItem,
} from "./logic";

export interface Ds { id: string; name: string; type: string; default?: boolean; queryLanguages?: string[] }
export interface Diag { severity: "error" | "warning"; message: string; offset: number; line: number; column: number; length?: number }
export interface Completion { label: string; kind: string; detail?: string; insert?: string }
export interface Analysis { valid: boolean; diagnostics: Diag[]; completions: Completion[]; summary?: string }
export interface Hist { buckets: Bucket[]; from: number; to: number; interval: string; source: "query" | "rows" }
export interface Outcome { frames: Frame[]; warnings: string[]; ms: number; language: string; datasource: string; executed?: string }
export interface State {
  loading: boolean; ready: boolean; setupError: string;
  datasources: Ds[]; languages: { id: string; label: string; datasourceTypes: string[] }[];
  dsId: string; lang: string; text: string; range: Range; timeField: string; maxRows: number;
  status: "idle" | "running" | "ok" | "error"; error: string; errorHint: string; out: Outcome | null; hist: Hist | null; histNote: string;
  analysis: Analysis | null; saved: SavedItem[]; notice: string; expanded: number[]; savedScope: "user" | "tenant";
}

type Json = Record<string, unknown>;
const initial: State = {
  loading: true, ready: false, setupError: "", datasources: [], languages: [], dsId: "", lang: "ppl", text: "", range: DEFAULT_RANGE, timeField: DEFAULT_TIME_FIELD, maxRows: 500,
  status: "idle", error: "", errorHint: "", out: null, hist: null, histNote: "", analysis: null, saved: [], notice: "", expanded: [], savedScope: "user",
};

export function createExplorer(ctx: ExtensionContext, opts: { analyzeDelayMs?: number; autoRun?: boolean } = {}) {
  let s: State = { ...initial };
  const subs = new Set<() => void>();
  const set = (p: Partial<State>) => { s = { ...s, ...p }; for (const f of [...subs]) f(); };
  let runAbort: AbortController | null = null, analyzeTimer: ReturnType<typeof setTimeout> | undefined, analyzeSeq = 0;

  const call = async <T,>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
    const r = await ctx.api.fetch(path, { method, signal, headers: body === undefined ? {} : { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() }, body: body === undefined ? undefined : JSON.stringify(body) });
    let j: Json | undefined;
    try { j = (await r.json()) as Json; } catch { /* not json */ }
    if (!r.ok) throw Object.assign(new Error(String(j?.message ?? `request failed (${r.status})`)), { code: String(j?.code ?? "http_" + r.status), hint: j?.hint as string | undefined });
    return j as T;
  };

  const ds = () => s.datasources.find((d) => d.id === s.dsId);
  /** Languages the selected datasource accepts, in the order PPL, SQL. */
  const langsOf = (d: Ds | undefined) => {
    if (!d) return [];
    const have = new Set(d.queryLanguages ?? []);
    return LANGS.filter((l) => have.has(l) && s.languages.some((x) => x.id === l && x.datasourceTypes.includes(d.type)));
  };
  /** A query that runs as-is against the example data (and a harmless one elsewhere), so a fresh Explorer is never empty. */
  const exampleFor = (lang: string, type = ds()?.type ?? "") =>
    lang === "sql"
      ? (/clickhouse/i.test(type) ? "SELECT * FROM otel.otel_logs LIMIT 100" : /opensearch|elastic/i.test(type) ? "SELECT * FROM otel-logs-demo LIMIT 100" : "SELECT 1 AS ok")
      : "source=otel-logs-demo | head 100";

  const api = {
    get: () => s,
    subscribe(f: () => void) { subs.add(f); return () => void subs.delete(f); },
    ds, langsOf, exampleFor,
    /** One-click starter queries for the selected datasource and language. */
    starters: () => startersFor(s.lang, exampleFor(s.lang)),
    async runText(text: string) { api.setText(text); await api.run(); },

    async init(params?: URLSearchParams) {
      try {
        const [list, langs] = await Promise.all([ctx.data.listDatasources(), call<{ items: State["languages"] }>("GET", "/v1/query-languages")]);
        const usable = (list as Ds[]).filter((d) => LANGS.some((l) => (d.queryLanguages ?? []).includes(l)));
        set({ datasources: usable, languages: langs.items, ready: true, loading: false, setupError: "" });
        const want = params ? fromParams(params) : {};
        const first = usable.find((d) => d.id === (want.datasourceId ?? s.dsId)) ?? usable.find((d) => d.default) ?? usable[0];
        if (first && first.id !== s.dsId) await api.setDatasource(first.id);
        if (want.language && langsOf(ds()).includes(want.language as never)) set({ lang: want.language });
        if (want.text) set({ text: want.text });
        if (want.range) set({ range: want.range });
        if (want.timeField) set({ timeField: want.timeField });
        void api.loadSaved();
        if (want.text) { api.analyzeSoon(0); }
        else if (opts.autoRun && s.dsId && !s.out && s.status === "idle") void api.run();
      } catch (e) { set({ loading: false, ready: false, setupError: errMessage(e) }); }
    },

    async setDatasource(id: string, o: { keepText?: boolean } = {}) {
      const d = s.datasources.find((x) => x.id === id);
      if (!d) throw new Error(`unknown datasource ${id}`);
      const langs = langsOf(d);
      const lang = langs.includes(s.lang as never) ? s.lang : langs[0] ?? "ppl";
      set({ dsId: id, lang, text: o.keepText && s.text ? s.text : exampleFor(lang, d.type), out: null, hist: null, status: "idle", error: "", errorHint: "", analysis: null, expanded: [], notice: "" });
    },
    setLanguage(lang: string) {
      if (!langsOf(ds()).includes(lang as never)) throw new Error(`${lang} is not available for this datasource`);
      set({ lang, analysis: null }); api.analyzeSoon();
    },
    setText(text: string) { set({ text }); api.analyzeSoon(); },
    setRange(r: Range) { if (!resolve(r)) throw new Error("invalid time range: use now-15m style times or RFC 3339, from before to"); set({ range: r }); },
    setTimeField(f: string) { set({ timeField: f.trim() || DEFAULT_TIME_FIELD }); },
    setMaxRows(n: number) { set({ maxRows: Math.max(1, Math.min(10000, Math.floor(n) || 500)) }); },
    toggleRow(i: number) { set({ expanded: s.expanded.includes(i) ? s.expanded.filter((x) => x !== i) : [...s.expanded, i] }); },

    analyzeSoon(delay = opts.analyzeDelayMs ?? 250) {
      clearTimeout(analyzeTimer);
      if (!s.text.trim()) { set({ analysis: null }); return; }
      const my = ++analyzeSeq;
      analyzeTimer = setTimeout(async () => {
        try {
          const r = await call<{ valid: boolean; diagnostics: { severity: "error" | "warning"; message: string; pos: { offset: number; line: number; column: number }; length?: number }[]; completions: Completion[]; explanation?: { summary?: string } }>(
            "POST", "/v1/query/analyze", { language: s.lang, text: s.text, cursor: s.text.length });
          if (my !== analyzeSeq) return;
          set({ analysis: { valid: r.valid, diagnostics: r.diagnostics.map((d) => ({ severity: d.severity, message: d.message, ...d.pos, length: d.length })), completions: r.completions.slice(0, 30), summary: r.explanation?.summary } });
        } catch { if (my === analyzeSeq) set({ analysis: null }); } // diagnostics are a help, never a blocker
      }, delay);
    },

    async run() {
      const d = ds();
      if (!d) { set({ status: "error", error: "Pick a datasource first.", errorHint: "" }); return; }
      if (!s.text.trim()) set({ text: exampleFor(s.lang) });
      const res = resolve(s.range);
      if (!res) { set({ status: "error", error: "The time range is not valid.", errorHint: "" }); return; }
      runAbort?.abort();
      const ac = (runAbort = new AbortController());
      const lang = s.lang, text = s.text, tf = s.timeField, t0 = performance.now();
      set({ status: "running", error: "", errorHint: "", notice: "", expanded: [] });
      const body = (q: string, extra: Json = {}) => ({ datasource: d.id, language: lang, text: q, timeRange: s.range, maxRows: s.maxRows, ...(lang === "ppl" ? { timeField: tf } : {}), ...extra });
      const interval = intervalFor(res.to - res.from);
      const hq = histogramQuery(lang, text, tf, interval);
      try {
        const main = call<{ frames: Frame[]; warnings?: string[]; language: string; datasource: string; text: string }>("POST", "/v1/query", body(text), ac.signal);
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
        set({ status: "ok", out: { frames, warnings: r.warnings ?? [], ms: Math.round(performance.now() - t0), language: lang, datasource: d.id, executed: first?.meta?.executedQuery }, hist, histNote });
      } catch (e) {
        if (ac.signal.aborted) return;
        set({ status: "error", error: e instanceof Error ? e.message : String(e), errorHint: (e as { hint?: string }).hint ?? "", out: null, hist: null });
      }
    },

    /** Narrow the search to rows where field = value. PPL only; SQL is edited by hand. Returns the new text or null. */
    addFilter(field: string, value: string, negate = false): string | null {
      const t = addFilter(s.lang, s.text, field, value, negate);
      if (t === null) { set({ notice: "Filters from the sidebar need a PPL search. Edit the SQL by hand." }); return null; }
      set({ text: t, notice: "" }); api.analyzeSoon();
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
      const q: Saved = { id: prev?.id ?? newId(nm), createdBy: prev?.createdBy ?? ctx.user.id, name: nm, datasourceId: s.dsId, language: s.lang, text: s.text, range: s.range, timeField: s.timeField, updatedAt: new Date().toISOString() };
      await ctx.storage.set(scope, SAVED_PREFIX + q.id, q);
      await api.loadSaved();
      set({ notice: `Saved "${nm}"${scope === "tenant" ? " for everyone in the workspace" : ""}.` });
      return q;
    },
    async openSaved(id: string) {
      const q = s.saved.find((x) => x.id === id);
      if (!q) throw new Error(`no saved query ${id}`);
      if (s.datasources.some((d) => d.id === q.datasourceId) && q.datasourceId !== s.dsId) await api.setDatasource(q.datasourceId);
      set({ lang: q.language, text: q.text, range: q.range, timeField: q.timeField ?? DEFAULT_TIME_FIELD, notice: `Loaded "${q.name}".`, out: null, hist: null, status: "idle" });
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
      return "/explorer?" + toParams({ datasourceId: s.dsId, language: s.lang, text: s.text, range: s.range, timeField: s.timeField });
    },
    /** Open the trace of a log line (the Trace extension, M8.8, owns the page). */
    openTrace(id: string) { ctx.ui.navigate(traceLink(id, s.dsId)); },
    /** The Metrics page with the request rate of a service over this range. */
    openMetrics(service: string) { const link = metricsLink(service, s.range); markPivot(link); ctx.ui.navigate(link); },
    /** May the current user replace or delete this saved query? (the view hides the button when not) */
    canModify: (q: SavedItem) => canModify(q, ctx.user),
    setSavedScope(v: "user" | "tenant") { set({ savedScope: v }); },
    setNotice(n: string) { set({ notice: n }); },
    /** What the agent and tests see: small, no raw rows beyond a few. */
    summary() {
      const f = s.out?.frames[0];
      return { datasourceId: s.dsId, datasourceName: ds()?.name, language: s.lang, text: s.text, range: s.range, status: s.status, error: s.error || undefined,
        rows: s.out ? s.out.frames.map((x) => ({ name: x.name, shape: (x.meta as { shape?: string } | undefined)?.shape ?? "table", rows: x.values[0]?.length ?? 0, fields: x.fields.map((y) => y.name) })) : null,
        histogram: s.hist ? { buckets: s.hist.buckets.length, total: s.hist.buckets.reduce((a, b) => a + b.count, 0), source: s.hist.source } : null,
        diagnostics: s.analysis ? { valid: s.analysis.valid, errors: s.analysis.diagnostics.filter((d) => d.severity === "error").map((d) => d.message) } : null,
        expandedRows: s.expanded, firstRow: f ? Object.fromEntries(f.fields.map((x, i) => [x.name, f.values[i]?.[0] ?? null])) : null };
    },
    dispose() { clearTimeout(analyzeTimer); runAbort?.abort(); subs.clear(); },
  };
  return api;
}
export type Explorer = ReturnType<typeof createExplorer>;
