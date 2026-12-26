import { useEffect, useRef, useState } from "preact/hooks";
import { Button, ChatPanel, CommandPalette, Icon, IconButton, type Command } from "@nebula/ui";
import type { HostRegistry } from "../../packages/sdk/src/host";
import { ApprovalCard } from "./approval";
import { componentNames, makeBlockRenderers } from "./blocks";
import type { ActionHost } from "./actions";
import type { Controller } from "./controller";

export interface UiState { open: boolean; palette: boolean; extPanel: string | null; suggestion: string | null }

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
  controller: Controller; registry: HostRegistry; actions: ActionHost; ui: UiState; setUi(u: Partial<UiState>): void;
  commands(): Command[];
}) {
  useStore(p.controller.subscribe);
  useStore((fn) => { const x = p.registry.listen(fn); return () => x.dispose(); });
  const { controller: c, ui } = p;
  const s = c.state;
  const streaming = s.status !== "idle";
  const blocks = makeBlockRenderers(p.registry, p.actions);
  const extDef = ui.extPanel ? p.registry.panels.get(ui.extPanel) : undefined;
  return (
    <>
      {ui.open && (
        <aside class="nb-agent-dock" aria-label="Agent" data-status={s.status}>
          <div class="nb-panel-head">
            <span class="nb-agent-mark"><Icon name="sparkles" size={15} /></span>
            <h2 class="nb-panel-title">Agent</h2>
            {streaming && <Button size="sm" variant="danger" data-testid="stop" onClick={() => void c.cancel()}><Icon name="stop" size={12} />Stop</Button>}
            <Button size="sm" variant="ghost" disabled={streaming} onClick={() => c.reset()}><Icon name="plus" size={13} />New chat</Button>
            <IconButton icon="x" label="Close agent" onClick={() => p.setUi({ open: false })} style="width:28px;height:28px" />
          </div>
          {s.status === "reconnecting" && <div class="nb-agent-note" role="status"><span class="nb-spinner" style="width:12px;height:12px;border-width:2px" />Connection lost. Reconnecting...</div>}
          {s.error && <div class="nb-agent-note nb-bad" role="alert" data-testid="agent-error"><Icon name="alert-circle" size={14} />{s.error}</div>}
          {ui.suggestion && <div class="nb-agent-note">Suggested: <button type="button" class="nb-link" onClick={() => { const t = ui.suggestion!; p.setUi({ suggestion: null }); void c.send(t); }}>{ui.suggestion}</button></div>}
          <div class="nb-agent-chat">
            <ChatPanel events={s.entries} streaming={streaming} onSend={(t) => void c.send(t)} blocks={blocks}
              decisions={s.decisions}
              renderApproval={(it) => <ApprovalCard approvalId={it.approvalId} action={it.action} input={it.input} diff={it.diff}
                decision={s.decisions[it.approvalId]} busy={!!s.answering[it.approvalId]} onDecide={(id, d, sc) => void c.decide(id, d, sc)} />} />
          </div>
          {extDef && <ExtPanelHost def={extDef} onClose={() => p.setUi({ extPanel: null })} />}
        </aside>
      )}
      <CommandPalette open={ui.palette} onClose={() => p.setUi({ palette: false })} commands={p.commands()} placeholder="Go to, run a command, or ask the agent..." />
    </>
  );
}

export { componentNames };
