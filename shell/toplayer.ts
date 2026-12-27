import { native } from "./native";
// Shared by the shell's own modal surfaces (confirm, extension dialogs, consent, notices): they live in the browser top layer
// (<dialog>.showModal(), which no z-index can outrank) inside a closed root, and a click only counts when the control is really what the
// pointer hit. Every DOM call below goes through the captured originals in ./native (R38-01), never the live prototypes.
export const SCRIM_CSS = `dialog.scrim{position:fixed;inset:0;width:100%;height:100%;max-width:none;max-height:none;margin:0;padding:0;border:0;background:var(--nb-overlay);color:var(--nb-fg);display:grid;place-items:center;opacity:1;visibility:visible;pointer-events:auto;transform:none;filter:none;clip-path:none;font:var(--nb-font-size)/1.5 var(--nb-font)}
dialog.scrim:not([open]){display:none}dialog.scrim::backdrop{background:transparent}`;

/** R37-01: what a shell-owned modal surface must keep true while it asks the person something. The host is a light-DOM element an extension can
 * reach (querySelector), detach and re-attach: that drops the <dialog> out of the top layer, after which it is an ordinary fixed element that a
 * pointer-events:none decoy can sit over. So (1) removing or moving the host fails the surface closed at once (`lose`), (2) an affirmative click
 * (`allow`) also needs the dialog still to be modal, no other top-layer element the shell can see (an open popover or modal dialog of the light DOM)
 * and no open popover or modal dialog in the extension roots the shell holds (`above`, given by the shell: an extension's own popover is in the top layer
 * above the dialog and a pointer-events:none caption in it passes the hit-test; IntersectionObserver v2 would see it but reported "obscured" for a clean dialog
 * in the test browser, so it is not used), and (3) no affirmative click counts in the first 300 ms after the surface appears. A negative answer (Cancel, Escape) is never blocked by these. */
export interface Surface { allow(ev: Event): boolean; stop(): void }
export function watchSurface(host: HTMLElement, dlg: HTMLDialogElement, lose: () => void, above?: () => boolean, armMs = 300): Surface {
  const born = native.now();
  let gone = false;
  const fail = () => { if (!gone) { gone = true; stop(); lose(); } };
  const stop = native.observeRemovals(native.documentElement(), (removed) => {
    for (const n of removed) if (n === host || native.contains(n, host)) { fail(); return; }
    if (!native.isConnected(host)) fail();
  });
  return {
    stop,
    allow(ev) {
      if (gone || !hitsHost(ev, host) || !native.isConnected(host) || !native.dialogOpen(dlg) || native.now() - born < armMs) return false;
      try { if (!native.matches(dlg, ":modal")) return false; } catch { return false; }
      try { if (native.probe(":popover-open, dialog:modal")) return false; } catch { /* no :popover-open support */ }
      try { if (above?.()) return false; } catch { return false; }
      return true;
    },
  };
}

/** R37-02: is a shell-drawn notice really on screen: attached, rendered (not display:none or content-visibility), opaque, visible, non-empty, and open in the top layer.
 * R38-01: best effort: it uses the captured APIs, but an extension can still change what the browser paints (a stylesheet) in ways no API call reveals. */
export function noticeShown(host: Element, el: HTMLElement): boolean {
  try {
    if (!native.isConnected(host) || native.parentNode(host) !== native.body() || !native.isConnected(el)) return false;
    if (native.hasAttribute(el, "popover") && !native.matches(el, ":popover-open")) return false;
    if (!native.checkVisibility(el, { checkOpacity: true, opacityProperty: true, checkVisibilityCSS: true, visibilityProperty: true })) return false;
    if (native.style(el, "display") === "none" || native.style(el, "visibility") !== "visible" || Number(native.style(el, "opacity")) < 0.9) return false;
    const r = native.rect(el), v = native.viewport();
    return r.width > 8 && r.height > 8 && r.right > 0 && r.bottom > 0 && r.left < v.w && r.top < v.h;
  } catch { return false; }
}

/** R36-03: the control must be the topmost thing at the click point: an overlay, an opacity trick or a clip on top of the button defeats the click. */
export function hitsHost(ev: Event, host: Element): boolean {
  if (!native.trusted(ev) || !native.isConnected(host)) return false;
  const p = native.pointer(ev), t = native.currentTarget(ev);
  let x = p.x, y = p.y;
  if (!p.detail && t) { const r = native.rect(t); x = r.left + r.width / 2; y = r.top + r.height / 2; } // a keyboard activation has no pointer position
  return native.elementsFromPoint(x, y)[0] === host;
}
