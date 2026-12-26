// The confirmation a scripted destructive command must pass. The dialog lives in a closed shadow root that the shell created,
// and only a trusted user click (event.isTrusted) answers it: page scripts and extensions can neither read it nor click it.
import type { ConfirmRequest } from "./commands";
import { maskSecrets } from "./mask";

const CSS = `:host{all:initial}.scrim{position:fixed;inset:0;z-index:2147483000;background:var(--nb-overlay,rgba(0,0,0,.5));display:grid;place-items:center;font:var(--nb-font-size,14px)/1.5 var(--nb-font,system-ui)}
.box{max-width:30rem;width:calc(100% - 32px);background:var(--nb-card,#fff);color:var(--nb-fg,#111);border:1px solid var(--nb-border-strong,#ccc);border-radius:var(--nb-radius-lg,10px);box-shadow:var(--nb-shadow,0 8px 30px rgba(0,0,0,.3));padding:20px;display:grid;gap:12px}
h2{margin:0;font-size:var(--nb-text-lg,16px)}p{margin:0}code,pre{font-family:var(--nb-mono,monospace);font-size:12px;white-space:pre-wrap;word-break:break-all;background:var(--nb-muted,#eee);border-radius:6px;padding:6px 8px;display:block;max-height:9rem;overflow:auto}
.row{display:flex;gap:8px;justify-content:flex-end}`;

export function createConfirm(deps: { base: string; attachShadow: (this: Element, init: ShadowRootInit) => ShadowRoot; timeoutMs?: number }) {
  let queue: Promise<unknown> = Promise.resolve();
  const ask = (req: ConfirmRequest) => new Promise<boolean>((resolve) => {
    const host = document.createElement("div");
    host.dataset.nebulaConfirm = "";
    const root = deps.attachShadow.call(host, { mode: "closed" });
    const link = document.createElement("link");
    link.rel = "stylesheet"; link.href = deps.base + "/_shell/shell.css"; // the shell's own sheet: tokens and .nb- buttons
    const style = document.createElement("style");
    style.textContent = CSS;
    const scrim = document.createElement("div");
    scrim.className = "scrim";
    const box = document.createElement("div");
    box.className = "box";
    box.setAttribute("role", "alertdialog"); box.setAttribute("aria-modal", "true"); box.setAttribute("aria-labelledby", "t"); box.setAttribute("aria-describedby", "d");
    const h = document.createElement("h2"); h.id = "t"; h.textContent = "A script wants to run a destructive action";
    const p = document.createElement("p"); p.id = "d"; p.textContent = req.description.slice(0, 300);
    const id = document.createElement("code"); id.textContent = req.id;
    const inp = document.createElement("pre"); inp.textContent = JSON.stringify(maskSecrets(req.input), null, 2).slice(0, 600);
    const row = document.createElement("div"); row.className = "row";
    const mk = (label: string, cls: string, testid: string, ok: boolean) => {
      const b = document.createElement("button"); b.type = "button"; b.className = "nb-btn " + cls; b.textContent = label; b.dataset.testid = testid;
      b.addEventListener("click", (ev) => { if (ev.isTrusted) done(ok); }); // a synthetic click() from script is ignored
      return b;
    };
    const cancel = mk("Cancel", "nb-btn-outline", "automation-confirm-cancel", false);
    const allow = mk("Allow", "nb-btn-danger", "automation-confirm-allow", true);
    row.append(cancel, allow);
    box.append(h, p, id, inp, row);
    scrim.append(box);
    root.append(link, style, scrim);
    const timer = setTimeout(() => done(false), deps.timeoutMs ?? 60_000);
    const onKey = (ev: KeyboardEvent) => { if (ev.key === "Escape" && ev.isTrusted) done(false); };
    const done = (ok: boolean) => { clearTimeout(timer); document.removeEventListener("keydown", onKey, true); host.remove(); resolve(ok); };
    document.addEventListener("keydown", onKey, true);
    document.body.append(host);
    cancel.focus(); // the safe choice has focus
  });
  // one dialog at a time
  return (req: ConfirmRequest) => { const r = queue.then(() => ask(req)); queue = r.catch(() => undefined); return r; };
}
