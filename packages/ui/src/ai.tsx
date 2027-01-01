import type { ComponentChildren } from "preact";
import { useEffect, useErrorBoundary, useId, useRef, useState } from "preact/hooks";
import { Button, Badge, cx } from "./primitives.js";
import { Icon } from "./components.js";
import { foldEvents, type ApiError, type ChatItem, type StreamEntry } from "./events.js";

const pretty = (v: unknown) => { try { return typeof v === "string" ? v : JSON.stringify(v, null, 2) ?? ""; } catch { return String(v); } };

export interface Source { id: string | number; title: string; url?: string }

export function Citation({ source, index }: { source: Source; index?: number }) {
  const safe = source.url && /^https?:\/\//i.test(source.url) ? source.url : undefined; // never render javascript: URLs
  const label = String(index ?? source.id);
  return (
    <sup class="nb-cite">
      {safe ? <a href={safe} target="_blank" rel="noopener noreferrer" title={source.title} aria-label={`Source ${label}: ${source.title}`}>[{label}]</a>
        : <button type="button" title={source.title} aria-label={`Source ${label}: ${source.title}`}>[{label}]</button>}
    </sup>
  );
}

/**
 * Text that grows as stream chunks arrive. Plain text only (never HTML). `[n]` markers become
 * Citation links when `sources` has a matching id. Announced politely; the caret is decorative.
 */
export function StreamingText(p: { text: string; streaming?: boolean; sources?: Source[] }) {
  const parts: ComponentChildren[] = [];
  if (p.sources?.length) {
    const re = /\[(\d+)\]/g; let last = 0; let m: RegExpExecArray | null;
    while ((m = re.exec(p.text))) {
      const s = p.sources.find((x) => String(x.id) === m![1]);
      if (!s) continue;
      parts.push(p.text.slice(last, m.index), <Citation source={s} />);
      last = m.index + m[0].length;
    }
    parts.push(p.text.slice(last));
  } else parts.push(p.text);
  return (
    <span class="nb-stream" aria-live="polite" aria-busy={p.streaming ? "true" : undefined}>
      {parts}{p.streaming && <span class="nb-caret" aria-hidden="true" data-testid="caret" />}
    </span>
  );
}

export function ToolCallCard(p: { name: string; input: unknown; status: "running" | "ok" | "error"; output?: unknown; error?: ApiError }) {
  const tone = p.status === "ok" ? "success" : p.status === "error" ? "danger" : "primary";
  return (
    <details class="nb-tool" data-status={p.status} open={p.status === "error"}>
      <summary><span class="nb-tool-ico"><Icon name="bolt" size={13} /></span><span class="nb-tool-name" title={p.name}>{p.name}</span><Badge tone={tone} dot>{p.status === "running" ? "running" : p.status}</Badge></summary>
      <pre aria-label="Input">{pretty(p.input)}</pre>
      {p.status === "ok" && p.output !== undefined && <pre aria-label="Output">{pretty(p.output)}</pre>}
      {p.status === "error" && <pre aria-label="Error" role="alert">{p.error?.message ?? pretty(p.error)}</pre>}
    </details>
  );
}

export type ApprovalDecision = "approved" | "denied";
export function ApprovalPrompt(p: {
  approvalId: string; action: string; input?: unknown; diff?: unknown;
  decision?: ApprovalDecision; onDecide?: (approvalId: string, d: ApprovalDecision) => void;
}) {
  const id = useId();
  return (
    <div class="nb-approval" role="group" aria-labelledby={`${id}-t`} data-decision={p.decision}>
      <div id={`${id}-t`} class="nb-approval-head"><span class="nb-approval-ico"><Icon name="shield" size={15} /></span><span class="nb-approval-title"><strong>Approval needed</strong><code>{p.action}</code></span></div>
      {p.diff !== undefined && <pre aria-label="Proposed change">{pretty(p.diff)}</pre>}
      {p.input !== undefined && p.diff === undefined && <pre aria-label="Input">{pretty(p.input)}</pre>}
      {p.decision ? <Badge tone={p.decision === "approved" ? "success" : "danger"}>{p.decision}</Badge> : (
        <div class="nb-approval-actions">
          <Button size="sm" onClick={() => p.onDecide?.(p.approvalId, "approved")}>Approve</Button>
          <Button size="sm" variant="outline" onClick={() => p.onDecide?.(p.approvalId, "denied")}>Deny</Button>
        </div>
      )}
    </div>
  );
}

