// The palette's "recent commands" list (command ids only). Scoped by tenant and user like the persisted layout, so on a shared
// browser the next person does not see what the previous one ran; cleared on sign out (R27-04).
const LEGACY = "nebula.recent";
export const recentKey = () => { try { return LEGACY + ":" + (document.documentElement.dataset.nebulaScope || "anon"); } catch { return LEGACY + ":anon"; } };

export function readRecents(): string[] {
  try { const v = JSON.parse(localStorage.getItem(recentKey()) ?? "[]"); return Array.isArray(v) ? v.filter((x): x is string => typeof x === "string").slice(0, 8) : []; } catch { return []; }
}
export function writeRecents(ids: string[]): void { try { localStorage.setItem(recentKey(), JSON.stringify(ids.slice(0, 8))); } catch { /* storage blocked */ } }
/** Removes this user's list and the old global key, and (R37-05) the data pages' trail and pivot mark, which hold the queries the person ran
 * (keys of extensions/_shared/src/journey.ts and links.ts; the tab's sessionStorage outlives a sign-out). */
export function clearRecents(): void {
  try { localStorage.removeItem(recentKey()); localStorage.removeItem(LEGACY); } catch { /* storage blocked */ }
  try { sessionStorage.removeItem("nebula.journey"); sessionStorage.removeItem("nebula.pivot"); } catch { /* storage blocked */ }
}
