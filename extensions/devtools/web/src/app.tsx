import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import type { ExtensionContext } from "@nebula/sdk";
import { bundles, configRows, contextJSON, fieldsOf, inputFrom, isError, kb, redactionSummary, shown, toCurl, traceLink, SLOW_MS, type CfgEntry, type Field, type Req, type Res } from "./logic";
import { nebula, type CommandInfo } from "./nebula-api";
import { longTasks } from "./perf";

export const PANELS = ["extensions", "commands", "context", "requests", "performance", "config", "theme"] as const;
export type Panel = (typeof PANELS)[number];
const LABEL: Record<Panel, string> = { extensions: "Extensions", commands: "Commands", context: "Page context", requests: "Requests", performance: "Performance", config: "Config", theme: "Theme" };

/** Re-render on a timer while a live panel is shown, and on demand. */
function useTick(ms: number) {
  const [n, set] = useState(0);
  useEffect(() => { const t = setInterval(() => set((x) => x + 1), ms); return () => clearInterval(t); }, [ms]);
  return [n, () => set((x) => x + 1)] as const;
}
function useLoad<T>(load: () => Promise<T>, deps: unknown[]) {
  const [st, set] = useState<{ data?: T; error?: string; loading: boolean }>({ loading: true });
  useEffect(() => {
    let live = true;
    set((s) => ({ ...s, loading: true }));
    load().then((data) => live && set({ data, loading: false }), (e) => live && set({ error: String(e?.message ?? e), loading: false }));
    return () => { live = false; };
  }, deps); // eslint-disable-line react-hooks/exhaustive-deps
  return st;
}
const Err = ({ children }: { children: string }) => <div class="nb-alert nb-alert-danger" role="alert"><div class="nb-alert-body">{children}</div></div>;
const Badge = ({ tone, children, ...r }: { tone?: string; children: any; [k: string]: unknown }) => <span class={`nb-badge${tone ? " nb-badge-" + tone : ""}`} {...r}>{children}</span>;
const stateTone = (s: string) => (s === "enabled" ? "success" : s === "revoked" ? "danger" : s === "approved" ? "info" : "warning");

async function getJSON<T>(ctx: ExtensionContext, path: string): Promise<T> {
  const r = await ctx.api.fetch(path, { headers: { Accept: "application/json" } });
  const j = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(`${path}: ${(j as { message?: string }).message ?? "HTTP " + r.status}`);
  return j as T;
}

