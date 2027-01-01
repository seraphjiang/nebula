// Small shared pieces for the screens: async loading, error text, permission lists.
import type { ComponentChildren } from "preact";
import { useCallback, useEffect, useRef, useState } from "preact/hooks";
import { Alert as UiAlert, Badge, Button, Icon, Skeleton } from "@nebula/ui";
import { ApiError, describeError } from "./api";
import { describePermission } from "./logic";

export interface Async<T> { data?: T; error?: string; retryAfter?: number; loading: boolean; reload(): void; set(v: T): void }
/** Runs `fn` on mount and whenever `deps` change; a stale result never overwrites a newer one. */
export function useAsync<T>(fn: () => Promise<T>, deps: unknown[]): Async<T> {
  const [st, setSt] = useState<{ data?: T; error?: string; retryAfter?: number; loading: boolean }>({ loading: true });
  const [n, setN] = useState(0);
  const seq = useRef(0);
  useEffect(() => {
    const my = ++seq.current;
    setSt((s) => ({ ...s, loading: true, error: undefined }));
    fn().then((data) => { if (my === seq.current) setSt({ data, loading: false }); },
      (e) => { if (my === seq.current) setSt({ error: describeError(e), retryAfter: e instanceof ApiError ? e.retryAfter : 0, loading: false }); });
    return () => { seq.current++; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, n]);
  const reload = useCallback(() => setN((x) => x + 1), []);
  return { ...st, reload, set: (v: T) => setSt({ data: v, loading: false }) };
}

/** True at phone width (the same 640 px the card layout switches at). */
export function useNarrow(max = 640): boolean {
  const q = () => (typeof window !== "undefined" && window.matchMedia ? window.matchMedia(`(max-width:${max}px)`) : null);
  const [n, setN] = useState(() => q()?.matches ?? false);
  useEffect(() => { const m = q(); if (!m) return; const f = () => setN(m.matches); m.addEventListener("change", f); f(); return () => m.removeEventListener("change", f); }, [max]);
  return n;
}
/** A collapsed group of rows (X25.23): one line with a count; `open` forces it open (a filter is active). */
export function Fold(p: { title: string; count: number; open?: boolean; testId?: string; children: ComponentChildren }) {
  return (
    <details class="nbv-fold" data-testid={p.testId} open={p.open || undefined}>
      <summary class="nbv-fold-sum"><Icon name="chevron-right" size={14} /><span class="nbv-fold-t">{p.title}</span><span class="nbv-muted nb-num">{p.count}</span></summary>
      <div class="nbv-fold-body">{p.children}</div>
    </details>
  );
}

export const Alert = (p: { children: ComponentChildren; tone?: "error" | "info" }) =>
  <UiAlert tone={p.tone === "info" ? "info" : "danger"}>{p.children}</UiAlert>;

/** Placeholder for a table or list while it loads (announced once as a status). */
export function Loading(p: { rows?: number }) {
  return <div role="status" class="nbv-loading">Loading…<Skeleton lines={p.rows ?? 4} /></div>;
}

/** firstParty: the extension is one of the project's own (id in the nebula. namespace); display only, the server decides what mounts. */
export function PermList(p: { perms: readonly string[]; mark?: readonly string[]; empty?: string; firstParty?: boolean; vizOnly?: boolean; /** Show this many, the rest behind "Show all" (a long list makes a dialog as tall as the screen, P10-10). */ fold?: number }) {
  const [all, setAll] = useState(false);
  if (!p.perms.length) return <p class="nbv-muted">{p.empty ?? "No permissions requested."}</p>;
  const folded = !!p.fold && p.perms.length > p.fold + 1 && !all;
  const shown = folded ? p.perms.slice(0, p.fold) : p.perms;
  return (
    <>
    <ul class="nbv-perms">
      {shown.map((x) => (
        <li key={x}><code>{x}</code> <span class="nbv-muted">{describePermission(x, { firstParty: p.firstParty, vizOnly: p.vizOnly })}</span>{p.mark?.includes(x) && <> <Badge tone="warning">new</Badge></>}</li>
      ))}
    </ul>
    {folded && <p class="nbv-muted nbv-permmore"><Button variant="ghost" size="sm" data-testid="perms-show-all" onClick={() => setAll(true)}>Show all {p.perms.length} permissions</Button> <span>{p.perms.length - shown.length} more not shown</span></p>}
    {p.fold && p.perms.length > p.fold + 1 && all && <p class="nbv-muted nbv-permmore"><Button variant="ghost" size="sm" data-testid="perms-show-less" onClick={() => setAll(false)}>Show fewer</Button></p>}
    </>
  );
}

/** The agent actions an extension lists as running without a click (contributes.agent.safeActions), so the install review shows them (R116-04). Nothing when it lists none. */
export function NoClickActions(p: { ids: readonly string[] }) {
  if (!p.ids.length) return null;
  return <div data-testid="no-click-actions">
    <h3>Agent actions that run without asking you</h3>
    <p class="nbv-muted">The agent may run these on its own, up to 5 automatic runs per message in all, in any mix. Every other action it offers waits for your click.</p>
    <ul class="nbv-list">{p.ids.map((x) => <li key={x}><code>{x}</code></li>)}</ul>
  </div>;
}

export function Confirm(p: { busy?: boolean; onCancel(): void; onOk(): void; ok: string; danger?: boolean; disabled?: boolean }) {
  return <>
    <Button variant="outline" data-testid="dialog-cancel" onClick={p.onCancel} disabled={p.busy}>Cancel</Button>
    <Button variant={p.danger ? "danger" : "primary"} data-testid="dialog-confirm" onClick={p.onOk} disabled={p.busy || p.disabled}>{p.busy ? "Working..." : p.ok}</Button>
  </>;
}

export const VIEWS_CSS = `
:host{contain:none} /* built-in views own modal dialogs (position:fixed), which layout containment would trap */
.nbv{padding:0;color:var(--nb-fg);font:var(--nb-text-md)/var(--nb-leading) var(--nb-font);max-width:72rem}
.nbv h3{margin:18px 0 6px;font-size:var(--nb-text-md);font-weight:600}
.nbv-muted{color:var(--nb-muted-fg)}.nbv-mono{font-family:var(--nb-mono)}
.nbv-howto{margin-top:16px;border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg);background:var(--nb-card);padding:12px 16px}
.nbv-howto-h{margin:0 0 8px;font-size:var(--nb-text-sm);font-weight:600}
.nbv-howto-list{margin:0;display:grid;gap:0}
.nbv-howto-list>div{display:grid;grid-template-columns:11rem minmax(0,1fr);gap:4px 16px;padding:8px 0;border-top:1px solid var(--nb-border)}
.nbv-howto-list>div:first-child{border-top:0}
.nbv-howto-list dt{font-weight:600;font-size:var(--nb-text-sm)}
.nbv-howto-list dd{margin:0;color:var(--nb-muted-fg);font-size:var(--nb-text-sm)}
@media (max-width:640px){.nbv-howto-list>div{grid-template-columns:minmax(0,1fr)}}
.nbv-stats{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:8px;margin:0 0 12px}
.nbv-stats>div{border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg);background:var(--nb-card);padding:8px 12px}
.nbv-stats dt{font-size:var(--nb-text-xs);color:var(--nb-muted-fg)}
.nbv-stats dd{margin:0;font-size:var(--nb-text-xl);font-weight:650;font-variant-numeric:tabular-nums}
.nbv-row{display:flex;gap:12px;align-items:flex-end;flex-wrap:wrap;margin:0 0 16px}
.nbv-row>.nb-field{min-width:12rem}.nbv-grow{flex:1;min-width:12rem}
.nbv-note{display:flex;align-items:center;gap:8px;margin:0 0 10px;font-size:var(--nb-text-xs);color:var(--nb-muted-fg)}
.nbv-note-scan{align-items:flex-start;font-size:var(--nb-text-md);color:var(--nb-fg);line-height:var(--nb-leading)} /* X25.69: the scan sentence is read, so it is body text (not xs grey) */
.nbv-scanmode{margin:0 0 12px}
.nbv-row-actions{min-width:8rem}
@media (max-width:640px){
.nbv-cards{border:0;background:transparent;box-shadow:none;overflow:visible}
.nbv-cards .nb-table,.nbv-cards tbody,.nbv-cards tr,.nbv-cards td{display:block;width:100%;box-sizing:border-box}
.nbv-cards thead{position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0 0 0 0)}
.nbv-cards tr{margin:0 0 10px;padding:10px 14px;border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg);background:var(--nb-card)}
.nbv-cards td,.nbv-wrap.nbv-cards .nb-table td:first-child{padding:4px 0;border:0;display:flex;justify-content:space-between;align-items:center;gap:12px;text-align:right}
.nbv-cards td::before{content:attr(data-label);color:var(--nb-muted-fg);font-size:var(--nb-text-xs);text-align:left;flex:none}
.nbv-wrap.nbv-cards .nb-table td[data-label="Extension"]{display:block;text-align:left}
.nbv-cards td[data-label="Extension"]::before,.nbv-cards td[data-label=""]::before{display:none}
.nbv-cards td[data-label="Actions"],.nbv-cards td[data-label=""]{justify-content:flex-start}
.nbv-row-actions{min-width:0}
.nbv-cards .nb-select{min-width:0}
}
@media (min-width:641px){.nbv-cards .nb-table td{padding-top:8px;padding-bottom:8px}}
.nbv-bar{display:flex;gap:8px 12px;align-items:center;flex-wrap:wrap;margin:0 0 14px}
.nbv-bar .nbv-grow{max-width:26rem}
.nbv-bar .nb-input,.nbv-bar .nb-select{height:var(--nb-control-h-sm);font-size:var(--nb-text-sm)}
.nbv-chips{margin-left:auto;gap:2px;padding:2px;border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg);background:var(--nb-muted)}
.nbv-chips .nb-btn{box-shadow:none}.nbv-chips .nb-btn[aria-pressed="true"]{background:var(--nb-card);box-shadow:0 0 0 1px var(--nb-border-strong)}
.nbv-count{color:var(--nb-muted-fg);font-variant-numeric:tabular-nums;font-weight:500}
.nbv-fold{margin:0 0 12px;border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg);background:var(--nb-card)}
.nbv-fold-sum{display:flex;align-items:center;gap:8px;min-height:44px;padding:0 14px;cursor:pointer;list-style:none;font-weight:600;font-size:var(--nb-text-sm)}
.nbv-fold-sum::-webkit-details-marker{display:none}
.nbv-fold-sum:focus-visible{outline:2px solid var(--nb-focus,var(--nb-primary));outline-offset:-2px;border-radius:var(--nb-radius-lg)}
.nbv-fold[open]>.nbv-fold-sum svg{transform:rotate(90deg)}
.nbv-fold-body{padding:0 10px 4px}
.nbv-group{margin:0 0 18px}.nbv-group-h{font-size:var(--nb-text-sm);font-weight:600;margin:14px 0 8px}
.nbv-status{display:inline-block;width:7px;height:7px;margin-right:8px;vertical-align:middle}
.nbv-pol{color:var(--nb-muted-fg);white-space:nowrap}.nbv-act{width:1%;white-space:nowrap}.nbv-act .nbv-actions{justify-content:flex-end;flex-wrap:nowrap}
.nbv-got{display:inline-flex;align-items:center;gap:5px;color:var(--nb-muted-fg);font-size:var(--nb-text-sm)}.nbv-got svg{color:var(--nb-success)}
@media (max-width:640px){.nbv-cards .nbv-pol{white-space:normal}.nbv-cards .nbv-act .nbv-actions{justify-content:flex-start;flex-wrap:wrap}}
.nbv-sig{display:inline-flex;align-items:center;gap:5px;margin-left:6px;white-space:nowrap}
.nbv-sig .nb-dot{width:6px;height:6px;box-shadow:none!important}
.nbv-perms{margin:6px 0;padding:0;list-style:none;display:grid;gap:6px}
.nbv-perms li{display:flex;gap:8px;align-items:baseline;flex-wrap:wrap;padding:6px 10px;border:1px solid var(--nb-border);border-radius:var(--nb-radius);background:var(--nb-muted)}
.nbv-check{display:flex;gap:8px;align-items:flex-start;margin:12px 0;cursor:pointer}
.nbv-check input{width:16px;height:16px;margin:2px 0 0;accent-color:var(--nb-primary);flex:none}
.nbv-check input.nb-switch{width:34px;height:20px;margin:0}
.nbv .nb-empty{margin-bottom:16px}
.nbv-actions{display:flex;gap:6px;flex-wrap:wrap}
.nbv-wrap{overflow:auto;border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg);background:var(--nb-card);box-shadow:var(--nb-shadow-1)}
.nbv-wrap .nb-select{min-width:8.5rem}
.nbv-wrap .nb-table th:first-child,.nbv-wrap .nb-table td:first-child{padding-left:16px}
.nbv-sub{display:block;font-size:var(--nb-text-xs);color:var(--nb-muted-fg);margin-top:2px;overflow-wrap:anywhere}
.nbv-title{font-weight:600}
.nbv-loading{padding:16px;border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg);background:var(--nb-card)}
/* sections and status dots (Home) */
.nb-section { display: grid; gap: 10px; margin-bottom: 28px; align-content: start; }
.nb-section-head { display: flex; align-items: center; gap: 10px; min-height: 30px; }
.nb-section-title { margin: 0; font-size: var(--nb-text-sm); font-weight: 600; letter-spacing: -.005em; }
.nb-section-sub { color: var(--nb-muted-fg); font-size: var(--nb-text-xs); margin-left: auto; }
.nb-dot { width: 8px; height: 8px; border-radius: 50%; flex: none; background: var(--nb-muted-fg); opacity: .55; display: inline-block; } /* neutral: visible on the card in both themes */
.nb-dot[data-tone] { opacity: 1; }
.nb-dot[data-tone="neutral"] { opacity: .55; }
.nb-dot[data-state="checking"] { animation: nbh-pulse 1.2s ease-in-out infinite; }
@keyframes nbh-pulse { 50% { opacity: .25; } }
@media (prefers-reduced-motion: reduce) { .nb-dot[data-state="checking"] { animation: none; } }
.nb-dot[data-tone="success"] { background: var(--nb-success); box-shadow: 0 0 0 3px color-mix(in srgb, var(--nb-success) 18%, transparent); }
.nb-dot[data-tone="warning"] { background: var(--nb-warning); box-shadow: 0 0 0 3px color-mix(in srgb, var(--nb-warning) 18%, transparent); }
.nb-dot[data-tone="danger"] { background: var(--nb-danger); box-shadow: 0 0 0 3px color-mix(in srgb, var(--nb-danger) 18%, transparent); }
/* Home */
.nbh{max-width:68rem}
.nbh-head{display:flex;gap:16px;align-items:flex-start;justify-content:space-between;flex-wrap:wrap;margin-bottom:24px}
.nbh-head .nb-page-desc{margin-top:4px}
.nbh-chain{margin:0 0 12px;padding:8px 12px;border:1px solid var(--nb-danger);border-radius:6px;color:var(--nb-danger)}
.nbh-firing{font-weight:600;color:var(--nb-danger)}
.nbh-firing-word{color:inherit;text-decoration:underline}
.nbh-firing[data-tone="ok"]{color:var(--nb-muted-fg);font-weight:500}
.nbh-firing[data-tone="warning"]{color:var(--nb-warning-fg,var(--nb-fg))}
.nbh-actions{display:flex;gap:8px;flex-wrap:wrap}
.nbh-actions .nb-kbd{margin-left:4px}
.nbh-signals{display:grid;grid-template-columns:repeat(auto-fit,minmax(16rem,1fr));gap:12px;margin:0 0 var(--nb-space-4,16px)}
.nbh-signal{display:flex;align-items:center;gap:12px;padding:14px 16px;border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg);background:var(--nb-card);color:var(--nb-fg);text-decoration:none;transition:border-color var(--nb-dur-1) var(--nb-ease),background var(--nb-dur-1) var(--nb-ease)}
.nbh-signal:hover{border-color:var(--nb-border-strong);background:var(--nb-hover)}
.nbh-signal:focus-visible{outline:2px solid var(--nb-ring);outline-offset:2px}
.nbh-signal .nbh-sub{white-space:normal}
.nbh-col{display:flex;flex-direction:column;gap:8px;min-width:0}
.nbh-list .nb-btn.nbh-keyrow{width:100%;height:auto;justify-content:flex-start;border:0;border-radius:0;text-align:left;font-weight:inherit}
.nbh-grid{display:grid;grid-template-columns:minmax(0,3fr) minmax(0,2fr);gap:8px 32px;align-items:start}
.nbh-grid>section:last-child{grid-column:1/-1}
@media (max-width:900px){.nbh-grid{grid-template-columns:minmax(0,1fr)}}
.nbh-quiet{margin:0;color:var(--nb-muted-fg);font-size:var(--nb-text-xs);padding:2px 2px 0}
.nbh-list,.nbh-apps,.nbh-steps{list-style:none;margin:0;padding:0}
.nbh-list{border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg);background:var(--nb-card);overflow:hidden}
.nbh-list>li+li{border-top:1px solid var(--nb-border)}
.nbh-list{container-type:inline-size}
.nbh-list a,.nbh-row{display:flex;align-items:center;gap:12px;padding:10px 14px;color:inherit;text-decoration:none;transition:background var(--nb-dur-1) var(--nb-ease)}
.nbh-list a:hover,.nbh-app:hover{background:var(--nb-hover)}
.nbh-list a:focus-visible,.nbh-app:focus-visible{outline:2px solid var(--nb-ring);outline-offset:-2px}
.nbh-ico{width:28px;height:28px;border-radius:8px;display:inline-flex;align-items:center;justify-content:center;background:var(--nb-accent);color:var(--nb-accent-fg);flex:none}
.nbh-main{display:flex;flex-direction:column;min-width:0;flex:1}
.nbh-title{font-weight:550;font-size:var(--nb-text-sm);display:flex;gap:8px;align-items:center;min-width:0}
.nbh-name{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;min-width:0}
.nbh-sub{color:var(--nb-muted-fg);font-size:var(--nb-text-xs);overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.nbh-meta{color:var(--nb-muted-fg);font-size:var(--nb-text-xs);white-space:nowrap;font-variant-numeric:tabular-nums}
.nbh-meta[data-state="fail"]{color:var(--nb-danger);white-space:normal;max-width:14rem;text-align:right}
.nbh-meta[data-state="ok"]{color:var(--nb-muted-fg)}
@container (max-width:520px){.nbh-row{flex-wrap:wrap;row-gap:2px}.nbh-row .nbh-meta{flex-basis:100%;padding-left:20px;text-align:left;max-width:none;white-space:normal}.nbh-meta:empty{display:none}}
.nbh-head-actions{display:inline-flex;align-items:center;gap:4px}
.nbh-empty{display:flex;gap:12px;align-items:center;padding:14px;border:1px dashed var(--nb-border-strong);border-radius:var(--nb-radius-lg);background:var(--nb-card)}
.nbh-empty>div{display:flex;flex-direction:column;flex:1;min-width:0;font-size:var(--nb-text-sm)}
.nbh-empty span{color:var(--nb-muted-fg);font-size:var(--nb-text-xs)}
.nbh-stats{display:grid;grid-template-columns:repeat(2,1fr);gap:8px}
.nbh-stat{display:flex;flex-direction:column;padding:12px 14px;border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg);background:var(--nb-card)}
.nbh-stat-n{font-size:var(--nb-text-2xl);font-weight:650;letter-spacing:-.02em;line-height:1.1;font-variant-numeric:tabular-nums}
.nbh-stat-l{color:var(--nb-muted-fg);font-size:var(--nb-text-xs)}
.nbh-stat[data-tone="warning"] .nbh-stat-n{color:var(--nb-warning)}
.nbh-apps{display:grid;grid-template-columns:repeat(auto-fill,minmax(11rem,1fr));gap:8px}
.nbh-apps .nbh-app{display:flex;align-items:center;gap:10px;padding:10px 12px;border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg);background:var(--nb-card);color:var(--nb-fg);text-decoration:none;font-size:var(--nb-text-sm);transition:border-color var(--nb-dur-1) var(--nb-ease),transform var(--nb-dur-1) var(--nb-ease)}
.nbh-apps .nbh-app:hover{border-color:var(--nb-border-strong);transform:translateY(-1px)}
.nbh-apps .nbh-app:focus-visible{outline:2px solid var(--nb-ring);outline-offset:2px}
.nbh-start{padding:16px 18px;border:1px solid var(--nb-border);border-radius:var(--nb-radius-xl);background:radial-gradient(90% 140% at 0% 0%,color-mix(in srgb,var(--nb-primary) 8%,var(--nb-card)),var(--nb-card) 60%);margin-bottom:28px}
.nbh-start-actions{margin-left:auto;display:inline-flex;gap:4px;align-items:center;flex-wrap:wrap;justify-content:flex-end}
.nbh-start .nb-section-head .nb-section-sub{margin-left:0}
.nbh-start[data-compact="true"]{padding:8px 12px;gap:0}
.nbh-start .nb-section-head{flex-wrap:wrap;row-gap:4px}
.nbh-start .nb-section-title,.nbh-start-count{white-space:nowrap}
.nbh-progress-inline{width:7rem;flex:none}
@media (max-width:600px){.nbh-progress-inline{display:none}}
.nbh-progress{height:4px;border-radius:2px;background:var(--nb-muted);overflow:hidden}
.nbh-progress span{display:block;height:100%;background:var(--nb-primary);border-radius:2px;transition:width var(--nb-dur-3) var(--nb-ease)}
.nbh-steps{display:grid;gap:2px;margin-top:6px}
.nbh-steps li{display:flex;align-items:center;gap:12px;padding:8px 0}
.nbh-check{width:22px;height:22px;border-radius:50%;flex:none;display:inline-flex;align-items:center;justify-content:center;font-size:var(--nb-text-2xs);font-weight:650;border:1.5px solid var(--nb-border-strong);color:var(--nb-muted-fg)}
.nbh-steps li[data-done="true"] .nbh-check{background:var(--nb-success);border-color:var(--nb-success);color:var(--nb-card)}
.nbh-steps li[data-done="true"] .nbh-step-title{color:var(--nb-muted-fg);font-weight:500}
.nbh-steps li[data-done="true"] .nbh-step-text{display:none}
.nbh-step-body{display:flex;flex-direction:column;flex:1 1 14rem;min-width:0}
.nbh-step-title{font-weight:600;font-size:var(--nb-text-sm)}
.nbh-step-text{color:var(--nb-muted-fg);font-size:var(--nb-text-xs)}
@media (max-width:600px){.nbh-steps li{flex-wrap:wrap}.nbh-steps li .nb-btn{margin-left:34px}}
.nbv-tip{display:flex;gap:6px;align-items:center;flex-wrap:wrap}
.nbv-hub{display:grid;grid-template-columns:15rem minmax(0,1fr);gap:24px;align-items:start}
.nbv-hubnav{display:flex;flex-direction:column;gap:2px;padding:8px;background:var(--nb-card);border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg)}
.nbv-hubgroup{margin:10px 8px 2px;font-size:var(--nb-text-xs);font-weight:600;text-transform:uppercase;letter-spacing:.06em;color:var(--nb-muted-fg)}.nbv-hubgroup:first-child{margin-top:2px}
.nbv-hubtab{font:inherit;font-size:var(--nb-text-sm);text-align:left;padding:7px 10px;border:0;border-radius:var(--nb-radius);background:none;color:var(--nb-fg);cursor:pointer}
.nbv-hubtab:hover{background:var(--nb-hover)}.nbv-hubtab[aria-selected=true]{background:var(--nb-accent);color:var(--nb-accent-fg);font-weight:600}
.nbv-hubtab:focus-visible{outline:2px solid var(--nb-ring);outline-offset:-2px}
.nbv-hubpanel{min-width:0;padding:16px 20px;background:var(--nb-card);border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg)}
.nbv-hubtitle{margin:0;font-size:var(--nb-text-lg)}.nbv-hubhint{margin:2px 0 14px}
.nbv-facts{display:grid;grid-template-columns:repeat(auto-fill,minmax(14rem,1fr));gap:10px 20px;margin:0 0 14px}.nbv-facts div{display:flex;flex-direction:column;gap:2px}
.nbv-facts dt{font-size:var(--nb-text-xs);color:var(--nb-muted-fg);font-weight:550}.nbv-facts dd{margin:0;overflow-wrap:anywhere}
.nbv-choice{border:0;margin:0 0 16px;padding:0;display:flex;flex-direction:column;gap:6px}.nbv-choice legend{font-weight:600;padding:0;margin-bottom:6px}.nbv-seg{display:flex;gap:6px;flex-wrap:wrap}
.nbv-segbtn{font:inherit;font-size:var(--nb-text-sm);padding:5px 14px;border:1px solid var(--nb-border-strong);border-radius:var(--nb-radius);background:var(--nb-card);color:var(--nb-fg);cursor:pointer}
.nbv-segbtn:hover{background:var(--nb-hover)}.nbv-segbtn[aria-pressed=true]{background:var(--nb-accent);color:var(--nb-accent-fg);border-color:var(--nb-accent-fg);font-weight:600}
.nbv-segbtn:focus-visible{outline:2px solid var(--nb-ring);outline-offset:1px}
.nbv-key{display:flex;gap:10px;align-items:flex-end;flex-wrap:wrap;margin-top:8px}.nbv-key .nb-field{min-width:18rem;flex:1;max-width:28rem}
@media print{.nbv-hubnav{display:none !important}.nbv-hub{display:block}} /* X25.p42-2: the tab list is navigation; the open section prints */
@media (max-width:760px){.nbv-hub{grid-template-columns:minmax(0,1fr)}.nbv-hubnav{flex-direction:row;flex-wrap:wrap}.nbv-hubgroup{display:none}}
.nbv-h3{margin:14px 0 6px;font-size:var(--nb-text-sm)}.nbv-scopes{margin:0 0 14px;padding-left:18px;display:flex;flex-direction:column;gap:4px}
.nbv-links{list-style:none;margin:0 0 14px;padding:0;display:grid;grid-template-columns:repeat(auto-fill,minmax(16rem,1fr));gap:8px}.nbv-links li{display:flex;flex-direction:column;gap:2px;padding:10px 12px;border:1px solid var(--nb-border);border-radius:var(--nb-radius)}.nbv-links .nb-link{font-weight:600}
.nbv-strip{list-style:none;margin:0 0 14px;padding:0;display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:12px}
.nbv-strip li{display:flex;flex-direction:column;gap:2px;padding:10px 14px;background:var(--nb-card);border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg)}
.nbv-k,.nbv-s{font-size:var(--nb-text-xs);color:var(--nb-muted-fg)}.nbv-k{font-weight:550}.nbv-v{font-size:var(--nb-text-2xl);font-weight:650;line-height:1.1;font-variant-numeric:tabular-nums}
.nbv-cols{display:grid;grid-template-columns:minmax(0,1fr) 19rem;gap:20px;align-items:start}.nbv-main{min-width:0}
.nbv-side{display:flex;flex-direction:column;gap:8px;padding:14px 16px;background:var(--nb-card);border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg);font-size:var(--nb-text-sm)}
.nbv-side ol{margin:0;padding-left:18px;display:flex;flex-direction:column;gap:4px}
.nbv-sh{margin:0;font-size:var(--nb-text-xs);font-weight:600;text-transform:uppercase;letter-spacing:.06em;color:var(--nb-muted-fg)}
@media (max-width:1000px){.nbv-cols{grid-template-columns:minmax(0,1fr)}}
@media (max-width:640px){.nbv-strip{grid-template-columns:repeat(2,minmax(0,1fr))}}
.nbv-ext-grid{display:grid;gap:10px;grid-template-columns:repeat(auto-fill,minmax(min(100%,27rem),1fr))}
.nbv-ext-grid .nb-card-body{padding-top:8px;padding-bottom:10px}
.nbv-ext-grid .nb-card-body p{display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden}
.nbv-ext-grid .nbv-ext-meta{margin-top:4px}
.nbv-ext-head{display:flex;gap:12px;align-items:center;justify-content:space-between;flex-wrap:wrap}
.nbv-ext-meta{display:flex;gap:6px;align-items:center;flex-wrap:wrap;margin-top:8px}
.nbv-detail pre{margin:6px 0 0;padding:8px 10px;max-width:36rem;overflow:auto;font-family:var(--nb-mono);font-size:var(--nb-text-xs);background:var(--nb-muted);border:1px solid var(--nb-border);border-radius:var(--nb-radius)}
.nbv-detail summary{cursor:pointer;color:var(--nb-link);font-size:var(--nb-text-sm)}
/* sign-in and setup */
.nbv-auth{min-height:100vh;min-height:100dvh;display:flex;flex-direction:column;gap:20px;align-items:center;justify-content:center;padding:24px 16px;background:radial-gradient(60rem 30rem at 50% -10%,color-mix(in srgb,var(--nb-primary) 14%,transparent),transparent),var(--nb-bg)}
.nbv-auth-card{width:min(26rem,100%);padding:32px;border:1px solid var(--nb-border);border-radius:var(--nb-radius-xl);background:var(--nb-card);box-shadow:var(--nb-shadow-2);display:grid;gap:16px}
.nbv-auth-brand{display:flex;flex-direction:column;align-items:center;gap:10px;text-align:center}
.nbv-auth-brand .nb-brand-mark{width:44px;height:44px;border-radius:13px}
.nbv-auth-title{margin:0;font-size:var(--nb-text-2xl);font-weight:650;letter-spacing:-.025em}
.nbv-auth-sub{margin:0;color:var(--nb-muted-fg);font-size:var(--nb-text-sm);max-width:34ch;text-wrap:balance}
.nbv-auth-title{text-wrap:balance}
.nbv-auth form{display:grid;gap:14px}
.nbv-auth .nb-alert{margin:0}
.nbv-auth-body{display:grid;gap:14px}
.nbv-pw{position:relative}
.nbv-pw .nb-input{padding-right:40px}
.nbv-pw-toggle{position:absolute;right:4px;top:24px;width:32px;height:32px;display:inline-flex;align-items:center;justify-content:center;border:0;border-radius:var(--nb-radius);background:transparent;color:var(--nb-muted-fg);cursor:pointer}
.nbv-pw:has(.nb-error,.nb-hint) .nbv-pw-toggle{top:24px}
.nbv-pw-toggle:hover{color:var(--nb-fg);background:var(--nb-hover)}
.nbv-pw-toggle:focus-visible{outline:2px solid var(--nb-ring);outline-offset:0}
.nbv-auth-foot{display:flex;gap:8px;align-items:center;font-size:var(--nb-text-xs);color:var(--nb-muted-fg)}

.nbv-auth-foot a:hover{color:var(--nb-fg);text-decoration:underline}
.nbv-divider{display:flex;align-items:center;gap:12px;color:var(--nb-muted-fg);font-size:var(--nb-text-xs)}
.nbv-divider::before,.nbv-divider::after{content:"";flex:1;height:1px;background:var(--nb-border)}
.nbv-auth-foot{text-align:center;color:var(--nb-muted-fg);font-size:var(--nb-text-xs);margin:0}
/* X25.54: touch targets, every control at least 40 px on a phone (the runner's minTarget budget) */
@media (max-width:640px){.nb-section-head a.nb-link-quiet{display:inline-flex;align-items:center;min-height:40px;padding-block:8px;box-sizing:border-box}.nbv-hubtab{min-height:40px}.nbv-auth-foot a{display:inline-flex;align-items:center;min-height:40px}}
/* G9.2: the generated settings form */
.nbx{display:grid;gap:12px;max-width:44rem}.nbx-prop{display:grid;gap:4px;padding:12px 0;border-top:1px solid var(--nb-border)}.nbx-prop:first-of-type{border-top:0}
.nbx-hint{margin:0;font-size:var(--nb-text-sm);overflow-wrap:anywhere}.nbx-meta{margin:2px 0 0;display:flex;flex-wrap:wrap;gap:6px;align-items:center}.nbx-meta .nb-btn{margin-left:auto}/* X25.p33-5: Reset to default sits at the right end of the chip row, and stays right aligned when the row wraps */
.nbx-area{min-height:6rem;font-family:var(--nb-mono);resize:vertical}.nbx-actions{display:flex;flex-wrap:wrap;gap:8px;align-items:center;margin-top:12px}.nbx-ok{margin:8px 0;color:var(--nb-success,var(--nb-fg));font-weight:600}
@media (max-width:640px){.nbx-actions .nb-btn,.nbx-meta .nb-btn{min-height:40px}}
`;
