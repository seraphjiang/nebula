// Small shared pieces: async loading, alert, loading placeholder, dialog buttons.
import type { ComponentChildren } from "preact";
import { useCallback, useEffect, useRef, useState } from "preact/hooks";
import { Alert as UiAlert, Button, Skeleton } from "@nebula/ui";
import { describeError } from "./api";

export interface Async<T> { data?: T; error?: string; loading: boolean; reload(): void }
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
  return { ...st, reload };
}
export const Alert = (p: { children: ComponentChildren }) => <UiAlert tone="danger">{p.children}</UiAlert>;
export function Loading() { return <div role="status" aria-label="Loading" class="ds-loading"><Skeleton lines={4} /></div>; }
export function Confirm(p: { busy?: boolean; onCancel(): void; onOk(): void; ok: string; danger?: boolean }) {
  return <>
    <Button variant="outline" data-testid="dialog-cancel" onClick={p.onCancel} disabled={p.busy}>Cancel</Button>
    <Button variant={p.danger ? "danger" : "primary"} data-testid="dialog-confirm" onClick={p.onOk} disabled={p.busy}>{p.busy ? "Working..." : p.ok}</Button>
  </>;
}
