// "Waiting for approval" (X34.3a): alert rule groups that run unattended as a service identity wait here for a person. Approving is done in Access, not in the
// Alerting extension, because it is an authority decision (who the checks run as, which queries run on their own) and only this extension holds access:admin.
// Session only: the server refuses an access token, and may ask the administrator to confirm their identity again. What is approved is exactly what the page
// shows (the hash it loaded); a group changed meanwhile is a conflict, never a silent approval.
import { useEffect, useRef, useState } from "preact/hooks";
import { Alert, Badge, Button, Dialog, EmptyState, Skeleton } from "@nebula/ui";
import { ErrorState } from "@nebula/ui/data";
import { groupKind, groupLine } from "../../../_shared/src/group-state";
import { HelpLink } from "../../../_shared/src/help-link";
import { cannotApprove, said, queryOf, identityLabel, ruleChange, sourceLabel, waiting, approvedText, type AlertGroup, type AlertRule, type ApprovalsApi } from "./approvals-model";

type Names = { id: string; name: string }[];

function ReviewDialog({ group, api, names, onClose, onDone }: { group: AlertGroup; api: ApprovalsApi; names?: Names; onClose: () => void; onDone: (g?: AlertGroup) => void }) {
  const [rules, setRules] = useState<AlertRule[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string>("");
  const [blocked, setBlocked] = useState("");
  const loadErr = useRef("");
  const [sources, setSources] = useState<Names>([]);
  useEffect(() => {
    let live = true;
    api.datasources().then((d) => live && setSources(d), () => undefined);
    api.rules(group.id).then((r) => live && setRules(r), (e) => { if (live) { loadErr.current = said(e).text; setRules([]); setBlocked("The rules of this group could not be read, so it cannot be reviewed. " + loadErr.current); } });
    // ask the server first (nothing is stored): a refusal no click can fix is said up front and the button stays off
    api.check(group.id, group.hash).catch((e) => { const x = said(e, identityLabel(names, group.identity)); if (live && x.final) setBlocked(x.text); });
    return () => { live = false; };
  }, [group.id]);
  const go = async () => { setBusy(true); setErr(""); try { const done = await api.approve(group.id, group.hash); onDone(done); } catch (e) { setErr(said(e, identityLabel(names, group.identity)).text); } finally { setBusy(false); } };
  const a = group.approved;
  const diff = (now: string, before?: string) => (before && before !== now ? <span class="ac-note"> (approved before: {identityLabel(names, before)})</span> : null);
  const diffText = (now: string, before?: string) => (before && before !== now ? <span class="ac-note"> (approved before: {before})</span> : null);
  return (
    <Dialog open onClose={onClose} title={`Approve "${group.name}"?`} description={"Approval is for exactly what you see here. If the group changes first, nothing is approved." + (group.approvedHash ? "" : " Until you approve, none of these rules is checked.")}
      actions={<><Button variant="ghost" onClick={onClose}>Not now</Button><Button loading={busy} onClick={() => void go()} disabled={!!blocked || !rules} data-testid="approve-confirm">Approve group</Button></>}>
      <dl class="ac-facts" data-testid="approve-facts">
        <div><dt>Runs as</dt><dd>{identityLabel(names, group.identity)}{diff(group.identity, a?.identity)}</dd></div>
        <div><dt>Checks every</dt><dd>{group.interval}{diffText(group.interval, a?.interval)}</dd></div>
        {a && <div><dt>Until you approve</dt><dd>{groupKind(group) === "changed" ? "The version approved before keeps being checked." : "Nothing is checked."}</dd></div>}
      </dl>
      <h4 class="ac-h4">Queries that will run on their own ({rules?.length ?? "..."})</h4>
      {!rules ? <Skeleton lines={2} /> : rules.length ? (
        <ul class="ac-plain" data-testid="approve-rules">{rules.map((r) => (
          <li key={r.id}><strong>{r.name}</strong> <span class="ac-note">{r.expr?.datasource ? `on ${sourceLabel(sources, r.expr.datasource)}` : ""}</span> {ruleChange(r) && <Badge tone="warning">{ruleChange(r)}</Badge>}
            <pre class="ac-pre" tabIndex={0} aria-label={`Query of ${r.name}`}>{queryOf(r)}</pre></li>))}</ul>
      ) : <p class="ac-note">This group has no rules yet.</p>}
      <p class="ac-note" data-testid="approve-session">Only a person who is signed in can approve, and the server may ask you to confirm your identity again. An access token cannot approve.</p>
      {blocked && <p class="ac-err" role="status" data-testid="approve-blocked">{blocked}</p>}
      {err && <p class="ac-err" role="alert" data-testid="approve-error">{err}</p>}
    </Dialog>
  );
}

export function Approvals({ api, names, focus, go }: { api: ApprovalsApi; names?: Names; focus?: string; go?: (path: string) => void }) {
  const [groups, setGroups] = useState<AlertGroup[] | null>(null);
  const [err, setErr] = useState(""); const [wait, setWait] = useState(0);
  const [open, setOpen] = useState<AlertGroup | null>(null);
  const [done, setDone] = useState("");
  const [loading, setLoading] = useState(false);
  const opened = useRef(false);
  const doneRef = useRef<HTMLParagraphElement>(null);
  useEffect(() => { if (done) doneRef.current?.focus(); }, [done]); // X25.p17-11: the dialog closed, so focus goes to the answer, not to the document
  const load = async () => {
    setLoading(true);
    try { const g = await api.groups(); setGroups(g); setErr(""); if (focus && !opened.current) { opened.current = true; const f = g.find((x) => x.id === focus && waiting(x)); if (f) setOpen(f); } }
    catch (e) { const s = said(e); setErr(s.text); setWait(s.retryAfter ?? 0); } finally { setLoading(false); }
  };
  useEffect(() => { void load(); }, []);
  const list = (groups ?? []).filter(waiting);
  return (
    <div class="ac-stack" data-testid="tab-approvals">
      <div class="ac-leadrow"><p class="ac-lead">Some things run on their own, as a service identity, and a person has to say yes first. Alert rule groups wait here.</p><HelpLink topic="access" section="approvals" /></div>
      {done && <p class="ac-ok" role="status" tabIndex={-1} ref={doneRef} data-testid="approve-done">{done}</p>}
      {err ? <ErrorState title="Could not load alert groups" message={err} retryAfter={wait} onRetry={() => void load()} retrying={loading} testId="approvals-error" />
        : !groups ? <div data-testid="loading"><Skeleton lines={3} /></div>
        : !list.length ? <div data-testid="approvals-empty"><EmptyState icon="check" title="Nothing is waiting for approval" description="New alert groups, and groups whose identity, interval or queries changed, appear here until a person approves them." /></div>
        : (
          <ul class="ac-plain" data-testid="approvals">{list.map((g) => (
            <li key={g.id} data-testid="approval" data-id={g.id} data-focus={String(g.id === focus)}>
              <div><strong>{g.name}</strong> <Badge tone="warning" dot>{g.approved ? "Changed, needs approval" : "New, needs approval"}</Badge>
                <p class="ac-note">Runs as {identityLabel(names, g.identity)}, every {g.interval}, {g.rules.length} rule{g.rules.length === 1 ? "" : "s"}.{" " + groupLine({ state: g.state, hash: g.hash, approvedHash: g.approvedHash, schedule: g.schedule }, g.name).text}</p></div>
              {cannotApprove(g, identityLabel(names, g.identity)) ? <p class="ac-note" data-testid={`cannot-approve-${g.id}`}>{cannotApprove(g, identityLabel(names, g.identity))}</p> : <Button size="sm" onClick={() => { setDone(""); setOpen(g); }} aria-label={`Review and approve ${g.name}`} data-testid={`approve-${g.id}`}>Review and approve</Button>}
            </li>))}</ul>
        )}
      <Alert tone="info"><span data-testid="approvals-jobs">Jobs that wait for approval are approved on the Jobs page. {go && <Button variant="ghost" size="sm" onClick={() => go("/jobs")} data-testid="approvals-jobs-go">Open Jobs</Button>}</span></Alert>
      {open && <ReviewDialog group={open} api={api} names={names} onClose={() => setOpen(null)} onDone={(g) => { setDone(g ? approvedText(g) : `"${open.name}" is approved.`); setOpen(null); void load(); }} />}
    </div>
  );
}