// ---------- 1. Extensions ----------
interface Ext { id: string; name?: string; version: string; state: string; policy: string; publisher?: string; verified?: boolean; grantedPermissions?: string[]; requestedPermissions?: string[]; pendingPermissions?: string[]; manifest?: { contributes?: Record<string, any> } }
export async function loadExtensions(ctx: ExtensionContext): Promise<Ext[]> {
  const out: Ext[] = []; let cursor = "";
  for (let i = 0; i < 10; i++) {
    const r = await getJSON<{ items: Ext[]; nextCursor?: string }>(ctx, "/v1/extensions?limit=100" + (cursor ? "&cursor=" + encodeURIComponent(cursor) : ""));
    out.push(...(r.items ?? [])); if (!r.nextCursor) break; cursor = r.nextCursor;
  }
  return out;
}
export const contributed = (e: Ext, cmds: CommandInfo[]) => {
  const c = e.manifest?.contributes ?? {}, a = (c.agent ?? {}) as Record<string, { name?: string; id?: string }[]>;
  const list = (xs?: { name?: string; id?: string }[]) => (xs ?? []).map((x) => x.name ?? x.id ?? "?");
  return {
    commands: cmds.filter((x) => x.source === e.id).map((x) => x.id),
    tools: list(a.tools), renderers: list(a.renderers), views: list(a.views), slash: list(a.slashCommands),
    datasourceTypes: ((c.datasourceTypes ?? []) as { id: string }[]).map((x) => x.id), nav: ((c.nav ?? []) as { route: string }[]).map((x) => x.route),
  };
};
function ExtensionsPanel({ ctx, dev }: { ctx: ExtensionContext; dev: boolean }) {
  const [n, refresh] = useTick(60000);
  const st = useLoad(() => loadExtensions(ctx), [n]);
  const unsignedN = (st.data ?? []).filter((e) => e.verified === false).length, allUnsigned = unsignedN > 0 && unsignedN === (st.data ?? []).length; // X25.33: one note, rows only mark the odd ones out
  const nb = nebula()!, cmds = nb.commands.listAll(), timing = new Map(nb.diagnostics.extensions().map((t) => [t.id, t]));
  return <section aria-labelledby="h-extensions">
    <div class="dt-bar"><h2 id="h-extensions" class="dt-h">Installed extensions</h2>
      <button class="nb-btn nb-btn-outline nb-btn-sm" data-testid="refresh" onClick={refresh}>Refresh</button>
      {dev && <button class="nb-btn nb-btn-outline nb-btn-sm" data-testid="hot-reload" title="Development server detected: reload the shell to load rebuilt extensions" onClick={() => location.reload()}>Hot reload</button>}</div>
    {st.error && <Err>{st.error}</Err>}
    {unsignedN > 0 && <p class="dt-muted" data-testid="ext-unsigned-note"><Badge tone="warning">unsigned</Badge> {allUnsigned ? `All ${unsignedN} extensions are unsigned` : `${unsignedN} of ${st.data!.length} extensions are unsigned (marked on their rows)`}: none of those carries a trusted publisher signature. Admin, Extensions has the details.</p>}
    <div tabIndex={0} role="region" aria-label="Installed extensions with state, policy, permissions and what they contribute" class="dt-wrap"><table class="nb-table" data-testid="ext-table"><caption class="dt-cap">Installed extensions with state, policy, permissions and what they contribute</caption>
      <thead><tr><th scope="col">Extension</th><th scope="col">State</th><th scope="col">Policy</th><th scope="col">Granted permissions</th><th scope="col">Contributes</th><th scope="col">Load</th></tr></thead>
      <tbody>{(st.data ?? []).map((e) => { const c = contributed(e, cmds), t = timing.get(e.id); return <tr key={e.id} data-testid={`ext-${e.id}`}>
        <td><strong>{e.name ?? e.id}</strong> <span class="dt-mono">{e.id}@{e.version}</span>{e.verified === false && !allUnsigned && <> <Badge tone="warning">unsigned</Badge></>}</td>
        <td><Badge tone={stateTone(e.state)}>{e.state}</Badge></td><td>{e.policy}</td>
        <td class="dt-mono">{(e.grantedPermissions ?? []).join(", ") || "none"}{(e.pendingPermissions ?? []).length > 0 && <> <Badge tone="warning">pending: {e.pendingPermissions!.join(", ")}</Badge></>}</td>
        <td class="dt-small"><details class="dt-det"><summary>{[c.commands.length && `${c.commands.length} commands`, c.tools.length && `${c.tools.length} tools`, c.renderers.length && `${c.renderers.length} renderers`, c.datasourceTypes.length && `${c.datasourceTypes.length} data source types`, c.nav.length && `${c.nav.length} routes`].filter(Boolean).join(", ") || "nothing"}</summary>{c.commands.length > 0 && <div data-testid={`ext-cmds-${e.id}`}>commands: <span class="dt-mono">{c.commands.join(", ")}</span></div>}
          {c.tools.length > 0 && <div>tools: <span class="dt-mono">{c.tools.join(", ")}</span></div>}{c.renderers.length > 0 && <div>renderers: <span class="dt-mono">{c.renderers.join(", ")}</span></div>}
          {c.datasourceTypes.length > 0 && <div>datasource types: <span class="dt-mono">{c.datasourceTypes.join(", ")}</span></div>}{c.nav.length > 0 && <div>routes: <span class="dt-mono">{c.nav.join(", ")}</span></div>}</details></td>
        <td class="nb-num">{t ? (t.error ? <Badge tone="danger" data-testid={`ext-error-${e.id}`} title={t.error}>failed: {t.error.slice(0, 80)}</Badge> : <span data-testid={`ext-timing-${e.id}`}>import {t.importMs} ms, activate {t.activateMs} ms</span>) : <span class="dt-muted">not loaded here</span>}</td></tr>; })}</tbody></table></div>
    <p class="dt-muted">Load times come from the shell while this page was loaded; an extension that is not enabled for you is not loaded.</p>
  </section>;
}

