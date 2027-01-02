// Frame host for the pages of an extension that runs isolated (G3.1, X32.2b, docs/ISOLATION.md "Pages in a frame").
//
// The server decides which extensions are framed (Extension.pageFrame: web.isolation "iframe", navigation only). The shell never imports such an
// extension's entry into its own realm. It registers the manifest's routes itself; when the person opens one it creates the sandboxed frame of the
// visualization runtime (same core owned document, same iframe attributes, same bridge, same validator: shell/viz/sandbox), sends the extension's
// bytes over the private channel, and relays what the page asks for:
//   - api: an operation id and arguments, checked against the permission to operation map the token mint returned (x-nebula-ext-permission), turned
//     into a request with the extension-bound token (never the session, never a cookie), and answered with a size capped JSON body;
//   - storage: the extension's own namespace, same token.
// Nothing else crosses: the frame sees no token, no header, no URL of the server, no identity beyond the route it was mounted for.
import type { Disposable, MountProps } from "@nebula/sdk";
import { acquireFrame, bindFrame, bundleOf, createFrame, releaseFrame, storageCall, tokenFor, type BoundFrame, type ExtOp, type SandboxDeps } from "../viz/sandbox/host";
import { readTheme } from "../../packages/ui/src/viz/theme";
import { LIMITS, type FromFrame } from "../viz/sandbox/protocol";
import { frameRouteOk, framedAutomationId, framedCommandKey } from "./frameroute";

export interface FramedExt { id: string; version: string; name: string; /** URL of the extension's entry module (the import map's @ext/<id>) */ entry: string; /** the command ids its manifest declares (G3.1 slice 2) */ commands?: string[]; /** the panel ids its manifest declares (G3.1 slice 3) */ panels?: string[] }
/** What one frame shows: a page at a route, or a panel of the agent side panel (G3.1 slice 3). The frame registers all of the extension's declared surfaces; the shell mounts this one. */
type Surface = { kind: "page"; path: string; routes: string[] } | { kind: "panel"; id: string; routes: string[] };
/** The frame's key of a panel: never a route (routes start with "/"). */
export const panelTypeId = (id: string): string => "panel:" + id;
export type PageFrameDeps = SandboxDeps & {
  /** G3.1 slice 4: what a panel's run needs from the shell. `confirm` is the shell-owned dialog (a trusted click answers it); absent: no panel runs anything. */
  confirm?(r: { id: string; label?: string; heading?: string; description: string; input: Record<string, unknown> }): Promise<boolean>;
  notify?(n: { level: string; title: string; body?: string }): void;
  /** G3.1 slice 5: `ctx.ui.navigate` of a frame. The shell's own router (an own path only) and its test for an open dialog; absent: no navigation. `gesture` is a test seam. */
  navigate?(path: string): Promise<void>;
  dialogOpen?(): boolean;
  gesture?(doc: Document): boolean;
  /** Test seam: whether the frame's own iframe has focus (default: `frameFocused`). */
  focused?(): boolean;
  /** The shell's command registry: the title shown for a framed command (with the "(third-party)" marker) is read from it by key; a command the shell did not register is refused. */
  registry?: { commands: Map<string, unknown>; routes?: ReadonlyMap<string, { extensionId: string }> };
  /** The owner text of a command for the dialog: name, id and granted permissions. */
  owner?(extId: string, title: string): string;
};
/** Where the frame document lives: the server tells it with the visualization list; absent when the sandbox runtime is off. */
export async function sandboxFrameUrl(base: string, headers: () => Record<string, string>, fetchImpl: typeof fetch): Promise<string | undefined> {
  try {
    const r = await fetchImpl(`${base}/v1/visualizations`, { headers: headers(), credentials: "same-origin" });
    if (!r.ok) return undefined;
    const j = (await r.json()) as { sandbox?: { frameUrl?: string } };
    const u = j.sandbox?.frameUrl;
    return typeof u === "string" && u.length < 2000 ? u : undefined;
  } catch { return undefined; }
}

/** Builds the request of one `api` message from the permission map. Pure: the unit test drives it with hostile input. Returns the request or the reason it is refused. */
/**
 * R167-03: what one frame may write in a minute: a number of calls, a number of writes and a number of body bytes. A refusal is a plain error to the
 * page (not a strike: a page that is only fast is not hostile), and the server's own per extension totals are the second line (extkv).
 */
export class CallBudget {
  private at: Array<{ t: number; bytes: number; write: boolean }> = [];
  constructor(private now: () => number = Date.now, private lim = { calls: LIMITS.apiCallsPerMin, writes: LIMITS.apiWritesPerMin, bytes: LIMITS.apiWriteBytesPerMin }) {}
  /** Returns an error sentence when the call must wait, otherwise records it. */
  take(write: boolean, bytes: number): string | null {
    const t = this.now();
    this.at = this.at.filter((x) => t - x.t < 60_000);
    const writes = this.at.filter((x) => x.write), used = writes.reduce((n, x) => n + x.bytes, 0);
    if (this.at.length >= this.lim.calls) return "This page is calling too fast; wait a moment and try again.";
    if (write && (writes.length >= this.lim.writes || used + bytes > this.lim.bytes)) return "This page has saved a lot in the last minute (up to " + (this.lim.bytes >> 20) + " MB); wait a moment and try again.";
    this.at.push({ t, bytes, write });
    return null;
  }
}
const budgets = new Map<string, CallBudget>(); // one per extension in this tab: a second frame of the same page shares it
const budgetOf = (id: string) => budgets.get(id) ?? budgets.set(id, new CallBudget()).get(id)!;
/** Bytes of a value on the wire (UTF-8), not characters: a CJK text is three times its length (R168-05). */
export const wireBytes = (s: string | undefined): number => (s === undefined ? 0 : new TextEncoder().encode(s).length);
/** The bytes a storage message writes: the JSON the shell would send. Reads and deletes write none. */
export const storageBytes = (m: Extract<FromFrame, { t: "storage" }>): number => (m.op === "put" ? wireBytes(JSON.stringify({ value: m.value, shared: !!m.shared })) : 0);