export type BlockRenderers = Record<string, (props: unknown, meta?: { id?: string; scope?: string; live?: boolean }) => ComponentChildren>;

/** R196-01: a name the model or server supplies selects an entry only when the object owns it ("constructor", "toString", "__proto__" are not entries). */
export function own<T>(o: Record<string, T> | undefined, k: unknown): T | undefined {
  return o && typeof k === "string" && Object.hasOwn(o, k) ? o[k] : undefined;
}

const failedLogged = new Set<string>(); // keys of blocks already logged (name and id)
/** One block is drawn inside its own error boundary: a renderer that throws shows a plain note and leaves the rest of the chat alone. */
function BlockView(p: { name: string; render: BlockRenderers[string]; item: Extract<ChatItem, { kind: "block" }> }) {
  const [err, reset] = useErrorBoundary();
  if (err) {
    const key = p.name + "\u0000" + String(p.item.id);
    if (!failedLogged.has(key)) { failedLogged.add(key); console.error("chat block failed", p.name, err); } // R197-03: once per failure, not on every re-render
    return <div class="nb-hint" role="note" data-testid="block-error">The block "{p.name.slice(0, 64)}" could not be drawn.</div>;
  }
  void reset;
  return <div class="nb-block"><BlockBody {...p} /></div>;
}
/** The renderer is called in a child of the boundary: a boundary only sees errors thrown below it. */
function BlockBody(p: { render: BlockRenderers[string]; item: Extract<ChatItem, { kind: "block" }> }) {
  return <>{p.render(p.item.props, { id: p.item.id, scope: p.item.scope, live: p.item.live })}</>;
}

function renderItem(it: ChatItem, last: boolean, p: ChatPanelProps) {
  switch (it.kind) {
    case "user": return <div class="nb-msg nb-msg-user">{it.text}</div>;
    case "agent": return <div class="nb-msg nb-msg-agent"><StreamingText text={it.text} streaming={last && p.streaming} sources={p.sources} /></div>;
    case "tool": return <ToolCallCard name={it.name} input={it.input} status={it.status} output={it.output} error={it.error} />;
    case "approval": return p.renderApproval ? p.renderApproval(it) : <ApprovalPrompt approvalId={it.approvalId} action={it.action} input={it.input} diff={it.diff}
      decision={own(p.decisions, it.approvalId)} onDecide={p.onDecide} />;
    case "block": {
      const r = own(p.blocks, it.component);
      return typeof r === "function" ? <BlockView name={it.component} render={r} item={it} /> : <ToolCallCard name={`ui:${it.component}`} input={it.props} status="ok" />;
    }
    case "done": return it.usage ? <div class="nb-chat-usage">{Object.entries(it.usage).map(([k, v]) => `${k}: ${String(v)}`).join(" | ")}</div> : null;
  }
}

