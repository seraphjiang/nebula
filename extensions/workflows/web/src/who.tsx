// "Who can run it": the Run permission, who holds it, and the stored approval (creator delegation). Granting and approving are signed-in-session
// actions; the server says so in its own words when a token is used, and the SDK host guard needs this extension's access:share permission.
import { useEffect, useState } from "preact/hooks";
import { Alert, Badge, Button, Dialog, Icon, Input, Select, Skeleton } from "@nebula/ui";
import { ago } from "../../../_shared/src/ago";
import { DELEGATION_STATUS, LEVEL_TEXT, authorityPreview, can, endsText, lentScopes, withChild, type Lent, said, whoCanRun, type Access, personName, type Def, type Json, type Said } from "./model";
import { useDirectory } from "./names";
import type { Api, Delegation } from "./store";

export function Who({ api, id, def, access, onAccess, canWrite, version, dirty }: { api: Api; id: string; def: Def; access: Access | null; onAccess: (a: Access) => void; canWrite: boolean; version: number; dirty: boolean }) {
  const [dels, setDels] = useState<Delegation[] | null>(null);
  const [err, setErr] = useState<Said | null>(null);
  const [kind, setKind] = useState<"user" | "group">("user");
  const [who, setWho] = useState("");
  const [busy, setBusy] = useState(false);
  const [rm, setRm] = useState<{ kind: string; id: string; name: string } | null>(null);
  const [revoke, setRevoke] = useState<Delegation | null>(null);
  const [days, setDays] = useState("");
  const dir = useDirectory(api);
  const [allowErr, setAllowErr] = useState<Said | null>(null);
  const [allow, setAllow] = useState(false);
  const [approve, setApprove] = useState(false);
  const [pv, setPv] = useState<{ d: Delegation; lent: Lent } | null>(null);
  const [pvErr, setPvErr] = useState<Said | null>(null);
  const [pvBusy, setPvBusy] = useState(false);
  const as = (((def.run as Json | undefined)?.as ?? {}) as Json), creator = as.kind === "creator";
  const load = async () => { try { setDels(await api.delegations(id)); } catch (e) { setDels([]); setErr(said(e)); } };
  useEffect(() => { void load(); }, [id, version]);
  const act = async (f: () => Promise<unknown>) => { setBusy(true); setErr(null); try { await f(); } catch (e) { setErr(said(e)); } finally { setBusy(false); } };
  // ask the server what it would record for the version on this page, then show that (R70-02); a newer stored version answers 409 here already (R70-01)
  const openApprove = async () => {
    setApprove(true); setPv(null); setPvErr(null); setPvBusy(true);
    try {
      const n = Number(days);
      const d = await api.previewApproval(id, version, Number.isInteger(n) && n > 0 ? n : undefined);
      let lent = authorityPreview(def);
      for (const c of Object.keys(d.children ?? {})) { try { const w = await api.get(c); if (w.definition) lent = withChild(lent, c, w.definition); } catch { /* a child this person cannot open stays listed by name only */ } }
      for (const c of Object.keys(d.children ?? {})) if (!lent.children.includes(c)) lent = { ...lent, children: [c, ...lent.children] };
      setPv({ d, lent });
    } catch (e) { const x = said(e); setPvErr(x.status === 409 ? { ...x, text: "This workflow was changed after you opened it. Reload the page, look at the new steps, then approve again." } : x); } finally { setPvBusy(false); }
  };
  const reload = async () => onAccess(await api.access(id));
  const mayShare = can(access, "share"), grants = (access?.grants ?? []).filter((g) => g.kind !== "everyone");
  const runners = grants.filter((g) => g.level === "execute"), others = grants.filter((g) => g.level !== "execute");
  const everyone = (access?.grants ?? []).find((g) => g.kind === "everyone");
  return (
    <div class="wf-who" data-testid="who">
      <section aria-labelledby="wf-who-h1"><h2 id="wf-who-h1" class="wf-h3">Who can run it</h2>
        {whoCanRun(def, access).map((l, i) => <p key={i} class="wf-note" data-testid={i === 1 ? "who-you" : undefined}>{l}</p>)}
        {err && <Alert tone="danger"><span data-testid="who-error">{err.text}</span></Alert>}
        {!access ? <Skeleton lines={2} /> : !mayShare ? <p class="wf-note" data-testid="who-hidden">Only people who can share this workflow see the full list of who can run it.</p> : (
          <>
            <h3 class="wf-h4">People and groups who can run it</h3>
            {!runners.length ? <p class="wf-note" data-testid="who-none">Nobody has been given "Can run it" yet.</p> : (
              <ul class="wf-list" data-testid="runners">{runners.map((g) => (
                <li key={g.kind + g.id}><span><Icon name={g.kind === "group" ? "layers" : "user"} size={14} /> {g.name || g.id} <span class="wf-note">({g.kind})</span></span>
                  <Button size="sm" variant="ghost" onClick={() => setRm({ kind: g.kind, id: g.id, name: g.name || g.id })} aria-label={`Take away ${g.name || g.id}'s permission to run`}>Remove</Button></li>))}</ul>
            )}
            {others.length > 0 && <><h3 class="wf-h4">Other access</h3><ul class="wf-list">{others.map((g) => <li key={g.kind + g.id}><span>{g.name || g.id} <span class="wf-note">({g.kind}): {LEVEL_TEXT[g.level] ?? g.level}</span></span></li>)}</ul></>}
            {everyone && <p class="wf-note">Everyone in the workspace: {LEVEL_TEXT[everyone.level] ?? everyone.level}. That never includes running it.</p>}
            <form class="wf-add-grant" data-testid="grant-form" onSubmit={(e) => { e.preventDefault(); if (who.trim()) { setAllowErr(null); setAllow(true); } }}>
              <Select label="Give it to" value={kind} options={[{ value: "user", label: "A person" }, { value: "group", label: "A group" }]} onChange={(e: Event) => setKind((e.target as HTMLSelectElement).value as "user" | "group")} data-testid="grant-kind" />
              <Input label={kind === "user" ? "Person's name" : "Group name"} value={who} onInput={(e: Event) => setWho((e.target as HTMLInputElement).value)} data-testid="grant-who" autocomplete="off" list={`wf-names-${kind}`} hint={dir && kind === "user" && !dir.listed ? "Type the exact sign-in name. Only administrators can browse the list of people." : 'This replaces any other access that person or group has to this workflow with "Can run it".'} />
              <datalist id={`wf-names-${kind}`}>{(kind === "user" ? dir?.people : dir?.groups)?.map((n) => <option key={n} value={n} />)}</datalist>
              <Button type="submit" disabled={!who.trim()} data-testid="grant-add">Allow to run</Button>
            </form>
          </>
        )}
      </section>
      <section aria-labelledby="wf-who-h2"><h2 id="wf-who-h2" class="wf-h3">Stored approval for background runs</h2>
        {creator ? <p class="wf-note">This workflow runs as its creator through the stored approval "{String(as.delegation ?? "")}". Only a signed-in person with edit access can approve it. It ends on a date and stops working when the workflow's steps, who it runs as, its triggers or its parameters change.</p>
          : <p class="wf-note" data-testid="deleg-na">A stored approval is only used when a workflow runs as its creator. This one runs as {as.kind === "service" ? "a service identity" : "the person who starts it"}, so there is nothing to approve. Change that under Settings.</p>}
        {dels === null ? <Skeleton lines={2} /> : !dels.length ? (creator ? <p class="wf-note" data-testid="deleg-none">Not approved yet. Without an approval a background run is refused.</p> : null) : (
          <ul class="wf-list" data-testid="delegations">{dels.map((d) => { const s = DELEGATION_STATUS[d.status] ?? { label: d.status, tone: "neutral" as const, text: "" }; return (
            <li key={d.id} data-testid="delegation" data-status={d.status}><span><Badge tone={s.tone} dot>{s.label}</Badge> Approved by {personName(d.creator, dir)}{d.approvedAt ? ", " + ago(d.approvedAt) : ""}{d.expiresAt ? `, ends ${new Date(d.expiresAt).toLocaleDateString()}` : ""}. {d.ceiling?.length ? <span data-testid="delegation-ceiling">Covers: {d.ceiling.join(", ")}. </span> : null} <span class="wf-note">{s.text}</span></span>
              {canWrite && d.status !== "revoked" && <Button size="sm" variant="ghost" onClick={() => setRevoke(d)} aria-label="Take back this approval">Take back</Button>}</li>); })}</ul>
        )}
        {creator && canWrite && (
          <form class="wf-add-grant" data-testid="approve-form" onSubmit={(e) => { e.preventDefault(); void openApprove(); }}>
            <Input label="Ends after (days, optional)" value={days} inputMode="numeric" onInput={(e: Event) => setDays((e.target as HTMLInputElement).value)} hint="Leave empty for the longest your security level allows." data-testid="approve-days" />
            <Button type="submit" disabled={dirty} data-testid="approve">Approve as me</Button>
            {dirty && <p class="wf-note" data-testid="approve-dirty">Save your changes first. An approval covers the saved version only.</p>}
          </form>
        )}
      </section>
      <Dialog open={allow} onClose={() => setAllow(false)} title={`Allow ${who.trim()} to run this workflow?`}
        description={`This gives the ${kind === "group" ? "group" : "person"} "${who.trim()}" the permission "Can run it" and replaces any other access they have to this workflow: someone who can edit it, for example, would no longer be able to open or edit it. They can start runs, and each run acts as whoever starts it.`}
        actions={<><Button variant="ghost" onClick={() => setAllow(false)}>Cancel</Button><Button loading={busy} data-testid="grant-confirm" onClick={() => { setAllowErr(null); void (async () => { setBusy(true); try { await api.grant(id, kind, who.trim()); setWho(""); setAllow(false); await reload(); } catch (e) { setAllowErr(said(e)); } finally { setBusy(false); } })(); }}>Allow to run</Button></>}>
        {allowErr && <p class="wf-err" role="alert" data-testid="allow-error">{allowErr.text}</p>}
      </Dialog>
      <Dialog open={approve} onClose={() => setApprove(false)} title="Lend your access to this workflow?"
        description="A stored approval lets this workflow run without you present, using your access at the time of each run, and no more than the access shown here. It ends on the date below and stops working when the workflow's steps, who it runs as, triggers or parameters change."
        actions={<><Button variant="ghost" onClick={() => setApprove(false)}>Cancel</Button><Button loading={busy} disabled={!pv} data-testid="approve-confirm" onClick={() => { const n = Number(days), d = pv?.d; if (!d?.bindingHash) return; setPvErr(null); void (async () => { setBusy(true); try { await api.approve(id, { version: d.version ?? version, bindingHash: d.bindingHash as string, children: d.children }, Number.isInteger(n) && n > 0 ? n : undefined); setApprove(false); await load(); } catch (e) { setPvErr(said(e)); } finally { setBusy(false); } })(); }}>Approve</Button></>}>
        {pvBusy && <Skeleton lines={3} />}
        {pvErr && <p class="wf-err" role="alert" data-testid="approve-error">{pvErr.text}</p>}
        {pv && (
          <dl class="wf-facts" data-testid="approve-preview">
            <div><dt>Your abilities it may use</dt><dd data-testid="approve-scopes">{lentScopes(pv.d.ceiling).join(", ") || "none beyond looking at things"}</dd></div>
            <div><dt>Data sources its steps use</dt><dd data-testid="approve-ds">{pv.lent.datasources.join(", ") || "none named"}</dd></div>
            <div><dt>Dashboards it refreshes</dt><dd data-testid="approve-dash">{pv.lent.dashboards.join(", ") || "none"}</dd></div>
            <div><dt>Other saved items</dt><dd data-testid="approve-res">{pv.lent.resources.join(", ") || "none"}</dd></div>
            <div><dt>Extension actions it calls</dt><dd data-testid="approve-act">{pv.lent.actions.join(", ") || "none"}</dd></div>
            <div><dt>Workflows it calls</dt><dd data-testid="approve-children">{pv.lent.children.join(", ") || "none"}</dd></div>
            <div><dt>Version approved</dt><dd data-testid="approve-version">{pv.d.version}</dd></div>
            <div><dt>Ends</dt><dd data-testid="approve-ends">{endsText(pv.d.expiresAt)}</dd></div>
          </dl>)}
      </Dialog>
      <Dialog open={!!rm} onClose={() => setRm(null)} title="Take away permission to run?" description={rm ? `${rm.name} will no longer be able to start this workflow. Runs already going are not stopped.` : ""}
        actions={<><Button variant="ghost" onClick={() => setRm(null)}>Keep it</Button><Button variant="danger" loading={busy} data-testid="grant-remove-confirm" onClick={() => { const r = rm; if (r) void act(async () => { await api.ungrant(id, r.kind, r.id); setRm(null); await reload(); }); }}>Take it away</Button></>} />
      <Dialog open={!!revoke} onClose={() => setRevoke(null)} title="Take back this approval?" description="Runs that use it are cancelled, and scheduled runs stop until someone approves it again."
        actions={<><Button variant="ghost" onClick={() => setRevoke(null)}>Keep it</Button><Button variant="danger" loading={busy} data-testid="revoke-confirm" onClick={() => { const r = revoke; if (r) void act(async () => { await api.revoke(id, r.id); setRevoke(null); await load(); }); }}>Take it back</Button></>} />
    </div>
  );
}
