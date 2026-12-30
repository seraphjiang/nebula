// A failed load on a screen: the sentence once, and Try again that counts down when the server asked to wait (429, Retry-After).
import { useEffect, useState } from "preact/hooks";
import { Alert, Button } from "@nebula/ui";
import type { Async } from "./kit";

export function LoadError({ a }: { a: Async<unknown> }) {
  const n = Number.isInteger(a.retryAfter) && a.retryAfter! >= 1 ? Math.min(60, a.retryAfter!) : 0;
  const [w, setW] = useState(n);
  useEffect(() => { setW(n); }, [n, a.error]);
  useEffect(() => { if (w <= 0) return; const t = setTimeout(() => setW((x) => x - 1), 1000); return () => clearTimeout(t); }, [w]);
  // as ErrorState (R125-01, R128-01): the alert text and the button label stay static; the countdown is a separate aria-hidden note, the name says the wait once
  return (
    <Alert tone="danger" actions={<><Button size="sm" variant="outline" disabled={w > 0} data-testid="retry" aria-label={w > 0 ? `Try again, available in about ${n} seconds` : undefined} onClick={a.reload}>Try again</Button>{w > 0 && <span class="nbv-muted" aria-hidden="true" data-testid="retry-wait">Available in {w}s</span>}</>}>{a.error}</Alert>
  );
}
