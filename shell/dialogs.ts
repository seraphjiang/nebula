// The modal dialog behind ctx.ui.openDialog (X26): chrome the shell draws (title, close, Escape, focus trap, focus return, inert page)
// around content an extension mounts. The dialog lives in a closed shadow root the shell created; the extension's content goes into a
// second closed root inside it with the extension's own manifest styles, so neither can reach the other. It is marked
// data-nebula-capture-ignore so page capture never includes the dialog that asked for the capture.
// R36-02/03: the shell draws "From <extension name>" under the title (not part of the definition, so an extension cannot change or hide it),
// R37-01: the host is watched; if an extension detaches or moves it (which drops the dialog out of the top layer and would leave the page inert) the dialog closes.
// the dialog is shown in the browser top layer (showModal, no z-index outranks it) and its tokens are pinned to boot-time values (tokens.ts).
import type { DialogDef, DialogHandle, MountProps, ThemeApi } from "../packages/sdk/src/index";
import { iconEl } from "../packages/ui/src/icons";
import { pinTokens } from "./tokens";
import { native } from "./native";
import { SCRIM_CSS, watchSurface, type Surface } from "./toplayer";

const CSS = `:host{all:initial}
${SCRIM_CSS}dialog.scrim{padding:16px}
.from{margin:0;padding:6px 18px;font-size:var(--nb-text-xs,12px);color:var(--nb-muted-fg,#52525b);background:var(--nb-muted,#f4f4f5);border-bottom:1px solid var(--nb-border,#ddd)}.from b{color:var(--nb-fg,#111);font-weight:600}
.panel{width:min(40rem,100%);max-height:calc(100dvh - 32px);display:grid;grid-template-rows:auto auto minmax(0,1fr);background:var(--nb-card,#fff);color:var(--nb-fg,#111);border:1px solid var(--nb-border-strong,#ccc);border-radius:var(--nb-radius-lg,10px);box-shadow:var(--nb-shadow-2,0 8px 30px rgba(0,0,0,.3));overflow:hidden}
.panel[data-size=wide]{width:min(64rem,100%)}
header{display:flex;align-items:center;gap:8px;padding:12px 12px 12px 18px;border-bottom:1px solid var(--nb-border,#ddd)}
h2{margin:0;flex:1;font-size:var(--nb-text-lg,16px);font-weight:600}
.body{min-height:0;overflow:auto;overscroll-behavior:contain}
@media (max-width:640px){dialog.scrim{padding:0;align-items:end}.panel{width:100%;max-height:100dvh;border-radius:var(--nb-radius-lg,10px) var(--nb-radius-lg,10px) 0 0}}`;
const FOCUSABLE = 'a[href],button:not([disabled]),input:not([disabled]):not([type=hidden]),select:not([disabled]),textarea:not([disabled]),[tabindex]:not([tabindex="-1"])';

export interface DialogDeps {
  base: string;
  attachShadow: (this: Element, init: ShadowRootInit) => ShadowRoot;
  /** Stylesheet URLs of an extension's manifest (already resolved against the base path and version). */
  stylesOf(extensionId: string): string[];
  /** The extension's display name from its reviewed manifest, for the shell-drawn attribution line. */
  nameOf(extensionId: string): string;
  theme: ThemeApi;
  route(): MountProps["route"];
  /** The shell's page root, made inert while a dialog is open. */
  pageRoot(): HTMLElement | null;
  /** Lets the capture service and focus return find roots (the shell is the only holder). */
  remember(host: Element, root: ShadowRoot): void;
  rootOf(host: Element): ShadowRoot | null | undefined;
}

