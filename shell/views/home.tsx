// Home: a working surface, not a menu. Greeting, quick actions, a getting-started checklist while the workspace is new, recent pages,
// the health of data sources and extensions, and the apps. All data comes from calls the user is allowed to make; every failure degrades to a quiet line.
import { brokenText, checkAudit } from "./audit";
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { Button, Icon, Kbd, Skeleton } from "@nebula/ui";
import type { Api } from "./api";
import { getCommands } from "../automation/instance";
import { readRecents } from "../recent";
import { alertLine, alertState, type AlertState } from "../firing";

export interface HomeItem { title: string; route: string; icon?: string; section?: string }
interface Ds { id: string; name: string; type: string; default?: boolean }
interface Ext { id: string; name?: string; state?: string; policy?: string; verified?: boolean; pendingPermissions?: string[] }
interface Visit { route: string; title: string; at: number }
// The server keeps the connection health (GET /v1/datasources/health, refreshed by a rate limited background probe); Home only reads it (R27-01b).
type Health = { state: "checking" } | { state: "ok"; at?: number } | { state: "fail"; message: string; at?: number } | { state: "skipped"; reason?: string } | { state: "unknown" };
interface HealthItem { id: string; status: string; reason?: string; message?: string; checkedAt?: string }
export const toHealth = (it: HealthItem): Health => {
  const at = it.checkedAt ? Date.parse(it.checkedAt) : undefined;
  return it.status === "ok" ? { state: "ok", at } : it.status === "error" ? { state: "fail", message: it.message || "Connection failed", at } : it.status === "skipped" ? { state: "skipped", reason: it.reason } : { state: "unknown" };
};

const EXT_PAGES = 10; // pages of 100 extensions Home reads before it shows "N+"
const SHELL_PREFIXES = ["/admin", "/me", "/settings"];
// X25.p18-8: "Install an app" is about the apps that read data (the step text names them); Access, Jobs or Alerting being there does not tick it
const DATA_APPS = ["/explorer", "/metrics", "/traces", "/dashboards"];
export const isAppRoute = (r: string) => !SHELL_PREFIXES.some((c) => r === c || r.startsWith(c + "/"));
const mac = () => /Mac|iPhone|iPad/.test(navigator.platform || "");
/** "Welcome back, Una": a plain greeting (the time of day is wrong half the time for a team across time zones), first name or the part of an address before the @. */
export const greeting = (name: string) => `Welcome back, ${name.trim().split(/[\s@]/)[0] || name}`;
export function ago(ms: number, now = Date.now()): string {
  const s = Math.max(0, Math.round((now - ms) / 1000));
  return s < 45 ? "just now" : s < 3600 ? `${Math.round(s / 60)} min ago` : s < 86400 ? `${Math.round(s / 3600)} h ago` : `${Math.round(s / 86400)} d ago`;
}
const readVisits = (): Visit[] => { try { const v = JSON.parse(localStorage.getItem("nebula.pages:" + document.documentElement.dataset.nebulaScope) ?? "[]"); return Array.isArray(v) ? v.filter((x) => x && typeof x.route === "string" && typeof x.title === "string") : []; } catch { return []; } };
const run = (id: string, input?: unknown) => getCommands().ui(id, input).catch(() => undefined);

