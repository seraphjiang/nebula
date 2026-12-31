// Frame loader and bridge host for non-first-party visualization packs (X32.2, ADR 0002 section 15). A lazy chunk: a page without such packs never loads it.
//
// The frame is the core-owned sandbox document (/_sbx/frame/<rev>/frame.html: its own CSP, opaque origin). This module creates the iframe
// (sandbox="allow-scripts" and nothing else), binds a private MessageChannel to that frame's contentWindow, fetches the pack's bytes itself
// (the frame has no network), and relays: data in, events/exports/storage requests out. The capability token never leaves this module.
import type { VizEventLike, VizExportKind, VizInstanceLike, VizPropsLike, VizSelectionLike, VizFrameLike } from "../../../packages/ui/src/viz/types";
import { FrameChannel, type PortLike } from "./channel";
import { LIMITS, exportCheck, safeLink, type FromFrame } from "./protocol";

export interface SandboxPackInfo { id: string; extension: string; extensionVersion: string; title: string; bundle?: string; siblings: string[] }
export interface SandboxDeps {
  base: string;
  /** The session headers of the shell; used for the shell's own calls (bundle, token mint). NEVER sent with a token call and never given to the frame. */
  headers(): Record<string, string>;
  fetchImpl: typeof fetch;
  frameUrl: string;
  audit?(extension: string, id: string, event: "registered" | "denied" | "ran", detail?: string): void;
  /** Ask the person before a link a pack asked for is opened (shows the full URL). Without it links are refused. */
  confirmLink?(url: string, pack: string): Promise<boolean>;
  maxFrames?: number;
}

export const SANDBOX_ATTR = "allow-scripts"; // the ONLY value; a unit test pins it, the scanner fails any allow-same-origin in source
const MAX_FRAMES = 12;
const frames = { live: 0 };
const kills = new Map<string, number>();
const bundles = new Map<string, Promise<ArrayBuffer>>();

/** One frame slot for an extension: refused when the extension was stopped twice on this page or too many frames are live. Every acquire is paired with one release. */
export function acquireFrame(d: SandboxDeps, ext: string, title: string): void {
  if ((kills.get(ext) ?? 0) >= 2) throw new Error(`${title} was stopped twice on this page and is off until you reload.`);
  if (frames.live >= (d.maxFrames ?? MAX_FRAMES)) throw new Error(`Too many sandboxed panels on this page (${d.maxFrames ?? MAX_FRAMES}); the rest show their data as a table.`);
  frames.live++;
}
export function releaseFrame(ext: string, killed: boolean): void { frames.live--; if (killed) kills.set(ext, (kills.get(ext) ?? 0) + 1); }

/** The iframe element of a sandboxed extension: allow-scripts and nothing else, no referrer, no permissions (a unit test pins the attribute). */
export function createFrame(doc: Document, ext: string, title: string): HTMLIFrameElement {
  const iframe = doc.createElement("iframe");
  iframe.setAttribute("sandbox", SANDBOX_ATTR);
  iframe.setAttribute("referrerpolicy", "no-referrer");
  iframe.setAttribute("allow", "");
  iframe.setAttribute("loading", "eager");
  iframe.setAttribute("title", title);
  iframe.setAttribute("data-sandbox-frame", ext);
  return iframe;
}