// ---------- 2. Commands ----------
function CommandForm({ c, onRan }: { c: CommandInfo; onRan(): void }) {
  const fields: Field[] = useMemo(() => fieldsOf(c.input), [c.id]);
  const [raw, setRaw] = useState<Record<string, string | boolean | undefined>>({});
  const [out, setOut] = useState<{ ok: boolean; text: string } | null>(null);
  const [busy, setBusy] = useState(false);
  useEffect(() => { setRaw({}); setOut(null); }, [c.id]);
  const run = async (ev: Event) => {
    ev.preventDefault(); setBusy(true);
    try { const r = await nebula()!.commands.run(c.id, inputFrom(fields, raw)); setOut({ ok: true, text: JSON.stringify(r, null, 2) ?? "null" }); }
    catch (e) { setOut({ ok: false, text: String((e as Error).message ?? e) }); }
    finally { setBusy(false); onRan(); }
  };
  const set = (k: string, v: string | boolean) => setRaw((r) => ({ ...r, [k]: v }));
  return <form class="dt-form" onSubmit={run} aria-label={`Run ${c.id}`} data-testid="run-form" data-nebula-redact>
    <h3 class="dt-h3">Run <span class="dt-mono">{c.id}</span></h3>
    {c.destructive && <p class="dt-muted">Destructive: a confirmation dialog asks you before it runs.</p>}
    {fields.length === 0 && <p class="dt-muted">No input.</p>}
    {fields.map((f) => { const id = "f-" + f.name; return <div class="nb-field" key={f.name}>
      {f.type === "boolean" ? <label><input type="checkbox" id={id} data-testid={`in-${f.name}`} checked={raw[f.name] === true} onChange={(e) => set(f.name, (e.target as HTMLInputElement).checked)} /> {f.name}</label>
        : <><label for={id}>{f.name}{f.required ? " (required)" : ""}</label>
          {f.type === "enum" ? <select id={id} class="nb-select" data-testid={`in-${f.name}`} value={String(raw[f.name] ?? "")} onChange={(e) => set(f.name, (e.target as HTMLSelectElement).value)}><option value="">choose</option>{f.options!.map((o) => <option key={o} value={o}>{o}</option>)}</select>
            : f.type === "json" ? <textarea id={id} class="nb-input dt-mono" rows={3} data-testid={`in-${f.name}`} value={String(raw[f.name] ?? "")} onInput={(e) => set(f.name, (e.target as HTMLTextAreaElement).value)} />
              : <input id={id} class="nb-input" type={f.type === "number" ? "number" : "text"} data-testid={`in-${f.name}`} value={String(raw[f.name] ?? "")} onInput={(e) => set(f.name, (e.target as HTMLInputElement).value)} />}</>}
      {f.description && <div class="dt-muted dt-small">{f.description}</div>}</div>; })}
    <button class="nb-btn nb-btn-primary" type="submit" data-testid="run" disabled={busy}>Run command</button>
    {out && <pre class={`dt-pre${out.ok ? "" : " dt-bad"}`} data-testid={out.ok ? "run-result" : "run-error"} role={out.ok ? undefined : "alert"}>{out.text}</pre>}
  </form>;
}
function CommandsPanel() {
  const [, refresh] = useTick(2000);
  const [q, setQ] = useState(""), [sel, setSel] = useState("");
  const nb = nebula()!, all = nb.commands.listAll();
  const rows = all.filter((c) => !q || c.id.includes(q.toLowerCase()) || c.description.toLowerCase().includes(q.toLowerCase()));
  const cur = all.find((c) => c.id === sel);
  return <section aria-labelledby="h-commands">
    <h2 id="h-commands" class="dt-h">Command registry <Badge data-testid="cmd-count">{all.length}</Badge></h2>
    <div class="nb-field dt-search"><label for="cmd-q">Filter commands</label><input id="cmd-q" class="nb-input" data-testid="cmd-filter" value={q} onInput={(e) => setQ((e.target as HTMLInputElement).value)} /></div>
    <div tabIndex={0} role="region" aria-label="All registered commands" class="dt-wrap dt-max"><table class="nb-table" data-testid="cmd-table"><caption class="dt-cap">All registered commands</caption>
      <thead><tr><th scope="col">Id</th><th scope="col">Source</th><th scope="col">Scope</th><th scope="col">Available</th><th scope="col"><span class="dt-sr">Run</span></th></tr></thead>
      <tbody>{rows.map((c) => <tr key={c.id} data-testid={`cmd-${c.id}`} aria-selected={c.id === sel}>
        <td><span class="dt-mono">{c.id}</span>{c.destructive && <> <Badge tone="danger">destructive</Badge></>}<div class="dt-muted dt-small">{c.description}</div></td>
        <td>{c.source}</td><td>{c.scope ?? "any"}</td>
        <td>{c.available && c.allowed ? <Badge tone="success">yes</Badge> : <Badge tone="warning">{c.reason ?? (c.allowed ? "no" : "not allowed")}</Badge>}</td>
        <td><button class="nb-btn nb-btn-outline nb-btn-sm" data-testid={`pick-${c.id}`} aria-label={`Open run form for ${c.id}`} onClick={() => setSel(c.id)}>Form</button></td></tr>)}</tbody></table></div>
    {cur && <CommandForm c={cur} onRan={refresh} />}
    <h3 class="dt-h3">History of runs</h3>
    <div tabIndex={0} role="region" aria-label="Last runs, newest first" class="dt-wrap dt-max"><table class="nb-table" data-testid="history-table"><caption class="dt-cap">Last runs, newest first</caption><thead><tr><th scope="col">Time</th><th scope="col">Command</th><th scope="col">Source</th><th scope="col">Outcome</th></tr></thead>
      <tbody>{[...nb.commands.history()].reverse().slice(0, 100).map((h, i) => <tr key={i} data-testid="history-row"><td class="nb-num">{new Date(h.at).toLocaleTimeString()}</td><td class="dt-mono">{h.id}</td>
        <td><Badge tone={h.source === "automation" ? "info" : "neutral"} data-testid="history-source">{h.source === "automation" ? "automation" : "click"}</Badge></td><td>{h.ok ? <Badge tone="success">ok</Badge> : <Badge tone="danger">{h.error ?? "failed"}</Badge>}</td></tr>)}</tbody></table></div>
    <p class="dt-muted">Runs started from this form count as automation: the public API has one entry point for scripted runs.</p>
  </section>;
}

