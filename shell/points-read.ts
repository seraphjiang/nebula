import type { ResolvedPointDTO } from "../packages/sdk/src/points";

type Items = ResolvedPointDTO[];
/**
 * Reads the extension points and hands the answer on (R165-02). Only the newest read counts: an older answer landing last must not bring back an entry
 * the newer read removed. A failed read (a refusal, the network, a 5xx) leaves no contributions, not the old ones, so a disabled contributor never stays
 * in a menu; it is tried again after `wait` ms, doubling, up to `tries` times.
 */
export function pointsReader(get: (signal: AbortSignal) => Promise<Items | null>, apply: (items: Items) => void, wait = 2000, tries = 3, limit = 8000): () => Promise<void> {
  let seq = 0, timer: ReturnType<typeof setTimeout>;
  const read = async (n = tries, w = wait): Promise<void> => {
    const mine = ++seq;
    clearTimeout(timer);
    // R166-01: a read that hangs is a failed read after `limit` ms (aborted), so the fail-closed path runs instead of leaving the old list showing.
    const ac = new AbortController(), cut = setTimeout(() => ac.abort(), limit);
    const items = await Promise.race([get(ac.signal), new Promise<null>((r) => ac.signal.addEventListener("abort", () => r(null)))]).catch(() => null);
    clearTimeout(cut);
    if (mine !== seq) return;
    apply(items ?? []);
    if (!items && n) timer = setTimeout(() => void read(n - 1, w * 2), w);
  };
  return () => read();
}

/** Reads the points now and again after every extension write (G4.1): a page shows or drops a contribution without a reload. */
export function watchPoints(url: string, headers: () => Record<string, string>, points: { setResolved(items: Items): void }): Promise<void> {
  const read = pointsReader((signal) => fetch(url, { headers: headers(), signal, credentials: "same-origin" }).then((r) => (r.ok ? r.json() : null)).then((j: { items: Items } | null) => j && j.items), (l) => points.setResolved(l));
  addEventListener("nebula:extensions-changed", () => void read());
  return read();
}