export interface BoundFrame { readonly channel: FrameChannel | undefined }
/** Binds a private MessageChannel to the frame's contentWindow on its first load; a second load (the frame navigated) kills it. The only thing posted to the window is the one `init`. */
export function bindFrame(iframe: HTMLIFrameElement, frameUrl: string, h: { onMessage(m: FromFrame): void; onKill(reason: string): void; isDone(): boolean }): BoundFrame {
  let channel: FrameChannel | undefined, loads = 0;
  iframe.addEventListener("load", () => {
    if (h.isDone()) return;
    if (++loads > 1) { channel?.kill("the frame navigated"); return; } // a navigated frame gets nothing
    const win = iframe.contentWindow;
    if (!win) { h.onKill("no window"); return; }
    const mc = new MessageChannel();
    const port = mc.port1 as unknown as PortLike;
    channel = new FrameChannel({
      port, now: () => performance.now(), setInterval: (f, ms) => setInterval(f, ms), clearInterval: (x) => clearInterval(x as number), setTimeout: (f, ms) => setTimeout(f, ms), clearTimeout: (x) => clearTimeout(x as number),
      onMessage: h.onMessage, onKill: h.onKill,
    });
    mc.port1.start?.();
    // targetOrigin must be "*": the frame's origin is opaque. The only thing sent to the window is this one init, bound to this frame's contentWindow.
    win.postMessage({ v: 1, t: "init" }, "*", [mc.port2]);
  });
  iframe.src = frameUrl;
  return { get channel() { return channel; } };
}
export async function bundleOf(d: SandboxDeps, p: SandboxPackInfo): Promise<ArrayBuffer> {
  const url = p.bundle ?? "";
  let b = bundles.get(url);
  if (!b) {
    b = (async () => {
      const r = await d.fetchImpl(url, { headers: d.headers(), credentials: "same-origin" });
      if (!r.ok) throw new Error(`The pack could not be fetched (${r.status})`);
      const buf = await r.arrayBuffer();
      if (buf.byteLength > LIMITS.bundleBytes) throw new Error("The pack is larger than 8 MB");
      return buf;
    })();
    bundles.set(url, b);
    b.catch(() => bundles.delete(url));
  }
  return b;
}

export interface ExtOp { id: string; method: string; path: string; permission: string }
interface Minted { token: string; exp: number; operations: ExtOp[] }
const tokens = new Map<string, Minted>();

/** An extension-bound token (S-002, S-003, X32.2c). `all` asks for every permission the tenant granted that opens an operation (pages); without it the token holds kv only (visualization storage). The answer lists the operations those permissions open: the allow-list of the page proxy. */
export async function tokenFor(d: SandboxDeps, ext: string, force = false, all = false): Promise<Minted> {
  const key = ext + (all ? "|all" : "");
  const c = tokens.get(key);
  if (!force && c && c.exp - Date.now() > 60_000) return c;
  const r = await d.fetchImpl(`${d.base}/v1/extensions/${encodeURIComponent(ext)}/sandbox-token`, { method: "POST", headers: { ...d.headers(), "Content-Type": "application/json" }, body: JSON.stringify(all ? { scopes: ["read", "write"], allGranted: true } : { scopes: ["read", "write"] }), credentials: "same-origin" });
  if (!r.ok) throw new Error(r.status === 403 ? "This extension has not been granted storage" : `Could not get a token (${r.status})`);
  const j = (await r.json()) as { token: string; expiresAt: string; operations?: ExtOp[] };
  const m = { token: j.token, exp: Date.parse(j.expiresAt), operations: Array.isArray(j.operations) ? j.operations : [] };
  tokens.set(key, m);
  return m;
}

/** Storage call of the frame: the extension-bound token, no shell headers, no cookies, own namespace, user scope only. */
export async function storageCall(d: SandboxDeps, ext: string, m: Extract<FromFrame, { t: "storage" }>, all = false): Promise<unknown> {
  const root = `${d.base}/v1/ext-storage/${encodeURIComponent(ext)}/user`;
  const once = async (force: boolean) => {
    const tok = (await tokenFor(d, ext, force, all)).token;
    const h: Record<string, string> = { Authorization: "Bearer " + tok };
    let url = root, init: RequestInit = { headers: h, credentials: "omit", referrerPolicy: "no-referrer" };
    switch (m.op) {
      case "list": url += "?prefix=" + encodeURIComponent(m.prefix ?? ""); break;
      case "get": url += "/" + encodeURIComponent(m.key!); break;
      case "delete": url += "/" + encodeURIComponent(m.key!); init = { ...init, method: "DELETE" }; break;
      case "put": url += "/" + encodeURIComponent(m.key!); h["Content-Type"] = "application/json"; init = { ...init, method: "PUT", body: JSON.stringify({ value: m.value, shared: !!m.shared }) }; break;
    }
    return d.fetchImpl(url, init);
  };
  let r = await once(false);
  if (r.status === 401) r = await once(true); // the token expired between the check and the call
  if (r.status === 404 && m.op === "get") return null;
  if (!r.ok) throw new Error(r.status === 403 ? "storage refused" : `storage failed (${r.status})`);
  if (m.op === "delete" || r.status === 204) return null;
  const j = (await r.json()) as { value?: unknown; items?: { key: string; value: unknown }[] };
  if (m.op === "list") return (j.items ?? []).map((i) => ({ key: i.key, value: i.value }));
  return j.value ?? null;
}