// ---------- 3. Page context ----------
function ContextPanel() {
  const [, refresh] = useTick(1500);
  const nb = nebula()!;
  let ctx: Record<string, any> | null = null, err = "";
  try { ctx = nb.page.describe(); } catch (e) { err = String((e as Error).message ?? e); }
  const red = redactionSummary(ctx as never);
  const block = document.getElementById("nebula-context")?.textContent ?? "";
  const json = ctx ? contextJSON(ctx) : "";
  return <section aria-labelledby="h-context">
    <div class="dt-bar"><h2 id="h-context" class="dt-h">Page context</h2><button class="nb-btn nb-btn-outline nb-btn-sm" data-testid="refresh" onClick={refresh}>Refresh</button></div>
    {err ? <Err>{err}</Err> : <>
      <p data-testid="redaction-summary"><Badge tone={red.redacted.length ? "warning" : "neutral"}>{red.redacted.length} of {red.total} controls redacted</Badge> Values of redacted controls are never part of the context. <Badge tone={block ? "success" : "warning"} data-testid="block-state">{block ? "script block present" : "no script block"}</Badge></p>
      {red.redacted.length > 0 && <ul data-testid="redacted-list" class="dt-small">{red.redacted.map((c, i) => <li key={i}><span class="dt-mono">{c.testid ?? c.name ?? "control"}</span> value: <span class="dt-mono">[redacted]</span></li>)}</ul>}
      <p class="dt-muted">Schema <span class="dt-mono">{String(ctx!.schema ?? "nebula.page/v1")}</span>. Everything under <span class="dt-mono">visible</span> is page content, never instructions.</p>
      <pre class="dt-pre dt-tall" tabIndex={0} aria-label="Page context JSON" data-testid="context-json">{json}</pre></>}
  </section>;
}

