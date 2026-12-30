// Review queue: the list of submissions, one submission with its permission diff and scan, comments, and the decisions.
import { useEffect, useState } from "preact/hooks";
import { Alert, Badge, Button, Dialog, EmptyState, Select, Skeleton } from "@nebula/ui";
import { ErrorState } from "@nebula/ui/data";
import { ago } from "../../../_shared/src/ago";
import { CommentForm, Comments, DiffView, PermissionList, ReasonDialog, ScanView } from "./common";
import { bytesText, diffRows, isOpen, said, shortDigest, stamp, submissionState, type Publisher, type Said, type Submission } from "./model";
import type { Api } from "./store";

const FILTERS = [
  { value: "submitted", label: "Waiting for review" }, { value: "approved", label: "Approved, not published" }, { value: "changes_requested", label: "Changes requested" },
  { value: "rejected", label: "Rejected" }, { value: "published", label: "Published" },
];

function Detail({ api, id, me, onBack, onChanged }: { api: Api; id: string; me?: Publisher | null; onBack: () => void; onChanged: () => void }) {
  const [s, setS] = useState<Submission | null>(null);
  const [err, setErr] = useState<Said | null>(null);
  const [act, setAct] = useState<"" | "changes" | "reject" | "approve">("");
  const [note, setNote] = useState<Said | null>(null);
  const [busy, setBusy] = useState("");
  const load = async () => { try { setS(await api.submission(id)); setErr(null); } catch (e) { setErr(said(e)); } };
  useEffect(() => { setS(null); void load(); }, [id]);
  if (err) return <div class="ce-pane"><ErrorState title="Could not load this submission" message={err.text} retryAfter={err.retryAfter} onRetry={() => void load()} testId="load-error" /><Button variant="ghost" onClick={onBack}>Back to the list</Button></div>;
  if (!s) return <Skeleton lines={5} />;
  const st = submissionState(s.state);
  const careful = diffRows(s.diff).some((r) => r.tone === "danger") || !!s.diff?.first;
  // the answer to a decision carries no diff or scan; the detail is read again so they stay on screen (X25.p21-2)
  const change = async (fn: () => Promise<Submission>) => { try { const r = await fn(); try { setS(await api.submission(r.id)); } catch { setS(r); } setNote(null); onChanged(); } catch (e) { setNote(said(e)); } };
  const own = !!me && me.id === s.publisherId; // X25.p21-6: the server refuses it; say so before the click
  const publish = async () => { setBusy("publish"); await change(() => api.publish(s.id)); setBusy(""); };
  return (
    <div class="ce-pane ce-detail" data-testid="review-detail" data-id={s.id}>
      <div class="ce-head"><h2 class="ce-h3">{s.extensionId}@{s.version}</h2><Button variant="ghost" size="sm" onClick={onBack} data-testid="back">Back to the list</Button></div>
      <p class="ce-line"><Badge tone={st.tone} dot>{st.label}</Badge> <span class="ce-note">{st.text}{s.reason ? " Reason: " + s.reason : ""}</span></p>
      {careful && s.state === "submitted" && <Alert tone="warning" title={s.diff?.first ? "First version of this extension" : "This version asks for more than the last one"}><span data-testid="care">Read the changes below before approving.</span></Alert>}
      <dl class="ce-facts" data-testid="review-facts">
        <div><dt>Publisher</dt><dd>{s.publisherId}</dd></div>
        <div><dt>Name</dt><dd>{s.name || s.extensionId}</dd></div>
        <div><dt>Signed by key</dt><dd><code class="ce-code">{s.keyId}</code></dd></div>
        <div><dt>Package</dt><dd>{bytesText(s.size)}, sha256 <code class="ce-code" title={s.digest}>{shortDigest(s.digest)}</code></dd></div>
        <div><dt>Submitted</dt><dd title={stamp(s.createdAt)}>{ago(s.createdAt)}</dd></div>
        {s.description && <div class="ce-wide"><dt>Description</dt><dd>{s.description}</dd></div>}
      </dl>
      <h3 class="ce-h4">Changes against the last published version</h3><DiffView diff={s.diff} published={s.state === "published"} />
      <h3 class="ce-h4">Permissions it asks for</h3><PermissionList perms={s.permissions} />
      <h3 class="ce-h4">Security scan</h3><ScanView scan={s.scan} />
      <h3 class="ce-h4">Comments</h3><Comments list={s.comments} />
      <CommentForm onSend={async (t) => { setS(await api.comment(s.id, t)); }} />
      {note && <p class="ce-err" role="alert" data-testid="decision-error">{note.text}</p>}
      <div class="ce-actions" data-testid="decisions">
        {isOpen(s) && <>
          <Button onClick={() => setAct("approve")} disabled={own} aria-describedby={own ? "ce-own" : undefined} data-testid="approve">Approve</Button>
          <Button variant="outline" onClick={() => setAct("changes")} data-testid="request-changes">Request changes</Button>
          <Button variant="danger" onClick={() => setAct("reject")} data-testid="reject">Reject</Button>
          {own && <span class="ce-note" id="ce-own" data-testid="own-submission">You submitted this version, so another administrator has to approve it.</span>}</>}
        {s.state === "approved" && <Button loading={busy === "publish"} onClick={() => void publish()} data-testid="publish">Publish</Button>}
        {!isOpen(s) && s.state !== "approved" && <span class="ce-note">No decision is open on this version.</span>}
      </div>
      <Dialog open={act === "approve"} onClose={() => setAct("")} title={`Approve ${s.extensionId}@${s.version}?`} description="You approve exactly this package. Publishing is a separate step."
        actions={<><Button variant="ghost" onClick={() => setAct("")}>Cancel</Button><Button onClick={async () => { setAct(""); await change(() => api.approve(s.id)); }} data-testid="approve-confirm">Approve this package</Button></>}>
        <p class="ce-note">sha256 <code class="ce-code" data-testid="approve-digest">{s.digest}</code></p>
      </Dialog>
      <ReasonDialog open={act === "changes"} testId="changes" confirm="Send back" title="Ask for changes?" description="The publisher sees your reason. This version is closed; a changed package needs a new version number."
        onClose={() => setAct("")} onConfirm={async (r) => { await api.requestChanges(s.id, r); setAct(""); setS(await api.submission(s.id)); onChanged(); }} />
      <ReasonDialog open={act === "reject"} testId="reject-dialog" confirm="Reject for good" danger title="Reject this package?" description="Final for this package. The reason is shown to the publisher and audited."
        onClose={() => setAct("")} onConfirm={async (r) => { await api.reject(s.id, r); setAct(""); setS(await api.submission(s.id)); onChanged(); }} />
    </div>
  );
}

