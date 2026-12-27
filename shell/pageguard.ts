// R36-01: what stands between an extension and the pixels or the sensitive page data of the page a person is on (ctx.page.capture,
// ctx.page.context). The permission alone was a promise; this makes the shell enforce what the install dialog says:
//   1. Every call needs transient user activation and a trusted click or key press the shell itself saw in the last 3 seconds (a click or key press just now), so a timer or a background task is refused.
//   2. Every call is shown to the person by the shell ("<extension> took a picture of this page"), in a closed root in the top layer, with the
//      extension's name taken from its reviewed manifest, and is written to an access log (console and, for administrators, devtools).
//   3. Calls are rate limited per extension.
//   4. includeSensitive is honoured only after a consent dialog the shell draws, listing what will be read; it answers only to a trusted click
//      on a button that is the topmost element at that point (an extension can neither script it nor cover it). Consent covers 30 seconds.
//   5. R37-02: the notice is verified to be on screen (attached, rendered, opaque, in the top layer, non-empty) after a frame and again after the pixels
//      were taken; if an extension hid it (display:none from a style, removal in a MutationObserver) the call is refused and nothing is returned.
//   6. R37-01: the consent dialog's host is watched like the confirmation (toplayer.ts watchSurface): detaching it declines at once.
// What it cannot do: tell a click the person meant for the extension from one meant for something else; the extension's own button is exactly
// such a click. The notice is how the person finds out afterwards, and the log is how an administrator does.
import { pinTokens } from "./tokens";
import { SCRIM_CSS, noticeShown, watchSurface, type Surface } from "./toplayer";

export interface PageAccess { at: number; extension: string; what: "capture" | "context" | "context+sensitive"; result: "allowed" | "refused"; reason?: string }
export interface GuardDeps {
  base: string;
  attachShadow: (this: Element, init: ShadowRootInit) => ShadowRoot;
  nameOf(extensionId: string): string;
  /** Labels of the extension page data that includeSensitive would release (what the consent dialog lists). */
  sensitiveItems(): string[];
  log?(a: PageAccess): void;
  active?(): boolean;
  /** True when the shell itself saw a trusted pointer or key event a moment ago. Browsers also grant activation after a navigation, so the flag alone is not enough. */
  recentInput?(): boolean;
  /** True when an extension root holds an open popover or modal dialog (a decoy above the consent dialog). */
  above?(): boolean;
  now?(): number;
  perMinute?: number;
  noticeMs?: number;
  consentMs?: number;
}
const ACTIVE = () => (navigator as Navigator & { userActivation?: { isActive: boolean } }).userActivation?.isActive === true;
const CSS = `:host{all:initial}${SCRIM_CSS}
.n{position:fixed;inset:auto 16px 16px auto;margin:0;max-width:min(26rem,calc(100vw - 32px));padding:10px 14px;border:1px solid var(--nb-border-strong);border-radius:var(--nb-radius-lg);background:var(--nb-card);color:var(--nb-fg);box-shadow:var(--nb-shadow-2);font:var(--nb-font-size)/1.5 var(--nb-font);width:auto;height:auto;overflow:visible}
.n b{font-weight:600}
.box{max-width:30rem;width:calc(100% - 32px);background:var(--nb-card);color:var(--nb-fg);border:1px solid var(--nb-border-strong);border-radius:var(--nb-radius-lg);box-shadow:var(--nb-shadow);padding:20px;display:grid;gap:12px}
h2{margin:0;font-size:var(--nb-text-lg)}p{margin:0}ul{margin:0;padding-left:20px}.row{display:flex;gap:8px;justify-content:flex-end}`;

