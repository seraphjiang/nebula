/** Mirrors components.schemas.AgentEvent in api/openapi.yaml. */
export interface ApiError { code?: string; message?: string; [k: string]: unknown }
export type AgentEvent =
  | { type: "message"; text: string }
  | { type: "tool_call"; id: string; name: string; input: unknown }
  | { type: "tool_result"; id: string; output?: unknown; error?: ApiError }
  | { type: "ui_block"; id?: string; /** Set by the shell: session and turn of the block, and whether it came from the live stream (false: replayed history). */ scope?: string; live?: boolean; component: string; props: unknown }
  | { type: "approval_request"; approvalId: string; action: string; input?: unknown; diff?: unknown }
  | { type: "done"; usage?: Record<string, unknown> };

export type ChatItem =
  | { kind: "user"; text: string }
  | { kind: "agent"; text: string }
  | { kind: "tool"; id: string; name: string; input: unknown; status: "running" | "ok" | "error"; output?: unknown; error?: ApiError }
  | { kind: "block"; id?: string; scope?: string; live?: boolean; component: string; props: unknown }
  | { kind: "approval"; approvalId: string; action: string; input?: unknown; diff?: unknown }
  | { kind: "done"; usage?: Record<string, unknown> };

export type StreamEntry = AgentEvent | { type: "user"; text: string };

/**
 * Fold a raw event list into renderable items: consecutive `message` events are chunks of one
 * agent message; `tool_result` is merged into its `tool_call` by id.
 */
export function foldEvents(events: readonly StreamEntry[]): ChatItem[] {
  const out: ChatItem[] = [];
  const tools = new Map<string, number>();
  for (const e of events) {
    switch (e.type) {
      case "user": out.push({ kind: "user", text: e.text }); break;
      case "message": {
        const last = out[out.length - 1];
        if (last && last.kind === "agent") last.text += e.text; else out.push({ kind: "agent", text: e.text });
        break;
      }
      case "tool_call": tools.set(e.id, out.length); out.push({ kind: "tool", id: e.id, name: e.name, input: e.input, status: "running" }); break;
      case "tool_result": {
        const i = tools.get(e.id);
        const t = i === undefined ? undefined : out[i];
        if (t && t.kind === "tool") { t.output = e.output; t.error = e.error; t.status = e.error ? "error" : "ok"; }
        else out.push({ kind: "tool", id: e.id, name: "(unknown)", input: undefined, status: e.error ? "error" : "ok", output: e.output, error: e.error });
        break;
      }
      case "ui_block": out.push({ kind: "block", ...(e.id ? { id: e.id } : {}), ...(e.scope ? { scope: e.scope } : {}), ...(e.live !== undefined ? { live: e.live } : {}), component: e.component, props: e.props }); break;
      case "approval_request": out.push({ kind: "approval", approvalId: e.approvalId, action: e.action, input: e.input, diff: e.diff }); break;
      case "done": out.push({ kind: "done", usage: e.usage }); break;
    }
  }
  return out;
}