type Plain = Record<string, unknown>;
/** What the frame is allowed to know about a panel: frames, options, size, theme, locale, mode, view state. No functions, no identity. */
function serial(p: Partial<VizPropsLike>): Plain {
  const o: Plain = {};
  if (p.input) o.input = { frames: limitFrames(p.input.frames), timeRange: p.input.timeRange, stats: p.input.stats, variables: p.input.variables };
  for (const k of ["options", "size", "theme", "locale", "mode", "state"] as const) if (p[k] !== undefined) o[k] = p[k];
  return o;
}
const MAX_CELLS = 1_000_000;
function limitFrames(fs: readonly VizFrameLike[]): VizFrameLike[] {
  let left = MAX_CELLS;
  return fs.map((f) => {
    const cols = Math.max(1, f.fields.length), rows = f.values.reduce((m, c) => Math.max(m, c?.length ?? 0), 0);
    const keep = Math.max(0, Math.min(rows, Math.floor(left / cols))); left -= keep * cols;
    return keep === rows ? f : { ...f, values: f.values.map((c) => c.slice(0, keep)), meta: { ...f.meta, truncated: true } };
  });
}

/** Mounts one sandboxed type into `root` (a closed shadow root VizHost created). Returns the instance VizHost drives. */
export function mountFrame(d: SandboxDeps, p: SandboxPackInfo, root: ShadowRoot, props: VizPropsLike): VizInstanceLike {
  const doc = root.ownerDocument;
  const report = (s: { state: "loading" | "ready" | "empty" | "error"; message?: string }) => { try { cur.report?.(s); } catch { /* host handler */ } };
  let cur: VizPropsLike = props;
  acquireFrame(d, p.extension, p.title);

  const iframe = createFrame(doc, p.extension, `${p.title} (third party visualization, sandboxed)`);
  iframe.style.cssText = "border:0;display:block;width:100%;height:100%;contain:strict;isolation:isolate;background:transparent";
  // X25.55: the element's colour-scheme must equal the one the frame document uses (the runtime sets it from the same theme); a mismatch makes the browser paint an opaque white canvas. Hidden until the pack has drawn, so the unthemed first paint never shows.
  const scheme = (m: string | undefined) => { iframe.style.colorScheme = m === "dark" ? "dark" : "light"; };
  scheme(props.theme?.mode); iframe.style.opacity = "0";
  iframe.style.width = props.size.width + "px"; iframe.style.height = props.size.height + "px";

  let bound: BoundFrame | undefined, done = false, mounted = false;
  const chan = () => bound?.channel;
  const exportsPending = new Map<number, { ok(b: Blob): void; bad(e: Error): void; kind: VizExportKind; timer: ReturnType<typeof setTimeout> }>();
  let exportSeq = 0, lastLink = 0, flush: ReturnType<typeof setTimeout> | undefined, pending: Partial<VizPropsLike> | undefined;

  const stop = (reason: string | undefined) => {
    if (done) return; done = true; releaseFrame(p.extension, !!reason);
    clearTimeout(flush);
    for (const [, e] of exportsPending) { clearTimeout(e.timer); e.bad(new Error("The visualization was closed")); }
    exportsPending.clear();
    if (reason) { d.audit?.(p.extension, p.id, "denied", "frame killed: " + reason); chan()?.close(); }
    else chan()?.close();
    iframe.remove();
    if (reason) report({ state: "error", message: `Misbehaved: ${p.title} was stopped (${reason}).` });
  };

  const handle = (m: FromFrame) => {
    switch (m.t) {
      case "hello":
        void bundleOf(d, p).then((buf) => { if (done) return; const copy = buf.slice(0); chan()?.send("load", { bytes: copy, ids: p.siblings }, [copy]); }, (e) => { if (!done) { report({ state: "error", message: String(e?.message ?? e).slice(0, 300) }); stop(undefined); } });
        break;
      case "ready":
        if (!m.types.includes(p.id)) { report({ state: "error", message: `The pack did not register ${p.id}.` }); stop(undefined); break; }
        if (!mounted) { mounted = true; chan()?.send("mount", { typeId: p.id, props: serial(cur) }); chan()?.expectRendered(); }
        break;
      case "rendered": iframe.style.opacity = ""; break;
      case "event": try { cur.emit(m.event as unknown as VizEventLike); } catch { /* host handler */ } break;
      case "state": try { cur.onState?.(m.state); } catch { /* host handler */ } break;
      case "report": report({ state: m.state, message: m.message }); break;
      case "error": report({ state: "error", message: m.message }); break;
      case "exported": {
        const e = exportsPending.get(m.id); if (!e) { chan()?.kill("unsolicited export"); break; }
        exportsPending.delete(m.id); clearTimeout(e.timer);
        if (m.kind !== e.kind) { chan()?.kill("export of another kind"); break; }
        if (m.error || !m.bytes) { e.bad(new Error(m.error ?? "export failed")); break; }
        const chk = exportCheck(e.kind, new Uint8Array(m.bytes));
        if ("error" in chk) e.bad(new Error(chk.error)); else e.ok(new Blob([m.bytes], { type: chk.type })); // a Blob only: never parsed into the page
        break;
      }
      case "storage":
        void storageCall(d, p.extension, m).then((value) => chan()?.send("storage.reply", { id: m.id, ok: true, value }), (err) => chan()?.send("storage.reply", { id: m.id, ok: false, error: String(err?.message ?? err).slice(0, 200) }));
        break;
      case "link": {
        const now = Date.now();
        if (now - lastLink < LIMITS.linkIntervalMs) { chan()?.kill("links too fast"); break; }
        lastLink = now;
        const url = safeLink(m.url);
        if (!url || !d.confirmLink) break;
        void d.confirmLink(url, p.title).then((ok) => { if (ok && !done) window.open(url, "_blank", "noopener,noreferrer"); });
        break;
      }
    }
  };

  bound = bindFrame(iframe, d.frameUrl, { onMessage: handle, onKill: (reason) => stop(reason), isDone: () => done });
  root.append(iframe);
  report({ state: "loading" });

  const sendUpdate = () => { flush = undefined; const u = pending; pending = undefined; if (u && mounted) chan()?.send("update", { props: serial(u) }); chan()?.expectRendered(); };
  return {
    update(u) {
      cur = { ...cur, ...u, emit: u.emit ?? cur.emit, report: u.report ?? cur.report, onState: u.onState ?? cur.onState };
      const { emit: _e, report: _r, onState: _o, ...data } = u; void _e; void _r; void _o;
      pending = { ...pending, ...data };
      if (u.theme) scheme(u.theme.mode);
      if (!flush) flush = setTimeout(sendUpdate, 16); // coalesced: the latest data wins
    },
    resize(size) { iframe.style.width = size.width + "px"; iframe.style.height = size.height + "px"; if (mounted) chan()?.send("resize", { size }); },
    export(kind: VizExportKind) {
      return new Promise<Blob>((ok, bad) => {
        if (!mounted || done) return bad(new Error("Nothing is drawn to export"));
        const id = ++exportSeq;
        const timer = setTimeout(() => { exportsPending.delete(id); bad(new Error("The export took too long")); }, 15_000);
        exportsPending.set(id, { ok, bad, kind, timer });
        chan()?.send("export", { id, kind });
      });
    },
    focus() { iframe.focus(); },
    highlight(sel: VizSelectionLike | null) { if (mounted) chan()?.send("highlight", { selection: sel }); },
    destroy() { try { chan()?.send("destroy"); } catch { /* closing */ } stop(undefined); },
  };
}