export interface ChatPanelProps {
  /** AgentEvent stream so far, plus local `{type:"user"}` entries. */
  events: readonly StreamEntry[];
  onSend: (text: string) => void;
  streaming?: boolean;
  sources?: Source[];
  blocks?: BlockRenderers;
  decisions?: Record<string, ApprovalDecision>;
  onDecide?: (approvalId: string, d: ApprovalDecision) => void;
  /** Replace the default approval card (for example to add session scope or a diff view). */
  renderApproval?: (it: Extract<ChatItem, { kind: "approval" }>) => ComponentChildren;
  placeholder?: string;
  /** Starter prompts for the empty state (a click sends the text). */
  suggestions?: (string | { text: string; note?: string })[];
  /** Headline and sentence of the empty state. */
  emptyTitle?: string; emptyText?: string;
  /** M2b.6: text placed in the composer as an editable draft. A new `seq` replaces what is typed; it is shown as plain text and is never sent until the person sends it. */
  draft?: { text: string; seq: number; /** who suggested it: shown as plain text "Suggested by ..." next to the composer until the draft is sent */ from?: string };
}
export function ChatPanel(p: ChatPanelProps) {
  const [text, setText] = useState("");
  const log = useRef<HTMLDivElement>(null);
  const items = foldEvents(p.events);
  useEffect(() => { const l = log.current; if (l) l.scrollTop = l.scrollHeight; }, [items.length, p.events.length]);
  const box = useRef<HTMLTextAreaElement>(null);
  const seen = useRef(0);
  const [from, setFrom] = useState<string | undefined>();
  useEffect(() => { // a draft is put in the field and focused (cursor at the end); it is never submitted from here
    const d = p.draft;
    if (!d || d.seq === seen.current) return;
    seen.current = d.seq; setText(d.text); setFrom(d.from);
    requestAnimationFrame(() => { const b = box.current; if (b) { b.focus(); b.setSelectionRange(d.text.length, d.text.length); } });
  }, [p.draft?.seq]);
  const send = (e: Event) => {
    e.preventDefault();
    const t = text.trim();
    if (!t || p.streaming) return;
    p.onSend(t); setText(""); setFrom(undefined);
  };
  // The composer is a multi-line field that grows with its text (up to about eight lines): Enter sends, Shift+Enter starts a new line.
  useEffect(() => { const b = box.current; if (!b) return; b.style.height = "auto"; b.style.height = Math.min(b.scrollHeight, 168) + "px"; }, [text]);
  const hintId = useId();
  return (
    <div class={cx("nb-chat")}>
      <div class="nb-chat-log" ref={log} role="log" aria-label="Conversation" tabIndex={0}>
        {!items.length && <div class="nb-chat-empty"><span class="nb-chat-empty-mark"><Icon name="sparkles" size={20} /></span><strong>{p.emptyTitle ?? "Ask the agent"}</strong><span>{p.emptyText ?? "It can look things up, propose changes and ask for your approval first."}</span>
          {!!p.suggestions?.length && <ul class="nb-chat-suggest" aria-label="Suggested prompts">{p.suggestions.map((sg) => { const t = typeof sg === "string" ? sg : sg.text, note = typeof sg === "string" ? undefined : sg.note; return <li key={t}><button type="button" class="nb-chat-suggestion" disabled={p.streaming} onClick={() => p.onSend(t)}><span class="nb-chat-sug-text"><span>{t}</span>{note && <span class="nb-chat-sug-note">{note}</span>}</span><Icon name="chevron-right" size={14} /></button></li>; })}</ul>}
        </div>}
        {items.map((it, i) => <div key={i} style="display:contents">{renderItem(it, i === items.length - 1, p)}</div>)}
      </div>
      <form class="nb-chat-form" onSubmit={send}>
        {from && <span class="nb-chat-draftnote" data-testid="draft-from">Suggested by {from}</span>}
        <div class="nb-chat-compose">
          <textarea ref={box} class="nb-chat-input" rows={1} aria-label="Message" aria-describedby={hintId} placeholder={p.placeholder ?? "Ask the agent..."} value={text}
            onInput={(e) => setText((e.target as HTMLTextAreaElement).value)}
            onKeyDown={(e) => { if (e.key === "Enter" && !e.shiftKey && !e.isComposing) { e.preventDefault(); send(e); } }} />
          <Button type="submit" size="sm" disabled={p.streaming || !text.trim()}><Icon name="send" size={14} />Send</Button>
        </div>
        <span class="nb-chat-hint" id={hintId}><kbd class="nb-kbd">Enter</kbd> to send, <kbd class="nb-kbd">Shift Enter</kbd> for a new line</span>
      </form>
    </div>
  );
}
