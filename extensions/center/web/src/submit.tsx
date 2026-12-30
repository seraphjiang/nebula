// Submit: upload a signed package, see what the automated gate found, follow your own submissions and answer comments.
import { useEffect, useState } from "preact/hooks";
import { Alert, Badge, Button, EmptyState, Skeleton } from "@nebula/ui";
import { ErrorState } from "@nebula/ui/data";
import { ago } from "../../../_shared/src/ago";
import { CommentForm, Comments, DiffView, PermissionList, ScanView, type Nav } from "./common";
import { bytesText, checkUpload, publisherStatus, said, shortDigest, stamp, submissionState, type Publisher, type Said, type Submission } from "./model";
import type { Api } from "./store";

/** What the server found when it took the package in: the whole answer, not only "ok". */
export function GateResult({ s }: { s: Submission }) {
  const st = submissionState(s.state);
  return (
    <div class="ce-result" data-testid="gate-result" data-state={s.state}>
      <p class="ce-line"><strong>{s.extensionId}@{s.version}</strong> <Badge tone={st.tone} dot>{st.label}</Badge></p>
      <p class="ce-note">{st.text}{s.reason ? " " + s.reason : ""}</p>
      <dl class="ce-facts">
        <div><dt>Checks passed</dt><dd>Package limits, manifest, files, signature by your key {s.keyId}, namespace and version order.</dd></div>
        <div><dt>Package</dt><dd>{bytesText(s.size)}, sha256 <code class="ce-code" title={s.digest}>{shortDigest(s.digest)}</code></dd></div>
      </dl>
      <h3 class="ce-h4">Permissions</h3><PermissionList perms={s.permissions} />
      <h3 class="ce-h4">Changes against the last version</h3><DiffView diff={s.diff} />
      <p class="ce-note" data-testid="deps-note">Dependencies: all resolve against this center and the first party{(s.diff?.addedDependencies?.length ?? 0) ? "; new: " + s.diff!.addedDependencies!.join(", ") : "; none new"}.</p>
      <h3 class="ce-h4">Security scan</h3><ScanView scan={s.scan} />
    </div>
  );
}

export function SubmitView({ api, me, loaded, nav }: { api: Api; me: Publisher | null; loaded: boolean; nav: Nav }) {
  const [file, setFile] = useState<File | null>(null);
  const [sigName, setSigName] = useState("");
  const [sig, setSig] = useState("");
  const [err, setErr] = useState("");
  const [said_, setSaid] = useState<Said | null>(null);
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<Submission | null>(null);
  const [mine, setMine] = useState<Submission[] | null>(null);
  const [loadErr, setLoadErr] = useState<Said | null>(null);
  const [open, setOpen] = useState<Submission | null>(null);
  const loadMine = async () => {
    try { setMine((await api.submissions()).filter((s) => !me || s.publisherId === me.id)); setLoadErr(null); } catch (e) { setLoadErr(said(e)); }
  };
  useEffect(() => { if (me) void loadMine(); }, [me?.id]);
  if (!loaded) return <Skeleton lines={3} />;
  if (!me) return (
    <div data-testid="submit-needs-account"><EmptyState icon="store" title="Join as a publisher first" description="Only a publisher can submit. You need an invite code from an administrator."
      actions={<Button onClick={() => nav.go("")} data-testid="go-join">Open Publishers</Button>} /></div>
  );
  const st = publisherStatus(me.status);
  const canSubmit = me.status === "verified";
  const go = async () => {
    const bad = checkUpload(file && { name: file.name, size: file.size }, sig);
    if (bad) { setErr(bad); return; }
    setBusy(true); setErr(""); setSaid(null); setResult(null);
    try { const r = await api.submit(file!, sig); setResult(await api.submission(r.id).catch(() => r)); /* the answer to a submit has no scan or diff; the one submission does */ void loadMine(); } catch (e) { setSaid(said(e)); } finally { setBusy(false); }
  };
  return (
    <div class="ce-stack">
      <section class="ce-pane" aria-labelledby="ce-sub" data-testid="submit">
        <h2 class="ce-h3" id="ce-sub">Submit a package</h2>
        {!canSubmit && <Alert tone="warning" title={st.label}><span data-testid="submit-blocked">{st.text}{me.statusReason ? " " + me.statusReason : ""}</span></Alert>}
        <p class="ce-note">Make both files with <code class="ce-code">nebula ext pack &lt;dir&gt; --key mykey.key</code>. The checks run at once; nothing is published until a reviewer approves it.</p>
        <div class="ce-form ce-grid">
          <div class="nb-field"><label class="nb-label" for="ce-pkg">Package (.nebulaext)</label>
            <input id="ce-pkg" type="file" class="nb-input" accept=".nebulaext" disabled={!canSubmit} onChange={(e) => { setFile((e.target as HTMLInputElement).files?.[0] ?? null); setResult(null); setSaid(null); setErr(""); }} data-testid="pkg-file" /></div>
          <div class="nb-field"><label class="nb-label" for="ce-sig">Signature (.minisig)</label>
            <input id="ce-sig" type="file" class="nb-input" accept=".minisig,text/plain" disabled={!canSubmit} onChange={async (e) => { const f = (e.target as HTMLInputElement).files?.[0]; setSigName(f?.name ?? ""); setSig(f ? await f.text() : ""); setErr(""); }} data-testid="sig-file" />
            {sigName && <span class="nb-hint">{sigName}</span>}</div>
        </div>
        {err && <p class="ce-err" role="alert" data-testid="submit-error">{err}</p>}
        {said_ && <Alert tone="danger" title="The package was not accepted"><span data-testid="gate-refused">{said_.text}</span></Alert>}
        <div><Button loading={busy} disabled={!canSubmit} onClick={() => void go()} data-testid="submit-go">Submit for review</Button></div>
        {result && <GateResult s={result} />}
      </section>
      <section class="ce-pane" aria-labelledby="ce-mine" data-testid="my-submissions">
        <h2 class="ce-h3" id="ce-mine">Your submissions</h2>
        {loadErr ? <ErrorState title="Could not load your submissions" message={loadErr.text} retryAfter={loadErr.retryAfter} onRetry={() => void loadMine()} testId="load-error" />
          : !mine ? <Skeleton lines={2} />
          : !mine.length ? <p class="ce-note" data-testid="no-submissions">Nothing submitted yet.</p>
          : (
            <ul class="ce-list">{mine.map((s) => { const x = submissionState(s.state); return (
              <li key={s.id} data-testid="my-submission" data-id={s.id} data-state={s.state}>
                <span class="ce-grow"><strong>{s.extensionId}@{s.version}</strong> <Badge tone={x.tone} dot>{x.label}</Badge> <span class="ce-meta" title={stamp(s.updatedAt)}>{ago(s.updatedAt)}</span>
                  {s.reason && <span class="ce-note"> {s.reason}</span>}</span>
                <Button size="sm" variant="outline" aria-label={`Open ${s.extensionId}@${s.version}`} onClick={async () => { try { setOpen(await api.submission(s.id)); } catch (e) { setLoadErr(said(e)); } }} data-testid={`open-${s.id}`}>Open</Button>
              </li>); })}</ul>)}
        {open && (
          <div class="ce-detail" data-testid="my-detail">
            <h3 class="ce-h4">{open.extensionId}@{open.version}</h3>
            <p class="ce-note">{submissionState(open.state).text}</p>
            <Comments list={open.comments} />
            <CommentForm onSend={async (t) => { setOpen(await api.comment(open.id, t)); }} />
          </div>)}
      </section>
    </div>
  );
}
