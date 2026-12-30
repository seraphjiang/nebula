// The Jobs page: the list with the "needs a person" queue, and one job with its facts, actions and run history.
import { useEffect, useRef, useState } from "preact/hooks";
import { Alert, Badge, Button, Dialog, Icon, PageHeader, Skeleton } from "@nebula/ui";
import { ErrorState } from "@nebula/ui/data";
import { HelpLink } from "../../../_shared/src/help-link";
import { ago } from "../../../_shared/src/ago";
import { PAUSE_PRESETS, attention, checkPause, isLive, jobState, kindLabel, limitText, endedNote, reasonText, runState, said, schedulesText, stamp, isSet, runWhen, runsAs, took, until, workflowRunOf, workflowRunPath, type Health, reportFileText, type Job, type ReportRun, type RunRec, type Said } from "./model";
import type { Api } from "./store";

export interface Nav { go: (path: string) => void }
const jobPath = (id: string) => "/jobs/" + encodeURIComponent(id);
const MAX_PAUSE_HOURS = 24 * 30;

const StateBadge = ({ state }: { state?: string }) => { const s = jobState(state); return <Badge tone={s.tone} dot>{s.label}</Badge>; };
const RunBadge = ({ state }: { state?: string }) => { const s = runState(state); return <Badge tone={s.tone} dot>{s.label}</Badge>; };

function ProviderBanner({ health }: { health: Health }) {
  if (health.state === "ok" || !health.state) return null;
  const down = health.state === "down" || health.state === "unavailable";
  return (
    <Alert tone={down ? "danger" : "warning"} title={down ? "The clock that starts jobs is not running" : "The clock that starts jobs is struggling"}>
      <span data-testid="provider-banner">{health.detail ? health.detail + " " : ""}Jobs are not lost: they start late or are caught up by their missed-run rule.{health.refused?.length ? ` ${health.refused.length} job${health.refused.length === 1 ? " was" : "s were"} refused by the clock.` : ""}</span>
    </Alert>
  );
}

/** Refusals of an approval that waiting or clicking again cannot change. */
const UNFIXABLE = new Set(["step_up_required", "four_eyes_unavailable", "identity_unavailable", "session_required"]);

function ApproveDialog({ job, api, onClose, onDone }: { job: Job | null; api: Api; onClose: () => void; onDone: (j: Job) => void }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<Said | null>(null);
  const [blocked, setBlocked] = useState("");
  useEffect(() => { setErr(null); setBusy(false); setBlocked(""); }, [job?.id]);
  // P11-05: ask the server first (nothing is stored); a refusal that no click can fix is said up front and the button stays off
  useEffect(() => {
    if (!job) return;
    let live = true;
    api.checkApprove(job.id, job.hash).catch((e) => { const x = said(e); if (live && UNFIXABLE.has(x.code)) setBlocked(x.text); });
    return () => { live = false; };
  }, [job?.id]);
  if (!job) return null;
  const go = async () => {
    setBusy(true); setErr(null);
    try { onDone(await api.approve(job.id, job.hash)); } catch (e) { setErr(said(e)); } finally { setBusy(false); }
  };
  return (
    <Dialog open onClose={onClose} title={`Approve "${job.name}"?`} description="Approval is for exactly this version. If it changes first, nothing is approved."
      actions={<><Button variant="ghost" onClick={onClose}>Not now</Button><Button loading={busy} onClick={() => void go()} data-testid="approve-confirm" disabled={!!blocked}>Approve job</Button></>}>
      {job.workflowChanged && <Alert tone="warning" title="The workflow was edited since this job was made"><span data-testid="workflow-changed">You approve the current version, with the time limit shown below.</span></Alert>}
      <dl class="jb-facts" data-testid="approve-facts">
        <div><dt>What it does</dt><dd>{kindLabel(job.kind)}</dd></div>
        <div><dt>When</dt><dd>{schedulesText(job)}</dd></div>
        <div><dt>Runs as</dt><dd>{runsAs(job, true)}</dd></div>
        <div><dt>Retries</dt><dd>{job.policy?.retryMax ?? 0}</dd></div>
        {limitText(job.policy?.timeoutMs) && <div><dt>Time limit</dt><dd>{limitText(job.policy?.timeoutMs)}{job.kind === "workflow.run" ? " (the workflow's own limit plus a short grace). A run that reaches it is stopped and not repeated." : ""}</dd></div>}
      </dl>
      {blocked && <p class="jb-err" role="status" data-testid="approve-blocked">{blocked}</p>}
      {err && <p class="jb-err" role="alert" data-testid="approve-error">{err.text}</p>}
    </Dialog>
  );
}