/**
 * R168-01: the one gate every call of a frame goes through, `api` and `storage` alike. A call is refused for too many in flight first, and that refusal
 * takes no slot of the budget (R168-05); then the shared per extension budget (calls, writes and UTF-8 bytes a minute); only then does it run.
 */
export class CallGate {
  inFlight = 0;
  constructor(private budget: CallBudget, private cap = LIMITS.apiInFlight) {}
  /** Returns an error sentence when refused, or runs `fn` and returns its outcome. */
  async run<T>(write: boolean, bytes: number, fn: () => Promise<T>): Promise<{ ok: true; value: T } | { ok: false; error: string }> {
    if (this.inFlight >= this.cap) return { ok: false, error: "too many calls in flight" };
    const wait = this.budget.take(write, bytes);
    if (wait) return { ok: false, error: wait };
    this.inFlight++;
    try { return { ok: true, value: await fn() }; } finally { this.inFlight--; }
  }
}

export function buildCall(ext: string, ops: ReadonlyMap<string, ExtOp>, m: Extract<FromFrame, { t: "api" }>): { method: string; path: string; body?: string } | { error: string } {
  const op = ops.get(m.op);
  if (!op) return { error: "the operation " + m.op.slice(0, 64) + " is not open to this extension" };
  const need = [...op.path.matchAll(/\{([A-Za-z][A-Za-z0-9]*)\}/g)].map((x) => x[1]!);
  const given = m.params ?? {};
  if ("extId" in given) return { error: "extId is set by the shell" };
  for (const k of Object.keys(given)) if (!need.includes(k)) return { error: "unknown parameter " + k };
  let path = "";
  for (const seg of op.path.split(/(\{[A-Za-z][A-Za-z0-9]*\})/)) {
    const mm = /^\{(.+)\}$/.exec(seg);
    if (!mm) { path += seg; continue; }
    const v = mm[1] === "extId" ? ext : given[mm[1]!];
    if (typeof v !== "string") return { error: "missing parameter " + mm[1] };
    path += encodeURIComponent(v);
  }
  if (!path.startsWith("/v1/") || path.includes("..")) return { error: "bad path" };
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(m.query ?? {})) q.append(k, String(v));
  const qs = q.toString();
  const hasBody = m.body !== undefined;
  if (hasBody && !/^(POST|PUT|PATCH)$/.test(op.method)) return { error: op.method + " takes no body" };
  return { method: op.method, path: path + (qs ? "?" + qs : ""), body: hasBody ? JSON.stringify(m.body) : undefined };
}

async function readCapped(r: Response, cap: number): Promise<string | null> {
  const len = Number(r.headers.get("content-length") ?? "0");
  if (len > cap) return null;
  if (!r.body) return await r.text();
  const rd = r.body.getReader(), dec = new TextDecoder();
  let n = 0, out = "";
  for (;;) {
    const { done, value } = await rd.read();
    if (done) return out + dec.decode();
    n += value.byteLength;
    if (n > cap) { void rd.cancel(); return null; }
    out += dec.decode(value, { stream: true });
  }
}

/**
 * X25.p29-1: what the person reads when a framed page is stopped or fails. The raw reason (a protocol word, a route, a limit) goes to the audit row and the
 * `title` of the notice for whoever debugs it; the sentence says what happened in plain words and what to do. No route, id or protocol word in it.
 */
export function plainFrameText(name: string, raw: string, what: "page" | "panel" = "page"): string {
  const r = String(raw ?? "");
  const again = " Reload the page to try again. If it keeps happening, tell the person who installed it.";
  if (/malformed message|unsolicited|another kind|could not send|navigated|links too fast|too many violations|refused notices or pages/i.test(r)) return `${name} did something Nebula does not allow, so Nebula stopped it. Nothing it had open was saved.` + again;
  if (/no heartbeat|not ready in time|did not draw in time|did not respond|timed out/i.test(r)) return `${name} stopped answering, so Nebula stopped it.` + again;
  if (/not granted|permission|operations it was not/i.test(r)) return `${name} tried to do something it has not been given permission for, so Nebula stopped it. An administrator can change what it may do under Extensions.`;
  if (/may not register|did not register|not announce|declared/i.test(r)) return `${name} could not show this ${what}: it tried to open a ${what} it never announced.` + again;
  if (/stopped twice/i.test(r)) return `${name} was stopped twice on this page and is off until you reload.`;
  return `${name} could not show this ${what}.` + again;
}

/**
 * G3.1 slice 2: commands of a framed page. The shell owns the command (id and title come from the manifest); the page's code runs only while its page
 * is open, in the frame. `runFramedCommand` is the one door: it finds the open frame of the extension, and that frame's gate, one at a time, a deadline.
 */