export function createDialogs(d: DialogDeps) {
  const open = new Map<string, { close(): void }>(); // one dialog per extension
  const deepActive = (): HTMLElement | null => {
    let a = document.activeElement as HTMLElement | null;
    for (let i = 0; a && i < 8; i++) { const r = d.rootOf(a) ?? a.shadowRoot; const n = r?.activeElement as HTMLElement | null | undefined; if (!n) break; a = n; }
    return a;
  };
  return {
    open(extensionId: string, def: DialogDef, onClosed?: (byPerson: boolean) => void): DialogHandle {
      open.get(extensionId)?.close();
      const returnTo = deepActive();
      const host = document.createElement("div");
      host.dataset.nebulaDialog = ""; host.dataset.extension = extensionId; host.setAttribute("data-nebula-capture-ignore", "");
      const root = d.attachShadow.call(host, { mode: "closed" });
      d.remember(host, root);
      const link = document.createElement("link"); link.rel = "stylesheet"; link.href = d.base + "/_shell/shell.css";
      const style = document.createElement("style"); style.textContent = CSS;
      const scrim = document.createElement("dialog"); scrim.className = "scrim"; pinTokens(scrim);
      const panel = document.createElement("div"); panel.className = "panel"; panel.dataset.size = def.size ?? "default";
      panel.setAttribute("role", "dialog"); panel.setAttribute("aria-modal", "true"); panel.setAttribute("aria-labelledby", "t");
      const head = document.createElement("header");
      const h = document.createElement("h2"); h.id = "t"; h.textContent = def.title.slice(0, 120);
      const x = document.createElement("button"); x.type = "button"; x.className = "nb-iconbtn"; x.setAttribute("aria-label", "Close"); x.dataset.testid = "dialog-close";
      x.append(iconEl("x", 18));
      head.append(h, x);
      const from = document.createElement("p"); from.className = "from"; from.dataset.testid = "dialog-from";
      const fromName = document.createElement("b"); fromName.textContent = d.nameOf(extensionId).slice(0, 80);
      from.append("From ", fromName, " (extension)");
      const bodyHost = document.createElement("div"); bodyHost.className = "body";
      const bodyRoot = d.attachShadow.call(bodyHost, { mode: "closed" });
      d.remember(bodyHost, bodyRoot);
      for (const href of d.stylesOf(extensionId)) { const l = document.createElement("link"); l.rel = "stylesheet"; l.href = href; bodyRoot.append(l); }
      const hs = document.createElement("style"); hs.textContent = ":host{display:block;color:var(--nb-fg);font:var(--nb-font-size)/var(--nb-leading) var(--nb-font)}"; bodyRoot.append(hs);
      panel.append(head, from, bodyHost); scrim.append(panel); root.append(link, style, scrim);

      let surface: Surface | undefined;
      let mountD: { dispose(): void } | void | undefined, closed = false;
      const ac = new AbortController();
      const page = d.pageRoot();
      const wasInert = page?.inert ?? false;
      const focusables = () => [x, ...[...bodyRoot.querySelectorAll<HTMLElement>(FOCUSABLE)].filter((e) => !e.closest("[hidden]") && e.getClientRects().length > 0)];
      const active = () => (bodyRoot.activeElement ?? root.activeElement) as HTMLElement | null;
      const onKey = (ev: KeyboardEvent) => {
        if (ev.key === "Escape") { ev.preventDefault(); ev.stopPropagation(); if (native.trusted(ev)) personClose(ev); else handle.close(); return; }
        if (ev.key !== "Tab") return;
        const list = focusables(); if (!list.length) return;
        const i = list.indexOf(active() as HTMLElement);
        const next = ev.shiftKey ? (i <= 0 ? list.length - 1 : i - 1) : (i === -1 || i === list.length - 1 ? 0 : i + 1);
        ev.preventDefault(); list[next]!.focus();
      };
      // R38-02: a close the person made (their own trusted click on the close button or the scrim, or Escape) is reported as such, so the shell's
      // back-off counts only closes the extension or a timer caused.
      let byPerson = false;
      const personClose = (ev: Event) => { if (native.trusted(ev)) { byPerson = true; handle.close(); } };
      const handle: DialogHandle = {
        close() {
          if (closed) return; closed = true;
          document.removeEventListener("keydown", onKey, true);
          ac.abort(); surface?.stop();
          try { mountD?.dispose(); } catch (e) { console.error("[nebula] dialog unmount failed", e); }
          host.remove();
          if (page) page.inert = wasInert;
          if (open.get(extensionId) === handle) open.delete(extensionId);
          try { returnTo?.focus?.(); } catch { /* the opener is gone */ }
          try { onClosed?.(byPerson); } catch { /* the shell's own bookkeeping */ }
          try { def.onClose?.(); } catch (e) { console.error("[nebula] dialog onClose failed", e); }
        },
        dispose() { handle.close(); },
      };
      x.addEventListener("click", (ev) => personClose(ev));
      scrim.addEventListener("pointerdown", (ev) => { if (ev.target === scrim) personClose(ev); });
      open.set(extensionId, handle);
      document.addEventListener("keydown", onKey, true);
      if (page) page.inert = true;
      scrim.addEventListener("cancel", (ev) => { ev.preventDefault(); handle.close(); }); // the browser's own close request (Escape): the keydown handler above already classified it
      document.body.append(host);
      scrim.showModal();
      surface = watchSurface(host, scrim, () => handle.close());
      Promise.resolve().then(() => def.mount({ root: bodyRoot, route: d.route(), theme: d.theme, signal: ac.signal })).then((r) => {
        if (closed) { try { (r as { dispose(): void } | void)?.dispose(); } catch { /* ignore */ } return; }
        mountD = r;
        requestAnimationFrame(() => { if (!closed) (focusables()[1] ?? x).focus(); });
      }, (e) => { console.error("[nebula] dialog failed to render", extensionId, e); handle.close(); });
      return handle;
    },
  };
}