// ---------- first run ----------

/** X25 first-run bar: nothing scheduled yet. One card with three cells (make it, schedule it, watch it here), the main action on the first, and what this page can see right now beside the last. */
function FirstRun({ nav, health }: { nav: Nav; health: Health }) {
  const clock = !health.state || health.state === "ok" ? "The clock that starts jobs is running." : "The clock that starts jobs is not running well; see the notice above.";
  return (
    <section class="jb-first" data-testid="empty" aria-labelledby="jb-first-h">
      <h2 id="jb-first-h" class="jb-first-h">No jobs you can see yet</h2>
      <p class="jb-first-lead">A job runs something on its own, such as a workflow every night. This list shows the jobs you may see. A job that someone else owns and has not shared with you does not appear here, even while it runs.</p>
      <ol class="jb-steps" data-testid="first-steps">
        <li class="jb-step"><h3>Make a workflow</h3>
          <p>A job starts a workflow or a report on a schedule. Start with a workflow: a few steps, such as a query and a message.</p>
          <Button size="sm" onClick={() => nav.go("/workflows")} data-testid="first-workflows">Open Workflows</Button></li>
        <li class="jb-step"><h3>Schedule it</h3>
          <p>On the workflow page, choose Schedule: when it runs, who it runs as and how often to try again if it fails. Someone may have to approve it before it starts. You can pause it later, with a reason.</p></li>
        <li class="jb-step"><h3>Watch it here</h3>
          <p data-testid="first-counts">You can see 0 jobs now: 0 running on schedule, 0 paused, 0 waiting for approval.</p>
          <p class="jb-note">{clock} Alert checks, reports and workflows that run on a schedule all appear here, each with when it runs next and how its last run went.</p></li>
      </ol>
    </section>
  );
}

// ---------- list ----------

