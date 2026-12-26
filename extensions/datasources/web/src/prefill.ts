// Hand-off of a half-filled "add data source" form from a script or the assistant to the person who must type the credentials.
// It lives in this module's memory (read once, then cleared) and never in the URL: a link must not be able to fill the form
// (R9-02), and settings in a URL end up in history, server logs and referrers (R9-03). The form still treats everything here as
// untrusted: endpoint fields must be confirmed by the person before the credential fields work.
export interface Prefill { type: string; name: string; config: Record<string, unknown>; default: boolean }
const MAX_JSON = 4096;
let pending: Prefill | null = null;

export function stashPrefill(p: Prefill): void {
  if (JSON.stringify(p).length > MAX_JSON) throw new Error("the prefilled settings are too large");
  if (typeof p.type !== "string" || !/^[a-z0-9-]{1,64}$/.test(p.type)) throw new Error("invalid data source type");
  const config = p.config && typeof p.config === "object" && !Array.isArray(p.config) ? p.config : {};
  pending = { type: p.type, name: String(p.name ?? "").slice(0, 200), config, default: p.default === true };
}
/** Reads and clears the hand-off. */
export function takePrefill(): Prefill | null { const p = pending; pending = null; return p; }
