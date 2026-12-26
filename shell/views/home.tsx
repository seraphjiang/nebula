// Home: a working surface, not a menu. Greeting, quick actions, a getting-started checklist while the workspace is new, recent pages,
// the health of data sources and extensions, and the apps. All data comes from calls the user is allowed to make; every failure degrades to a quiet line.
import { useEffect, useMemo, useState } from "preact/hooks";
import { Badge, Button, EmptyState, Icon, Kbd, Skeleton } from "@nebula/ui";
import type { Api } from "./api";
import { getCommands } from "../automation/instance";

export interface HomeItem { title: string; route: string; icon?: string }
interface Ds { id: string; name: string; type: string; default?: boolean }
interface Ext { id: string; name?: string; state?: string; policy?: string; pendingPermissions?: string[] }
interface Visit { route: string; title: string; at: number }
type Health = { state: "checking" } | { state: "ok"; ms: number } | { state: "fail"; message: string } | { state: "unknown" };

const SHELL_PREFIXES = ["/admin", "/me", "/settings"];
export const isAppRoute = (r: string) => !SHELL_PREFIXES.some((c) => r === c || r.startsWith(c + "/"));
const mac = () => /Mac|iPhone|iPad/.test(navigator.platform || "");
export const greeting = (d = new Date()) => { const h = d.getHours(); return h < 5 ? "Working late" : h < 12 ? "Good morning" : h < 18 ? "Good afternoon" : "Good evening"; };
export function ago(ms: number, now = Date.now()): string {
  const s = Math.max(0, Math.round((now - ms) / 1000));
  return s < 45 ? "just now" : s < 3600 ? `${Math.round(s / 60)} min ago` : s < 86400 ? `${Math.round(s / 3600)} h ago` : `${Math.round(s / 86400)} d ago`;
}
const readVisits = (): Visit[] => { try { const v = JSON.parse(localStorage.getItem("nebula.pages:" + document.documentElement.dataset.nebulaScope) ?? "[]"); return Array.isArray(v) ? v.filter((x) => x && typeof x.route === "string" && typeof x.title === "string") : []; } catch { return []; } };
const run = (id: string, input?: unknown) => getCommands().ui(id, input).catch(() => undefined);

