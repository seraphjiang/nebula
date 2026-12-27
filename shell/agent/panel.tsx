import { useEffect, useRef, useState } from "preact/hooks";
import { attachSeparator, Button, ChatPanel, Icon, IconButton } from "@nebula/ui";
import { CommandPalette, type Command } from "@nebula/ui/palette";
import type { HostRegistry } from "../../packages/sdk/src/host";
import { ApprovalCard } from "./approval";
import { componentNames, makeBlockRenderers } from "./blocks";
import type { ActionHost } from "./actions";
import type { Controller } from "./controller";

export interface ChipInfo { label: string; title: string; kind: "page" | "state" }
/** Starter prompts for the empty state, by where the person is (route prefixes only; the shell never names an extension). */
export function suggestFor(path: string): string[] {
  const p = path.replace(/\/+$/, "") || "/";
  if (p === "/") return ["Is anything unhealthy in this workspace?", "What changed recently?", "What can you do here?"];
  if (p.startsWith("/explorer")) return ["Why are there errors in the logs?", "Show the busiest services in the last hour", "Help me write a query"];
  if (p.startsWith("/metrics")) return ["Which metric changed most in the last hour?", "Explain this chart", "Write a PromQL query for request errors"];
  if (p.startsWith("/traces")) return ["Find the slowest traces", "Which service has the most errors?", "Explain this trace"];
  if (p.startsWith("/admin") || p.startsWith("/settings")) return ["Which extensions need attention?", "What permissions did I grant?", "How do I add a data source?"];
  return ["What can you do on this page?", "Summarize what I am looking at", "Take me somewhere useful"];
}
export interface UiState { open: boolean; palette: boolean; extPanel: string | null; suggestion: string | null; maximized: boolean; width: number }

function useStore(sub: (fn: () => void) => () => void) {
  const [, set] = useState(0);
  useEffect(() => sub(() => set((n) => n + 1)), []);
}

