// G5.1: activation events. An extension's manifest may say when its web code is needed (`activationEvents`); the shell then loads it on the first such
// event instead of at boot. Absent, empty, `*`, or nothing valid means "at boot", which is what every extension did before, so old manifests keep working.
// The server checks the same shapes (schema/extension.manifest.schema.json, core/server/manifest); the shell reads them again because it never trusts a boot answer.
//   onRoute:/path           the page /path (or anything under it) is opened and no registered route answers it
//   onCommand:<id>          the command <id> is chosen (palette, top bar, script); the shell lists it from the manifest before the code is loaded
//   onDatasourceType:<type> a data source of that type is selected
// An extension that provides extension points is always loaded at boot: other extensions rely on what it registers.
export type Trigger = { kind: "route"; prefix: string } | { kind: "command"; id: string } | { kind: "datasource"; type: string };
export interface Plan { eager: boolean; triggers: Trigger[] }

export const MAX_EVENTS = 16;
const ROUTE = /^\/[A-Za-z0-9._~:{}-]+(\/[A-Za-z0-9._~:{}-]+)*$/, CMD = /^[a-z0-9][a-z0-9_.-]{0,63}$/, DS = /^[a-z0-9][a-z0-9_-]{0,63}$/;

/** Reads `activationEvents`. Anything that is not a clean list of known events loads at boot (the safe default); a list with `*` too. */
export function planOf(events: unknown, provides = false): Plan {
  const eager: Plan = { eager: true, triggers: [] };
  if (provides || !Array.isArray(events) || events.length === 0 || events.length > MAX_EVENTS) return eager;
  const out: Trigger[] = [];
  for (const e of events) {
    if (typeof e !== "string" || e.length > 160) return eager;
    if (e === "*") return eager;
    const i = e.indexOf(":"), k = e.slice(0, i), v = e.slice(i + 1);
    if (i < 0) return eager;
    if (k === "onRoute" && ROUTE.test(v) && !v.split("/").some((s) => s === "." || s === "..")) out.push({ kind: "route", prefix: v });
    else if (k === "onCommand" && CMD.test(v)) out.push({ kind: "command", id: v });
    else if (k === "onDatasourceType" && DS.test(v)) out.push({ kind: "datasource", type: v });
    else return eager; // an event this shell does not know: do not guess, load it as before
  }
  return { eager: false, triggers: out };
}

/** Whether an opened path is the prefix itself or below it (segment wise: /reports does not match /reports2). `:param` segments match any one segment. */
export function routeMatches(prefix: string, path: string): boolean {
  const p = prefix.split("/"), q = path.split("?")[0]!.split("#")[0]!.replace(/\/+$/, "").split("/");
  if (q.length < p.length) return false;
  return p.every((seg, i) => (seg.startsWith(":") && seg.length > 1 ? q[i] !== "" : seg === q[i]));
}
