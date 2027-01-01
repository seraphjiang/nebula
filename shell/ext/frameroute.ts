// R167-01, R167-02: the navigation data of a framed page (an untrusted third party page that runs in a sandboxed frame) is the one thing that crosses
// into the shell realm without the frame. It is held to one narrow rule, the same as the server's (core/server/manifest FrameRouteOK): every route
// is /pages/<the extension's id> or a path of up to three lowercase segments under it. Nothing else can match: no first-party route, no pattern
// segment, no scheme, no `//`, no dot segment. The shell checks again here because it never trusts what a boot answer carries.
export const MAX_FRAME_NAV = 8, MAX_FRAME_TITLE = 40;
const SEG = /^[a-z0-9][a-z0-9_-]{0,31}$/;

export function frameRouteOk(id: string, route: unknown): route is string {
  if (typeof route !== "string" || typeof id !== "string" || !id) return false;
  const pre = "/pages/" + id;
  if (!route.startsWith(pre)) return false;
  const rest = route.slice(pre.length);
  if (rest === "") return true;
  if (rest[0] !== "/") return false;
  const segs = rest.slice(1).split("/");
  return segs.length <= 3 && segs.every((g) => SEG.test(g));
}

export interface FrameNav { id: string; title: string; route: string; [k: string]: unknown }

/** The nav entries of a framed page the shell will list: own routes only, at most 8, a title of at most 40 characters. Everything else is dropped. */
export function frameNav(id: string, nav: readonly unknown[] | undefined): FrameNav[] {
  const out: FrameNav[] = [], seen = new Set<string>();
  for (const n of nav ?? []) {
    if (out.length >= MAX_FRAME_NAV) break;
    const o = n as Partial<FrameNav> | null;
    if (!o || typeof o !== "object" || typeof o.title !== "string" || typeof o.id !== "string" || !frameRouteOk(id, o.route) || seen.has(o.route)) continue;
    seen.add(o.route);
    out.push({ id: o.id.slice(0, 64), title: o.title.trim().slice(0, MAX_FRAME_TITLE) || "Page", route: o.route, icon: typeof o.icon === "string" ? o.icon.slice(0, 32) : undefined, adminOnly: o.adminOnly === true, ...("when" in o ? { when: typeof o.when === "string" && o.when.length <= 512 ? o.when : "(invalid)" } : {}) }); // R172-02: a `when` is kept, and one that is not a short string fails closed
  }
  return out;
}

export const MAX_FRAME_COMMANDS = 8;
/** R173-01: the key of a framed command in the shell's registry, and (with the "ext." prefix) its automation id. "/" is in neither id's charset, so two pairs such as
 * acme.reports + export.csv and acme.reports.export + csv can never meet, and none can equal a first-party id (which never has a "/"). */
export const framedCommandKey = (ext: string, cmd: string): string => ext + "/" + cmd;
export const framedAutomationId = (ext: string, cmd: string): string => "ext." + framedCommandKey(ext, cmd);
const CMD_ID = /^[a-z0-9][a-z0-9_.-]{0,63}$/;
/** G3.1 slice 2: the commands of a framed page the shell will list: an id of the usual shape, a title of at most 40 characters, at most 8, no repeats. Nothing else is read. */
export function frameCommands(cmds: readonly unknown[] | undefined): { id: string; title: string; when?: unknown }[] {
  const out: { id: string; title: string; when?: unknown }[] = [], seen = new Set<string>();
  for (const c of cmds ?? []) {
    if (out.length >= MAX_FRAME_COMMANDS) break;
    const o = c as { id?: unknown; title?: unknown; when?: unknown } | null;
    if (!o || typeof o !== "object" || typeof o.id !== "string" || !CMD_ID.test(o.id) || typeof o.title !== "string" || !o.title.trim() || seen.has(o.id)) continue;
    seen.add(o.id);
    out.push({ id: o.id, title: o.title.trim().slice(0, MAX_FRAME_TITLE), ..."when" in o ? { when: o.when } : {} });
  }
  return out;
}

/**
 * Registers one route of a framed page the way every extension does (the owner check of host.ts `put`): an own route, and never over a route that
 * another extension or the shell holds. Returns whether it was registered; a refusal is a warning, not a crash, so one bad page cannot stop the shell.
 */
export function addFrameRoute<T extends { extensionId: string }>(routes: Map<string, T>, id: string, route: unknown, make: (route: string) => T, warn: (m: string) => void = () => undefined): boolean {
  if (!frameRouteOk(id, route)) { warn(`${id}: the route ${String(route).slice(0, 60)} is not under /pages/${id}`); return false; }
  const prev = routes.get(route);
  if (prev && prev.extensionId !== id) { warn(`${route} is already registered by ${prev.extensionId}`); return false; }
  routes.set(route, make(route));
  return true;
}