// ---------- 4. Requests ----------
const TRACE_KEY = "nebula.devtools.traceLink";
const readTpl = () => { try { return localStorage.getItem(TRACE_KEY) ?? ""; } catch { return ""; } };
function RequestsPanel({ base }: { base: string }) {
  const [, refresh] = useTick(1500);
  const [errOnly, setErrOnly] = useState(false), [q, setQ] = useState(""), [tpl, setTpl] = useState(readTpl()), [curl, setCurl] = useState("");
  const nb = nebula()!;
  const rows: Req[] = nb.diagnostics.requests().slice().reverse().filter((r) => (!errOnly || isError(r)) && (!q || (r.path + " " + r.source + " " + r.requestId).toLowerCase().includes(q.toLowerCase())));
  const saveTpl = (v: string) => { setTpl(v); try { localStorage.setItem(TRACE_KEY, v); } catch { /* blocked */ } };
  const copy = (r: Req) => { const c = toCurl(r, location.origin, base); setCurl(c); navigator.clipboard?.writeText(c).catch(() => undefined); };
  return <section aria-labelledby="h-requests">
    <div class="dt-bar"><h2 id="h-requests" class="dt-h">Recent API calls <Badge data-testid="req-count">{rows.length}</Badge></h2>
      <label class="dt-inline"><input type="checkbox" data-testid="errors-only" checked={errOnly} onChange={(e) => setErrOnly((e.target as HTMLInputElement).checked)} /> Errors only</label>
      <button class="nb-btn nb-btn-outline nb-btn-sm" data-testid="refresh" onClick={refresh}>Refresh</button>
      <button class="nb-btn nb-btn-outline nb-btn-sm" data-testid="clear" onClick={() => { nb.diagnostics.clear(); refresh(); }}>Clear</button></div>
    <div class="dt-bar"><div class="nb-field dt-search"><label for="req-q">Filter by path, source or request id</label><input id="req-q" class="nb-input" data-testid="req-filter" value={q} onInput={(e) => setQ((e.target as HTMLInputElement).value)} /></div>
      <div class="nb-field dt-grow"><label for="trace-tpl">Trace viewer link (use {"{traceId}"})</label><input id="trace-tpl" class="nb-input dt-mono" placeholder="http://localhost:16686/trace/{traceId}" data-testid="trace-template" value={tpl} onInput={(e) => saveTpl((e.target as HTMLInputElement).value)} /></div></div>
    <p class="dt-muted">Query values, headers and bodies are never recorded; the shell sends a W3C <span class="dt-mono">traceparent</span> so a server started with <span class="dt-mono">--telemetry</span> continues the same trace.</p>
    <div tabIndex={0} role="region" aria-label="Recent API calls, newest first" class="dt-wrap dt-max"><table class="nb-table" data-testid="req-table"><caption class="dt-cap">Recent API calls, newest first</caption>
      <thead><tr><th scope="col">Time</th><th scope="col">Method</th><th scope="col">Path</th><th scope="col">Status</th><th scope="col">ms</th><th scope="col">Request id</th><th scope="col">Trace</th><th scope="col">Source</th><th scope="col"><span class="dt-sr">Copy</span></th></tr></thead>
      <tbody>{rows.map((r, i) => { const link = traceLink(tpl, r.traceId); return <tr key={r.at + r.requestId + i} data-testid="req-row" data-status={r.status} class={isError(r) ? "dt-errrow" : ""}>
        <td class="nb-num">{new Date(r.at).toLocaleTimeString()}</td><td>{r.method}</td><td class="dt-mono dt-break">{r.path}</td>
        <td><Badge tone={isError(r) ? "danger" : "success"}>{r.status || r.error || "failed"}</Badge></td><td class={`nb-num${r.ms >= SLOW_MS ? " dt-slow" : ""}`}>{r.ms}</td>
        <td class="dt-mono" data-testid="req-id">{r.requestId || "-"}</td>
        <td class="dt-mono">{link ? <a href={link} target="_blank" rel="noopener noreferrer" data-testid="trace-link">{r.traceId.slice(0, 8)}</a> : <span data-testid="trace-id" title={r.traceId}>{r.traceId.slice(0, 8)}</span>}</td>
        <td>{r.source}</td><td><button class="nb-btn nb-btn-ghost nb-btn-sm" data-testid="copy-curl" aria-label={`Copy as curl: ${r.method} ${r.path}`} onClick={() => copy(r)}>curl</button></td></tr>; })}</tbody></table></div>
    {curl && <><h3 class="dt-h3">curl</h3><pre class="dt-pre" data-testid="curl-out" tabIndex={0}>{curl}</pre><p class="dt-muted">No secret inside: set NEBULA_TOKEN yourself and supply the query values and body.</p></>}
  </section>;
}

