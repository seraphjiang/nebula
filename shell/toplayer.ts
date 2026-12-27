// Shared by the shell's own modal surfaces (confirm, extension dialogs, consent, notices): they live in the browser top layer
// (<dialog>.showModal(), which no z-index can outrank) inside a closed root, and a click only counts when the control is really what the
// pointer hit.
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
  const born = performance.now();
  let gone = false;
  const fail = () => { if (!gone) { gone = true; stop(); lose(); } };
  const mo = new MutationObserver((recs) => {
    for (const r of recs) for (const n of r.removedNodes) if (n === host || (n as Element).contains?.(host)) { fail(); return; }
    if (!host.isConnected) fail();
  });
  mo.observe(document.documentElement, { childList: true, subtree: true });
  const stop = () => mo.disconnect();
  return {
    stop,
    allow(ev) {
      if (gone || !hitsHost(ev, host) || !host.isConnected || !dlg.open || performance.now() - born < armMs) return false;
      try { if (!dlg.matches(":modal")) return false; } catch { return false; }
      try { if (document.querySelector(":popover-open, dialog:modal")) return false; } catch { /* no :popover-open support */ }
      try { if (above?.()) return false; } catch { return false; }
      return true;
    },
  };
}

/** R37-02: is a shell-drawn notice really on screen: attached, rendered (not display:none or content-visibility), opaque, visible, non-empty, and open in the top layer. */
export function noticeShown(host: Element, el: HTMLElement): boolean {
  try {
    if (!host.isConnected || host.parentNode !== document.body || !el.isConnected) return false;
    if (el.hasAttribute("popover") && !el.matches(":popover-open")) return false;
    const cv = (el as HTMLElement & { checkVisibility?: (o?: object) => boolean }).checkVisibility;
    if (cv && !cv.call(el, { checkOpacity: true, opacityProperty: true, checkVisibilityCSS: true, visibilityProperty: true })) return false;
    const cs = getComputedStyle(el);
    if (cs.display === "none" || cs.visibility !== "visible" || Number(cs.opacity) < 0.9) return false;
    const r = el.getBoundingClientRect();
    return r.width > 8 && r.height > 8 && r.right > 0 && r.bottom > 0 && r.left < innerWidth && r.top < innerHeight;
  } catch { return false; }
}

/** R36-03: the control must be the topmost thing at the click point: an overlay, an opacity trick or a clip on top of the button defeats the click. */
export function hitsHost(ev: Event, host: Element): boolean {
  if (!ev.isTrusted || !host.isConnected) return false;
  const m = ev as MouseEvent, t = ev.currentTarget as Element | null;
  let x = m.clientX, y = m.clientY;
  if (!m.detail && t) { const r = t.getBoundingClientRect(); x = r.left + r.width / 2; y = r.top + r.height / 2; } // a keyboard activation has no pointer position
  return document.elementsFromPoint(x, y)[0] === host;
}