export function JobsList({ api, nav }: { api: Api; nav: Nav }) {
  const [jobs, setJobs] = useState<Job[] | null>(null);
  const [health, setHealth] = useState<Health>({ state: "ok" });
  const [err, setErr] = useState<Said | null>(null);
  const [loading, setLoading] = useState(false);
  const [appr, setAppr] = useState<Job | null>(null);
  const load = async (quiet = false) => {
    if (!quiet) { setLoading(true); setErr(null); }
    try { const r = await api.list(); setJobs(r.items); setHealth(r.health); setErr(null); }
    catch (e) { if (!quiet || !jobs) setErr(said(e)); } finally { setLoading(false); }
  };
  useEffect(() => { void load(); const t = setInterval(() => void load(true), 30000); return () => clearInterval(t); }, []);
  const queue = jobs ? attention(jobs) : [];
  return (
    <div class="jb-page" data-testid="jobs">
      <PageHeader title="Jobs" description="What Nebula does on a schedule, when it runs next and how the last runs went." actions={<HelpLink topic="jobs" section="list" />} />
      {err ? <ErrorState title="Could not load jobs" message={err.text} retryAfter={err.retryAfter} onRetry={() => void load()} retrying={loading} testId="load-error" />
        : !jobs ? <div data-testid="loading"><Skeleton lines={5} /></div>
        : (
          <>
            <ProviderBanner health={health} />
            {queue.length > 0 && (
              <section class="jb-pane" aria-labelledby="jb-q" data-testid="needs-person">
                <h2 class="jb-h3" id="jb-q">Needs a person <HelpLink topic="jobs" section="queue" /></h2>
                <ul class="jb-queue">{queue.map((a) => (
                  <li key={a.job.id} data-testid="queue-item" data-id={a.job.id}>
                    <span><strong>{a.job.name}</strong><br /><span class="jb-note">{a.why}</span></span>
                    {a.action === "approve" ? <Button size="sm" onClick={() => setAppr(a.job)} aria-label={`Review and approve ${a.job.name}`} data-testid={`approve-${a.job.id}`}>Review and approve</Button>
                      : <Button size="sm" variant="outline" onClick={() => nav.go(jobPath(a.job.id))} aria-label={`Open ${a.job.name}`}>Open</Button>}
                  </li>))}</ul>
              </section>
            )}
            {!jobs.length ? <FirstRun nav={nav} health={health} /> : (
              <div class="jb-scroll jb-cards" tabIndex={0} role="region" aria-label="Jobs">
                <table class="jb-table" data-testid="jb-table"><caption class="nb-sr">Jobs, their state, when they run next and how the last run went</caption>
                  <thead><tr><th scope="col">Job</th><th scope="col">State</th><th scope="col">When</th><th scope="col">Next run</th><th scope="col">Last run</th></tr></thead>
                  <tbody>{jobs.map((j) => (
                    <tr key={j.id} data-testid="jb-row" data-id={j.id}>
                      <th scope="row" class="jb-name"><a href={jobPath(j.id)} onClick={(e) => { e.preventDefault(); nav.go(jobPath(j.id)); }} data-testid={`jb-open-${j.id}`}>{j.name || j.id}</a><span class="jb-kind">{kindLabel(j.kind)}</span></th>
                      <td data-label="State"><StateBadge state={j.state} />{endedNote(j, jobs) && <span class="jb-note jb-ended" data-testid={`jb-ended-${j.id}`}> {endedNote(j, jobs)!.text}{endedNote(j, jobs)!.live && <> <a href={jobPath(endedNote(j, jobs)!.live!.id)} onClick={(e) => { e.preventDefault(); nav.go(jobPath(endedNote(j, jobs)!.live!.id)); }}>Open the live job</a></>}</span>}</td>
                      <td data-label="When">{schedulesText(j)}</td>
                      <td data-label="Next run" data-testid={`jb-next-${j.id}`}>{j.state === "active" && j.nextRun ? <span title={stamp(j.nextRun)}>{until(j.nextRun)}</span> : <span class="jb-note">{j.state === "paused" && j.stateUntil ? `Resumes ${until(j.stateUntil)}` : "None"}</span>}</td>
                      <td data-label="Last run" data-testid={`jb-last-${j.id}`}>{j.lastRun ? <><RunBadge state={j.lastRun.state} /> <span class="jb-note">{ago(j.lastRun.finishedAt ?? j.lastRun.startedAt ?? j.lastRun.createdAt)}</span></> : <span class="jb-note">Not run yet</span>}</td>
                    </tr>))}</tbody>
                </table>
              </div>
            )}
          </>
        )}
      <ApproveDialog job={appr} api={api} onClose={() => setAppr(null)} onDone={() => { setAppr(null); void load(true); }} />
    </div>
  );
}

// ---------- one job ----------