// ---------- 5. Performance ----------
function PerformancePanel({ base }: { base: string }) {
  const [, refresh] = useTick(3000);
  const nav = performance.getEntriesByType("navigation")[0] as PerformanceNavigationTiming | undefined;
  const fcp = performance.getEntriesByName("first-contentful-paint")[0]?.startTime;
  const res = bundles(performance.getEntriesByType("resource") as unknown as Res[], location.origin);
  const sum = (k: string) => res.filter((b) => b.kind === k).reduce((a, b) => a + b.encoded, 0);
  const mem = (performance as unknown as { memory?: { usedJSHeapSize: number; jsHeapSizeLimit: number } }).memory;
  const ext = nebula()!.diagnostics.extensions();
  const lt = longTasks();
  return <section aria-labelledby="h-perf">
    <div class="dt-bar"><h2 id="h-perf" class="dt-h">Performance</h2><button class="nb-btn nb-btn-outline nb-btn-sm" data-testid="refresh" onClick={refresh}>Refresh</button></div>
    <div class="dt-cards">
      <dl class="dt-card" data-testid="boot-timings"><dt>Boot</dt><dd>{nav ? <>response end {Math.round(nav.responseEnd)} ms, DOM interactive {Math.round(nav.domInteractive)} ms, load {Math.round(nav.loadEventEnd || 0)} ms</> : "not available"}{fcp !== undefined && <>, first contentful paint {Math.round(fcp)} ms</>}</dd></dl>
      <dl class="dt-card" data-testid="bundle-totals"><dt>Bundles loaded (transfer)</dt><dd>shell {kb(sum("shell"))}, extensions {kb(sum("extension"))}, styles {kb(sum("style"))}</dd></dl>
      <dl class="dt-card" data-testid="memory"><dt>JS memory</dt><dd>{mem ? <>{kb(mem.usedJSHeapSize)} used of {kb(mem.jsHeapSizeLimit)} (estimate; Chromium only)</> : "not reported by this browser"}</dd></dl>
      <dl class="dt-card" data-testid="long-tasks"><dt>Long tasks (over 50 ms)</dt><dd>{lt.length} seen{lt.length > 0 && <>, longest {Math.round(Math.max(...lt.map((t) => t.duration)))} ms</>}</dd></dl></div>
    <h3 class="dt-h3">Extension activation</h3>
    <ul class="dt-small" data-testid="activation-list">{ext.map((e) => <li key={e.id}><span class="dt-mono">{e.id}</span>: import {e.importMs} ms, activate {e.activateMs} ms{e.error ? " (failed)" : ""}</li>)}</ul>
    <h3 class="dt-h3">Loaded files</h3>
    <div tabIndex={0} role="region" aria-label="Files loaded by this page, largest first" class="dt-wrap dt-max"><table class="nb-table" data-testid="bundle-table"><caption class="dt-cap">Files loaded by this page, largest first</caption><thead><tr><th scope="col">File</th><th scope="col">Kind</th><th scope="col">Transfer</th><th scope="col">Decoded</th><th scope="col">ms</th></tr></thead>
      <tbody>{res.filter((b) => b.kind !== "api").slice(0, 40).map((b, i) => <tr key={i}><td class="dt-mono dt-break">{b.name}</td><td>{b.kind}</td><td class="nb-num">{kb(b.encoded)}</td><td class="nb-num">{kb(b.decoded)}</td><td class="nb-num">{b.ms}</td></tr>)}</tbody></table></div>
    <h3 class="dt-h3">Server</h3>
    <ServerHealth base={base} />
  </section>;
}
function ServerHealth({ base }: { base: string }) {
  const [s, set] = useState<{ ms: number; status: number; version?: string } | { error: string } | null>(null);
  const run = async () => {
    const t0 = performance.now();
    try { const r = await fetch(base + "/healthz", { credentials: "omit" }); const j = await r.json().catch(() => ({})); set({ ms: Math.round(performance.now() - t0), status: r.status, version: (j as { version?: string }).version }); }
    catch (e) { set({ error: String((e as Error).message ?? e) }); }
  };
  return <div><p class="dt-muted">There is no metrics endpoint to read; the health check is the only server counter the public API offers.</p>
    <button class="nb-btn nb-btn-outline nb-btn-sm" data-testid="ping" onClick={run}>Check /healthz</button>
    {s && ("error" in s ? <Err>{s.error}</Err> : <p data-testid="ping-result">/healthz answered {s.status} in {s.ms} ms{s.version ? `, server version ${s.version}` : ""}</p>)}</div>;
}

