import { useEffect, useRef, useState } from "preact/hooks";
import { attachSeparator, Button, ChatPanel, Icon, IconButton } from "@nebula/ui";
import { CommandPalette, type Command } from "@nebula/ui/palette";
import { plain } from "./plain";
import type { HostRegistry } from "../../packages/sdk/src/host";
import { ApprovalCard } from "./approval";
import { componentNames, makeBlockRenderers } from "./blocks";
import type { ActionHost } from "./actions";
import type { Controller } from "./controller";
import type { ContextEntry, SentSummary } from "./context";

export interface Starter { text: string; /** The prompt is about what is on the page: it works best with Send page data on. */ needsData?: boolean }
const S = (text: string, needsData?: boolean): Starter => (needsData ? { text, needsData } : { text });
/** Starter prompts for the empty state, by where the person is (route prefixes only; the shell never names an extension). */
export function suggestFor(path: string): Starter[] {
  const p = path.replace(/\/+$/, "") || "/";
  if (p === "/") return [S("Is anything unhealthy in this workspace?"), S("What changed recently?"), S("What can you do here?")];
  if (p.startsWith("/explorer")) return [S("Why are there errors in the logs?", true), S("Show the busiest services in the last hour"), S("Help me write a query")];
  if (p.startsWith("/metrics")) return [S("Which metric changed most in the last hour?"), S("Explain this chart", true), S("Write a PromQL query for request errors")];
  if (p.startsWith("/traces")) return [S("Find the slowest traces"), S("Which service has the most errors?"), S("Explain this trace", true)];
  if (p.startsWith("/admin") || p.startsWith("/settings")) return [S("Which extensions need attention?"), S("What permissions did I grant?"), S("How do I add a data source?")];
  return [S("What can you do on this page?"), S("Summarize what I am looking at", true), S("Take me somewhere useful")];
}
/** X25.50: the starters as the chat draws them: one that needs the page's data says so while that data stays in the browser. */
export const annotateStarters = (list: readonly Starter[], sendPageData: boolean): (string | { text: string; note: string })[] =>
  list.map((s) => (s.needsData && !sendPageData ? { text: s.text, note: "Needs page data: turn on Send page data (above) first." } : s.text));
/** One line that names what the model gets and what stays back, instead of two counts. */
export function contextSummary(entries: readonly ContextEntry[]): string {
  const META = new Set(["frontendActions", "uiComponents", "howToUse", "note"]);
  const names = (xs: readonly ContextEntry[]) => xs.map((e) => (e.id === "route" ? `page (${e.label})` : e.label.toLowerCase())).join(", ");
  const sent = entries.filter((e) => e.sent && !META.has(e.id)), held = entries.filter((e) => !e.sent);
  return `Sent to the model: ${sent.length ? names(sent) : "nothing about the page"}${held.length ? `. Withheld: ${names(held)}` : ""}`;
}
/** What went with the most recent message: labels of what was sent and of what stayed in the browser. */
export type LastSent = SentSummary;
export interface UiState { open: boolean; palette: boolean; extPanel: string | null; suggestion: string | null; /** who suggested it (an extension's title); null for core */ suggestionFrom?: string | null; /** bumps with every new draft so the same text can be prefilled again */ draftSeq?: number; maximized: boolean; width: number }

function useStore(sub: (fn: () => void) => () => void) {
  const [, set] = useState(0);
  useEffect(() => sub(() => set((n) => n + 1)), []);
}

