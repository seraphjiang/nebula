// The confirmation a scripted destructive command must pass. The dialog lives in a closed shadow root that the shell created and is shown
// in the browser top layer (<dialog>.showModal), so no extension overlay can outrank it; its tokens are pinned to boot-time values
// (shell/tokens.ts), so document-level --nb-* properties cannot restyle it; and a click only counts when it is a trusted user click AND the
// button is the topmost element at that point (elementFromPoint, R36-03). Extensions can neither read the dialog nor script a click on it.
// R37-01: an extension can reach the host element and detach and re-attach it (which drops the dialog out of the top layer), so the host is
// watched: removing or moving it denies the request at once (the queue moves on), and Allow also needs the dialog to be still modal, nothing
// above it and the button unobscured (toplayer.ts watchSurface). What it cannot do: stop an extension from denying the request that way.
import type { ConfirmRequest } from "./commands";
import { maskSecrets } from "./mask";
import { native } from "../native";
import { pinTokens } from "../tokens";
import { rememberFocus } from "../focus-return";
import { SCRIM_CSS, hitsHost, watchSurface, type Surface } from "../toplayer";

const CSS = `:host{all:initial}${SCRIM_CSS}
.box{max-width:30rem;width:calc(100% - 32px);background:var(--nb-card,#fff);color:var(--nb-fg,#111);border:1px solid var(--nb-border-strong,#ccc);border-radius:var(--nb-radius-lg,10px);box-shadow:var(--nb-shadow,0 8px 30px rgba(0,0,0,.3));padding:20px;display:grid;gap:12px}
h2{margin:0;font-size:var(--nb-text-lg,16px)}p{margin:0}code,pre{font-family:var(--nb-mono,monospace);font-size:12px;white-space:pre-wrap;word-break:break-all;background:var(--nb-muted,#eee);border-radius:6px;padding:6px 8px;display:block;max-height:9rem;overflow:auto}
.row{display:flex;gap:8px;justify-content:flex-end}`;

/** R201-01: what the dialog draws of the input; a cut says so, so the person never reads less than is sent without knowing. */
const shown = (t: string): string => (t.length > 600 ? t.slice(0, 600) + `\n... and ${t.length - 600} more characters` : t);
export function createConfirm(deps: { base: string; attachShadow: (this: Element, init: ShadowRootInit) => ShadowRoot; timeoutMs?: number; /** True when an extension root holds an open popover or modal dialog (shell/app.ts). */ above?: () => boolean }) {
  let queue: Promise<unknown> = Promise.resolve();
  const ask = (req: ConfirmRequest) => new Promise<boolean>((resolve) => {
    const giveBack = rememberFocus(); // X25.p45-2: whatever had focus when the dialog opened gets it back when it closes
    const host = document.createElement("div");
    host.dataset.nebulaConfirm = "";
    const root = deps.attachShadow.call(host, { mode: "closed" });
    const link = document.createElement("link");
    link.rel = "stylesheet"; link.href = deps.base + "/_shell/shell.css"; // the shell's own sheet: tokens and .nb- buttons
    const style = document.createElement("style");
    style.textContent = CSS;
    const scrim = document.createElement("dialog");
    scrim.className = "scrim"; pinTokens(scrim);
    const box = document.createElement("div");
    box.className = "box";
    box.setAttribute("role", "alertdialog"); box.setAttribute("aria-modal", "true"); box.setAttribute("aria-labelledby", "t"); box.setAttribute("aria-describedby", "d");
    const h = document.createElement("h2"); h.id = "t"; h.textContent = (req.heading ?? "A script wants to run a destructive action").slice(0, 120);
    const p = document.createElement("p"); p.id = "d"; // X25.p32-3: the title is shown once, as the label below; a description that starts with it ("<title>: ...") loses that start here
    const lead = req.label ? req.label + ": " : "";
    const d = lead && req.description.startsWith(lead) ? req.description.slice(lead.length) : req.description;
    p.textContent = (d.charAt(0).toUpperCase() + d.slice(1)).slice(0, 480);
    const id = document.createElement("code"); id.textContent = (req.label ?? req.id).slice(0, 120);
    // R177-02: the automation id is shown again (the label is the title); the shell's own first-run question has no id of its own to show
    const aid = req.label && req.label !== req.id && req.id.startsWith("ext.") ? document.createElement("small") : null;
    if (aid) { aid.textContent = req.id.slice(0, 160); aid.dataset.testid = "automation-confirm-id"; aid.style.cssText = "display:block;margin:0 0 8px;color:var(--nb-muted-fg);font-size:var(--nb-text-sm);overflow-wrap:anywhere"; }
    const inp = document.createElement("pre"); inp.textContent = Object.keys(req.input ?? {}).length ? shown(JSON.stringify(maskSecrets(req.input), null, 2)) : "No input";
    const row = document.createElement("div"); row.className = "row";
    const mk = (label: string, cls: string, testid: string, ok: boolean) => {
      const b = document.createElement("button"); b.type = "button"; b.className = "nb-btn " + cls; b.textContent = label; b.dataset.testid = testid;
      b.addEventListener("click", (ev) => { if (ok ? surface.allow(ev) : hitsHost(ev, host)) done(ok); }); // a synthetic click() from script, a covered button or a detached host is ignored
      return b;
    };
    const cancel = mk("Cancel", "nb-btn-outline", "automation-confirm-cancel", false);
    const allow = mk("Allow", "nb-btn-danger", "automation-confirm-allow", true);
    row.append(cancel, allow);
    box.append(h, p, id, ...(aid ? [aid] : []), inp, row);
    scrim.append(box);
    root.append(link, style, scrim);
    const timer = setTimeout(() => done(false), deps.timeoutMs ?? 60_000);
    const onKey = (ev: KeyboardEvent) => { if (ev.key === "Escape" && native.trusted(ev)) { ev.preventDefault(); done(false); } }; // preventDefault: the dock (another document listener) sees defaultPrevented and keeps itself open
    let surface: Surface;
    const done = (ok: boolean) => { clearTimeout(timer); surface?.stop(); document.removeEventListener("keydown", onKey, true); host.remove(); resolve(ok); try { giveBack(); } catch { /* an element that refuses focus must not wedge the queue (R194-02) */ } };
    document.addEventListener("keydown", onKey, true);
    scrim.addEventListener("cancel", (ev) => { ev.preventDefault(); done(false); });
    document.body.append(host);
    scrim.showModal();
    surface = watchSurface(host, scrim, () => done(false), deps.above);
    cancel.focus(); // the safe choice has focus
  });
  // one dialog at a time
  return (req: ConfirmRequest) => { const r = queue.then(() => ask(req)); queue = r.catch(() => undefined); return r; };
}