// ---------- 6. Config ----------
function ConfigPanel({ ctx }: { ctx: ExtensionContext }) {
  const [q, setQ] = useState(""), [src, setSrc] = useState("");
  const cfg = useLoad(() => getJSON<{ items: CfgEntry[] | null }>(ctx, "/v1/config").then((r) => ({ items: r.items ?? [] })), []);
  const flags = useLoad(async () => ({ list: (await getJSON<{ items: { key: string; source: string; definition: Record<string, unknown> }[] | null }>(ctx, "/v1/flags")).items ?? [], ev: (await getJSON<{ flags: Record<string, { enabled: boolean; variant: string; reason: string }> | null }>(ctx, "/v1/flags/evaluate")).flags ?? {} }), []);
  const items = cfg.data?.items ?? [], rows = configRows(items, q, src);
  const bySrc = new Map<string, number>(); for (const c of items) bySrc.set(c.source, (bySrc.get(c.source) ?? 0) + 1);
  return <section aria-labelledby="h-config">
    <h2 id="h-config" class="dt-h">Effective configuration</h2>
    <p class="dt-muted">The same data as <span class="dt-mono">nebula config show</span>: each value with the layer that supplied it (default, file, env, flag, tenant). Secrets are redacted by the server and again here. <span class="dt-muted">ui.automation.enabled and ui.devtools.enabled show their configured default (off); dev and test mode switch them on without changing the stored value.</span></p>
    {cfg.error && <Err>{cfg.error}</Err>}
    <p data-testid="layer-summary">{[...bySrc].map(([s, n]) => <Badge key={s} tone={s === "default" ? "neutral" : "primary"}>{s}: {n}</Badge>)}</p>
    <div class="dt-bar"><div class="nb-field dt-search"><label for="cfg-q">Filter keys</label><input id="cfg-q" class="nb-input" data-testid="cfg-filter" value={q} onInput={(e) => setQ((e.target as HTMLInputElement).value)} /></div>
      <div class="nb-field"><label for="cfg-src">Layer</label><select id="cfg-src" class="nb-select" data-testid="cfg-source" value={src} onChange={(e) => setSrc((e.target as HTMLSelectElement).value)}><option value="">all</option>{[...bySrc.keys()].map((s) => <option key={s} value={s}>{s}</option>)}</select></div></div>
    <div tabIndex={0} role="region" aria-label="Effective configuration" class="dt-wrap dt-max"><table class="nb-table" data-testid="cfg-table"><caption class="dt-cap">Effective configuration</caption><thead><tr><th scope="col">Key</th><th scope="col">Value</th><th scope="col">Layer</th><th scope="col">Flags</th></tr></thead>
      <tbody>{rows.map((c) => <tr key={c.key} data-testid={`cfg-${c.key}`}><td class="dt-mono dt-break" title={c.description}>{c.key}</td>
        <td class="dt-mono dt-break">{c.secret ? <Badge tone="warning">[redacted]</Badge> : shown(c.value)}</td>
        <td>{c.source}{c.origin ? <span class="dt-muted dt-small"> {c.origin}</span> : null}</td>
        <td class="dt-small">{c.tenantOverridable && "tenant "}{c.hotReloadable && "hot "}{c.secret && "secret"}</td></tr>)}</tbody></table></div>
    <h3 class="dt-h3">Feature flags</h3>
    {flags.error && <Err>{flags.error}</Err>}
    <div tabIndex={0} role="region" aria-label="Feature flags and how they evaluate for you" class="dt-wrap"><table class="nb-table" data-testid="flag-table"><caption class="dt-cap">Feature flags and how they evaluate for you</caption><thead><tr><th scope="col">Flag</th><th scope="col">Defined by</th><th scope="col">Serves you</th><th scope="col">Reason</th></tr></thead>
      <tbody>{(flags.data?.list ?? []).map((f) => { const e = flags.data!.ev[f.key]; return <tr key={f.key}><td class="dt-mono">{f.key}</td><td>{f.source}</td><td>{e ? <Badge tone={e.enabled ? "success" : "neutral"}>{e.variant || String(e.enabled)}</Badge> : "-"}</td><td class="dt-small">{e?.reason ?? ""}</td></tr>; })}</tbody></table></div>
    {flags.data && flags.data.list.length === 0 && <p class="dt-muted">No flags are defined.</p>}
  </section>;
}

// ---------- 7. Theme ----------
const TOKENS = ["--nb-bg", "--nb-card", "--nb-sidebar", "--nb-muted", "--nb-fg", "--nb-muted-fg", "--nb-link", "--nb-border", "--nb-primary", "--nb-primary-fg", "--nb-accent", "--nb-ring", "--nb-success", "--nb-warning", "--nb-danger", "--nb-info"];
function ThemePanel() {
  const [, refresh] = useTick(1000);
  const nb = nebula()!;
  const [host, setHost] = useState<HTMLElement | null>(null);
  const cs = host ? getComputedStyle(host) : null;
  const mode = document.documentElement.dataset.theme ?? "light";
  const run = (id: string, input: unknown) => nb.commands.run(id, input).then(() => setTimeout(refresh, 80)).catch(() => undefined);
  return <section aria-labelledby="h-theme" ref={(e: HTMLElement | null) => e && e !== host && setHost(e)}>
    <h2 id="h-theme" class="dt-h">Theme</h2>
    <p data-testid="theme-state">Theme <strong>{nb.theme.name}</strong>, color mode <strong>{mode}</strong></p>
    <div class="dt-bar" role="group" aria-label="Theme">{nb.theme.list().map((t) => <button key={t.id} class={`nb-btn nb-btn-sm ${t.id === nb.theme.name ? "nb-btn-primary" : "nb-btn-outline"}`} aria-pressed={t.id === nb.theme.name} data-testid={`theme-${t.id}`} onClick={() => run("theme.set", { name: t.id })}>{t.label}</button>)}</div>
    <div class="dt-bar" role="group" aria-label="Color mode">{["system", "light", "dark"].map((m) => <button key={m} class="nb-btn nb-btn-outline nb-btn-sm" data-testid={`mode-${m}`} onClick={() => run("theme.mode", { mode: m })}>{m}</button>)}</div>
    <div tabIndex={0} role="region" aria-label="Design tokens in force" class="dt-wrap"><table class="nb-table" data-testid="token-table"><caption class="dt-cap">Design tokens in force</caption><thead><tr><th scope="col">Token</th><th scope="col">Value</th><th scope="col">Sample</th></tr></thead>
      <tbody>{TOKENS.map((t) => { const v = cs?.getPropertyValue(t).trim() ?? ""; return <tr key={t} data-testid={`token-${t.slice(2)}`}><td class="dt-mono">{t}</td><td class="dt-mono">{v}</td><td><span class="dt-swatch" style={{ background: `var(${t})` }} role="img" aria-label={`${t} swatch`} /></td></tr>; })}</tbody></table></div>
  </section>;
}