export function createPageGuard(d: GuardDeps) {
  const now = d.now ?? (() => Date.now()), active = d.active ?? ACTIVE;
  const hits = new Map<string, number[]>(), consented = new Map<string, number>();
  const rec = (extension: string, what: PageAccess["what"], result: PageAccess["result"], reason?: string) => {
    const a: PageAccess = { at: now(), extension, what, result, ...(reason ? { reason } : {}) };
    try { d.log?.(a); } catch { /* logging is best effort */ }
    return a;
  };
  const refuse = (ext: string, what: PageAccess["what"], reason: string, msg: string): never => { rec(ext, what, "refused", reason); throw new Error(msg); };

  const surface = (build: (root: ShadowRoot, host: HTMLElement) => HTMLElement) => {
    const host = document.createElement("div");
    host.setAttribute("data-nebula-capture-ignore", "");
    const root = d.attachShadow.call(host, { mode: "closed" });
    const link = document.createElement("link"); link.rel = "stylesheet"; link.href = d.base + "/_shell/shell.css";
    const style = document.createElement("style"); style.textContent = CSS;
    const el = build(root, host); pinTokens(el);
    root.append(link, style, el);
    return { host, el };
  };
  const notice = (text: string, who: string) => {
    const { host, el } = surface(() => { const n = document.createElement("div"); n.className = "n"; n.setAttribute("popover", "manual"); n.setAttribute("role", "status"); return n; });
    host.dataset.nebulaPageNotice = "";
    const b = document.createElement("b"); b.textContent = who.slice(0, 80);
    el.append(b, " " + text);
    document.body.append(host);
    try { el.showPopover(); } catch { /* no popover support: the notice stays in the page layer */ }
    const n = { host, el, expired: false };
    setTimeout(() => { n.expired = true; host.remove(); }, d.noticeMs ?? 5000);
    return n;
  };
  type Notice = ReturnType<typeof notice>;
  const intact = (n: Notice) => n.expired || noticeShown(n.host, n.el);
  /** Give the page one frame (an extension's MutationObserver or style change runs before it), then check the notice is really there. */
  const settled = () => new Promise<void>((r) => { let done = false; const f = () => { if (!done) { done = true; r(); } }; setTimeout(f, 120); try { requestAnimationFrame(() => setTimeout(f, 0)); } catch { /* no frames in the background */ } });
  const last = new Map<string, Notice>();
  const consent = (ext: string, items: string[]) => new Promise<boolean>((resolve) => {
    const { host, el } = surface(() => { const s = document.createElement("dialog"); s.className = "scrim"; return s; });
    host.dataset.nebulaConsent = "";
    const dlg = el as HTMLDialogElement;
    const box = document.createElement("div"); box.className = "box"; box.setAttribute("role", "alertdialog"); box.setAttribute("aria-modal", "true");
    const h = document.createElement("h2"); h.textContent = "Share page data with " + d.nameOf(ext).slice(0, 80) + "?";
    const p = document.createElement("p"); p.textContent = "This extension asks to read what other extensions published about the page you are on. It may include query text, names and settings. Secrets are removed.";
    const ul = document.createElement("ul"); for (const i of items.slice(0, 20)) { const li = document.createElement("li"); li.textContent = i.slice(0, 120); ul.append(li); }
    if (!items.length) { const li = document.createElement("li"); li.textContent = "Nothing is published on this page right now."; ul.append(li); }
    const row = document.createElement("div"); row.className = "row";
    const mk = (label: string, cls: string, tid: string, ok: boolean) => { const b = document.createElement("button"); b.type = "button"; b.className = "nb-btn " + cls; b.textContent = label; b.dataset.testid = tid; b.addEventListener("click", (ev) => { if (ok ? watch.allow(ev) : ev.isTrusted && host.isConnected && document.elementsFromPoint((ev as MouseEvent).clientX, (ev as MouseEvent).clientY)[0] === host) done(ok); }); return b; };
    const no = mk("Do not share", "nb-btn-outline", "page-consent-deny", false), yes = mk("Share page data", "nb-btn-primary", "page-consent-allow", true);
    row.append(no, yes); box.append(h, p, ul, row); dlg.append(box);
    const timer = setTimeout(() => done(false), 60_000);
    let watch: Surface;
    const done = (ok: boolean) => { clearTimeout(timer); watch?.stop(); host.remove(); resolve(ok); };
    dlg.addEventListener("cancel", (ev) => { ev.preventDefault(); done(false); });
    document.body.append(host); dlg.showModal(); watch = watchSurface(host, dlg, () => done(false), d.above); no.focus();
  });

  const showAndCheck = async (ext: string, what: PageAccess["what"], n: Notice) => {
    await settled();
    if (!intact(n)) { n.host.remove(); n.expired = true; rec(ext, what, "refused", "notice hidden"); throw new Error(`ctx.page: the shell's notice to the person was hidden or removed (the page is not shown), so nothing was returned.`); }
  };

  return {
    /** Call first in capture() and context(). Throws (and logs) when the call must not go ahead. */
    admit(ext: string, what: "capture" | "context"): void {
      if (!(active() && (d.recentInput?.() ?? true))) refuse(ext, what, "no user activation", `ctx.page.${what} needs a click or key press from the person: it was called with no user activation, so it was refused.`);
      const t = now(), w = (hits.get(ext) ?? []).filter((x) => t - x < 60_000), max = d.perMinute ?? 10;
      if (w.length >= max) refuse(ext, what, "rate limit", `ctx.page.${what}: too many calls (more than ${max} a minute); try again shortly.`);
      w.push(t); hits.set(ext, w);
    },
    /** After admit(): tell the person what happened, and (includeSensitive) ask them. Resolves true when the extension may have the sensitive data. */
    async announce(ext: string, what: "capture" | "context", sensitive: boolean): Promise<boolean> {
      const who = d.nameOf(ext);
      if (sensitive) {
        const t = now();
        if (!((consented.get(ext) ?? 0) > t - (d.consentMs ?? 30_000))) {
          const ok = await consent(ext, d.sensitiveItems());
          if (!ok) { rec(ext, "context+sensitive", "refused", "person declined"); notice("was not given page data (you declined).", who); return false; }
          consented.set(ext, now());
        }
        const n = notice("read page details, including data other extensions published.", who);
        await showAndCheck(ext, "context+sensitive", n);
        rec(ext, "context+sensitive", "allowed"); last.set(ext, n); return true;
      }
      const n = notice(what === "capture" ? "took a picture of this page." : "read page details.", who);
      await showAndCheck(ext, what, n);
      rec(ext, what, "allowed"); last.set(ext, n);
      return true;
    },
    /** R37-02: call again after the pixels or data were produced and before they are returned: throws (and logs) if the notice was hidden meanwhile. */
    verify(ext: string, what: "capture" | "context"): void {
      const n = last.get(ext);
      if (!n || !intact(n)) refuse(ext, what, "notice hidden", `ctx.page.${what}: the shell's notice to the person was hidden or removed, so nothing was returned.`);
    },
  };
}