type CmdResult = { ok: true; result?: string } | { ok: false; error: string };
/** One command in flight at most. `answer` is true only for the id the shell chose and only while it waits: a reply nobody asked for is a violation. */
export class CommandSlot {
  private seq = 0;
  private wait: { id: number; settle: (r: CmdResult) => void } | undefined;
  get busy(): boolean { return !!this.wait; }
  begin(settle: (r: CmdResult) => void): number | null { if (this.wait) return null; const id = ++this.seq; this.wait = { id, settle }; return id; }
  /** R173-03: ids whose deadline passed. An honest slow page answers them once, late; that is ignored (and reported as "late"), not a violation. */
  private expired = new Set<number>();
  private floorHits = 0;
  private floor = 0; // R174-04: ids up to this one fell out of the remembered window; a reply to one is ignored, not a violation
  /** "ok": the answer the shell waited for. "late": the one answer of a command whose deadline passed (ignored). "unsolicited": anything else. */
  answer(id: number, r: CmdResult): "ok" | "late" | "unsolicited" {
    const w = this.wait;
    if (w && w.id === id) { this.wait = undefined; w.settle(r); return "ok"; }
    if (this.expired.delete(id)) return "late";
    // R175-05: an answer to an id older than the window is ignored, but only a few times a page: a page that keeps replying to old ids is not honest
    if (id > 0 && id <= this.floor && ++this.floorHits <= 3) return "late";
    return "unsolicited";
  }
  /** The deadline passed: settle what waits and remember its id as expired (at most 64 are kept; older ones are ignored when answered, never a violation). */
  expire(id: number, r: CmdResult): boolean {
    const w = this.wait; if (!w || w.id !== id) return false;
    this.wait = undefined; w.settle(r);
    this.expired.add(id); if (this.expired.size > 64) { const o = this.expired.values().next().value as number; this.expired.delete(o); this.floor = Math.max(this.floor, o); }
    return true;
  }
  /** The deadline passed or the frame closed: settle what waits. */
  abandon(id: number | undefined, r: CmdResult): boolean { const w = this.wait; if (!w || (id !== undefined && w.id !== id)) return false; this.wait = undefined; w.settle(r); return true; }
}
/**
 * G3.1 slice 4: what a panel's frame may ask for. The id must be one this extension's manifest declared (an array lookup: "constructor" or "__proto__" are
 * not in it, and no other extension's id can be, because the list is the mounting extension's own). `strike` counts toward the same five-refusals rule as
 * api calls. Pure: the unit test drives it with hostile names.
 */
export function panelRunCheck(declared: readonly string[] | undefined, cmd: string): { ok: true } | { ok: false; error: string; strike: true } {
  return Array.isArray(declared) && declared.includes(cmd) ? { ok: true } : { ok: false, error: "This extension does not declare that command.", strike: true };
}
/**
 * R201-06: the panel's frame gives up on a run after 90 s; the shell must agree. The person's answer counts only if it came within PANEL_APPROVAL_MS of the ask
 * (the wait in the shared dialog queue included); later, nothing runs, so the panel is never told "timed out" and then run. 70 s plus the 10 s command deadline is under 90 s.
 */
export const PANEL_APPROVAL_MS = 70_000;
export async function awaitApproval(ask: () => Promise<boolean>, now: () => number = Date.now): Promise<{ yes: boolean; late: boolean }> {
  const t0 = now();
  let yes = false;
  try { yes = (await ask()) === true; } catch { yes = false; }
  return now() - t0 > PANEL_APPROVAL_MS ? { yes: false, late: true } : { yes, late: false };
}
export const PANEL_RUNS_PER_MIN = LIMITS.runsPerMin;
/** At most `PANEL_RUNS_PER_MIN` panel-started runs a minute per extension in this tab, counted when asked (a refused or declined run counts too, so a flood of dialogs is not possible). */
export class PanelRunBudget {
  private at: number[] = [];
  constructor(private now: () => number = Date.now) {}
  take(): string | null {
    const t = this.now();
    this.at = this.at.filter((x) => t - x < 60_000);
    if (this.at.length >= PANEL_RUNS_PER_MIN) return "This panel is asking to run commands too fast; wait a moment and try again.";
    this.at.push(t); return null;
  }
}
const panelRunBudgets = new Map<string, PanelRunBudget>();
const panelRunBudget = (id: string) => panelRunBudgets.get(id) ?? panelRunBudgets.set(id, new PanelRunBudget()).get(id)!;
/** What a command returned, as text the shell may show: data, never markup. Clipped to 500 characters; anything that is not a string (or whose conversion throws) is empty. */
export function cleanResult(raw: unknown): string {
  try { return typeof raw === "string" ? cleanPageText(raw.slice(0, 2000)).slice(0, 500) : ""; } catch { return ""; }
}

/**
 * G3.1 slice 5: `ctx.ui.notify(level, text)` and `ctx.ui.navigate(route)` of a frame. The frame is untrusted: the validator checked the shape, these check the content.
 * A notice is plain text under the extension's own name with the third-party marker (so it cannot pass for a shell notice): one of four levels, control and bidi
 * characters gone, links removed, 200 characters at most, five a minute per extension. A navigation goes only to a route this extension declared AND that the shell's
 * own registry holds for it, a few a minute, never while a dialog is open, and only right after the person clicked in the visible page.
 */