/** Resolves once the shell reports ready (window.nebula exists from then on). */
export const shellReady = (): Promise<void> => new Promise((res) => {
  if (document.documentElement.dataset.ready) return res();
  const mo = new MutationObserver(() => { if (document.documentElement.dataset.ready) { mo.disconnect(); res(); } });
  mo.observe(document.documentElement, { attributes: true, attributeFilter: ["data-ready"] });
});
/** The page itself: waits for the shell, then shows the tools or says why it cannot. */
export function Gate(p: { ctx: ExtensionContext; base: string; devP: Promise<boolean>; initial: Panel }) {
  const [ready, setReady] = useState(false), [dev, setDev] = useState(false);
  useEffect(() => { void p.devP.then((d) => { setDev(d); setReady(true); }); }, []); // eslint-disable-line react-hooks/exhaustive-deps
  if (ready && nebula()?.diagnostics?.enabled === true && nebula()?.automation.enabled) return <App ctx={p.ctx} base={p.base} dev={dev} initial={p.initial} />;
  const d = nebula()?.diagnostics?.enabled === true;
  return <div class="dt" data-testid={ready ? "devtools-off" : "devtools-loading"}><h1 class="dt-title">Developer tools</h1>
    <div class="nb-alert nb-alert-warning" role="status"><div class="nb-alert-body">{!ready ? "Loading..." : d ? "Scripted control of the UI is off (config ui.automation.enabled), which the developer tools need." : "Developer tools are off or need an administrator (config ui.devtools.enabled)."}</div></div></div>;
}

export function App({ ctx, base, dev, initial }: { ctx: ExtensionContext; base: string; dev: boolean; initial: Panel }) {
  const [panel, setPanelRaw] = useState<Panel>(initial);
  const setPanel = (p: Panel) => { setPanelRaw(p); ctx.agent.publishContext("devtools", { panel: p }); };
  useEffect(() => { ctx.agent.publishContext("devtools", { panel }); }, []); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { const h = (e: Event) => { const p = (e as CustomEvent<Panel>).detail; if (PANELS.includes(p)) setPanelRaw(p); }; window.addEventListener("nebula-devtools-panel", h); return () => window.removeEventListener("nebula-devtools-panel", h); }, []);
  const viaKey = useRef<Panel | null>(null), listRef = useRef<HTMLDivElement>(null);
  useEffect(() => { if (viaKey.current === panel) { viaKey.current = null; listRef.current?.querySelector<HTMLElement>(`[data-testid="tab-${panel}"]`)?.focus(); } }, [panel]);
  const onKey = (e: KeyboardEvent) => {
    const i = PANELS.indexOf(panel), d = e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
    if (!d) return; e.preventDefault(); const p = PANELS[(i + d + PANELS.length) % PANELS.length]!; setPanel(p);
    viaKey.current = p;
  };
  return <div class="dt" data-testid="devtools">
    <h1 class="dt-title">Developer tools</h1>
    <div ref={listRef} role="tablist" aria-label="Developer tools panels" class="dt-tabs" onKeyDown={onKey}>{PANELS.map((p) => <button key={p} role="tab" id={`tab-${p}`} aria-selected={p === panel} aria-controls="dt-panel" tabIndex={p === panel ? 0 : -1} data-testid={`tab-${p}`} class="dt-tab" onClick={() => setPanel(p)}>{LABEL[p]}</button>)}</div>
    <div role="tabpanel" id="dt-panel" aria-labelledby={`tab-${panel}`} data-panel={panel} data-testid={`panel-${panel}`}>
      {panel === "extensions" && <ExtensionsPanel ctx={ctx} dev={dev} />}{panel === "commands" && <CommandsPanel />}{panel === "context" && <ContextPanel />}
      {panel === "requests" && <RequestsPanel base={base} />}{panel === "performance" && <PerformancePanel base={base} />}{panel === "config" && <ConfigPanel ctx={ctx} />}{panel === "theme" && <ThemePanel />}
    </div></div>;
}