function PauseDialog({ open, api, job, onClose, onDone }: { open: boolean; api: Api; job: Job; onClose: () => void; onDone: (j: Job) => void }) {
  const [reason, setReason] = useState("");
  const [hours, setHours] = useState(24);
  const [err, setErr] = useState<string>("");
  const [busy, setBusy] = useState(false);
  const field = useRef<HTMLTextAreaElement>(null);
  if (!open) return null;
  const go = async () => {
    const c = checkPause(reason, hours, MAX_PAUSE_HOURS);
    if (c.error) { setErr(c.error); if (c.field === "reason") field.current?.focus(); return; }
    setBusy(true); setErr("");
    try { onDone(await api.pause(job.id, new Date(Date.now() + hours * 3600_000).toISOString(), reason.trim())); } catch (e) { setErr(said(e).text); } finally { setBusy(false); }
  };
  return (
    <Dialog open onClose={onClose} title={`Pause "${job.name}"?`} description="It will not start new runs until the end time, or until someone resumes it."
      actions={<><Button variant="ghost" onClick={onClose}>Keep running</Button><Button loading={busy} onClick={() => void go()} data-testid="pause-confirm">Pause job</Button></>}>
      <div class="jb-form">
        <div class="nb-field"><label class="nb-label" for="jb-reason">Why</label>
          <textarea id="jb-reason" ref={field} class="nb-input jb-area" value={reason} maxLength={400} onInput={(e: Event) => setReason((e.target as HTMLTextAreaElement).value)} data-testid="pause-reason" /></div>
        <div class="nb-field"><span class="nb-label" id="jb-for">For how long</span>
          <div class="jb-presets" role="group" aria-labelledby="jb-for">{PAUSE_PRESETS.map((p) => <Button key={p.hours} size="sm" variant={hours === p.hours ? "primary" : "outline"} aria-pressed={hours === p.hours} onClick={() => setHours(p.hours)} data-testid={`pause-${p.hours}`}>{p.label}</Button>)}</div>
          <span class="nb-hint">Resumes {stamp(new Date(Date.now() + hours * 3600_000).toISOString())}</span></div>
        {err && <p class="jb-err" role="alert" data-testid="pause-error">{err}</p>}
      </div>
    </Dialog>
  );
}

function RunItem({ r, onCancel }: { r: RunRec; onCancel: (r: RunRec) => void }) {
  const wf = workflowRunOf(r);
  const why = reasonText(r.reason || r.errorCode);
  return (
    <li data-testid="run-item" data-id={r.id} data-state={r.state}>
      <div class="jb-run-head"><RunBadge state={r.state} /><span>{runWhen(r)}</span>
        {r.triggerSource === "manual" && <Badge tone="neutral">By hand</Badge>}
        {(r.attempt ?? 1) > 1 && <span class="jb-note">Try {r.attempt}</span>}
        {took(r) && <span class="jb-note">took {took(r)}</span>}
        {isLive(r.state) && <Button size="sm" variant="danger" onClick={() => onCancel(r)} aria-label="Cancel this run" data-testid="run-cancel">Cancel run</Button>}</div>
      {why && <p class="jb-note">{why}</p>}
      {r.state === "queued" && r.nextAttemptAt && <p class="jb-note">Tries again {until(r.nextAttemptAt)}.</p>}
      {wf && <a href={workflowRunPath(wf)} data-testid="wf-run-link">Open the workflow run</a>}
    </li>
  );
}

