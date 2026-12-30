// Pieces shared by the pages of the Extension center: the reason dialog, the permission diff, the scan result, the comment thread.
import { useRef, useState } from "preact/hooks";
import type { ComponentChildren } from "preact";
import { Alert, Badge, Button, Dialog } from "@nebula/ui";
import { ago } from "../../../_shared/src/ago";
import { checkReason, diffRows, diffSummary, permissionWord, scanSummary, said, stamp, type Comment, type Diff, type Scan } from "./model";

export interface Nav { go: (path: string) => void }

/** Asks for a written reason (at least 3 characters) before an action that is recorded and cannot be taken back lightly. */
export function ReasonDialog(p: {
  open: boolean; what?: string; title: string; description: string; label?: string; confirm: string; danger?: boolean; testId: string; initial?: string; optional?: boolean;
  /** Extra confirmation the person must tick (revoke). */ ack?: string;
  onClose: () => void; onConfirm: (reason: string) => Promise<void>; children?: ComponentChildren;
}) {
  // the state lives in the inner part, which is new for every dialog that opens: nothing typed earlier comes back, and nothing is reset after a person starts typing
  return p.open ? <ReasonBody key={p.title} {...p} /> : null;
}
function ReasonBody(p: Parameters<typeof ReasonDialog>[0]) {
  const [text, setText] = useState(p.initial ?? "");
  const [ackd, setAck] = useState(false);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const field = useRef<HTMLTextAreaElement>(null);
  const label = p.label ?? "Reason";
  const go = async () => {
    const bad = p.optional ? "" : checkReason(text, p.what);
    if (bad) { setErr(bad); field.current?.focus(); return; }
    if (p.ack && !ackd) { setErr("Tick the box to confirm."); return; }
    setBusy(true); setErr("");
    try { await p.onConfirm(text.trim()); } catch (e) { setErr(said(e).text); } finally { setBusy(false); }
  };
  return (
    <Dialog open onClose={p.onClose} title={p.title} description={p.description}
      actions={<><Button variant="ghost" onClick={p.onClose}>Cancel</Button><Button variant={p.danger ? "danger" : "primary"} loading={busy} onClick={() => void go()} data-testid={`${p.testId}-confirm`}>{p.confirm}</Button></>}>
      <div class="ce-form">
        {p.children}
        <div class="nb-field"><label class="nb-label" for={`${p.testId}-text`}>{label}</label>
          <textarea id={`${p.testId}-text`} ref={field} class="nb-input ce-area" value={text} maxLength={500} aria-invalid={err && !text.trim() ? "true" : undefined}
            onInput={(e: Event) => setText((e.target as HTMLTextAreaElement).value)} data-testid={`${p.testId}-text`} /></div>
        {p.ack && <label class="ce-ack"><input type="checkbox" checked={ackd} onChange={(e) => setAck((e.target as HTMLInputElement).checked)} data-testid={`${p.testId}-ack`} /> {p.ack}</label>}
        {err && <p class="ce-err" role="alert" data-testid={`${p.testId}-error`}>{err}</p>}
      </div>
    </Dialog>
  );
}

export function PermissionList({ perms }: { perms: string[] }) {
  if (!perms.length) return <p class="ce-note">No permissions requested.</p>;
  return (
    <ul class="ce-plain" data-testid="permissions">{perms.map((p) => { const w = permissionWord(p); return (
      <li key={p}>{w.text} <code class="ce-code">{w.id}</code>{w.risky && <> <Badge tone="warning">powerful</Badge></>}</li>); })}</ul>
  );
}

/** What changed against the previous published version. Always shows something: silence would look like "not checked". */
export function DiffView({ diff, published }: { diff?: Diff; published?: boolean }) {
  const rows = diffRows(diff, published);
  return (
    <div data-testid="diff">
      <p class="ce-note" data-testid="diff-summary">{diff ? diffSummary(diff, published) : "No comparison is available."}</p>
      {rows.length > 0 && <dl class="ce-diff">{rows.map((r) => (
        <div key={r.key} data-testid={`diff-${r.key}`} data-tone={r.tone}><dt><Badge tone={r.tone}>{r.label}</Badge></dt><dd><ul class="ce-plain">{r.items.map((i) => <li key={i}>{i}</li>)}</ul></dd></div>))}</dl>}
    </div>
  );
}

export function ScanView({ scan }: { scan?: Scan }) {
  const s = scanSummary(scan);
  const f = scan?.findings ?? [];
  return (
    <div data-testid="scan">
      <p class="ce-note"><Badge tone={s.tone} dot>{s.text}</Badge>{scan?.rulesVersion ? <span class="ce-meta"> Rules {scan.rulesVersion}</span> : null}</p>
      {f.length > 0 && <ul class="ce-findings">{f.map((x, i) => (
        <li key={i}><Badge tone={x.severity === "critical" || x.severity === "high" ? "danger" : x.severity === "medium" ? "warning" : "neutral"}>{x.severity}</Badge> {x.message}
          {x.file ? <span class="ce-meta"> {x.file}{x.line ? ":" + x.line : ""}</span> : null}{x.fix ? <span class="ce-meta"> Fix: {x.fix}</span> : null}</li>))}</ul>}
      {scan?.truncated && <p class="ce-note">The list is cut; more findings exist.</p>}
    </div>
  );
}

export function Comments({ list }: { list?: Comment[] }) {
  if (!list?.length) return <p class="ce-note" data-testid="no-comments">No comments yet.</p>;
  return (
    <ol class="ce-comments" data-testid="comments">{list.map((c) => (
      <li key={c.id} data-kind={c.kind} data-role={c.role}>
        <span class="ce-who"><strong>{c.author}</strong> <Badge tone={c.role === "reviewer" ? "info" : "neutral"}>{c.role}</Badge>
          {c.kind !== "comment" && <> <Badge tone={c.kind === "rejected" ? "danger" : "warning"}>{c.kind === "rejected" ? "rejected" : "asked for changes"}</Badge></>}
          <span class="ce-meta" title={stamp(c.at)}> {ago(c.at)}</span></span>
        <span class="ce-text">{c.text}</span>
      </li>))}</ol>
  );
}

/** Add a comment to a submission (the publisher and administrators). */
export function CommentForm({ onSend }: { onSend: (text: string) => Promise<void> }) {
  const [t, setT] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const go = async () => {
    if (!t.trim()) { setErr("Write a comment first."); return; }
    setBusy(true); setErr("");
    try { await onSend(t.trim()); setT(""); } catch (e) { setErr(said(e).text); } finally { setBusy(false); }
  };
  return (
    <div class="ce-form">
      <div class="nb-field"><label class="nb-label" for="ce-comment">Add a comment</label>
        <textarea id="ce-comment" class="nb-input ce-area" value={t} maxLength={2000} onInput={(e: Event) => setT((e.target as HTMLTextAreaElement).value)} data-testid="comment-text" /></div>
      {err && <p class="ce-err" role="alert" data-testid="comment-error">{err}</p>}
      <div><Button size="sm" variant="outline" loading={busy} onClick={() => void go()} data-testid="comment-send">Send comment</Button></div>
    </div>
  );
}

export const Note = ({ tone = "info", title, children, testId }: { tone?: "info" | "warning" | "danger" | "success"; title: string; children?: ComponentChildren; testId?: string }) =>
  <Alert tone={tone} title={title}><span data-testid={testId}>{children}</span></Alert>;
