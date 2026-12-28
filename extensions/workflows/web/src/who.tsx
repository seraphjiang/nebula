// "Who can run it": the Run permission, who holds it, and the stored approval (creator delegation). Granting and approving are signed-in-session
// actions; the server says so in its own words when a token is used, and the SDK host guard needs this extension's access:share permission.
import { useEffect, useState } from "preact/hooks";
import { Alert, Badge, Button, Dialog, Icon, Input, Select, Skeleton } from "@nebula/ui";
import { ago } from "../../../_shared/src/ago";
import { DELEGATION_STATUS, LEVEL_TEXT, can, said, whoCanRun, type Access, type Def, type Json, type Said } from "./model";
import type { Api, Delegation } from "./store";

export function Who({ api, id, def, access, onAccess, canWrite, version }: { api: Api; id: string; def: Def; access: Access | null; onAccess: (a: Access) => void; canWrite: boolean; version: number }) {
  const [dels, setDels] = useState<Delegation[] | null>(null);
  const [err, setErr] = useState<Said | null>(null);
  const [kind, setKind] = useState<"user" | "group">("user");
  const [who, setWho] = useState("");
  const [busy, setBusy] = useState(false);
  const [rm, setRm] = useState<{ kind: string; id: string; name: string } | null>(null);
  const [revoke, setRevoke] = useState<Delegation | null>(null);
  const [days, setDays] = useState("");
  const as = (((def.run as Json | undefined)?.as ?? {}) as Json), creator = as.kind === "creator";
  const load = async () => { try { setDels(await api.delegations(id)); } catch (e) { setDels([]); setErr(said(e)); } };
  useEffect(() => { void load(); }, [id, version]);
  const act = async (f: () => Promise<unknown>) => { setBusy(true); setErr(null); try { await f(); } catch (e) { setErr(said(e)); } finally { setBusy(false); } };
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
            <form class="wf-add-grant" data-testid="grant-form" onSubmit={(e) => { e.preventDefault(); if (who.trim()) void act(async () => { await api.grant(id, kind, who.trim()); setWho(""); await reload(); }); }}>
              <Select label="Give it to" value={kind} options={[{ value: "user", label: "A person" }, { value: "group", label: "A group" }]} onChange={(e: Event) => setKind((e.target as HTMLSelectElement).value as "user" | "group")} data-testid="grant-kind" />
              <Input label={kind === "user" ? "Person's name" : "Group name"} value={who} onInput={(e: Event) => setWho((e.target as HTMLInputElement).value)} data-testid="grant-who" autocomplete="off" hint={'This replaces any other access that person or group has to this workflow with "Can run it".'} />
              <Button type="submit" loading={busy} disabled={!who.trim()} data-testid="grant-add">Allow to run</Button>
            </form>
          </>
        )}
      </section>
      <section aria-labelledby="wf-who-h2"><h2 id="wf-who-h2" class="wf-h3">Stored approval for background runs</h2>
        {creator ? <p class="wf-note">This workflow runs as its creator through the stored approval "{String(as.delegation ?? "")}". Only a signed-in person with edit access can approve it. It ends on a date and stops working when the workflow's steps, who it runs as, its triggers or its parameters change.</p>
          : <p class="wf-note" data-testid="deleg-na">A stored approval is only used when a workflow runs as its creator. This one runs as {as.kind === "service" ? "a service identity" : "the person who starts it"}, so there is nothing to approve. Change that under Settings.</p>}
        {dels === null ? <Skeleton lines={2} /> : !dels.length ? (creator ? <p class="wf-note" data-testid="deleg-none">Not approved yet. Without an approval a background run is refused.</p> : null) : (
          <ul class="wf-list" data-testid="delegations">{dels.map((d) => { const s = DELEGATION_STATUS[d.status] ?? { label: d.status, tone: "neutral" as const, text: "" }; return (
            <li key={d.id} data-testid="delegation" data-status={d.status}><span><Badge tone={s.tone} dot>{s.label}</Badge> Approved by {d.creator}{d.approvedAt ? ", " + ago(d.approvedAt) : ""}{d.expiresAt ? `, ends ${new Date(d.expiresAt).toLocaleDateString()}` : ""}. <span class="wf-note">{s.text}</span></span>
              {canWrite && d.status !== "revoked" && <Button size="sm" variant="ghost" onClick={() => setRevoke(d)} aria-label="Take back this approval">Take back</Button>}</li>); })}</ul>
        )}
        {creator && canWrite && (
          <form class="wf-add-grant" data-testid="approve-form" onSubmit={(e) => { e.preventDefault(); const n = Number(days); void act(async () => { await api.approve(id, Number.isInteger(n) && n > 0 ? n : undefined); await load(); }); }}>
            <Input label="Ends after (days, optional)" value={days} inputMode="numeric" onInput={(e: Event) => setDays((e.target as HTMLInputElement).value)} hint="Leave empty for the longest your security level allows." data-testid="approve-days" />
            <Button type="submit" loading={busy} data-testid="approve">Approve as me</Button>
          </form>
        )}
      </section>
      <Dialog open={!!rm} onClose={() => setRm(null)} title="Take away permission to run?" description={rm ? `${rm.name} will no longer be able to start this workflow. Runs already going are not stopped.` : ""}
        actions={<><Button variant="ghost" onClick={() => setRm(null)}>Keep it</Button><Button variant="danger" loading={busy} data-testid="grant-remove-confirm" onClick={() => { const r = rm; if (r) void act(async () => { await api.ungrant(id, r.kind, r.id); setRm(null); await reload(); }); }}>Take it away</Button></>} />
      <Dialog open={!!revoke} onClose={() => setRevoke(null)} title="Take back this approval?" description="Runs that use it are cancelled, and scheduled runs stop until someone approves it again."
        actions={<><Button variant="ghost" onClick={() => setRevoke(null)}>Keep it</Button><Button variant="danger" loading={busy} data-testid="revoke-confirm" onClick={() => { const r = revoke; if (r) void act(async () => { await api.revoke(id, r.id); setRevoke(null); await load(); }); }}>Take it back</Button></>} />
    </div>
  );
}