export function ExtPanelHost(p: { def: HostRegistry["panels"] extends Map<string, infer V> ? V : never; onClose(): void }) {
  const el = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const outer = el.current; if (!outer) return;
    const host = document.createElement("div"); outer.append(host); // a fresh child per run: a shadow root can be attached to an element once (R193-02)
    const root = host.attachShadow({ mode: "closed" });
    const ac = new AbortController();
    let d: { dispose(): void } | void;
    Promise.resolve(p.def.mount({ root, route: { path: location.pathname, params: {}, query: new URLSearchParams(location.search) }, theme: { mode: matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light", subscribe: () => ({ dispose() {} }) }, signal: ac.signal }))
      .then((x) => { if (ac.signal.aborted) x?.dispose(); else d = x; }).catch((e) => { root.textContent = "Panel failed: " + String(e?.message ?? e); });
    return () => { ac.abort(); try { d?.dispose(); } catch { /* ignore */ } host.remove(); };
  }, [p.def]);
  return (
    <section class="nb-agent-ext" aria-label={plain(p.def.title)}>
      <div class="nb-panel-head"><h3 class="nb-panel-title" data-testid="agent-ext-heading">{plain(p.def.title)}</h3><IconButton icon="x" label="Close panel" onClick={p.onClose} style="width:28px;height:28px" /></div>
      <div ref={el} />
    </section>
  );
}

/** X25.p42-3: the visible way to the extension panels: a button in the dock header that lists them (a framed one already carries "(third-party)" in its title) and opens the same view the palette command opens. */
export function PanelsMenu(p: { panels: { key: string; title: string }[]; current: string | null; onOpen(id: string): void }) {
  const [open, setOpen] = useState(false);
  const wrap = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    // The dock is a closed root: a listener on `document` sees the dock host as the target, and composedPath() leaves out nodes inside a closed root (R193-01).
    // So a press inside the dock is judged by a listener on the root itself (the target is real there), and the document listener handles presses outside the dock only.
    const w = wrap.current, rootNode = w?.getRootNode() as ShadowRoot | Document | undefined, dockHost = rootNode && "host" in rootNode ? rootNode.host : null;
    const inDock = (e: Event) => { if (!w?.contains(e.target as Node)) setOpen(false); };
    const outside = (e: Event) => { if (dockHost && e.target === dockHost) return; setOpen(false); };
    rootNode?.addEventListener("pointerdown", inDock);
    document.addEventListener("pointerdown", outside);
    return () => { rootNode?.removeEventListener("pointerdown", inDock); document.removeEventListener("pointerdown", outside); };
  }, [open]);
  const items = () => [...(wrap.current?.querySelectorAll<HTMLElement>(".nb-agent-panels-item") ?? [])];
  // X25.p45-1: the entry index lives in a ref and focus moves synchronously, so keys pressed faster than a frame each act on the entry the last key chose
  // (reading the focused element, or moving focus in a frame callback, dropped fast keys). Opening by key waits for the list to render, then focuses `want`.
  const at = useRef(-1), pend = useRef<{ keys: string[]; t: number } | null>(null);
  const go = (i: number) => { const l = items(); if (!l.length) return; at.current = Math.max(0, Math.min(l.length - 1, i)); l[at.current]?.focus(); };
  const nav = (key: string) => {
    const n = items().length, cur = at.current;
    if (key === "Home") go(0);
    else if (key === "End") go(n - 1);
    else if (cur < 0) go(key === "ArrowDown" ? 0 : n - 1);
    else go(key === "ArrowDown" ? (cur + 1) % n : (cur - 1 + n) % n);
  };
  // keys that arrive after the opening key but before the list is rendered are replayed once it is, in order
  useEffect(() => { if (open && pend.current) { const k = pend.current.keys; pend.current = null; k.forEach(nav); } else if (!open) at.current = -1; }, [open]);
  // aria-expanded menu: Arrow Down on the button opens the list and lands on the first entry; Arrow Up/Down, Home and End move between entries; Escape closes and returns to the button
  const onKey = (e: KeyboardEvent) => {
    const btn = wrap.current?.querySelector("button") as HTMLElement | null;
    if (e.key === "Escape" && open) { e.stopPropagation(); setOpen(false); btn?.focus(); return; }
    if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(e.key)) return;
    // a key that arrives while the list is still opening joins the queue; an entry older than a moment is left over from an opening that never rendered and is dropped
    if (pend.current && Date.now() - pend.current.t < 400) { e.preventDefault(); pend.current.keys.push(e.key); return; }
    pend.current = null;
    if (!open) { if (e.key === "ArrowDown" || e.key === "ArrowUp") { e.preventDefault(); pend.current = { keys: [e.key], t: Date.now() }; setOpen(true); } return; }
    e.preventDefault(); nav(e.key);
  };
  if (!p.panels.length) return null;
  return (
    <div class="nb-agent-panels" ref={wrap} onKeyDown={onKey}>
      <IconButton icon="panel" label="Panels" pressed={open} aria-haspopup="true" aria-expanded={open} aria-controls="nb-agent-panels-list" data-testid="agent-panels" onClick={() => setOpen(!open)} style="width:28px;height:28px" />
      {open && (
        <ul id="nb-agent-panels-list" class="nb-agent-panels-list" data-testid="agent-panels-list" aria-label="Extension panels">
          {p.panels.map((v) => <li key={v.key}><button type="button" class="nb-agent-panels-item" data-testid="agent-panel-item" onFocus={(e) => { at.current = items().indexOf(e.currentTarget as HTMLElement); }} data-panel={v.key} aria-current={p.current === v.key ? "true" : undefined} onClick={() => { setOpen(false); p.onOpen(v.key); }}>{plain(v.title)}</button></li>)}
        </ul>
      )}
    </div>
  );
}