/** X25.p32-1: a permission id in plain words for the consent and script dialogs ("kv" means nothing to a person). Short on purpose; the Extensions screen has the long text. */
export function plainPermission(p: string): string {
  const m = /^([a-z][a-z:-]*?)(?::(.{1,120}))?$/.exec(p);
  const k = m?.[1] ?? "", a = m?.[2];
  if (p.startsWith("kv:read:") && p.length > 8) return `read the stored data of ${p.slice(8, 68)}`; // R179-03: another extension's data, said in words
  if (p === "kv") return "keep its own small data in this workspace";
  if (p === "settings") return "read and change its own settings, as you";
  if (k === "datasource") return a === "*" ? "query all data sources" : `query the data source "${a}"`;
  if (k === "http" && a) return a === "*" ? "call any server over the network" : `call ${a} over the network`;
  if (k === "secret" && a) return a === "*" ? "use every stored secret" : `use the stored secret "${a}"`;
  if (k === "events" && a) return `listen to "${a}" events`;
  if (p === "agent:invoke") return "ask the AI assistant to act";
  if (p === "viz:render") return "see the data shown in panels of its charts";
  return `use the permission "${p.slice(0, 60)}"`;
}
/** The permissions as one plain sentence tail: "keep its own small data in this workspace, and call x over the network". R177-02: at most `max` characters, then "and N more", so the list can never push the question out of a dialog. */
export function plainPermissions(perms: readonly string[], max = 150): string {
  if (!perms.length) return "nothing beyond showing its own page";
  // R178-05: the list is sorted by risk before it is cut (secrets, network, data sources, agent first), so what a person most needs to know is never behind "and N more".
  const risk = (p: string) => (p.startsWith("secret:") ? 0 : p.startsWith("http:") ? 1 : p.startsWith("datasource:") || p.startsWith("kv:read:") ? 2 : p.startsWith("agent:") ? 3 : 4);
  const sorted = perms.map((p, i) => ({ p, i })).sort((a, b) => risk(a.p) - risk(b.p) || a.i - b.i).map((x) => x.p);
  let out = "", used = 0;
  for (const p of sorted) {
    const t = plainPermission(p), next = out ? out + ", " + t : t;
    if (used > 0 && next.length > max) break;
    out = next.length > max ? next.slice(0, max - 1) + "…" : next; used++;
  }
  const rest = sorted.slice(used);
  if (!rest.length) return out;
  const inc = [rest.some((p) => p.startsWith("secret:")) && "secret access", rest.some((p) => p.startsWith("http:")) && "network access", rest.some((p) => p.startsWith("datasource:")) && "data source access",
    rest.some((p) => p.startsWith("kv:read:")) && "other extensions' data", rest.some((p) => p.startsWith("agent:")) && "the AI assistant"].filter((x): x is string => !!x);
  return `${out}, and ${rest.length} more${inc.length ? " including " + inc.join(" and ") : ""}`;
}
/** R177-02: a part of a sentence cut on its own (an extension id has no length limit on the wire), so cutting the whole text can never remove the facts after it. */
export const clip = (s: string, n: number): string => {
  if (s.length <= n) return s;
  // X25.p34-1: cut at a word boundary when there is one in the last third, so a name is never left as "fixt…"; an id with no spaces is cut where it must be
  const cut = s.slice(0, n - 1), sp = s[n - 1] === " " ? cut.length : cut.lastIndexOf(" ");
  return (sp >= (n * 2) / 3 ? cut.slice(0, sp).trimEnd() : cut) + "…";
};

/** R177-02: the first-run question. The question and the permissions come first; every part is cut on its own, so no id or name can push them out of the dialog's text. */
export function firstRunText(name: string, id: string, perms: readonly string[]): string {
  return `It may: ${plainPermissions(perms)}. It is code of ${clip(name, 40)} (${clip(id, 60)}), a third-party page; the name of a command says nothing about what it does. You are asked once for each command.`;
}
/** R177-02: the description of a framed command in the script and agent dialog (the dialog shows the title and the automation id itself). */
export function ownerText(title: string, name: string, id: string, perms: readonly string[]): string {
  return `${clip(title, 60)}: runs third-party code that may: ${plainPermissions(perms)}. From ${clip(name, 40)} (${clip(id, 60)}).`;
}

/** R175-03: the key of a person's "yes" to run a framed command. It carries the extension's version and a hash of the permissions it holds, so an update or a new grant asks again. */
export function framedConsentKey(tenant: string, user: string, ext: string, cmd: string, version: string, perms: readonly string[]): string {
  const sorted = [...perms].sort().join(",");
  let h = 0x811c9dc5; // FNV-1a over the sorted list: enough to notice a change, not a secret
  for (let i = 0; i < sorted.length; i++) { h ^= sorted.charCodeAt(i); h = Math.imul(h, 0x01000193) >>> 0; }
  return `nebula.framedcmd:${tenant}:${user}:${framedCommandKey(ext, cmd)}:v${version}:p${h.toString(16)}`;
}
