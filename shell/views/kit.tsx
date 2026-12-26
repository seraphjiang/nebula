// Small shared pieces for the screens: async loading, error text, permission lists.
import type { ComponentChildren } from "preact";
import { useCallback, useEffect, useRef, useState } from "preact/hooks";
import { Alert as UiAlert, Badge, Button, Skeleton } from "@nebula/ui";
import { describeError } from "./api";
import { describePermission } from "./logic";

export interface Async<T> { data?: T; error?: string; loading: boolean; reload(): void; set(v: T): void }
/** Runs `fn` on mount and whenever `deps` change; a stale result never overwrites a newer one. */
export function useAsync<T>(fn: () => Promise<T>, deps: unknown[]): Async<T> {
  const [st, setSt] = useState<{ data?: T; error?: string; loading: boolean }>({ loading: true });
  const [n, setN] = useState(0);
  const seq = useRef(0);
  useEffect(() => {
    const my = ++seq.current;
    setSt((s) => ({ ...s, loading: true, error: undefined }));
    fn().then((data) => { if (my === seq.current) setSt({ data, loading: false }); },
      (e) => { if (my === seq.current) setSt({ error: describeError(e), loading: false }); });
    return () => { seq.current++; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, n]);
  const reload = useCallback(() => setN((x) => x + 1), []);
  return { ...st, reload, set: (v: T) => setSt({ data: v, loading: false }) };
}

export const Alert = (p: { children: ComponentChildren; tone?: "error" | "info" }) =>
  <UiAlert tone={p.tone === "info" ? "info" : "danger"}>{p.children}</UiAlert>;

/** Placeholder for a table or list while it loads (announced once as a status). */
export function Loading(p: { rows?: number }) {
  return <div role="status" aria-label="Loading" class="nbv-loading"><Skeleton lines={p.rows ?? 4} /></div>;
}

export function PermList(p: { perms: readonly string[]; mark?: readonly string[]; empty?: string }) {
  if (!p.perms.length) return <p class="nbv-muted">{p.empty ?? "No permissions requested."}</p>;
  return (
    <ul class="nbv-perms">
      {p.perms.map((x) => (
        <li key={x}><code>{x}</code> <span class="nbv-muted">{describePermission(x)}</span>{p.mark?.includes(x) && <> <Badge tone="warning">new</Badge></>}</li>
      ))}
    </ul>
  );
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
.nbv-row{display:flex;gap:12px;align-items:flex-end;flex-wrap:wrap;margin:0 0 16px}
.nbv-row>.nb-field{min-width:12rem}.nbv-grow{flex:1;min-width:12rem}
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
.nbv-tiles{list-style:none;margin:0 0 20px;padding:0;display:grid;grid-template-columns:repeat(auto-fill,minmax(15rem,1fr));gap:12px}
.nbv-tile{display:grid;grid-template-columns:auto 1fr;gap:2px 12px;align-items:center;padding:14px 16px;border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg);background:var(--nb-card);color:var(--nb-fg);text-decoration:none;box-shadow:var(--nb-shadow-1);transition:border-color var(--nb-dur-1) var(--nb-ease),box-shadow var(--nb-dur-1) var(--nb-ease)}
.nbv-tile:hover{border-color:var(--nb-primary);box-shadow:var(--nb-shadow-2)}
.nbv-tile:focus-visible{outline:2px solid var(--nb-ring);outline-offset:2px}
.nbv-tile-icon{grid-row:span 2;width:36px;height:36px;border-radius:10px;display:inline-flex;align-items:center;justify-content:center;background:var(--nb-accent);color:var(--nb-accent-fg)}
.nbv-tile-title{font-weight:600}
.nbv-tip{display:flex;gap:6px;align-items:center;flex-wrap:wrap}
.nbv-ext-grid{display:grid;gap:12px}
.nbv-ext-head{display:flex;gap:12px;align-items:center;justify-content:space-between;flex-wrap:wrap}
.nbv-ext-meta{display:flex;gap:6px;align-items:center;flex-wrap:wrap;margin-top:8px}
.nbv-detail pre{margin:6px 0 0;padding:8px 10px;max-width:36rem;overflow:auto;font-family:var(--nb-mono);font-size:var(--nb-text-xs);background:var(--nb-muted);border:1px solid var(--nb-border);border-radius:var(--nb-radius)}
.nbv-detail summary{cursor:pointer;color:var(--nb-link);font-size:var(--nb-text-sm)}
/* datasource form */
.nbv-form{display:grid;gap:12px}
.nbv-ta{font-family:var(--nb-mono);height:auto;min-height:4.5rem;resize:vertical}
.nbv-secrets{border:1px dashed var(--nb-border-strong);border-radius:var(--nb-radius);padding:10px 12px;display:grid;gap:12px;margin:0}
.nbv-secrets legend{font-size:var(--nb-text-sm);font-weight:600;padding:0 6px}
.nbv-prefill{border:1px solid var(--nb-warning-border);background:var(--nb-warning-bg);border-radius:var(--nb-radius);padding:10px 12px;display:grid;gap:6px;font-size:var(--nb-text-sm)}
.nbv-prefill ul{margin:0;padding-left:18px}.nbv-prefill code{font-family:var(--nb-mono);word-break:break-all}
.nbv-inline{margin:4px 0 0;font-size:var(--nb-text-xs)}
/* sign-in and setup */
.nbv-auth{min-height:100vh;min-height:100dvh;display:flex;align-items:center;justify-content:center;padding:24px 16px;background:radial-gradient(60rem 30rem at 50% -10%,color-mix(in srgb,var(--nb-primary) 14%,transparent),transparent),var(--nb-bg)}
.nbv-auth-card{width:min(25rem,100%);padding:28px;border:1px solid var(--nb-border);border-radius:var(--nb-radius-xl);background:var(--nb-card);box-shadow:var(--nb-shadow-2);display:grid;gap:16px}
.nbv-auth-brand{display:flex;flex-direction:column;align-items:center;gap:10px;text-align:center}
.nbv-auth-brand .nb-brand-mark{width:44px;height:44px;border-radius:13px}
.nbv-auth-title{margin:0;font-size:var(--nb-text-xl);font-weight:650;letter-spacing:-.015em}
.nbv-auth-sub{margin:0;color:var(--nb-muted-fg);font-size:var(--nb-text-sm);max-width:30ch}
.nbv-auth form{display:grid;gap:14px}
.nbv-auth .nb-alert{margin:0}
.nbv-divider{display:flex;align-items:center;gap:12px;color:var(--nb-muted-fg);font-size:var(--nb-text-xs)}
.nbv-divider::before,.nbv-divider::after{content:"";flex:1;height:1px;background:var(--nb-border)}
.nbv-auth-foot{text-align:center;color:var(--nb-muted-fg);font-size:var(--nb-text-xs);margin:0}
`;
