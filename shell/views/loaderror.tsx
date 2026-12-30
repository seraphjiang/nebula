// A failed load on a screen: the sentence once, and Try again that counts down when the server asked to wait (429, Retry-After).
import { useEffect, useState } from "preact/hooks";
import { Alert, Button } from "@nebula/ui";
import type { Async } from "./kit";

export function LoadError({ a }: { a: Async<unknown> }) {
  const n = Number.isInteger(a.retryAfter) && a.retryAfter! >= 1 ? Math.min(60, a.retryAfter!) : 0;
  const [w, setW] = useState(n);
  useEffect(() => { setW(n); }, [n, a.error]);
  useEffect(() => { if (w <= 0) return; const t = setTimeout(() => setW((x) => x - 1), 1000); return () => clearTimeout(t); }, [w]);
  return (
    <Alert tone="danger" actions={<Button size="sm" variant="outline" disabled={w > 0} data-testid="retry" onClick={a.reload}>{w > 0 ? `Try again in ${w}s` : "Try again"}</Button>}>{a.error}</Alert>
  );
}