export const NOTIFY_LEVELS: readonly string[] = ["info", "success", "warning", "error"];
const LINKISH = /\b(?:[a-z][a-z0-9+.-]{1,20}:\/\/|www\.|(?:javascript|data|vbscript|file|blob|mailto|tel):)\S*/gi;
export function noticeCheck(level: unknown, text: unknown): { ok: true; level: string; text: string } | { ok: false; error: string } {
  if (typeof level !== "string" || !NOTIFY_LEVELS.includes(level)) return { ok: false, error: "unknown notice level" };
  if (typeof text !== "string") return { ok: false, error: "a notice is plain text" };
  const t = cleanPageText(text.slice(0, LIMITS.noticeIn)).replace(LINKISH, "[link removed]").slice(0, LIMITS.noticeChars).trim();
  return t ? { ok: true, level, text: t } : { ok: false, error: "an empty notice" };
}
/** The toast title of a notice: the extension's name (from the reviewed manifest, cleaned again, 40 characters) and the marker. */
export const noticeTitle = (name: string): string => `${cleanPageText(String(name ?? "")).slice(0, 40).trim() || "Extension"} (third-party)`;
/** At most `limit` of something a minute per extension in this tab. `take` is false when the minute is full (nothing is recorded then). */
export class UiBudget {
  private at: number[] = [];
  constructor(private limit: number, private now: () => number = Date.now) {}
  take(): boolean { const t = this.now(); this.at = this.at.filter((x) => t - x < 60_000); if (this.at.length >= this.limit) return false; this.at.push(t); return true; }
}
const uiBudgets = new Map<string, UiBudget>();
const uiBudget = (kind: "notify" | "nav", id: string) => { const k = kind + "\u0000" + id; return uiBudgets.get(k) ?? uiBudgets.set(k, new UiBudget(kind === "notify" ? LIMITS.notifiesPerMin : LIMITS.navsPerMin)).get(k)!; };
/** A route the frame may be sent to: the exact string of a route its manifest declared (array lookup: no prototype names), shaped like an own framed route, and held by this extension in the shell's registry. */
export function navCheck(extId: string, declared: readonly string[] | undefined, owned: ReadonlyMap<string, { extensionId: string }> | undefined, route: unknown): { ok: true; route: string } | { ok: false; error: string; strike: true } {
  const no = { ok: false as const, error: "That is not a page of this extension.", strike: true as const };
  if (typeof route !== "string" || route.length > LIMITS.routeChars || !Array.isArray(declared) || !declared.includes(route) || !frameRouteOk(extId, route)) return no;
  return owned?.get(route)?.extensionId === extId ? { ok: true, route } : no;
}
/** R202-02/R202-01: `navigator.userActivation.isActive` is true for the whole top document after a click anywhere in the shell, so the gate also asks that the frame's OWN iframe
 * is the active element of the root it sits in (the document, or the closed shadow root of its page or panel): a click inside the frame focuses it, a click on the chrome does not. */
export function frameFocused(iframe: { getRootNode(): unknown }): boolean {
  try { const r = iframe.getRootNode() as { activeElement?: unknown } | undefined; return !!r && r.activeElement === iframe; } catch { return false; }
}
/** R202-03: over-budget notices are dropped silently and never a strike (an honest burst is not abuse); only this many drops in the life of one frame stop it. */
export const NOTICE_DROP_CAP = 200;
export class NoticeDrops { private n = 0; /** true when the frame has dropped too many and should be stopped */ drop(): boolean { return ++this.n >= NOTICE_DROP_CAP; } }
/** Not a refusal of the frame, only "not now": a dialog is open, the page is hidden, or the person has not just clicked. */
export function navGate(s: { dialogOpen: boolean; visible: boolean; activated: boolean; focused?: boolean }): string | null {
  if (s.dialogOpen) return "A dialog is open. Answer it first.";
  if (!s.visible) return "This page is not in view.";
  if (!s.activated || s.focused !== true) return "Moving to another page needs a click on this page first.";
  return null;
}

const liveRunners = new Map<string, (cmd: string) => Promise<{ ok: true } | { ok: false; error: string }>>();
export const framedLive = (ext: string): boolean => liveRunners.has(ext);
export async function runFramedCommand(ext: string, cmd: string): Promise<{ ok: true } | { ok: false; error: string }> {
  const run = liveRunners.get(ext);
  return run ? run(cmd) : { ok: false, error: "Open its page first: this command runs while the page is open." };
}

/**
 * What the page said went wrong, attributed to it. R175-04: an allowlist, not a list of classes to strip. Only letters, digits, punctuation, symbols and
 * ordinary spaces pass; everything else (control, format, separators, private use, unassigned, the blank-looking letters such as the Hangul and halfwidth
 * fillers and the braille blank, variation selectors, the grapheme joiner, enclosing marks) becomes a space; a combining mark is kept only right after a
 * base and at most 2 in a row, so text cannot be stacked into a smear. The shell never takes this text as a status.
 */
