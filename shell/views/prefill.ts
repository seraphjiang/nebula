// Hand-off of a half-filled "add data source" form from a script or the assistant to the person who must type the credentials.
// It goes through sessionStorage (one tab, read once, then deleted) and never through the URL: a link must not be able to fill the form
// (R9-02), and settings in a URL end up in history, server logs and referrers (R9-03). The form still treats everything here as
// untrusted: endpoint fields must be confirmed by the person before the credential fields work.
export interface Prefill { type: string; name: string; config: Record<string, unknown>; default: boolean }
export const PREFILL_KEY = "nebula.datasource.prefill";
const MAX_JSON = 4096;

export function stashPrefill(p: Prefill): void {
  const s = JSON.stringify({ type: p.type, name: p.name, config: p.config, default: p.default });
  if (s.length > MAX_JSON) throw new Error("the prefilled settings are too large");
  try { sessionStorage.setItem(PREFILL_KEY, s); } catch { throw new Error("cannot hand the form to the page (browser storage is blocked)"); }
}

/** Reads and deletes the hand-off. Anything malformed is ignored; the values are bounded. */
export function takePrefill(): Prefill | null {
  let raw: string | null = null;
  try { raw = sessionStorage.getItem(PREFILL_KEY); sessionStorage.removeItem(PREFILL_KEY); } catch { return null; }
  if (!raw || raw.length > MAX_JSON) return null;
  try {
    const j = JSON.parse(raw) as Record<string, unknown>;
    if (typeof j.type !== "string" || !/^[a-z0-9-]{1,64}$/.test(j.type)) return null;
    const config = j.config && typeof j.config === "object" && !Array.isArray(j.config) ? (j.config as Record<string, unknown>) : {};
    return { type: j.type, name: typeof j.name === "string" ? j.name.slice(0, 200) : "", config, default: j.default === true };
  } catch { return null; }
}