export function Home(p: { items: HomeItem[]; name: string; tenant?: string; navigate(to: string): void; api?: Api; isAdmin?: boolean; hasQuery?: boolean }) {
  const go = (to: string) => (e: MouseEvent) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); p.navigate(to); };
  const apps = p.items.filter((i) => isAppRoute(i.route) && i.section !== "Samples"); // developer samples live in their own nav group, not in the app list
  const visits = useMemo(readVisits, []);
  const [ds, setDs] = useState<Ds[] | null>(null);
  const [exts, setExts] = useState<Ext[] | null>(null);
  const [extsMore, setExtsMore] = useState(false); // R40-03: more pages exist than Home reads, so the counts read "N+"
  const [health, setHealth] = useState<Record<string, Health>>({});
  const [alerts, setAlerts] = useState<AlertState | null>(null); // X25.p13-2: alerts firing now (null: unknown, or the person may not read alerts)
  const [Unread, setUnread] = useState<typeof import("./notices").UnreadNotices | null>(null); // the notices list is its own chunk, loaded for administrators only
  const [chainBroken, setChainBroken] = useState<string | null>(null); // X25.p22-6: the audit chain failed its check (admins only)
  const [refreshing, setRefreshing] = useState(false); // an admin's explicit refresh (POST /v1/datasources/health/refresh), itself rate limited by the server
  const [refreshNote, setRefreshNote] = useState("");
  const [healthLoaded, setHealthLoaded] = useState(false);
  const [settled, setSettled] = useState(false); // polling for first results is over
  const [showSteps, setShowSteps] = useState(false);
  const [dismissed, setDismissed] = useState(() => { try { return localStorage.getItem("nebula.onboarding.done") === "1"; } catch { return false; } });

  useEffect(() => {
    const ac = new AbortController();
    if (!p.api) { setDs([]); return; }
    if (p.items.some((i) => i.route === "/alerting")) void alertState((u) => p.api!.get(u, undefined, ac.signal)).then((n) => { if (!ac.signal.aborted) setAlerts(n); });
    p.api.get<{ items: Ds[] }>("/v1/datasources", { limit: 50 }, ac.signal).then((r) => {
      setDs(r.items ?? []);
    }).catch(() => { if (!ac.signal.aborted) setDs([]); });
    if (p.isAdmin) void import("./notices").then((m) => { if (!ac.signal.aborted) setUnread(() => m.UnreadNotices); });
    if (p.isAdmin) void checkAudit(p.api).then((r) => { if (!ac.signal.aborted && r.ok && r.audit.state === "broken") setChainBroken(brokenText(r.audit, "Treat the log as altered.")); });
    if (p.isAdmin) (async () => {
      // Follow nextCursor (up to EXT_PAGES pages); when pages are still left the counts read "N+", never a silent cut.
      const all: Ext[] = []; let cursor: string | undefined;
      for (let i = 0; i < EXT_PAGES; i++) {
        const r = await p.api!.get<{ items: Ext[]; nextCursor?: string }>("/v1/extensions", cursor ? { limit: 100, cursor } : { limit: 100 }, ac.signal);
        all.push(...(r.items ?? [])); cursor = r.nextCursor || undefined;
        if (!cursor) break;
      }
      if (!ac.signal.aborted) { setExts(all); setExtsMore(!!cursor); }
    })().catch(() => { if (!ac.signal.aborted) setExts([]); });
    return () => ac.abort();
  }, []);

  const readHealth = async (signal?: AbortSignal) => {
    const r = await p.api!.get<{ items: HealthItem[] }>("/v1/datasources/health", {}, signal);
    setHealth(Object.fromEntries((r.items ?? []).map((it) => [it.id, toHealth(it)])));
    return r.items ?? [];
  };
  // Reading the stored record makes no backend call, so every user who may query reads it on load.
  useEffect(() => {
    if (!p.api || !p.hasQuery) return;
    const ac = new AbortController();
    // One source of truth: the stored record. A source the server has not probed yet reads "Checking…" while we look a few more times
    // (the server probes in the background), and only then "Not checked yet"; it never flips from one to the other without a cue.
    (async () => {
      for (let i = 0; i < 4 && !ac.signal.aborted; i++) {
        const items = await readHealth(ac.signal).catch(() => undefined);
        if (!items) break;
        if (items.every((it) => it.status !== "unknown")) return;
        await new Promise((r) => setTimeout(r, 1500));
      }
      if (!ac.signal.aborted) setSettled(true);
    })().catch(() => undefined).finally(() => { if (!ac.signal.aborted) setHealthLoaded(true); });
    return () => ac.abort();
  }, []);
  const alive = useRef(true);
  useEffect(() => () => { alive.current = false; }, []);
  const refresh = async () => {
    if (!p.api || refreshing) return;
    setRefreshing(true); setRefreshNote("");
    try {
      await p.api.request("POST", "/v1/datasources/health/refresh");
      setHealth((h) => Object.fromEntries(Object.entries(h).map(([k, v]) => [k, v.state === "skipped" ? v : { state: "checking" } as Health])));
      for (let i = 0; i < 8 && alive.current; i++) { // the server probes in the background: look a few times, then leave what it has
        await new Promise((r) => setTimeout(r, 1500));
        const items = await readHealth();
        if (items.every((it) => it.status === "skipped" || (it.checkedAt && Date.now() - Date.parse(it.checkedAt) < 60000))) break;
      }
    } catch (e) {
      setRefreshNote((e as { status?: number })?.status === 429 ? "Checked a moment ago. Showing the stored results." : "Could not start the check.");
      await readHealth().catch(() => undefined);
    } finally { if (alive.current) setRefreshing(false); }
  };

  const usedPalette = (() => { try { return readRecents().length > 0; } catch { return false; } })();
  const steps = [
    { id: "ds", done: (ds?.length ?? 0) > 0, title: "Connect a data source", text: "Point Nebula at OpenSearch, Prometheus or ClickHouse. Credentials are encrypted at rest.", to: "/admin/datasources", cta: "Add data source", admin: true },
    { id: "ext", done: apps.some((i) => DATA_APPS.some((r) => i.route === r || i.route.startsWith(r + "/"))), title: "Install an app", text: "Explorer, Metrics and Traces are extensions. Approve them under Extensions.", to: "/admin/extensions", cta: "Open extensions", admin: true },
    { id: "run", done: visits.some((v) => isAppRoute(v.route)), title: "Open an app and run a query", text: "Pick an app on the left. Queries run against your default data source.", to: apps[0]?.route ?? "/", cta: apps[0] ? `Open ${apps[0].title}` : "", admin: false },
    ...(p.items.some((i) => i.route === "/alerting") ? [{ id: "al", done: (alerts?.groups ?? 0) > 0, title: "Set up alerts", text: "Make a group of rules and approve it; Alerting then tells you when something fails.", to: "/alerting", cta: "Open Alerting", admin: true }] : []), // X25.p17-8
    { id: "k", done: usedPalette, title: "Try the command palette", text: `Press ${mac() ? "⌘" : "Ctrl"} K to jump anywhere or run any command.`, to: "", cta: "Open palette", admin: false },
  ].filter((s) => p.isAdmin || !s.admin);
  const doneN = steps.filter((s) => s.done).length;
  const showChecklist = !dismissed && doneN < steps.length;
  // Half done or more: the checklist shrinks to one progress row (steps on request); the next step stays one click away.
  const compact = doneN * 2 >= steps.length && !showSteps;
  const next = steps.find((x) => !x.done);
  const dismiss = () => { setDismissed(true); try { localStorage.setItem("nebula.onboarding.done", "1"); } catch { /* storage blocked */ } };
  const stepAction = (s: (typeof steps)[number], primary: boolean) => s.cta ? (s.to
    ? <Button size="sm" variant={primary ? "primary" : "outline"} onClick={() => p.navigate(s.to)}>{s.cta}</Button>
    : <Button size="sm" variant="outline" onClick={() => void run("palette.open")}>{s.cta}</Button>) : null;
  const defaultSeen = new Set<string>();
  // X25.33: the count agrees with the Extensions page, which warns about unsigned extensions: problems (revoked, blocked, waiting for approval) and unsigned ones are counted once each
  const problems = (exts ?? []).filter((e) => e.state === "revoked" || e.policy === "blocked" || (e.pendingPermissions?.length ?? 0) > 0);
  const unsigned = (exts ?? []).filter((e) => e.verified === false && !problems.includes(e));
  // P8-13: when every extension is unsigned (a fresh or test workspace) that is the state of the workspace, not something that changed: it stays as one neutral line and is not counted
  const allUnsigned = !extsMore && unsigned.length > 0 && unsigned.length === (exts ?? []).length;
  const attention = allUnsigned ? [...problems] : [...problems, ...unsigned];
  // one-click starts for the three signals (only for pages that are installed); each opens on an answer, with Related links to the other two
  const signals = ([["logs", "/explorer", "Search logs", "compass", "Query events, open a row, jump to its trace"], ["metrics", "/metrics", "Check metrics", "chart-line", "Charts and PromQL for one service"], ["traces", "/traces", "Find traces", "clock", "Slow and failing requests, span by span"]] as const)
    .filter(([, route]) => apps.some((a) => a.route === route)).map(([id, route, label, icon, text]) => ({ id, route, label, icon, text }));
  const fresh = ds !== null && ds.length === 0;

  return (
    <div class="nbv nbh" data-view="home">
      <div class="nbh-head">
        <div>
          <h1 class="nb-page-title">{greeting(p.name)}</h1>
          <p class="nb-page-desc">{p.tenant ? <>Workspace <strong>{p.tenant}</strong>. </> : null}{fresh ? "Nothing is connected yet. Start with a data source." : "Here is where things stand."}{alerts && !fresh && (() => { const l = alertLine(alerts, !!p.isAdmin), to = l.link === "approvals" && p.isAdmin ? "/access/approvals" : "/alerting"; const at = l.word ? l.text.lastIndexOf(l.word) : -1;
      if (l.word && at >= 0) return <> <span class="nbh-firing" data-testid="home-firing" data-firing={alerts.firing} data-tone={l.tone}>{l.text.slice(0, at)}<a class="nbh-firing-word" data-testid="home-firing-link" href={to} onClick={go(to)}>{l.word}</a>{l.text.slice(at + l.word.length)}</span>{l.text.endsWith(".") ? null : "."}</>;
      return <> <a class="nbh-firing" data-testid="home-firing" data-firing={alerts.firing} data-tone={l.tone} href={to} onClick={go(to)}>{l.text}</a>.</>; })()}</p>
        </div>
        <div class="nbh-actions">
          <Button variant="outline" onClick={() => void run("palette.open")} data-testid="home-palette"><Icon name="search" size={15} />Search or run<Kbd>{mac() ? "⌘ K" : "Ctrl K"}</Kbd></Button>
          <Button variant="outline" onClick={() => void run("agent.panel.open")} data-testid="home-agent"><Icon name="sparkles" size={15} />Ask the agent</Button>
        </div>
      </div>

      {chainBroken && <div class="nbh-chain" role="alert" data-testid="home-chain-broken"><strong>The audit log chain is broken.</strong> {chainBroken} <a class="nb-link" href="/settings" onClick={go("/settings")}>Open Settings, Workspace</a>.</div>}

      {p.isAdmin && p.api && Unread && <Unread api={p.api} navigate={p.navigate} />}

      {signals.length > 0 && (
        <nav class="nbh-signals" aria-label="Investigate" data-testid="home-signals">
          {signals.map((x) => <a key={x.route} class="nbh-signal" href={x.route} data-testid={`home-signal-${x.id}`} onClick={go(x.route)}><span class="nbh-ico"><Icon name={x.icon} size={16} /></span><span class="nbh-main"><span class="nbh-title">{x.label}</span><span class="nbh-sub">{x.text}</span></span><Icon name="chevron-right" size={14} /></a>)}
        </nav>
      )}

      {showChecklist && (
        <section class="nbh-start nb-section" aria-labelledby="nbh-start" data-testid="getting-started" data-compact={compact ? "true" : undefined}>
          <div class="nb-section-head">
            <h2 class="nb-section-title" id="nbh-start">Getting started</h2>
            <span class="nb-section-sub nbh-start-count">{doneN} of {steps.length} done</span>
            {compact && <div class="nbh-progress nbh-progress-inline" role="progressbar" aria-label="Setup progress" aria-valuemin={0} aria-valuemax={steps.length} aria-valuenow={doneN}><span style={`width:${(doneN / steps.length) * 100}%`} /></div>}
            <span class="nbh-start-actions">
              {compact && next && stepAction(next, true)}
              <Button size="sm" variant="ghost" aria-expanded={!compact} data-testid="steps-toggle" onClick={() => setShowSteps(compact)}>{compact ? "Show steps" : "Hide steps"}</Button>
              <Button size="sm" variant="ghost" onClick={dismiss}>Dismiss</Button>
            </span>
          </div>
          {!compact && <div class="nbh-progress" role="progressbar" aria-label="Setup progress" aria-valuemin={0} aria-valuemax={steps.length} aria-valuenow={doneN}><span style={`width:${(doneN / steps.length) * 100}%`} /></div>}
          {!compact && <ol class="nbh-steps">
            {steps.map((s, i) => (
              <li key={s.id} data-done={s.done} data-testid={`step-${s.id}`}>
                <span class="nbh-check" aria-hidden="true">{s.done ? <Icon name="check" size={13} /> : i + 1}</span>
                <span class="nbh-step-body"><span class="nbh-step-title">{s.title}{s.done && <span class="nb-sr"> (done)</span>}</span><span class="nbh-step-text">{s.text}</span></span>
                {!s.done && stepAction(s, s === next)}
              </li>
            ))}
          </ol>}
        </section>
      )}

      <div class="nbh-grid">
        <div class="nbh-col">
        {/* X25.9: "Jump back in" only exists once there is history. Before that the sidebar and the three signal cards are the way in, so the same destinations are not listed a third time. */}
        {visits.length > 0 && (
          <section class="nb-section" aria-labelledby="nbh-recent">
            <div class="nb-section-head"><h2 class="nb-section-title" id="nbh-recent">Jump back in</h2></div>
            <ul class="nbh-list nb-stagger" aria-label="Recent pages">{visits.slice(0, 5).map((v) => (
              <li key={v.route}><a class="nbh-link" href={v.route} onClick={go(v.route)}><span class="nbh-ico"><Icon name={p.items.find((i) => i.route === v.route)?.icon ?? "layers"} size={16} /></span><span class="nbh-main"><span class="nbh-title">{v.title}</span><span class="nbh-sub">{v.route}</span></span><span class="nbh-meta">{ago(v.at)}</span></a></li>
            ))}</ul>
          </section>
        )}

        <section class="nb-section" aria-labelledby="nbh-ds">
          <div class="nb-section-head"><h2 class="nb-section-title" id="nbh-ds">Data sources</h2>{p.isAdmin && <span class="nb-section-sub nbh-head-actions">{ds && ds.length > 0 && p.hasQuery && <Button size="sm" variant="ghost" data-testid="home-check-connections" loading={refreshing} onClick={() => void refresh()}>{refreshing ? "Checking…" : "Check connections"}</Button>}<a class="nb-link-quiet" href="/admin/datasources" onClick={go("/admin/datasources")}>Manage</a></span>}</div>
          {refreshNote && <p class="nb-hint" role="status" data-testid="home-refresh-note">{refreshNote}</p>}
          {ds === null ? <Skeleton lines={3} /> : ds.length === 0
            ? <div class="nbh-empty"><Icon name="layers" size={18} /><div><strong>No data sources yet</strong><span>{p.isAdmin ? "Connect one to start exploring logs, metrics and traces." : "Ask an administrator to connect one."}</span></div>{p.isAdmin && <Button size="sm" onClick={() => p.navigate("/admin/datasources")}>Connect</Button>}</div>
            : <ul class="nbh-list nb-stagger" aria-label="Data sources">{ds.map((d) => {
              const stored = health[d.id] ?? ({ state: "unknown" } as Health);
              const h: Health = stored.state === "unknown" && !settled && p.hasQuery ? { state: "checking" } : stored;
              const tone = h.state === "ok" ? "success" : h.state === "fail" ? "danger" : "neutral";
              const isDefault = !!d.default && !defaultSeen.has(d.type) && !!defaultSeen.add(d.type); // one "default" label per type
              const text = h.state === "ok" ? `Healthy${h.at ? " · " + ago(h.at) : ""}` : h.state === "fail" ? h.message : h.state === "checking" ? "Checking…" : h.state === "skipped" ? (h.reason === "metered" ? "Not checked automatically (billed per call)" : "No connection test") : p.hasQuery ? "Not checked yet" : "";
              const Row = p.isAdmin ? ((q: { children?: unknown }) => <a class="nbh-row" href="/admin/datasources" onClick={go("/admin/datasources")} title="Manage data sources">{q.children as never}</a>) : ((q: { children?: unknown }) => <span class="nbh-row">{q.children as never}</span>);
              return (<li key={d.id} data-testid={`ds-${d.name}`}><Row><span class="nb-dot" data-tone={tone} data-state={h.state} aria-hidden="true" /><span class="nbh-main"><span class="nbh-title"><span class="nbh-name">{d.name}</span></span><span class="nbh-sub">{d.type}{isDefault && " · default"}</span></span>
                <span class="nbh-meta" data-state={h.state} role="status">{text}</span></Row></li>);
            })}</ul>}
        </section>

        </div>
        <div class="nbh-col">
        {p.isAdmin && (
          <section class="nb-section" aria-labelledby="nbh-ext">
            <div class="nb-section-head"><h2 class="nb-section-title" id="nbh-ext">Extensions</h2><a class="nb-section-sub nb-link-quiet" href="/admin/extensions" onClick={go("/admin/extensions")}>Manage</a></div>
            {exts === null ? <Skeleton lines={2} /> : (
              <div class="nbh-stats">
                <div class="nbh-stat"><span class="nbh-stat-n">{exts.length}{extsMore ? "+" : ""}</span><span class="nbh-stat-l">installed</span></div>
                <div class="nbh-stat" data-testid="home-attention" data-tone={problems.length ? "warning" : attention.length ? undefined : "success"}><span class="nbh-stat-n">{attention.length}{extsMore ? "+" : ""}</span><span class="nbh-stat-l">{attention.length === 1 && !extsMore ? "needs attention" : "need attention"}</span></div>
              </div>
            )}
            {(attention.length > 0 || allUnsigned) && <ul class="nbh-list" aria-label="Needs attention">{problems.slice(0, 3).map((e) => <li key={e.id}><a class="nbh-link" href="/admin/extensions" onClick={go("/admin/extensions")}><span class="nb-dot" data-tone="warning" aria-hidden="true" /><span class="nbh-main"><span class="nbh-title">{e.name ?? e.id}</span><span class="nbh-sub">{e.state === "revoked" ? "Revoked" : "Awaiting approval"}</span></span></a></li>)}{unsigned.length > 0 && <li data-testid="home-unsigned"><a class="nbh-link" href="/admin/extensions" onClick={go("/admin/extensions")}><span class="nb-dot" aria-hidden="true" /><span class="nbh-main"><span class="nbh-title">{unsigned.length === (exts ?? []).length && !extsMore ? `All ${unsigned.length} extensions are unsigned` : `${unsigned.length} unsigned`}</span><span class="nbh-sub">No trusted publisher signature</span></span></a></li>}</ul>}
          </section>
        )}

        <section class="nb-section nbh-keys" aria-labelledby="nbh-keys" data-testid="home-shortcuts">
          <div class="nb-section-head"><h2 class="nb-section-title" id="nbh-keys">Shortcuts</h2></div>
          <ul class="nbh-list" aria-label="Keyboard shortcuts">
            <li><Button variant="ghost" class="nbh-row nbh-keyrow" onClick={() => void run("palette.open")}><span class="nbh-main"><span class="nbh-title">Search or run any command</span><span class="nbh-sub">Pages, data sources, dashboards and actions</span></span><Kbd>{mac() ? "⌘ K" : "Ctrl K"}</Kbd></Button></li>
            <li><Button variant="ghost" class="nbh-row nbh-keyrow" data-testid="home-feedback" onClick={() => document.dispatchEvent(new KeyboardEvent("keydown", { code: "KeyF", key: "F", altKey: true, shiftKey: true, bubbles: true }))}><span class="nbh-main"><span class="nbh-title">Share feedback with a picture</span><span class="nbh-sub">Captures this page and its context</span></span><Kbd>Alt Shift F</Kbd></Button></li>
            <li><Button variant="ghost" class="nbh-row nbh-keyrow" onClick={() => void run("agent.panel.open")}><span class="nbh-main"><span class="nbh-title">Ask the agent about this page</span><span class="nbh-sub">It sees the page you are on</span></span><Icon name="sparkles" size={14} /></Button></li>
          </ul>
        </section>

        </div>
      </div>
    </div>
  );
}