export function JobPage({ api, id, nav }: { api: Api; id: string; nav: Nav }) {
  const [job, setJob] = useState<Job | null>(null);
  const [runs, setRuns] = useState<RunRec[]>([]);
  const [more, setMore] = useState("");
  const [err, setErr] = useState<Said | null>(null);
  const [actErr, setActErr] = useState<Said | null>(null);
  const [busy, setBusy] = useState("");
  const [note, setNote] = useState("");
  const [pause, setPause] = useState(false);
  const [appr, setAppr] = useState(false);
  const [cancel, setCancel] = useState<RunRec | null>(null);
  const [idName, setIdName] = useState<{ id: string; name: string | null } | null>(null);; const [peers, setPeers] = useState<Job[]>([]); // the name is keyed by the identity id: an answer for another job never shows here (R101-04)
  useEffect(() => { setIdName(null); }, [job?.identity?.id]);
  useEffect(() => { let live = true; const i = job?.identity?.id; if (i) void api.identityName(i).then((n) => { if (live) setIdName({ id: i, name: n }); }); if (job?.state === "disabled") void api.list().then((r) => { if (live) setPeers(r.items); }, () => undefined); return () => { live = false; }; }, [job?.identity?.id, job?.state]);
  const load = async (quiet = false) => {
    try {
      const [j, r] = await Promise.all([api.get(id), api.runs(id)]);
      setJob(j); setRuns(r.items); setMore(r.nextCursor); setErr(null);
    } catch (e) { if (!quiet || !job) setErr(said(e)); }
  };
  useEffect(() => { void load(); const t = setInterval(() => void load(true), 15000); return () => clearInterval(t); }, [id]);
  const act = async (name: string, f: () => Promise<unknown>) => {
    setBusy(name); setActErr(null); setNote("");
    try { await f(); await load(true); if (name === "run") setNote("Started. The result will show in the run history below."); } catch (e) { setActErr(said(e)); } finally { setBusy(""); }
  };
  const older = async () => { setBusy("older"); try { const r = await api.runs(id, more); setRuns((o) => [...o, ...r.items]); setMore(r.nextCursor); } catch (e) { setActErr(said(e)); } finally { setBusy(""); } };
  const back = <Button variant="ghost" size="sm" onClick={() => nav.go("/jobs")}><Icon name="chevron-left" size={14} />All jobs</Button>;
  if (err) return <div class="jb-page"><PageHeader title="Job" actions={back} /><ErrorState title="Could not load this job" message={err.text} retryAfter={err.retryAfter} onRetry={() => void load()} testId="load-error" /></div>;
  if (!job) return <div class="jb-page" data-testid="loading"><Skeleton lines={5} /></div>;
  const active = job.state === "active", paused = job.state === "paused", waiting = job.state === "pending_review";
  return (
    <div class="jb-page" data-testid="job">
      <PageHeader title={job.name || job.id} description={job.description || kindLabel(job.kind)} actions={<>{back}<HelpLink topic="jobs" section="one" /></>} />
      <section class="jb-pane" aria-label="About this job">
        <div class="jb-row jb-state-row"><StateBadge state={job.state} />
          {endedNote(job, peers) ? <span class="jb-note" data-testid="state-reason">{endedNote(job, peers)!.text}{endedNote(job, peers)!.live && <> <a href={jobPath(endedNote(job, peers)!.live!.id)} onClick={(e) => { e.preventDefault(); nav.go(jobPath(endedNote(job, peers)!.live!.id)); }} data-testid="open-live-job">Open the live job</a></>}</span>
            : reasonText(job.stateReason) && <span class="jb-note" data-testid="state-reason">{reasonText(job.stateReason)}</span>}
          {paused && job.stateUntil && <span class="jb-note">Resumes {until(job.stateUntil)} ({stamp(job.stateUntil)})</span>}</div>
        <dl class="jb-facts">
          <div><dt>What it does</dt><dd>{kindLabel(job.kind)}</dd></div>
          <div><dt>When</dt><dd>{schedulesText(job)}</dd></div>
          <div><dt>Next run</dt><dd data-testid="next-run">{active && job.nextRun ? `${until(job.nextRun)} (${stamp(job.nextRun)})` : "None"}</dd></div>
          <div><dt>Runs as</dt><dd>{runsAs(job, false, idName && idName.id === job.identity?.id ? idName.name ?? undefined : undefined)}</dd></div>
          {job.binding?.approvedAt && <div><dt>Approved</dt><dd>{stamp(job.binding.approvedAt)}</dd></div>}
          <div><dt>Ends</dt><dd>{isSet(job.expiresAt) ? stamp(job.expiresAt) : "No end date"}</dd></div>
          <div><dt>Retries</dt><dd>{job.policy?.retryMax ?? 0}</dd></div>
          {limitText(job.policy?.timeoutMs) && <div><dt>Time limit</dt><dd data-testid="time-limit">{limitText(job.policy?.timeoutMs)}</dd></div>}
          <div><dt>If a run is still going</dt><dd>{({ forbid: "Skip the new one", queue: "Wait for it", replace: "Replace it" } as Record<string, string>)[job.policy?.concurrency ?? "forbid"] ?? job.policy?.concurrency}</dd></div>
        </dl>
        {job.notScheduled && active && <Alert tone="warning" title="The clock did not take this job">Nothing will start it until the clock accepts it. Run now still works.</Alert>}
        <div class="jb-row jb-actions">
          {(active || paused) && <Button loading={busy === "run"} onClick={() => void act("run", () => api.runNow(id))} data-testid="run-now"><Icon name="send" size={14} />Run now</Button>}
          {active && <Button variant="outline" onClick={() => setPause(true)} data-testid="pause-open">Pause</Button>}
          {paused && <Button variant="outline" loading={busy === "resume"} onClick={() => void act("resume", () => api.resume(id))} data-testid="resume">Resume</Button>}
          {waiting && <Button onClick={() => setAppr(true)} data-testid="approve-open">Review and approve</Button>}
        </div>
        {note && <p class="jb-note" role="status" data-testid="action-note">{note}</p>}
        {actErr && <p class="jb-err" role="alert" data-testid="action-error">{actErr.text}</p>}
      </section>
      <section class="jb-pane" aria-labelledby="jb-h" data-testid="history">
        <h2 class="jb-h3" id="jb-h">Run history</h2>
        {!runs.length ? <p class="jb-note" data-testid="no-runs">No runs yet.</p> : <ul class="jb-runs">{runs.map((r) => <RunItem key={r.id} r={r} onCancel={setCancel} />)}</ul>}
        {more && <div><Button variant="outline" size="sm" loading={busy === "older"} onClick={() => void older()} data-testid="older">Show older runs</Button></div>}
      </section>
      <PauseDialog open={pause} api={api} job={job} onClose={() => setPause(false)} onDone={(j) => { setPause(false); setJob(j); void load(true); }} />
      {appr && <ApproveDialog job={job} api={api} onClose={() => setAppr(false)} onDone={(j) => { setAppr(false); setJob(j); void load(true); }} />}
      <Dialog open={!!cancel} onClose={() => setCancel(null)} title="Cancel this run?" description="It stops at the next safe point. A run with effects that already happened is not undone."
        actions={<><Button variant="ghost" onClick={() => setCancel(null)}>Keep it going</Button><Button variant="danger" onClick={() => { const r = cancel!; setCancel(null); void act("cancel", () => api.cancel(r.id)); }} data-testid="cancel-confirm">Cancel run</Button></>} />
    </div>
  );
}

