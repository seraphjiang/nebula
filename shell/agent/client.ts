// HTTP client for the agent gateway (operations createAgentSession, sendAgentMessage, resolveApproval,
// getAgentSession, cancelAgentRun). No DOM; fetch is injectable for tests.
import { readSse } from "./sse";

export interface ApiFailure { status: number; code: string; message: string; hint?: string }
export class AgentHttpError extends Error {
  constructor(public failure: ApiFailure) { super(failure.message); }
}

export interface SessionDetail {
  id: string; running: boolean; tokensUsed: number; tokenBudget: number;
  messages: { role: "user" | "assistant" | "tool"; text?: string; toolCalls?: { id: string; name: string; input: unknown }[]; toolCallId?: string; toolName?: string; isError?: boolean }[];
  pendingApprovals: { approvalId: string; action: string; input?: unknown; diff?: unknown; expiresAt: string }[];
}

export interface ClientDeps { base: string; headers(): Record<string, string>; fetchImpl?: typeof fetch; sleep?(ms: number): Promise<void> }

async function fail(r: Response): Promise<never> {
  let j: { code?: string; message?: string; hint?: string; error?: { code?: string; message?: string; hint?: string } } = {};
  try { j = await r.json(); } catch { /* not JSON */ }
  const e = j.error ?? j;
  throw new AgentHttpError({ status: r.status, code: e.code ?? "http_" + r.status, message: e.message ?? `HTTP ${r.status}`, hint: e.hint });
}

export type StreamResult = "done" | "dropped";

export function createAgentClient(d: ClientDeps) {
  const f = d.fetchImpl ?? ((...a: Parameters<typeof fetch>) => fetch(...a));
  const sleep = d.sleep ?? ((ms: number) => new Promise<void>((r) => setTimeout(r, ms)));
  const req = (method: string, path: string, body?: unknown, signal?: AbortSignal) =>
    f(d.base + "/v1/agent" + path, {
      method, signal, credentials: "same-origin",
      headers: { ...d.headers(), ...(body !== undefined ? { "Content-Type": "application/json" } : {}), ...(method === "POST" ? { "Idempotency-Key": crypto.randomUUID() } : {}) },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  const json = async <T>(r: Response): Promise<T> => (r.ok ? ((await r.json()) as T) : fail(r));

  const get = async (id: string, signal?: AbortSignal) => json<SessionDetail>(await req("GET", `/sessions/${encodeURIComponent(id)}`, undefined, signal));

  return {
    async createSession(context?: Record<string, unknown>): Promise<{ id: string }> {
      return json(await req("POST", "/sessions", context ? { context } : {}));
    },
    getSession: get,
    async cancel(id: string): Promise<void> {
      const r = await req("POST", `/sessions/${encodeURIComponent(id)}/cancel`, {});
      if (!r.ok) await fail(r);
    },
    async resolveApproval(id: string, approvalId: string, decision: "approve" | "deny", scope: "once" | "session" = "once"): Promise<void> {
      const r = await req("POST", `/sessions/${encodeURIComponent(id)}/approvals/${encodeURIComponent(approvalId)}`, { decision, scope });
      if (!r.ok) await fail(r);
    },
    /**
     * Send a message and feed each AgentEvent to onEvent. Resolves "done" when the server closed the stream after
     * a `done` event, "dropped" if the connection ended or failed without one (the caller then calls resume()).
     * HTTP errors before the stream starts throw AgentHttpError (they carry the real status, e.g. 503 or 429).
     */
    async send(id: string, text: string, context: Record<string, unknown> | undefined, onEvent: (e: { type: string; [k: string]: unknown }) => void, signal?: AbortSignal): Promise<StreamResult> {
      const r = await req("POST", `/sessions/${encodeURIComponent(id)}/messages`, context ? { text, context } : { text }, signal);
      if (!r.ok) await fail(r);
      if (!r.body) return "dropped";
      let sawDone = false;
      try {
        await readSse(r.body, (m) => {
          let v: unknown;
          try { v = JSON.parse(m.data); } catch { return; } // malformed event: skip, never execute or render raw
          if (!v || typeof v !== "object") return;
          const e = v as { type?: unknown; [k: string]: unknown };
          const type = typeof e.type === "string" ? e.type : m.event;
          if (type === "done") sawDone = true;
          onEvent({ ...e, type });
        });
      } catch (err) {
        if (signal?.aborted) throw err;
        return sawDone ? "done" : "dropped";
      }
      return sawDone ? "done" : "dropped";
    },
    /**
     * After a dropped stream: poll the session until no run is in progress, handing every snapshot to onSnapshot
     * (so pending approvals stay answerable). Backs off; gives up after `attempts` consecutive failures.
     */
    async resume(id: string, onSnapshot: (s: SessionDetail) => void, o: { signal?: AbortSignal; attempts?: number; baseDelayMs?: number; maxDelayMs?: number } = {}): Promise<SessionDetail> {
      const attempts = o.attempts ?? 6, base = o.baseDelayMs ?? 500, max = o.maxDelayMs ?? 8000;
      let fails = 0, delay = base;
      for (;;) {
        if (o.signal?.aborted) throw new DOMException("aborted", "AbortError");
        try {
          const s = await get(id, o.signal);
          fails = 0; onSnapshot(s);
          if (!s.running) return s;
          delay = base;
        } catch (e) {
          if (o.signal?.aborted) throw e;
          const st = (e as { failure?: ApiFailure } | null)?.failure?.status;
          if (st !== undefined && st >= 400 && st < 500 && st !== 429) throw e;
          if (++fails >= attempts) throw e;
          delay = Math.min(delay * 2, max);
        }
        await sleep(delay);
      }
    },
  };
};
export type AgentClient = ReturnType<typeof createAgentClient>;
