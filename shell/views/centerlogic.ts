// Pure logic of the centers in the Store (X45.3b). Apart from logic.ts, which the initial app bundle shares: only the lazy Extensions screen needs it.
import type { CenterOffer } from "./types";

/** The key id minisign shows for a public key text (a .pub file or only its key line): the fingerprint an admin compares with the center's own page. Null when it is not a minisign key. */
export function keyFingerprint(text: string): string | null {
  const line = text.split(/\r?\n/).map((l) => l.trim()).filter((l) => l && !/^untrusted comment:/i.test(l)).pop() ?? "";
  if (!/^[A-Za-z0-9+/]{56}$/.test(line)) return null;
  let raw: string;
  try { raw = atob(line); } catch { return null; }
  if (raw.length !== 42 || raw.slice(0, 2) !== "Ed") return null;
  let out = "";
  for (let i = 9; i >= 2; i--) out += raw.charCodeAt(i).toString(16).padStart(2, "0");
  return out.toUpperCase();
}
/** "acme.", "acme, other." or one per line: the id prefixes a center may offer. Returns the clean list and the entries that are not a prefix. */
export function parseNamespaces(text: string): { ok: string[]; bad: string[] } {
  const parts = text.split(/[\s,;]+/).map((x) => x.trim().toLowerCase()).filter(Boolean);
  const ok: string[] = [], bad: string[] = [];
  for (const x of new Set(parts)) (/^[a-z0-9]+(\.[a-z0-9-]+)*\.$/.test(x) && !x.startsWith("nebula.") ? ok : bad).push(x);
  return { ok, bad };
}
/** Subscription names: the same rule as the server (a-z, 0-9, . _ -). */
export const validRegistryName = (n: string): boolean => /^[a-z0-9][a-z0-9._-]{0,62}$/.test(n);
/** Dotted numbers with an optional prerelease: 1.2.10 > 1.2.9, 1.0.0-beta < 1.0.0. */
export function compareVersions(a: string, b: string): number {
  const split = (v: string) => { const [core, pre] = v.replace(/\+.*/, "").split("-", 2); return { n: core.split(".").map((x) => parseInt(x, 10) || 0), pre }; };
  const x = split(a), y = split(b);
  for (let i = 0; i < Math.max(x.n.length, y.n.length); i++) { const d = (x.n[i] ?? 0) - (y.n[i] ?? 0); if (d) return d < 0 ? -1 : 1; }
  if (x.pre === y.pre) return 0;
  if (x.pre === undefined) return 1;
  if (y.pre === undefined) return -1;
  return x.pre < y.pre ? -1 : 1;
}
/** Which center offers which extension, and its newest version that is not revoked (a revoked version is never offered). */
export function centerOffers(subs: readonly { registry: string; items: readonly { id: string; versions: readonly { version: string; revoked?: boolean }[] }[] }[]): Map<string, CenterOffer> {
  const m = new Map<string, CenterOffer>();
  for (const s of subs) for (const e of s.items) {
    let best = "";
    for (const v of e.versions) if (!v.revoked && (!best || compareVersions(v.version, best) > 0)) best = v.version;
    if (best && !m.has(e.id)) m.set(e.id, { registry: s.registry, version: best });
  }
  return m;
}