// ---------- the link of a delivered report ----------

/** The page a notification links to: what the file is, and the download. Opening it needs read on the report now; a person without it sees the same "not found" as for a missing file. */
export function ReportRunPage({ api, runId }: { api: Api; runId: string }) {
  const [run, setRun] = useState<ReportRun | null>(null);
  const [err, setErr] = useState<Said | null>(null);
  const [busy, setBusy] = useState(false);
  const [dlErr, setDlErr] = useState<Said | null>(null);
  const load = async () => { try { setRun(await api.reportRun(runId)); setErr(null); } catch (e) { setErr(said(e)); } };
  useEffect(() => { void load(); }, [runId]);
  const get = async () => { setBusy(true); setDlErr(null); try { await api.downloadReport(runId); } catch (e) { setDlErr(said(e)); } finally { setBusy(false); } };
  if (err) return <div class="jb-page"><PageHeader title="Report" /><ErrorState title="This report file is not available" message={err.text} retryAfter={err.retryAfter} onRetry={() => void load()} testId="load-error" /></div>;
  if (!run) return <div class="jb-page" data-testid="loading"><Skeleton lines={3} /></div>;
  return (
    <div class="jb-page" data-testid="report-run">
      <PageHeader title={run.reportName} description="A scheduled report" />
      <section class="jb-pane" aria-label="The file">
        <dl class="jb-facts">
          <div><dt>Made</dt><dd>{stamp(run.artifact.createdAt)}</dd></div>
          <div><dt>File</dt><dd data-testid="file-text">{reportFileText(run.artifact)}</dd></div>
          <div><dt>Kept until</dt><dd>{stamp(run.artifact.expiresAt)}</dd></div>
        </dl>
        {run.artifact.truncated && <Alert tone="warning" title="The file is not complete">The result was longer than the limit for a report, so the last rows are left out.</Alert>}
        {run.expired ? <p class="jb-note" data-testid="expired">This file is past its retention and will be deleted.</p>
          : <div class="jb-row"><Button loading={busy} onClick={() => void get()} data-testid="download"><Icon name="download" size={14} />Download</Button></div>}
        {dlErr && <p class="jb-err" role="alert" data-testid="download-error">{dlErr.text}</p>}
        <p class="jb-note">Opening this page is noted for the report history. The file leaves the server only to people who can read the report.</p>
      </section>
    </div>
  );
}