function ExtPanelHost(p: { def: HostRegistry["panels"] extends Map<string, infer V> ? V : never; onClose(): void }) {
  const el = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const host = el.current; if (!host) return;
    const root = host.attachShadow({ mode: "open" });
    const ac = new AbortController();
    let d: { dispose(): void } | void;
    Promise.resolve(p.def.mount({ root, route: { path: location.pathname, params: {}, query: new URLSearchParams(location.search) }, theme: { mode: matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light", subscribe: () => ({ dispose() {} }) }, signal: ac.signal }))
      .then((x) => { if (ac.signal.aborted) x?.dispose(); else d = x; }).catch((e) => { root.textContent = "Panel failed: " + String(e?.message ?? e); });
    return () => { ac.abort(); try { d?.dispose(); } catch { /* ignore */ } };
  }, [p.def]);
  return (
    <section class="nb-agent-ext" aria-label={p.def.title}>
      <div class="nb-panel-head"><h3 class="nb-panel-title">{p.def.title}</h3><IconButton icon="x" label="Close panel" onClick={p.onClose} style="width:28px;height:28px" /></div>
      <div ref={el} />
    </section>
  );
}

export function Dock(p: {
  controller: Controller; registry: HostRegistry; actions: ActionHost; ui: UiState; setUi(u: Partial<UiState>, final?: boolean): void;
  commands(): Command[]; recent(): string[]; onRan(c: Command): void; fallback(q: string): Command | undefined; onSend(text: string): void; chips: ChipInfo[]; suggestions: string[]; minWidth: number; defaultWidth: number; maxWidth(): number;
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
  const s = c.state;
  const streaming = s.status !== "idle";
  const blocks = makeBlockRenderers(p.registry, p.actions);
  const extDef = ui.extPanel ? p.registry.panels.get(ui.extPanel) : undefined;
  return (
    <>
      {ui.open && (
        <aside class="nb-agent-dock" id="nb-agent-dock" aria-label="Agent" data-status={s.status} data-maximized={ui.maximized ? "true" : undefined} style={{ "--nb-agent-w": ui.width + "px" } as never}>
          {!ui.maximized && <div ref={bar} class="nb-agent-bar" data-testid="agent-resize" aria-label="Resize agent sidebar" aria-controls="nb-agent-dock" title="Drag to resize, double-click to reset, Enter to maximize" />}
          <div class="nb-panel-head">
            <span class="nb-agent-mark"><Icon name="sparkles" size={15} /></span>
            <h2 class="nb-panel-title">Agent</h2>
            {streaming && <Button size="sm" variant="danger" data-testid="stop" onClick={() => void c.cancel()}><Icon name="stop" size={12} />Stop</Button>}
            <Button size="sm" variant="ghost" disabled={streaming} onClick={() => c.reset()}><Icon name="plus" size={13} />New chat</Button>
            <IconButton icon={ui.maximized ? "minimize" : "maximize"} label={ui.maximized ? "Restore agent size" : "Maximize agent"} pressed={ui.maximized} data-testid="agent-maximize" data-nebula-command={ui.maximized ? "agent.panel.restore" : "agent.panel.maximize"}
              onClick={() => p.setUi({ maximized: !ui.maximized })} style="width:28px;height:28px" />
            <IconButton icon="x" label="Close agent" onClick={() => p.setUi({ open: false })} style="width:28px;height:28px" />
          </div>
          {s.status === "reconnecting" && <div class="nb-agent-note" role="status"><span class="nb-spinner" style="width:12px;height:12px;border-width:2px" />Connection lost. Reconnecting...</div>}
          {s.error && <div class="nb-agent-note nb-bad" role="alert" data-testid="agent-error"><Icon name="alert-circle" size={14} />{s.error}{c.canRetry && <button type="button" class="nb-link" data-testid="agent-retry" onClick={() => void c.retry()}>Retry</button>}</div>}
          {p.chips.length > 0 && (
            <ul class="nb-agent-chips" aria-label="Context the agent receives" data-testid="agent-chips">
              {p.chips.filter((x) => x.kind === "page").map((x) => <li key={x.title} class="nb-badge" title={x.title}>{x.label}</li>)}
              {p.chips.some((x) => x.kind === "state") && <li class="nb-agent-ctx"><details><summary>Context ({p.chips.filter((x) => x.kind === "state").length})</summary>
                <ul>{p.chips.filter((x) => x.kind === "state").map((x) => <li key={x.title} class="nb-badge" title={x.title}>{x.label}</li>)}</ul></details></li>}
            </ul>)}
          {ui.suggestion && <div class="nb-agent-note">Suggested: <button type="button" class="nb-link" onClick={() => { const t = ui.suggestion!; p.setUi({ suggestion: null }); void c.send(t); }}>{ui.suggestion}</button></div>}
          <div class="nb-agent-chat">
            <ChatPanel events={s.entries} streaming={streaming} onSend={p.onSend} blocks={blocks} suggestions={p.suggestions} emptyText="It can look things up, explain what is on screen and propose changes. You approve anything that changes something."
              decisions={s.decisions}
              renderApproval={(it) => <ApprovalCard approvalId={it.approvalId} action={it.action} input={it.input} diff={it.diff}
                decision={s.decisions[it.approvalId]} busy={!!s.answering[it.approvalId]} onDecide={(id, d, sc) => void c.decide(id, d, sc)} />} />
          </div>
          {extDef && <ExtPanelHost def={extDef} onClose={() => p.setUi({ extPanel: null })} />}
        </aside>
      )}
      <CommandPalette open={ui.palette} onClose={() => p.setUi({ palette: false })} commands={p.commands()} recent={p.recent()} onRan={p.onRan} fallback={p.fallback} placeholder="Search pages, run a command, or ask the agent..." />
    </>
  );
}

export { componentNames };
