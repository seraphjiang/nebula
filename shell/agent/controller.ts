// Conversation controller: owns the session, runs the SSE stream, reconnects/resumes, cancels, answers approvals.
// No DOM. The panel subscribes and renders `state`.
import type { AgentClient, ApiFailure } from "./client";
import { initialState, reduce, type Action, type ChatState, type WireEvent } from "./state";

export interface ControllerDeps {
  client: AgentClient;
  /** Called at send time so the context reflects the screen right now. */
  getContext(): Record<string, unknown>;
  resumeOpts?: { attempts?: number; baseDelayMs?: number; maxDelayMs?: number };
}

const describe = (e: unknown): string => {
  const f = (e as { failure?: ApiFailure } | null)?.failure; // duck-typed: survives bundling the class twice
  if (f && typeof f.status === "number") {
    if (f.status === 503) return "The agent is not configured on this server.";
    if (f.status === 401 || f.status === 403) return "You are not allowed to use the agent: " + f.message;
    return f.message + (f.hint ? " " + f.hint : "");
  }
  return e instanceof Error ? e.message : String(e);
};

export function createController(d: ControllerDeps) {
  let state: ChatState = initialState;
  let sessionId: string | undefined;
  let ac: AbortController | undefined;
  let lastText = "";
  const subs = new Set<() => void>();
  const dispatch = (a: Action) => { const n = reduce(state, a); if (n !== state) { state = n; subs.forEach((f) => f()); } };

  /** `context`: the already built and frozen object the panel described (R197-02); without it the context is built at send time. */
  async function send(text: string, context?: Record<string, unknown>): Promise<void> {
    text = text.trim();
    if (!text || state.status !== "idle") return;
    lastText = text;
    dispatch({ type: "user_sent", text });
    const run = (ac = new AbortController());
    try {
      if (!sessionId) { sessionId = (await d.client.createSession()).id; dispatch({ type: "session", id: sessionId }); }
      const sid = sessionId;
      const r = await d.client.send(sid, text, context ?? d.getContext(), (e) => dispatch({ type: "event", event: e as WireEvent }), run.signal);
      if (r === "dropped") {
        dispatch({ type: "status", status: "reconnecting" });
        const last = await d.client.resume(sid, (s) => dispatch({ type: "snapshot", detail: s }), { signal: run.signal, ...d.resumeOpts });
        dispatch({ type: "snapshot", detail: last });
      }
      dispatch({ type: "status", status: "idle" });
    } catch (e) {
      if (run.signal.aborted) dispatch({ type: "status", status: "idle" });
      else dispatch({ type: "failed", message: describe(e) });
    } finally {
      if (ac === run) ac = undefined;
    }
  }

  return {
    get state() { return state; },
    get sessionId() { return sessionId; },
    subscribe(fn: () => void) { subs.add(fn); return () => void subs.delete(fn); },
    send,
    /** Send the last message again (after a failure). */
    retry(): Promise<void> { return lastText ? send(lastText) : Promise.resolve(); },
    get canRetry() { return !!lastText && state.status === "idle"; },
    /** Stop the run. The server ends the stream with an error + done event; if it cannot be reached we stop listening. */
    async cancel(): Promise<void> {
      if (!sessionId || state.status === "idle") return;
      try { await d.client.cancel(sessionId); }
      catch (e) { dispatch({ type: "failed", message: describe(e) }); ac?.abort(); }
    },
    async decide(approvalId: string, decision: "approve" | "deny", scope: "once" | "session" = "once"): Promise<void> {
      if (!sessionId || Object.hasOwn(state.decisions, approvalId) || Object.hasOwn(state.answering, approvalId)) return;
      dispatch({ type: "answering", approvalId });
      try { await d.client.resolveApproval(sessionId, approvalId, decision, scope); }
      catch (e) { dispatch({ type: "answer_failed", approvalId, message: describe(e) }); }
    },
    reset() { ac?.abort(); sessionId = undefined; dispatch({ type: "reset" }); },
    dispatch,
  };
}
export type Controller = ReturnType<typeof createController>;