const BLANK_LOOKING = /[\u115F\u1160\u17B4\u17B5\u180B-\u180F\u2800\u3164\uFE00-\uFE0F\uFFA0\u034F\uFFFC]|[\u{E0100}-\u{E01EF}]/u;
export function cleanPageText(raw: string): string {
  const out: string[] = [];
  let marks = 0, base = false;
  for (const ch of String(raw ?? "")) {
    if (BLANK_LOOKING.test(ch)) { out.push(" "); base = false; marks = 0; continue; }
    if (/^[\p{Mn}\p{Mc}]$/u.test(ch)) { if (base && marks < 2) { out.push(ch); marks++; } continue; }
    marks = 0;
    if (/^[\p{L}\p{N}\p{P}\p{S}]$/u.test(ch)) { out.push(ch); base = true; } else { out.push(" "); base = false; }
  }
  return out.join("").replace(/ +/g, " ").trim();
}
export const plainCommandError = (name: string, raw: string | undefined): string => {
  const t = cleanPageText(raw ?? "");
  return t ? `${name} says: ${t}`.slice(0, 240) : `${name} could not do that.`;
};

const PANEL_ID = /^[a-z0-9][a-z0-9_.-]{0,63}$/;
export const MAX_FRAME_PANELS = 4;
/** G3.1 slice 3: the key of a framed panel in the shell's panel registry: "<extension>/<panel>", like a framed command (R173-01), so it never equals another extension's or a first-party panel id. */
export const framedPanelKey = (ext: string, panel: string): string => ext + "/" + panel;
const reservedPanel = (id: string): boolean => { const n = id.toLowerCase(); return n === "nebula" || n === "core" || n.startsWith("nebula.") || n.startsWith("core."); };
/**
 * G3.1 slice 3: the panels of a framed extension the shell will list (the server checked them at install; the shell reads them again because it never trusts a boot
 * answer): slot "sidebar" only, an id of the command shape outside the reserved namespaces, a title of at most 40 characters, at most 4, no repeats. Nothing else is read.
 */
export function framePanels(panels: readonly unknown[] | undefined): { id: string; title: string }[] {
  const out: { id: string; title: string }[] = [], seen = new Set<string>();
  for (const p of Array.isArray(panels) ? panels : []) {
    if (out.length >= MAX_FRAME_PANELS) break;
    const o = p as { id?: unknown; title?: unknown; slot?: unknown } | null;
    if (!o || typeof o !== "object" || o.slot !== "sidebar" || typeof o.id !== "string" || !PANEL_ID.test(o.id) || reservedPanel(o.id) || typeof o.title !== "string" || !o.title.trim() || seen.has(o.id)) continue;
    seen.add(o.id);
    out.push({ id: o.id, title: o.title.trim().slice(0, 40) });
  }
  return out;
}

/** G3.1 slice 3: lists the framed panels of one extension in the shell's panel registry (a taken key is skipped with a warning, never replaced). In this lazy chunk so the first paint does not carry it. */
export function registerFramedPanels(registry: { panels: Map<string, unknown> }, d: PageFrameDeps, ext: FramedExt, routes: string[], panels: { id: string; title: string }[], title: (t: string) => string): void {
  for (const pn of panels) {
    const key = framedPanelKey(ext.id, pn.id);
    if (registry.panels.has(key)) { console.warn("[nebula] frame page", ext.id, "panel", pn.id, "is taken"); continue; }
    registry.panels.set(key, { id: key, slot: "sidebar", title: title(pn.title), extensionId: ext.id, mount: (p: MountProps) => mountPanelFrame(d, ext, routes, pn.id, p) });
  }
}

/** Mounts one page of a framed extension into `props.root` (the closed root the shell made for the route). */
export function mountPageFrame(d: PageFrameDeps, ext: FramedExt, routes: string[], routePath: string, props: MountProps): Disposable {
  return mountFramed(d, ext, { kind: "page", path: routePath, routes }, props);
}

/**
 * G3.1 slice 3: mounts one panel of a framed extension into `props.root` (the closed root the agent dock made for it). The same frame, bridge, gate, budget,
 * permission map and kill rules as a page; what differs is what the panel is told: no route (the address of the page beside it is not its to read), and it
 * never runs the extension's commands (those need its page). The shell draws the third-party line above the frame itself.
 */
export function mountPanelFrame(d: PageFrameDeps, ext: FramedExt, routes: string[], panelId: string, props: MountProps): Disposable {
  const doc = props.root.ownerDocument, bar = doc.createElement("div");
  bar.setAttribute("data-testid", "panel-frame-bar");
  bar.style.cssText = "font-size:12px;color:var(--nb-fg-muted, inherit);padding:4px 0 6px;overflow-wrap:anywhere;white-space:normal"; // X25.p42-1: wraps, never truncated, so the id is always readable
  bar.textContent = `Third-party panel from ${ext.name.slice(0, 40)} (${ext.id.slice(0, 80)}), sandboxed`;
  bar.title = bar.textContent;
  props.root.append(bar);
  return mountFramed(d, ext, { kind: "panel", id: panelId, routes }, props);
}

