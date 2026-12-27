// Shared by the shell's own modal surfaces (confirm, extension dialogs, consent, notices): they live in the browser top layer
// (<dialog>.showModal(), which no z-index can outrank) inside a closed root, and a click only counts when the control is really what the
// pointer hit.
export const SCRIM_CSS = `dialog.scrim{position:fixed;inset:0;width:100%;height:100%;max-width:none;max-height:none;margin:0;padding:0;border:0;background:var(--nb-overlay);color:var(--nb-fg);display:grid;place-items:center;opacity:1;visibility:visible;pointer-events:auto;transform:none;filter:none;clip-path:none;font:var(--nb-font-size)/1.5 var(--nb-font)}
dialog.scrim:not([open]){display:none}dialog.scrim::backdrop{background:transparent}`;

/** R36-03: the control must be the topmost thing at the click point: an overlay, an opacity trick or a clip on top of the button defeats the click. */
export function hitsHost(ev: Event, host: Element): boolean {
  if (!ev.isTrusted || !host.isConnected) return false;
  const m = ev as MouseEvent, t = ev.currentTarget as Element | null;
  let x = m.clientX, y = m.clientY;
  if (!m.detail && t) { const r = t.getBoundingClientRect(); x = r.left + r.width / 2; y = r.top + r.height / 2; } // a keyboard activation has no pointer position
  return document.elementFromPoint(x, y) === host;
}