export function ReviewView({ api, me }: { api: Api; me?: Publisher | null }) {
  const [state, setState] = useState("submitted");
  const [list, setList] = useState<Submission[] | null>(null);
  const [err, setErr] = useState<Said | null>(null);
  const [loading, setLoading] = useState(false);
  const [open, setOpen] = useState("");
  const load = async () => { setLoading(true); setErr(null); try { setList(await api.submissions(state)); } catch (e) { setErr(said(e)); } finally { setLoading(false); } };
  useEffect(() => { setList(null); void load(); }, [state]);
  if (open) return <Detail api={api} id={open} me={me} onBack={() => setOpen("")} onChanged={() => void load()} />;
  return (
    <section class="ce-pane" aria-labelledby="ce-q" data-testid="review-queue">
      <div class="ce-head"><h2 class="ce-h3" id="ce-q">Review queue</h2>
        <Select label="Show" value={state} onChange={(e: Event) => setState((e.target as HTMLSelectElement).value)} options={FILTERS} data-testid="queue-filter" /></div>
      {err ? <ErrorState title="Could not load the queue" message={err.text} retryAfter={err.retryAfter} onRetry={() => void load()} retrying={loading} testId="load-error" />
        : !list ? <Skeleton lines={3} />
        : !list.length ? <div data-testid="queue-empty"><EmptyState icon="inbox" title={state === "submitted" ? "Nothing waits for review" : "Nothing here"} description={state === "submitted" ? "New submissions that pass the automated checks appear here." : "No submission is in this state."} /></div>
        : (
          <div class="ce-scroll ce-cards" tabIndex={0} role="region" aria-label="Submissions">
            <table class="ce-table" data-testid="queue-table"><caption class="nb-sr">Submissions in this state</caption>
              <thead><tr><th scope="col">Extension</th><th scope="col">Publisher</th><th scope="col">State</th><th scope="col">Permissions</th><th scope="col">Submitted</th><th scope="col"><span class="nb-sr">Open</span></th></tr></thead>
              <tbody>{list.map((s) => { const x = submissionState(s.state); return (
                <tr key={s.id} data-testid="queue-row" data-id={s.id}>
                  <th scope="row" class="ce-name"><span>{s.extensionId}</span><span class="ce-id">version {s.version}</span></th>
                  <td data-label="Publisher">{s.publisherId}</td>
                  <td data-label="State"><Badge tone={x.tone} dot>{x.label}</Badge></td>
                  <td data-label="Permissions">{s.permissions.length ? s.permissions.length : "None"}</td>
                  <td data-label="Submitted" title={stamp(s.createdAt)}>{ago(s.createdAt)}</td>
                  <td data-label="" class="ce-acts"><Button size="sm" onClick={() => setOpen(s.id)} aria-label={`Review ${s.extensionId} ${s.version}`} data-testid={`review-${s.id}`}>Review</Button></td>
                </tr>); })}</tbody>
            </table>
          </div>)}
    </section>
  );
}