/** The context bar: the page chip and one chip per thing sent to the model (real value on expand), and the opt-in for page data. */
function ContextBar(p: { entries: ContextEntry[]; sendPageData: boolean; onSendPageData(v: boolean): void; lastSent?: LastSent }) {
  const page = p.entries.find((e) => e.id === "route");
  const other = p.entries.filter((e) => e !== page);
  const sent = other.filter((e) => e.sent), held = other.filter((e) => !e.sent);
  return (
    <div class="nb-agent-ctxbar" data-testid="agent-chips" aria-label="Sent to the model">
      <div class="nb-agent-chips">
        {page && <span class="nb-badge" title={page.json}>{page.label}</span>}
        <details class="nb-agent-ctx" data-testid="agent-context">
          <summary data-testid="agent-context-summary" title="A preview: context providers run again when you send, and the line under the chips shows what that message really carried.">{contextSummary(p.entries)}</summary>
          <ul class="nb-agent-ctxlist">
            {[...(page ? [page] : []), ...other].map((e) => (
              <li key={e.id} data-sent={e.sent} data-ctx={e.id}>
                <details><summary><span class="nb-agent-ctxname">{e.label}</span><span class="nb-agent-ctxval">{e.preview}</span>{e.sent && <span class="nb-agent-ctxsize">{e.bytes} B</span>}</summary>{e.sent && <pre aria-label={`${e.label}: exact JSON sent`}>{e.json}</pre>}</details>
              </li>))}
          </ul>
        </details>
      </div>
      <label class="nb-agent-optin" data-on={p.sendPageData ? "true" : undefined}><input type="checkbox" class="nb-switch" data-testid="send-page-data" checked={p.sendPageData} onChange={(e) => p.onSendPageData((e.target as HTMLInputElement).checked)} />
        <span><strong>Send page data{p.sendPageData ? ": on" : ""}</strong>
          <span class="nb-hint" data-testid="send-page-data-state">{p.sendPageData
            ? ` Query text and the rows on the page go with your next messages. Secret-like values are masked.`
            : " Off: query text and result rows stay in your browser. Only the page and the data source go."}</span></span></label>
      {p.lastSent && (
        <p class="nb-agent-last" data-testid="agent-last-sent" role="status">
          <span><strong>Last message</strong> sent {p.lastSent.sent.length ? p.lastSent.sent.join(", ") : "nothing extra"}{p.lastSent.bytes ? ` (${p.lastSent.bytes < 1024 ? p.lastSent.bytes + " B" : (p.lastSent.bytes / 1024).toFixed(1) + " KB"})` : ""}.</span>
          {p.lastSent.withheld.length > 0 && <span class="nb-agent-withheld"> Withheld: {p.lastSent.withheld.join(", ")}.</span>}
        </p>
      )}
    </div>
  );
}