export function Home(p: { items: HomeItem[]; name: string; tenant?: string; navigate(to: string): void; api?: Api; isAdmin?: boolean; hasQuery?: boolean }) {
  const go = (to: string) => (e: MouseEvent) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); p.navigate(to); };
  const apps = p.items.filter((i) => isAppRoute(i.route));
  const visits = useMemo(readVisits, []);
  const [ds, setDs] = useState<Ds[] | null>(null);
  const [exts, setExts] = useState<Ext[] | null>(null);
  const [health, setHealth] = useState<Record<string, Health>>({});
  const [probeRun, setProbeRun] = useState(0); // health probes call the backends (billing, lockouts, audit): only an admin's explicit click starts them (R27-01)
  const [dismissed, setDismissed] = useState(() => { try { return localStorage.getItem("nebula.onboarding.done") === "1"; } catch { return false; } });

  useEffect(() => {
    const ac = new AbortController();
    if (!p.api) { setDs([]); return; }
    p.api.get<{ items: Ds[] }>("/v1/datasources", { limit: 50 }, ac.signal).then((r) => {
      setDs(r.items ?? []);
    }).catch(() => { if (!ac.signal.aborted) setDs([]); });
    if (p.isAdmin) p.api.get<{ items: Ext[] }>("/v1/extensions", { limit: 100 }, ac.signal).then((r) => setExts(r.items ?? [])).catch(() => setExts([]));
    return () => ac.abort();
  }, []);

  useEffect(() => {
    if (!probeRun || !p.api || !p.isAdmin || !p.hasQuery || !ds) return;
    const ac = new AbortController();
    {
      // Probe at most 6 sources, three at a time; a failed probe is information, not an error.
      const queue = ds.slice(0, 6); const next = async (): Promise<void> => {
        const d = queue.shift(); if (!d) return;
        setHealth((h) => ({ ...h, [d.id]: { state: "checking" } }));
        const t0 = performance.now();
        try { const r2 = await p.api!.request<{ ok: boolean; message?: string }>("POST", `/v1/datasources/${encodeURIComponent(d.id)}/test`, { signal: ac.signal }); setHealth((h) => ({ ...h, [d.id]: r2.ok ? { state: "ok", ms: Math.round(performance.now() - t0) } : { state: "fail", message: r2.message ?? "Connection failed" } })); }
        catch (e) { if ((e as Error)?.name !== "AbortError") setHealth((h) => ({ ...h, [d.id]: { state: "unknown" } })); }
        await next();
      };
      void Promise.all([next(), next(), next()]);
    }
    return () => ac.abort();
  }, [probeRun]);

  const usedPalette = (() => { try { return (JSON.parse(localStorage.getItem("nebula.recent") ?? "[]") as unknown[]).length > 0; } catch { return false; } })();
  const steps = [
    { id: "ds", done: (ds?.length ?? 0) > 0, title: "Connect a data source", text: "Point Nebula at OpenSearch, Prometheus or ClickHouse. Credentials are encrypted at rest.", to: "/admin/datasources", cta: "Add data source", admin: true },
    { id: "ext", done: apps.length > 0, title: "Install an app", text: "Explorer, Metrics and Traces are extensions. Approve them under Extensions.", to: "/admin/extensions", cta: "Open extensions", admin: true },
    { id: "run", done: visits.some((v) => isAppRoute(v.route)), title: "Open an app and run a query", text: "Pick an app on the left. Queries run against your default data source.", to: apps[0]?.route ?? "/", cta: apps[0] ? `Open ${apps[0].title}` : "", admin: false },
    { id: "k", done: usedPalette, title: "Try the command palette", text: `Press ${mac() ? "⌘" : "Ctrl"} K to jump anywhere or run any command.`, to: "", cta: "Open palette", admin: false },
  ].filter((s) => p.isAdmin || !s.admin);
  const doneN = steps.filter((s) => s.done).length;
  const showChecklist = !dismissed && doneN < steps.length;
  const attention = (exts ?? []).filter((e) => e.state === "revoked" || e.policy === "blocked" || (e.pendingPermissions?.length ?? 0) > 0);
  const fresh = ds !== null && ds.length === 0;

  return (
    <div class="nbv nbh" data-view="home">
      <div class="nbh-head">
        <div>
          <h1 class="nb-page-title">{greeting()}, {p.name}</h1>
          <p class="nb-page-desc">{p.tenant ? <>Workspace <strong>{p.tenant}</strong>. </> : null}{fresh ? "Nothing is connected yet. Start with a data source." : "Here is where things stand."}</p>
        </div>
        <div class="nbh-actions">
          <Button variant="outline" onClick={() => void run("palette.open")} data-testid="home-palette"><Icon name="search" size={15} />Search or run<Kbd>{mac() ? "⌘ K" : "Ctrl K"}</Kbd></Button>
          <Button variant="outline" onClick={() => void run("agent.panel.open")} data-testid="home-agent"><Icon name="sparkles" size={15} />Ask the agent</Button>
        </div>
      </div>

      {showChecklist && (
        <section class="nbh-start nb-section" aria-labelledby="nbh-start" data-testid="getting-started">
          <div class="nb-section-head">
            <h2 class="nb-section-title" id="nbh-start">Getting started</h2>
            <span class="nb-section-sub">{doneN} of {steps.length} done</span>
            <button type="button" class="nb-link nbh-dismiss" onClick={() => { setDismissed(true); try { localStorage.setItem("nebula.onboarding.done", "1"); } catch { /* storage blocked */ } }}>Dismiss</button>
          </div>
          <div class="nbh-progress" role="progressbar" aria-label="Setup progress" aria-valuemin={0} aria-valuemax={steps.length} aria-valuenow={doneN}><span style={`width:${(doneN / steps.length) * 100}%`} /></div>
          <ol class="nbh-steps">
            {steps.map((s, i) => (
              <li key={s.id} data-done={s.done} data-testid={`step-${s.id}`}>
                <span class="nbh-check" aria-hidden="true">{s.done ? <Icon name="check" size={13} /> : i + 1}</span>
                <span class="nbh-step-body"><span class="nbh-step-title">{s.title}{s.done && <span class="nb-sr"> (done)</span>}</span><span class="nbh-step-text">{s.text}</span></span>
                {!s.done && s.cta && (s.to
                  ? <Button size="sm" variant={i === steps.findIndex((x) => !x.done) ? "primary" : "outline"} onClick={() => p.navigate(s.to)}>{s.cta}</Button>
                  : <Button size="sm" variant="outline" onClick={() => void run("palette.open")}>{s.cta}</Button>)}
              </li>
            ))}
          </ol>
        </section>
      )}

      <div class="nbh-grid">
        <section class="nb-section" aria-labelledby="nbh-recent">
          <div class="nb-section-head"><h2 class="nb-section-title" id="nbh-recent">Jump back in</h2></div>
          {visits.length === 0
            ? <p class="nbh-quiet">Pages you open show up here.</p>
            : <ul class="nbh-list nb-stagger" aria-label="Recent pages">{visits.slice(0, 5).map((v) => (
              <li key={v.route}><a href={v.route} onClick={go(v.route)}><span class="nbh-ico"><Icon name={p.items.find((i) => i.route === v.route)?.icon ?? "layers"} size={16} /></span><span class="nbh-main"><span class="nbh-title">{v.title}</span><span class="nbh-sub">{v.route}</span></span><span class="nbh-meta">{ago(v.at)}</span></a></li>
            ))}</ul>}
        </section>

        <section class="nb-section" aria-labelledby="nbh-ds">
          <div class="nb-section-head"><h2 class="nb-section-title" id="nbh-ds">Data sources</h2>{p.isAdmin && <span class="nb-section-sub">{ds && ds.length > 0 && p.hasQuery && <button type="button" class="nb-link" data-testid="home-check-connections" onClick={() => setProbeRun((n) => n + 1)}>Check connections</button>} <a class="nb-link" href="/admin/datasources" onClick={go("/admin/datasources")}>Manage</a></span>}</div>
          {ds === null ? <Skeleton lines={3} /> : ds.length === 0
            ? <div class="nbh-empty"><Icon name="layers" size={18} /><div><strong>No data sources yet</strong><span>{p.isAdmin ? "Connect one to start exploring logs, metrics and traces." : "Ask an administrator to connect one."}</span></div>{p.isAdmin && <Button size="sm" onClick={() => p.navigate("/admin/datasources")}>Connect</Button>}</div>
            : <ul class="nbh-list nb-stagger" aria-label="Data sources">{ds.map((d) => {
              const h = health[d.id] ?? ({ state: "unknown" } as Health);
              const tone = h.state === "ok" ? "success" : h.state === "fail" ? "danger" : "neutral";
              return (<li key={d.id} data-testid={`ds-${d.name}`}><span class="nbh-row"><span class="nb-dot" data-tone={tone} aria-hidden="true" /><span class="nbh-main"><span class="nbh-title">{d.name}{d.default && <Badge>default</Badge>}</span><span class="nbh-sub">{d.type}</span></span>
                <span class="nbh-meta" data-state={h.state} role="status">{h.state === "ok" ? `Connected · ${h.ms} ms` : h.state === "fail" ? h.message : h.state === "checking" ? "Checking…" : ""}</span></span></li>);
            })}</ul>}
        </section>

        {p.isAdmin && (
          <section class="nb-section" aria-labelledby="nbh-ext">
            <div class="nb-section-head"><h2 class="nb-section-title" id="nbh-ext">Extensions</h2><a class="nb-section-sub nb-link" href="/admin/extensions" onClick={go("/admin/extensions")}>Manage</a></div>
            {exts === null ? <Skeleton lines={2} /> : (
              <div class="nbh-stats">
                <div class="nbh-stat"><span class="nbh-stat-n">{exts.length}</span><span class="nbh-stat-l">installed</span></div>
                <div class="nbh-stat" data-tone={attention.length ? "warning" : "success"}><span class="nbh-stat-n">{attention.length}</span><span class="nbh-stat-l">{attention.length === 1 ? "needs attention" : "need attention"}</span></div>
              </div>
            )}
            {attention.length > 0 && <ul class="nbh-list" aria-label="Needs attention">{attention.slice(0, 3).map((e) => <li key={e.id}><a href="/admin/extensions" onClick={go("/admin/extensions")}><span class="nb-dot" data-tone="warning" aria-hidden="true" /><span class="nbh-main"><span class="nbh-title">{e.name ?? e.id}</span><span class="nbh-sub">{e.state === "revoked" ? "Revoked" : "Awaiting approval"}</span></span></a></li>)}</ul>}
          </section>
        )}

        <section class="nb-section" aria-labelledby="nbh-apps">
          <div class="nb-section-head"><h2 class="nb-section-title" id="nbh-apps">Apps</h2></div>
          {apps.length === 0
            ? <EmptyState icon="puzzle" title="No extension pages yet" description="Nothing is installed that adds pages. An administrator can install and approve extensions under Admin, Extensions." />
            : <ul class="nbh-apps nb-stagger" aria-label="Apps">{apps.map((i) => <li key={i.route}><a href={i.route} onClick={go(i.route)}><span class="nbh-ico"><Icon name={i.icon ?? "layers"} size={16} /></span><span class="nbh-title">{i.title}</span></a></li>)}</ul>}
        </section>
      </div>
    </div>
  );
}
