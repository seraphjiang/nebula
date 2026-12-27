// Publishes window.nebula (commands, page context, theme) and keeps the machine-readable context block in the DOM in sync.
// Playwright, a browser MCP server and the in-app agent all use this one surface. See docs/AUTOMATION.md.
import { CommandError, type Commands } from "./commands";
import { toScriptJSON, type PageContext } from "./context";
import type { Diagnostics } from "../diagnostics";
import type { ThemeManager } from "../theme/manager";

export interface InstallOpts {
  commands: Commands;
  diagnostics: Diagnostics;
  describe(): PageContext;
  enabled(): boolean;
  theme: ThemeManager;
  /** Elements and roots whose changes should refresh the context block. */
  observe(): Node[];
  indicator: HTMLElement;
}

const BLOCK_ID = "nebula-context";

export function installAutomation(o: InstallOpts) {
  const doc = document;
  const guard = () => { if (!o.enabled()) throw new CommandError("automation_disabled", "scripted control of the UI is switched off (config ui.automation.enabled)"); };
  const dguard = () => { if (!o.diagnostics.enabled()) throw new CommandError("forbidden", "developer diagnostics are off or need an administrator (config ui.devtools.enabled)"); };
  // The block exists only while automation is allowed: with it off, the page publishes nothing extra.
  let timer: ReturnType<typeof setTimeout> | undefined;
  let watched: Node[] = [];
  const mo = new MutationObserver(() => schedule());
  const sync = () => {
    timer = undefined;
    let el = doc.getElementById(BLOCK_ID);
    if (!o.enabled()) { el?.remove(); return; }
    if (!el) { el = doc.createElement("script"); el.id = BLOCK_ID; el.setAttribute("type", "application/nebula-context+json"); doc.head.append(el); }
    el.textContent = toScriptJSON(o.describe());
    const now = o.observe();
    if (now.length !== watched.length || now.some((n, i) => n !== watched[i])) {
      mo.disconnect();
      for (const n of now) mo.observe(n, { subtree: true, childList: true, attributes: true, characterData: true, attributeFilter: ["aria-current", "aria-expanded", "aria-checked", "disabled", "hidden", "data-nav-open", "aria-pressed", "open", "value"] });
      watched = now;
    }
  };
  const schedule = () => { if (timer === undefined) timer = setTimeout(sync, 60); };
  let hideAt: ReturnType<typeof setTimeout> | undefined;
  const flash = () => { o.indicator.hidden = false; clearTimeout(hideAt); hideAt = setTimeout(() => { o.indicator.hidden = true; }, 8000); };

  const nebula = Object.freeze({
    version: "1",
    automation: Object.freeze({ get enabled() { return o.enabled(); } }),
    commands: Object.freeze({
      /** Commands that can run on this page right now, with their input schemas. */
      list() { guard(); return o.commands.runnable(); },
      /** Every registered command, including the ones the current page or user cannot run (see `available`, `allowed`, `reason`). */
      listAll() { guard(); return o.commands.all(); },
      /** The last 100 command runs (id, source "ui" | "automation", outcome). A click on a button shows up here too. */
      history() { guard(); return o.commands.history(); },
      /** Run a command. Destructive ones raise a confirmation dialog that a person must accept; { confirm: true } is honoured only in test mode (ui.automation.auto_confirm). Rejects with an Error whose message starts with a code, e.g. "forbidden: ...". */
      run(id: string, input?: unknown, opts?: { confirm?: boolean }) { return o.commands.automation(id, input, opts).finally(schedule); },
    }),
    // Read-only developer diagnostics (shell/diagnostics.ts): administrators and config ui.devtools.enabled only.
    diagnostics: Object.freeze({
      get enabled() { return o.diagnostics.enabled(); },
      requests() { dguard(); return o.diagnostics.requests(); },
      extensions() { dguard(); return o.diagnostics.extensions(); },
      pageAccess() { dguard(); return o.diagnostics.pageAccess(); },
      /** Journeys recorded in this tab while telemetry.journey.mode is local (X33.2d). */
      journeys() { dguard(); return o.diagnostics.journeys(); },
      clear() { dguard(); o.diagnostics.clear(); },
    }),
    page: Object.freeze({ describe(): PageContext { guard(); return o.describe(); } }),
    theme: Object.freeze({
      get name() { return o.theme.name; },
      list: () => o.theme.list(),
      set: (name: string) => o.theme.set(name).finally(schedule),
    }),
  });
  Object.defineProperty(window, "nebula", { value: nebula, writable: false, configurable: false, enumerable: false });
  schedule();
  return { refresh: schedule, flash, dispose() { mo.disconnect(); doc.getElementById(BLOCK_ID)?.remove(); } };
}