export function Dock(p: {
  controller: Controller; registry: HostRegistry; actions: ActionHost; ui: UiState; setUi(u: Partial<UiState>, final?: boolean): void;
  commands(): Command[]; recent(): string[]; onRan(c: Command): void; fallback(q: string): Command | undefined; onSend(text: string): void; entries: ContextEntry[]; sendPageData: boolean; onSendPageData(v: boolean): void; suggestions: (string | { text: string; note?: string })[]; lastSent?: LastSent; minWidth: number; defaultWidth: number; maxWidth(): number;
}) {
  useStore(p.controller.subscribe);
  useStore((fn) => { const x = p.registry.listen(fn); return () => x.dispose(); });
  const { controller: c, ui } = p;
  const bar = useRef<HTMLDivElement>(null);
  const live = useRef(p); live.current = p;
  // The sidebar's left edge is a window splitter: drag, arrow keys, Home/End, double-click resets, Enter maximizes or restores.
  useEffect(() => {
    const el = bar.current; if (!el || !ui.open) return;
    const a = attachSeparator(el, {
      edge: -1,
      get: () => ({ size: live.current.ui.width, min: live.current.minWidth, max: live.current.maxWidth() }),
      set: (w, final) => live.current.setUi({ width: w }, final),
      toggle: () => live.current.setUi({ maximized: !live.current.ui.maximized }),
      reset: () => live.current.setUi({ width: live.current.defaultWidth }),
    });
    return a.dispose;
  }, [ui.open, ui.maximized]);
  useEffect(() => { bar.current?.setAttribute("aria-valuenow", String(ui.width)); }, [ui.width]);
  // X25.p43-1: opening puts focus in the message box (the opener is remembered), Escape closes the dock and gives focus back, so the keyboard never gets stuck behind a full-screen overlay.
  const opener = useRef<HTMLElement | null>(null), dockEl = useRef<HTMLElement>(null);
  useEffect(() => {
    if (!ui.open) return;
    const a = document.activeElement as HTMLElement | null; // the shell's own opener (top bar button, palette input, shortcut); the dock is not in the page yet
    opener.current = a && a !== document.body ? a : document.querySelector<HTMLElement>('[data-nebula-command="agent.open"], [data-nebula-command="agent.close"]');
    const raf = requestAnimationFrame(() => { if (!live.current.ui.palette) dockEl.current?.querySelector<HTMLElement>("textarea.nb-chat-input")?.focus(); });
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented || live.current.ui.palette || !e.isTrusted) return;
      if (document.querySelector("[data-nb-confirm], dialog[open]")) return; // a shell dialog owns Escape
      e.preventDefault(); live.current.setUi({ open: false });
    };
    document.addEventListener("keydown", onKey);
    return () => {
      cancelAnimationFrame(raf); document.removeEventListener("keydown", onKey);
      const o = opener.current; opener.current = null;
      queueMicrotask(() => { if (o?.isConnected && !live.current.ui.open) o.focus(); });
    };
  }, [ui.open]);
  const s = c.state;
  const streaming = s.status !== "idle";
  const blocks = makeBlockRenderers(p.registry, p.actions);
  const extDef = ui.extPanel ? p.registry.panels.get(ui.extPanel) : undefined;
  return (
    <>
      {ui.open && (
        <aside ref={dockEl} class="nb-agent-dock" id="nb-agent-dock" aria-label="Agent" data-status={s.status} data-maximized={ui.maximized ? "true" : undefined} style={{ "--nb-agent-w": ui.width + "px" } as never}>
          {!ui.maximized && <div ref={bar} class="nb-agent-bar" data-testid="agent-resize" aria-label="Resize agent sidebar" aria-controls="nb-agent-dock" title="Drag to resize, double-click to reset, Enter to maximize" />}
          <div class="nb-panel-head">
            <span class="nb-agent-mark"><Icon name="sparkles" size={15} /></span>
            <h2 class="nb-panel-title">Agent</h2>
            {streaming && <Button size="sm" variant="danger" data-testid="stop" onClick={() => void c.cancel()}><Icon name="stop" size={12} />Stop</Button>}
            <Button size="sm" variant="ghost" disabled={streaming} onClick={() => c.reset()}><Icon name="plus" size={13} />New chat</Button>
            <PanelsMenu panels={[...p.registry.panels.entries()].filter(([, v]) => v.slot === "sidebar").map(([key, v]) => ({ key, title: plain(v.title) }))} current={ui.extPanel} onOpen={(id) => p.setUi({ open: true, extPanel: id })} />
            <IconButton icon={ui.maximized ? "minimize" : "maximize"} label={ui.maximized ? "Restore agent size" : "Maximize agent"} pressed={ui.maximized} data-testid="agent-maximize" data-nebula-command={ui.maximized ? "agent.panel.restore" : "agent.panel.maximize"}
              onClick={() => p.setUi({ maximized: !ui.maximized })} style="width:28px;height:28px" />
            <IconButton icon="x" label="Close agent" onClick={() => p.setUi({ open: false })} style="width:28px;height:28px" />
          </div>
          {s.status === "reconnecting" && <div class="nb-agent-note" role="status"><span class="nb-spinner" style="width:12px;height:12px;border-width:2px" />Connection lost. Reconnecting...</div>}
          {s.error && <div class="nb-agent-note nb-bad" role="alert" data-testid="agent-error"><Icon name="alert-circle" size={14} />{s.error}{c.canRetry && <button type="button" class="nb-link" data-testid="agent-retry" onClick={() => void c.retry()}>Retry</button>}</div>}
          <ContextBar lastSent={p.lastSent} entries={p.entries} sendPageData={p.sendPageData} onSendPageData={p.onSendPageData} />
          <div class="nb-agent-chat">
            <ChatPanel events={s.entries} streaming={streaming} onSend={p.onSend} draft={ui.suggestion ? { text: ui.suggestion, seq: ui.draftSeq ?? 0, ...(ui.suggestionFrom ? { from: ui.suggestionFrom } : {}) } : undefined} blocks={blocks} suggestions={p.suggestions} emptyText="It can look things up, explain what is on screen and propose changes. You approve anything that changes something."
              decisions={s.decisions}
              renderApproval={(it) => <ApprovalCard approvalId={it.approvalId} action={it.action} input={it.input} diff={it.diff}
                decision={Object.hasOwn(s.decisions, it.approvalId) ? s.decisions[it.approvalId] : undefined} busy={Object.hasOwn(s.answering, it.approvalId)} onDecide={(id, d, sc) => void c.decide(id, d, sc)} />} />
          </div>
          {extDef && <ExtPanelHost key={ui.extPanel} def={extDef} onClose={() => p.setUi({ extPanel: null })} />}
        </aside>
      )}
      <CommandPalette open={ui.palette} onClose={() => p.setUi({ palette: false })} commands={p.commands()} recent={p.recent()} onRan={p.onRan} fallback={p.fallback} returnTo={() => document.querySelector<HTMLElement>('[data-testid="palette-open"]')} placeholder="Search pages, run a command, or ask the agent..." />
    </>
  );
}

export { componentNames };
