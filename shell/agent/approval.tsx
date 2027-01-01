// Approval card: what the agent wants to run, the dryRun preview as a reviewable diff, and approve / session / deny.
import { Badge, Button, Icon } from "@nebula/ui";
import { maskSecrets } from "../automation/mask";
import { toDiffView } from "./diff";
import { trusted } from "./trusted";

const pretty = (v: unknown) => { try { return JSON.stringify(maskSecrets(v), null, 2) ?? ""; } catch { return String(v); } };

export function ApprovalCard(p: {
  approvalId: string; action: string; input?: unknown; diff?: unknown;
  decision?: "approved" | "denied"; busy?: boolean;
  onDecide(approvalId: string, decision: "approve" | "deny", scope: "once" | "session"): void;
}) {
  const v = toDiffView(p.diff);
  return (
    <div class="nb-approval" role="group" aria-label={`Approval needed: ${p.action}`} data-approval={p.approvalId} data-decision={p.decision}>
      <div class="nb-approval-head"><span class="nb-approval-ico"><Icon name="shield" size={15} /></span><span class="nb-approval-title"><strong>Approval needed</strong><code>{p.action}</code></span></div>
      {p.input !== undefined && <details><summary>Input</summary><pre aria-label="Input">{pretty(p.input)}</pre></details>}
      {v.kind === "error" && <div role="alert" class="nb-hint" data-testid="dryrun-error">Preview failed: {v.message}</div>}
      {v.kind === "plan" && <pre aria-label="Proposed change" data-testid="plan">{v.text}</pre>}
      {v.kind === "lines" && (
        <pre aria-label="Proposed change" data-testid="diff" class="nb-diff">
          {v.lines.map((l, i) => <div key={i} data-op={l.op} style={l.op === "+" ? "color:var(--nb-success);background:var(--nb-success-bg)" : l.op === "-" ? "color:var(--nb-danger);background:var(--nb-danger-bg)" : "color:var(--nb-muted-fg)"}>{l.op + " " + l.text}</div>)}
        </pre>)}
      {v.kind === "none" && <div class="nb-hint">No preview available for this action.</div>}
      {p.decision ? <div><Badge tone={p.decision === "approved" ? "success" : "danger"} dot>{p.decision}</Badge></div> : (
        <div class="nb-approval-actions">
          <Button size="sm" disabled={p.busy} onClick={trusted(() => p.onDecide(p.approvalId, "approve", "once"))}>Approve</Button>
          <Button size="sm" variant="outline" disabled={p.busy} onClick={trusted(() => p.onDecide(p.approvalId, "deny", "once"))}>Deny</Button>
          <Button size="sm" variant="ghost" class="nb-approval-session" disabled={p.busy} title="Approve this and later calls to the same tool in this conversation" onClick={trusted(() => p.onDecide(p.approvalId, "approve", "session"))}>Approve for session</Button>
        </div>
      )}
    </div>
  );
}