function mountFramed(d: PageFrameDeps, ext: FramedExt, surface: Surface, props: MountProps): Disposable {
  const root = props.root, doc = root.ownerDocument, isPage = surface.kind === "page", what = surface.kind;
  const routes = surface.routes, typeId = isPage ? surface.path : panelTypeId(surface.id), routePath = isPage ? surface.path : "panel " + surface.id; // routePath: the label of audit rows
  const note = doc.createElement("div");
  note.setAttribute("role", "alert");
  note.style.cssText = "display:none;border:1px solid var(--nb-danger-border);background:var(--nb-danger-bg);color:var(--nb-fg);border-radius:10px;padding:10px 14px;margin:8px 0";
  const say = (text: string, why?: string) => { note.textContent = text; note.title = why ? "Reason given by the page: " + why.slice(0, 300) : ""; note.style.display = "block"; }; // `why` is the raw reason, for whoever debugs: a tooltip, not the sentence
  root.append(note);
  if (!d.frameUrl) { say("This server does not run sandboxed extensions, so " + ext.name + " cannot be shown."); return { dispose() { /* nothing mounted */ } }; }
  try { acquireFrame(d, ext.id, ext.name); } catch (e) { const w = String((e as Error).message); say(/stopped twice/.test(w) ? plainFrameText(ext.name, w) : w, w); return { dispose() { /* nothing mounted */ } }; }

  const iframe = createFrame(doc, ext.id, `${ext.name} (third party ${what}, sandboxed)`);
  const fit = () => { if (!isPage) return; const top = iframe.getBoundingClientRect().top; iframe.style.height = Math.max(360, innerHeight - Math.max(0, top) - 16) + "px"; };
  iframe.style.cssText = "border:0;display:block;width:100%;contain:strict;isolation:isolate;background:transparent;opacity:0";
  iframe.style.colorScheme = (props.theme as { mode?: string } | undefined)?.mode === "dark" ? "dark" : "light";
  iframe.style.height = isPage ? "480px" : "360px"; // a panel has the dock's width and a fixed height; it scrolls inside its own frame
  root.append(iframe);
  if (isPage) { addEventListener("resize", fit); queueMicrotask(fit); }

  let bound: BoundFrame | undefined, done = false, mounted = false, denied = 0;
  // G3.1 themed tokens: the page gets the shell's colour tokens as DATA (text, border, status and series colours, mode, density), read where the frame sits, and is sent them again
  // when the person changes the theme or density. The frame turns them into --nb-* custom properties of its own root; it never sees the shell's stylesheet or DOM.
  const themeNow = () => { const t = readTheme(iframe); lastTheme = JSON.stringify(t); return t; };
  let lastTheme = "", themeTimer: ReturnType<typeof setTimeout> | undefined;
  const pushTheme = () => {
    themeTimer = undefined;
    if (done || !mounted) return;
    const before = lastTheme, t = themeNow();
    if (lastTheme === before) return;
    iframe.style.colorScheme = t.mode; // the element's colour-scheme must equal the frame document's (X25.55)
    chan()?.send("update", { props: { theme: t } }); chan()?.expectRendered();
  };
  const watchTheme = () => { if (!themeTimer) themeTimer = setTimeout(pushTheme, 50); };
  const themeObs = new MutationObserver(watchTheme);
  themeObs.observe(doc.documentElement, { attributes: true, attributeFilter: ["data-theme", "data-density", "class", "style"] });
  const dark = typeof matchMedia === "function" ? matchMedia("(prefers-color-scheme: dark)") : undefined;
  dark?.addEventListener?.("change", watchTheme);
  const gate = new CallGate(budgetOf(ext.id)); // api and storage share it (R168-01)
  const chan = () => bound?.channel;
  let opsP: Promise<Map<string, ExtOp>> | undefined;
  const ops = () => opsP ??= tokenFor(d, ext.id, false, true).then((t) => new Map(t.operations.map((o) => [o.id, o])), (e) => { opsP = undefined; throw e; });

  const stop = (reason: string | undefined) => {
    if (done) return; done = true; removeEventListener("resize", fit);
    themeObs.disconnect(); dark?.removeEventListener?.("change", watchTheme); if (themeTimer) clearTimeout(themeTimer);
    if (liveRunners.get(ext.id) === runner) liveRunners.delete(ext.id);
    slot.abandon(undefined, { ok: false, error: ext.name + " was closed." });
    releaseFrame(ext.id, !!reason);
    if (reason) d.audit?.(ext.id, routePath, "denied", "frame killed: " + reason);
    chan()?.close();
    iframe.remove();
    if (reason) say(plainFrameText(ext.name, reason, what), reason);
  };
  // commands: one at a time; the answer must carry the id the shell chose; silence is counted and ends the frame (the unsolicited and the late are refused)
  const slot = new CommandSlot();
  let silences = 0;
  const runner = async (cmd: string, args?: Record<string, unknown>): Promise<CmdResult> => {
    if (done || !mounted || !(ext.commands ?? []).includes(cmd)) return { ok: false, error: "Open its page first: this command runs while the page is open." };
    if (slot.busy) return { ok: false, error: "It is still running the last command. Try again in a moment." };
    const out = await gate.run(false, 0, () => new Promise<CmdResult>((settle) => {
      let t: ReturnType<typeof setTimeout> | undefined;
      const id = slot.begin((r) => { clearTimeout(t); settle(r); });
      if (id === null) { settle({ ok: false, error: "It is still running the last command. Try again in a moment." }); return; }
      t = setTimeout(() => { if (!slot.expire(id, { ok: false, error: ext.name + " did not answer in time." })) return; d.audit?.(ext.id, routePath, "denied", "command " + cmd.slice(0, 64) + ": did not respond in time"); if (++silences >= LIMITS.commandSilences) chan()?.kill("did not respond to commands"); }, LIMITS.commandMs);
      chan()?.send("command", args ? { id, cmd, args } : { id, cmd });
    }));
    const res: CmdResult = out.ok ? out.value : { ok: false, error: out.error.startsWith("too many") ? "It is busy. Try again in a moment." : "Slow down: " + out.error };
    d.audit?.(ext.id, routePath, "ran", "command " + cmd.slice(0, 64) + (res.ok ? "" : ": " + res.error.slice(0, 120)));
    return res;
  };
  const reply = (t: string, body: Record<string, unknown>) => { try { chan()?.send(t, body); } catch { /* the frame is closing */ } };

  // G3.1 slice 4: a panel asks to run one of its extension's declared commands, in its own frame. The door: declared id (else a strike), a few a minute, one at a time,
  // the person's yes in the shell's dialog (it shows the arguments; only a trusted click answers it), then the same gate, slot, deadline and silences as any command.
  let panelBusy = false, runDenied = 0; // refusals of panel-started runs have their own count, with the same limit as api refusals
  const panelRun = async (m: Extract<FromFrame, { t: "command.run" }>) => {
    const no = (error: string) => reply("command.reply", { id: m.id, ok: false, error });
    const chk = panelRunCheck(ext.commands, m.cmd);
    if (!chk.ok) { no(chk.error); d.audit?.(ext.id, routePath, "denied", "panel command " + m.cmd.slice(0, 64) + ": not declared"); if (++runDenied >= LIMITS.apiDenied) chan()?.kill("commands it did not declare"); return; }
    const title = (d.registry?.commands.get(framedCommandKey(ext.id, m.cmd)) as { title?: string } | undefined)?.title;
    if (!d.confirm || !d.owner || title === undefined) { no("This shell cannot ask you to approve it."); return; }
    if (panelBusy || slot.busy) { no("It is still running the last command. Try again in a moment."); return; }
    const wait = panelRunBudget(ext.id).take();
    if (wait) { no(wait); return; }
    panelBusy = true;
    try {
      const args = m.args ?? {};
      const confirm = d.confirm, owner = d.owner;
      const { yes, late } = await awaitApproval(() => confirm({ id: framedAutomationId(ext.id, m.cmd), label: title, heading: "A third-party panel wants to run a command", description: owner(ext.id, title), input: args }));
      if (done) return;
      if (late) { no("The time to answer was over, so nothing ran."); d.audit?.(ext.id, routePath, "denied", "panel command " + m.cmd.slice(0, 64) + ": answered after the time was up, not run"); return; }
      if (!yes) { no("You declined."); d.audit?.(ext.id, routePath, "denied", "panel command " + m.cmd.slice(0, 64) + ": declined"); return; }
      const r = await runner(m.cmd, m.args);
      if (done) return;
      if (r.ok) { const result = r.result ?? ""; reply("command.reply", { id: m.id, ok: true, ...(result ? { result } : {}) }); d.notify?.({ level: "success", title: `${ext.name.slice(0, 40)} reports it is done`, body: result || title }); }
      else no(r.error);
    } finally { panelBusy = false; }
  };

  // G3.1 slice 5: ctx.ui.notify and ctx.ui.navigate. Refusals (an unknown level, an empty notice, a route that is not the extension's own) count toward their own five, which stop the frame.
  let uiDenied = 0;
  const noticeDrops = new NoticeDrops();
  const uiRefuse = (what: string) => { d.audit?.(ext.id, routePath, "denied", "ui " + what); if (++uiDenied >= LIMITS.apiDenied) chan()?.kill("too many refused notices or pages"); };
  const uiNotify = (m: Extract<FromFrame, { t: "ui.notify" }>) => {
    const chk = noticeCheck(m.level, m.text);
    if (!chk.ok) { uiRefuse("notify: " + chk.error); return; }
    if (!uiBudget("notify", ext.id).take()) { if (noticeDrops.drop()) { d.audit?.(ext.id, routePath, "denied", "ui notify: flood"); chan()?.kill("a flood of notices"); } return; } // dropped without a word and without a strike (R202-03)
    d.notify?.({ level: chk.level, title: noticeTitle(ext.name), body: chk.text });
  };
  const uiNavigate = async (m: Extract<FromFrame, { t: "ui.navigate" }>) => {
    const no = (error: string) => { if (!done) reply("ui.navigate.reply", { id: m.id, ok: false, error }); };
    const chk = navCheck(ext.id, routes, d.registry?.routes, m.route);
    if (!chk.ok) { no(chk.error); uiRefuse("navigate: " + String(m.route).slice(0, 64)); return; }
    if (!d.navigate) { no("This shell cannot open pages for it."); return; }
    if (!uiBudget("nav", ext.id).take()) { no("Too many page changes; wait a moment."); uiRefuse("navigate: too many"); return; }
    const nav = typeof navigator === "undefined" ? undefined : navigator as Navigator & { userActivation?: { isActive?: boolean } };
    const why = navGate({ dialogOpen: panelBusy || !!d.dialogOpen?.(), visible: doc.visibilityState === "visible", activated: d.gesture ? d.gesture(doc) : nav?.userActivation?.isActive === true, focused: d.focused ? d.focused() : frameFocused(iframe) });
    if (why) { no(why); return; }
    try { await d.navigate(chk.route); if (!done) reply("ui.navigate.reply", { id: m.id, ok: true }); } catch { no("It could not open that page."); }
  };

  const apiCall = async (m: Extract<FromFrame, { t: "api" }>) => {
    let map: Map<string, ExtOp>;
    try { map = await ops(); } catch (e) { reply("api.reply", { id: m.id, ok: false, error: String((e as Error).message ?? e).slice(0, 200) }); return; }
    const built = buildCall(ext.id, map, m);
    if ("error" in built) {
      reply("api.reply", { id: m.id, ok: false, error: built.error });
      d.audit?.(ext.id, routePath, "denied", "api " + m.op.slice(0, 64) + ": " + built.error);
      if (++denied >= LIMITS.apiDenied) chan()?.kill("calls to operations it was not granted");
      return;
    }
    const out = await gate.run(built.method !== "GET", wireBytes(built.body), async () => {
      const once = async (force: boolean) => {
        const tok = (await tokenFor(d, ext.id, force, true)).token;
        const h: Record<string, string> = { Authorization: "Bearer " + tok, Accept: "application/json" };
        if (built.body !== undefined) h["Content-Type"] = "application/json";
        return d.fetchImpl(d.base + built.path, { method: built.method, headers: h, body: built.body, credentials: "omit", referrerPolicy: "no-referrer", signal: AbortSignal.timeout(LIMITS.apiTimeoutMs) });
      };
      let r = await once(false);
      if (r.status === 401) { opsP = undefined; r = await once(true); } // the token expired between the check and the call
      const text = await readCapped(r, LIMITS.apiResponseBytes);
      if (text === null) return { error: "the response is larger than 1 MB" };
      let value: unknown = null;
      if (text) { try { value = JSON.parse(text); } catch { value = null; } }
      return { status: r.status, value };
    }).catch((e) => ({ ok: false as const, error: String((e as Error)?.message ?? e).slice(0, 200) }));
    if (!out.ok) reply("api.reply", { id: m.id, ok: false, error: out.error });
    else if ("error" in out.value) reply("api.reply", { id: m.id, ok: false, error: out.value.error });
    else reply("api.reply", { id: m.id, ok: true, status: out.value.status, value: out.value.value });
  };

  const handle = (m: FromFrame) => {
    switch (m.t) {
      case "hello":
        // the frame is told every surface the manifest declares (so the extension's activate registers them all), and the shell mounts only `typeId`
        void bundleOf(d, { bundle: ext.entry } as never).then((buf) => { if (done) return; const copy = buf.slice(0); chan()?.send("load", { bytes: copy, ids: routes, commands: ext.commands ?? [], panels: ext.panels ?? [], kind: "page" }, [copy]); }, (e) => { if (!done) { say(plainFrameText(ext.name, "", what), String(e?.message ?? e)); stop(undefined); } });
        break;
      case "ready":
        if (!m.types.includes(typeId)) { say(plainFrameText(ext.name, "did not register", what), `did not register ${routePath}`); stop(undefined); break; }
        if (!mounted) {
          mounted = true;
          if (isPage && ext.commands?.length) liveRunners.set(ext.id, runner); // commands run in the page's frame only, never in a panel's
          // a page gets its own route; a panel gets none (the shell's address beside it is not the extension's to read)
          const route = isPage ? { path: props.route.path, params: props.route.params, query: props.route.query.toString() } : { path: "", params: {}, query: "" };
          chan()?.send("mount", { typeId, props: { route, theme: themeNow() } }); chan()?.expectRendered();
        }
        break;
      case "rendered": iframe.style.opacity = ""; break;
      case "report": if (m.state === "error") say(plainFrameText(ext.name, m.message ?? "", what), m.message ?? "the " + what + " failed to draw"); break;
      case "error": say(plainFrameText(ext.name, m.message, what), m.message); break;
      case "storage":
        void gate.run(m.op === "put" || m.op === "delete", storageBytes(m), () => storageCall(d, ext.id, m, true)).then((o) => reply("storage.reply", o.ok ? { id: m.id, ok: true, value: o.value } : { id: m.id, ok: false, error: o.error }), (err) => reply("storage.reply", { id: m.id, ok: false, error: String(err?.message ?? err).slice(0, 200) }));
        break;
      case "api": void apiCall(m); break;
      case "command.done":
        {
          const a = slot.answer(m.id, m.ok ? { ok: true, result: cleanResult(m.result) } : { ok: false, error: plainCommandError(ext.name, m.error) });
          if (a === "unsolicited") chan()?.kill("unsolicited command reply");
          else if (a === "ok") silences = 0;
          else { silences = Math.max(0, silences - 1); d.audit?.(ext.id, routePath, "denied", "command reply after its deadline, ignored"); } // R174-04: an answer, however late, undoes the silence it caused // R173-03: counted in the audit, the silence was already counted when the deadline passed
        }
        break;
      case "command.run": if (isPage) chan()?.kill("unsolicited command request"); else void panelRun(m); break; // only a panel asks; a page's commands come from the shell
      case "ui.notify": uiNotify(m); break;
      case "ui.navigate": void uiNavigate(m); break;
      case "exported": chan()?.kill("unsolicited export"); break; // a page asks for no export
      default: break; // heartbeat is handled by the channel; events, state and links mean nothing to a page and are dropped
    }
  };
  bound = bindFrame(iframe, d.frameUrl, { onMessage: handle, onKill: (reason) => stop(reason), isDone: () => done });
  props.signal.addEventListener("abort", () => { try { chan()?.send("destroy"); } catch { /* closing */ } stop(undefined); }, { once: true });
  return { dispose() { try { chan()?.send("destroy"); } catch { /* closing */ } stop(undefined); } };
}
