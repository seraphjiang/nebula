// Small shared pieces for the screens: async loading, error text, permission lists.
import type { ComponentChildren } from "preact";
import { useCallback, useEffect, useRef, useState } from "preact/hooks";
import { Badge, Button } from "@nebula/ui";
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
  <div class={"nbv-alert" + (p.tone === "info" ? " nbv-info" : "")} role={p.tone === "info" ? "status" : "alert"}>{p.children}</div>;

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
    <Button variant="outline" onClick={p.onCancel} disabled={p.busy}>Cancel</Button>
    <Button variant={p.danger ? "danger" : "primary"} onClick={p.onOk} disabled={p.busy || p.disabled}>{p.busy ? "Working..." : p.ok}</Button>
  </>;
}

export const VIEWS_CSS = `
:host{contain:none} /* built-in views own modal dialogs (position:fixed), which layout containment would trap */
.nbv{padding:0;color:var(--nb-fg);font:14px/1.5 var(--nb-font);max-width:72rem}
.nbv h2{margin:0 0 4px;font-size:20px}.nbv h3{margin:16px 0 6px;font-size:15px}
.nbv-muted{color:var(--nb-muted-fg)}.nbv-row{display:flex;gap:8px;align-items:flex-end;flex-wrap:wrap;margin:8px 0}
.nbv-row>.nb-field{min-width:12rem}.nbv-grow{flex:1}
.nbv-alert{border:1px solid var(--nb-danger);color:var(--nb-danger);border-radius:var(--nb-radius);padding:8px 12px;margin:8px 0}
.nbv-info{border-color:var(--nb-border);color:var(--nb-fg);background:var(--nb-muted)}
.nbv-perms{margin:6px 0;padding-left:18px}.nbv-perms li{margin:2px 0}
.nbv-check{display:flex;gap:8px;align-items:center;margin:8px 0;cursor:pointer}
.nbv-check input{width:16px;height:16px}
.nbv-actions{display:flex;gap:6px;flex-wrap:wrap}
.nbv-wrap{overflow-x:auto}
.nbv-sub{display:block;font-size:12px;color:var(--nb-muted-fg)}
.nbv-login{max-width:24rem;margin:10vh auto;padding:0 16px}
.nbv-login form{display:grid;gap:12px;margin-top:12px}
.nbv-menu{margin-top:1.5rem;padding-top:.75rem;border-top:1px solid var(--nb-border);font-size:13px}
`;
