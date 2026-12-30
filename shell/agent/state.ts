// Pure conversation state for the agent panel. Events come from the SSE stream (AgentEvent plus `error` and
// `approval_resolved`, see components.schemas.AgentEvent); the reducer never touches the DOM.
import type { AgentEvent, ApprovalDecision, StreamEntry } from "@nebula/ui";
import type { SessionDetail } from "./client";

export type WireEvent =
  | AgentEvent
  | { type: "error"; error?: { code?: string; message?: string; hint?: string } }
  | { type: "approval_resolved"; approvalId: string; decision: "approve" | "deny" | "expired" | "cancelled" };

export interface ChatState {
  entries: StreamEntry[];
  /** approvalId -> outcome. Only set once the server (or the user's click) settled it. */
  decisions: Record<string, ApprovalDecision>;
  /** Approvals the user answered but the server has not confirmed yet (button state). */
  answering: Record<string, true>;
  status: "idle" | "streaming" | "reconnecting";
  error?: string;
  usage?: Record<string, unknown>;
  /** The session this conversation belongs to: part of the identity of a block (R118-02). */
  sessionId?: string;
}
export const initialState: ChatState = { entries: [], decisions: {}, answering: {}, status: "idle" };

export type Action =
  | { type: "user_sent"; text: string }
  | { type: "event"; event: WireEvent }
  | { type: "status"; status: ChatState["status"] }
  | { type: "failed"; message: string }
  | { type: "answering"; approvalId: string }
  | { type: "answer_failed"; approvalId: string; message: string }
  | { type: "snapshot"; detail: SessionDetail }
  | { type: "session"; id: string }
  | { type: "reset" };

const KNOWN = new Set(["message", "tool_call", "tool_result", "ui_block", "approval_request", "done", "error", "approval_resolved"]);

export function reduce(s: ChatState, a: Action): ChatState {
  switch (a.type) {
    case "reset": return initialState;
    case "session": return { ...s, sessionId: a.id };
    case "user_sent": return { ...s, entries: [...s.entries, { type: "user", text: a.text }], status: "streaming", error: undefined };
    case "status": return { ...s, status: a.status };
    case "failed": return { ...s, status: "idle", error: a.message };
    case "answering": return { ...s, answering: { ...s.answering, [a.approvalId]: true } };
    case "answer_failed": { const { [a.approvalId]: _, ...rest } = s.answering; return { ...s, answering: rest, error: a.message }; }
    case "snapshot": return applySnapshot(s, a.detail);
    case "event": {
      const e = a.event;
      if (!e || typeof e !== "object" || !KNOWN.has(e.type)) return s; // forward compatible: unknown event types are ignored
      switch (e.type) {
        case "message": return typeof e.text === "string" ? { ...s, entries: [...s.entries, e] } : s;
        case "tool_call": case "tool_result": return { ...s, entries: [...s.entries, e] };
        // a block from the live stream: its scope is session and turn (provider call ids repeat across both), it may start a safe action (R118-02/03)
        case "ui_block": return { ...s, entries: [...s.entries, { ...e, scope: `${s.sessionId ?? ""}:${s.entries.filter((x) => x.type === "user").length}`, live: true }] };
        case "approval_request": return { ...s, entries: [...s.entries, e] };
        case "approval_resolved": {
          const { [e.approvalId]: _, ...rest } = s.answering;
          return { ...s, answering: rest, decisions: { ...s.decisions, [e.approvalId]: e.decision === "approve" ? "approved" : "denied" } };
        }
        case "error": return { ...s, error: e.error?.message ?? "The agent run failed." };
        case "done": return { ...s, entries: [...s.entries, e], usage: e.usage, status: "idle" };
      }
    }
  }
}

/** Rebuild the in-flight run from server history after a dropped connection. Local entries before the last user message are kept. */
function applySnapshot(s: ChatState, d: SessionDetail): ChatState {
  let lastUserLocal = -1;
  s.entries.forEach((e, i) => { if (e.type === "user") lastUserLocal = i; });
  let lastUserSrv = -1;
  d.messages.forEach((m, i) => { if (m.role === "user") lastUserSrv = i; });
  const head = s.entries.slice(0, lastUserLocal + 1);
  if (lastUserLocal < 0 || lastUserSrv < 0) return { ...s, status: d.running ? "reconnecting" : "idle" };
  const turn = d.messages.filter((m) => m.role === "user").length;
  const tail: StreamEntry[] = [];
  // R119-04: while the turn runs, a block this tab never showed (it came during the drop) is from this turn and may start a safe action once; only when the scope is the live one (else a record could be missed) and never one already shown
  const fresh = d.running === true && s.sessionId === d.id && s.entries.filter((e) => e.type === "user").length === turn;
  const shown = new Set(s.entries.slice(lastUserLocal + 1).filter((e) => e.type === "ui_block").map((e) => (e as { id?: string }).id));
  const names = new Map<string, string>();
  for (const m of d.messages.slice(lastUserSrv + 1)) {
    if (m.role === "assistant") {
      if (m.text) tail.push({ type: "message", text: m.text });
      for (const c of m.toolCalls ?? []) {
        names.set(c.id, c.name); tail.push({ type: "tool_call", id: c.id, name: c.name, input: c.input });
        // The live stream showed the block of a render_ui call; the history shows it again with the same id, so a safe action in it is not run twice (R116-06).
        const ri = c.name === "render_ui" && c.input && typeof c.input === "object" ? c.input as { component?: unknown; props?: unknown } : undefined;
        if (ri && typeof ri.component === "string" && ri.component) tail.push({ type: "ui_block", id: c.id, scope: `${d.id}:${turn}`, live: fresh && !shown.has(c.id), component: ri.component, props: ri.props });
      }
    } else if (m.role === "tool" && m.toolCallId) {
      tail.push(m.isError ? { type: "tool_result", id: m.toolCallId, error: { message: m.text ?? "error" } } : { type: "tool_result", id: m.toolCallId, output: m.text });
    }
  }
    for (const p of d.pendingApprovals) tail.push({ type: "approval_request", approvalId: p.approvalId, action: p.action, input: p.input, diff: p.diff });
  if (!d.running) tail.push({ type: "done" });
  return { ...s, sessionId: d.id ?? s.sessionId, entries: [...head, ...tail], status: d.running ? "reconnecting" : "idle" };
}
