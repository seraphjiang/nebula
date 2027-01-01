// Publishers: the administrator's table (invite, verify, suspend, verify a namespace) and everybody's own account (join, keys, namespaces).
import { useEffect, useRef, useState } from "preact/hooks";
import { Badge, Button, Dialog, EmptyState, FormField, Input, Select, Skeleton } from "@nebula/ui";
import { ErrorState } from "@nebula/ui/data";
import { ago } from "../../../_shared/src/ago";
import { ReasonDialog } from "./common";
import { RevokeKeyDialog, RotateDialog } from "./keys";
import { checkClaim, checkPublicKey, checkSignup, keyStateWord, publisherStatus, said, stamp, type Publisher, type Said } from "./model";
import type { Api } from "./store";

// ---------- invite (shown once) ----------

export function InviteDialog(p: { api: Api; open: boolean; onClose: () => void }) {
  return p.open ? <InviteBody api={p.api} onClose={p.onClose} /> : null; // new state for every invite: a code is never carried into the next dialog
}
function InviteBody({ api, onClose }: { api: Api; onClose: () => void }) {
  const [boundUser, setBound] = useState("");
  const [note, setNote] = useState("");
  const [days, setDays] = useState("7");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [made, setMade] = useState<{ code: string; expiresAt: string; boundUser?: string } | null>(null);
  const [copied, setCopied] = useState(false);
  const go = async () => {
    setBusy(true); setErr("");
    try { setMade(await api.invite({ ...(boundUser.trim() ? { boundUser: boundUser.trim() } : {}), ...(note.trim() ? { note: note.trim() } : {}), validitySeconds: Number(days) * 86400 })); }
    catch (e) { setErr(said(e).text); } finally { setBusy(false); }
  };
  const copy = async () => { try { await navigator.clipboard.writeText(made!.code); setCopied(true); } catch { setErr("Could not copy. Select the code and copy it by hand."); } };
  if (made) return (
    <Dialog open onClose={onClose} title="Invite created" description="Give this code to the person. It is shown once and cannot be shown again."
      actions={<Button onClick={onClose} data-testid="invite-done">I have copied it</Button>}>
      <div class="ce-form">
        <p class="ce-note">Valid until {stamp(made.expiresAt)}{made.boundUser ? `. Only the user ${made.boundUser} can use it` : ""}. It works once.</p>
        <code class="ce-secret" data-testid="invite-code" tabIndex={0}>{made.code}</code>
        <div><Button size="sm" variant="outline" onClick={() => void copy()} data-testid="invite-copy">{copied ? "Copied" : "Copy code"}</Button></div>
        {err && <p class="ce-err" role="alert">{err}</p>}
      </div>
    </Dialog>
  );
  return (
    <Dialog open onClose={onClose} title="Invite a publisher" description="A publisher joins with a single-use code. Nothing publishes until you verify them."
      actions={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button loading={busy} onClick={() => void go()} data-testid="invite-create">Create invite</Button></>}>
      <div class="ce-form">
        <Input label="Only this user (optional)" hint="A user name of this instance. Leave empty to let anyone with the code join." value={boundUser} maxLength={128} onInput={(e: Event) => setBound((e.target as HTMLInputElement).value)} data-testid="invite-user" />
        <Input label="Note for yourself (optional)" value={note} maxLength={200} onInput={(e: Event) => setNote((e.target as HTMLInputElement).value)} data-testid="invite-note" />
        <Select label="Valid for" value={days} onChange={(e: Event) => setDays((e.target as HTMLSelectElement).value)} options={[{ value: "1", label: "1 day" }, { value: "7", label: "7 days" }, { value: "30", label: "30 days" }]} data-testid="invite-days" />
        {err && <p class="ce-err" role="alert" data-testid="invite-error">{err}</p>}
      </div>
    </Dialog>
  );
}

// ---------- administrator table ----------

type Ask = { kind: "status"; pub: Publisher; status: "verified" | "suspended" | "pending" } | { kind: "ns"; pub: Publisher; prefix: string } | { kind: "key"; pub: Publisher; keyId: string } | null;

export function PublisherTable({ api, onChanged }: { api: Api; onChanged: () => void }) {
  const [list, setList] = useState<Publisher[] | null>(null);
  const [err, setErr] = useState<Said | null>(null);
  const [loading, setLoading] = useState(false);
  const [invite, setInvite] = useState(false);
  const [ask, setAsk] = useState<Ask>(null);
  const load = async () => {
    setLoading(true); setErr(null);
    try { setList(await api.publishers()); } catch (e) { setErr(said(e)); } finally { setLoading(false); }
  };
  useEffect(() => { void load(); }, []);
  const done = async () => { setAsk(null); await load(); onChanged(); };
  return (
    <section class="ce-pane" aria-labelledby="ce-pubs" data-testid="publisher-table-pane">
      <div class="ce-head"><h2 class="ce-h3" id="ce-pubs">Publishers</h2><Button size="sm" onClick={() => setInvite(true)} data-testid="invite-open">Invite a publisher</Button></div>
      {err ? <ErrorState title="Could not load publishers" message={err.text} retryAfter={err.retryAfter} onRetry={() => void load()} retrying={loading} testId="load-error" />
        : !list ? <Skeleton lines={3} />
        : !list.length ? <div data-testid="no-publishers"><EmptyState icon="puzzle" title="No publishers yet" description="Invite someone. They join with the code, you verify them, then they can claim a namespace and submit." /></div>
        : (
          <div class="ce-scroll ce-cards" tabIndex={0} role="region" aria-label="Publishers">
            <table class="ce-table" data-testid="publisher-table"><caption class="nb-sr">Publishers, their standing, keys and namespaces</caption>
              <thead><tr><th scope="col">Publisher</th><th scope="col">Status</th><th scope="col">Keys</th><th scope="col">Namespaces</th><th scope="col">Actions</th></tr></thead>
              <tbody>{list.map((p) => { const st = publisherStatus(p.status); return (
                <tr key={p.id} data-testid="publisher-row" data-id={p.id}>
                  <th scope="row" class="ce-name"><span>{p.displayName}</span><span class="ce-id">{p.id}{p.contact ? ` · ${p.contact}` : ""}</span><span class="ce-meta">Joined {ago(p.createdAt)}</span></th>
                  <td data-label="Status"><Badge tone={st.tone} dot>{st.label}</Badge>{p.statusReason ? <div class="ce-meta" data-testid={`reason-${p.id}`}>{p.statusReason}</div> : null}</td>
                  <td data-label="Keys"><ul class="ce-plain">{p.keys.map((k) => { const ks = keyStateWord(k.state); return (
                    <li key={k.keyId} data-testid="admin-key" data-state={k.state}><code class="ce-code">{k.keyId}</code> <Badge tone={ks.tone}>{ks.label}</Badge>
                      {k.state !== "revoked" && <> <Button size="sm" variant="outline" onClick={() => setAsk({ kind: "key", pub: p, keyId: k.keyId })} aria-label={`Revoke key ${k.keyId} of ${p.displayName}`} data-testid={`admin-revoke-${k.keyId}`}>Revoke key</Button></>}</li>); })}{p.keys.length === 0 ? <li class="ce-meta">No keys</li> : null}</ul></td>
                  <td data-label="Namespaces">{p.namespaces.length ? <ul class="ce-plain">{p.namespaces.map((n) => (
                    <li key={n.prefix} data-testid="ns-row" data-prefix={n.prefix}><code class="ce-code">{n.prefix}</code> <Badge tone={n.state === "verified" ? "success" : "warning"}>{n.state === "verified" ? "verified" : "pending"}</Badge>{n.domain ? <span class="ce-meta"> {n.domain}</span> : null}
                      {n.state === "pending" && <> <Button size="sm" variant="outline" onClick={() => setAsk({ kind: "ns", pub: p, prefix: n.prefix })} aria-label={`Verify namespace ${n.prefix} of ${p.displayName}`} data-testid={`verify-ns-${n.prefix}`}>Verify</Button></>}</li>))}</ul> : <span class="ce-meta">None claimed</span>}</td>
                  <td data-label="" class="ce-acts">
                    {p.status !== "verified" && <Button size="sm" onClick={() => setAsk({ kind: "status", pub: p, status: "verified" })} aria-label={`Verify ${p.displayName}`} data-testid={`verify-${p.id}`}>Verify</Button>}
                    {p.status !== "suspended" && <Button size="sm" variant="outline" onClick={() => setAsk({ kind: "status", pub: p, status: "suspended" })} aria-label={`Suspend ${p.displayName}`} data-testid={`suspend-${p.id}`}>Suspend</Button>}
                    {p.status === "suspended" && <Button size="sm" variant="outline" onClick={() => setAsk({ kind: "status", pub: p, status: "pending" })} aria-label={`Reset ${p.displayName} to waiting`} data-testid={`reset-${p.id}`}>Reset</Button>}
                  </td>
                </tr>); })}</tbody>
            </table>
          </div>
        )}
      <InviteDialog api={api} open={invite} onClose={() => setInvite(false)} />
      <ReasonDialog open={ask?.kind === "status"} testId="status" confirm={ask?.kind === "status" ? (ask.status === "verified" ? "Verify publisher" : ask.status === "suspended" ? "Suspend publisher" : "Reset to waiting") : "Confirm"}
        danger={ask?.kind === "status" && ask.status === "suspended"}
        title={ask?.kind === "status" ? `${ask.status === "verified" ? "Verify" : ask.status === "suspended" ? "Suspend" : "Reset"} ${ask.pub.displayName}?` : ""}
        description={ask?.kind === "status" ? (ask.status === "verified" ? "A verified publisher can submit versions in namespaces you verify. The reason is audited." : ask.status === "suspended" ? "Nothing new can be submitted. Published versions stay; revoke them separately if needed. The reason is audited." : "Back to waiting for verification. The reason is audited.") : ""}
        onClose={() => setAsk(null)} onConfirm={async (r) => { if (ask?.kind === "status") { await api.setStatus(ask.pub.id, ask.status, r); await done(); } }} />
      {ask?.kind === "key" && <RevokeKeyDialog api={api} keyId={ask.keyId} whose={ask.pub.id} onClose={() => setAsk(null)} onDone={() => void done()} />}
      <ReasonDialog open={ask?.kind === "ns"} testId="ns" label="How you checked" what="a note on how you checked" confirm="Verify namespace"
        title={ask?.kind === "ns" ? `Verify ${ask.prefix}?` : ""} description="Say how the claim was checked, for example the DNS record you saw. It is audited."
        onClose={() => setAsk(null)} onConfirm={async (r) => { if (ask?.kind === "ns") { await api.verifyNamespace(ask.prefix, r); await done(); } }} />
    </section>
  );
}

// ---------- own account ----------

function JoinForm({ api, onJoined }: { api: Api; onJoined: (p: Publisher) => void }) {
  const [f, setF] = useState({ invite: "", id: "", displayName: "", contact: "", publicKey: "" });
  const [err, setErr] = useState<{ field: string; text: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const form = useRef<HTMLElement>(null);
  const focus = (field: string) => (form.current?.querySelector("#ce-join-" + field) as HTMLElement | null)?.focus();
  const set = (k: keyof typeof f) => (e: Event) => setF({ ...f, [k]: (e.target as HTMLInputElement).value });
  const go = async () => {
    const bad = checkSignup(f);
    if (bad) { setErr(bad); focus(bad.field); return; }
    setBusy(true); setErr(null);
    try { onJoined(await api.signup({ ...f, invite: f.invite.trim(), displayName: f.displayName.trim(), contact: f.contact.trim() })); }
    catch (e) { setErr({ field: "", text: said(e).text }); } finally { setBusy(false); }
  };
  const at = (field: string) => (err?.field === field ? err.text : undefined);
  return (
    <section class="ce-pane" aria-labelledby="ce-join" data-testid="join" ref={form}>
      <h2 class="ce-h3" id="ce-join">Join as a publisher</h2>
      <p class="ce-note">You need an invite code from an administrator and a signing key. Make the key on your own machine with <code class="ce-code">nebula ext keygen --out mykey</code>; paste only the <code class="ce-code">.pub</code> file here. The secret key stays with you.</p>
      <div class="ce-form ce-grid">
        <Input label="Invite code" value={f.invite} error={at("invite")} onInput={set("invite")} id="ce-join-invite" autoComplete="off" data-testid="join-invite" />
        <Input label="Publisher id" hint="Lower case letters and digits. It starts every extension id you publish." value={f.id} error={at("id")} onInput={set("id")} id="ce-join-id" autoComplete="off" data-testid="join-id" />
        <Input label="Display name" value={f.displayName} maxLength={80} error={at("name")} onInput={set("displayName")} id="ce-join-name" data-testid="join-name" />
        <Input label="Contact address" hint="Private. Only administrators see it." value={f.contact} maxLength={200} error={at("contact")} onInput={set("contact")} id="ce-join-contact" data-testid="join-contact" />
      </div>
      <FormField label="Public key" htmlFor="ce-join-key" error={at("key")} hint="The text of the .pub file.">
        <textarea id="ce-join-key" class="nb-input ce-area ce-mono" value={f.publicKey} maxLength={512} onInput={set("publicKey")} data-testid="join-key" />
      </FormField>
      {err && !err.field && <p class="ce-err" role="alert" data-testid="join-error">{err.text}</p>}
      <div><Button loading={busy} onClick={() => void go()} data-testid="join-go">Join</Button></div>
    </section>
  );
}

function KeysAndNamespaces({ api, me, onChange }: { api: Api; me: Publisher; onChange: (p: Publisher) => void }) {
  const [newKey, setNewKey] = useState("");
  const [keyErr, setKeyErr] = useState("");
  const [prefix, setPrefix] = useState(me.id + ".");
  const [domain, setDomain] = useState("");
  const [nsErr, setNsErr] = useState("");
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState("");
  const [dlg, setDlg] = useState<{ kind: "rotate" | "revoke"; keyId: string } | null>(null);
  const [saidDone, setSaidDone] = useState("");
  const active = me.keys.filter((k) => k.state === "active");
  const run = async (what: string, fn: () => Promise<Publisher>, fail: (t: string) => void) => {
    setBusy(what); fail("");
    try { onChange(await fn()); } catch (e) { fail(said(e).text); } finally { setBusy(""); }
  };
  return (
    <div class="ce-two">
      <section class="ce-sub" aria-labelledby="ce-keys">
        <h3 class="ce-h4" id="ce-keys">Signing keys</h3>
        <ul class="ce-plain" data-testid="my-keys">{me.keys.map((k) => (
          <li key={k.keyId} data-testid="my-key" data-state={k.state}><code class="ce-code">{k.keyId}</code> <Badge tone={keyStateWord(k.state).tone}>{keyStateWord(k.state).label}</Badge> <span class="ce-meta">added {ago(k.createdAt)}</span>
            {k.state === "active" && <> <Button size="sm" variant="outline" onClick={() => setDlg({ kind: "rotate", keyId: k.keyId })} aria-label={`Hand over key ${k.keyId} to a new key`} data-testid={`rotate-${k.keyId}`}>Hand over</Button></>}
            {k.state !== "revoked" && <> <Button size="sm" variant="outline" onClick={() => setDlg({ kind: "revoke", keyId: k.keyId })} aria-label={`Revoke key ${k.keyId}`} data-testid={`revoke-key-${k.keyId}`}>Revoke</Button></>}
            {k.state === "active" && <> <Button size="sm" variant="outline" disabled={active.length < 2} loading={busy === "r" + k.keyId} onClick={() => void run("r" + k.keyId, () => api.retireKey(k.keyId), setKeyErr)} aria-label={`Retire key ${k.keyId}`} title={active.length < 2 ? "Your last active key cannot be retired" : undefined} data-testid={`retire-${k.keyId}`}>Retire</Button></>}</li>))}</ul>
        <p class="ce-note">Retire a key you no longer use: it still vouches for what it signed and signs nothing new. Hand over moves your extensions to a new key in good order. Revoke is for a lost or stolen key: it blocks every version signed with it.</p>
        {saidDone && <p class="ce-note" role="status" data-testid="key-done">{saidDone}</p>}
        {dlg?.kind === "rotate" && <RotateDialog api={api} me={me} keyId={dlg.keyId} onClose={() => setDlg(null)} onDone={(x) => { setDlg(null); onChange(x); setSaidDone(`Handed over from ${dlg.keyId}. The old key is retired and keeps vouching for what it signed; the statements go into the next signed index.`); }} />}
        {dlg?.kind === "revoke" && <RevokeKeyDialog api={api} keyId={dlg.keyId} onClose={() => setDlg(null)} onDone={(x) => { setDlg(null); onChange(x); setSaidDone(`Key ${dlg.keyId} is revoked. Every version it signed is revoked in the next signed index.`); }} />}
        <FormField label="Add another key" htmlFor="ce-newkey" error={keyErr || undefined}>
          <textarea id="ce-newkey" class="nb-input ce-area ce-mono" value={newKey} maxLength={512} onInput={(e: Event) => setNewKey((e.target as HTMLTextAreaElement).value)} data-testid="add-key-text" />
        </FormField>
        <div><Button size="sm" variant="outline" loading={busy === "k"} onClick={() => { const bad = checkPublicKey(newKey); if (bad) { setKeyErr(bad); return; } void run("k", () => api.addKey(newKey.trim()), setKeyErr).then(() => setNewKey("")); }} data-testid="add-key">Add key</Button></div>
      </section>
      <section class="ce-sub" aria-labelledby="ce-ns">
        <h3 class="ce-h4" id="ce-ns">Namespaces</h3>
        {me.namespaces.length === 0 ? <p class="ce-note" data-testid="no-ns">None claimed. You can submit only inside a verified namespace.</p> : (
          <ul class="ce-plain" data-testid="my-ns">{me.namespaces.map((n) => (
            <li key={n.prefix} data-testid="my-ns-row" data-prefix={n.prefix}><code class="ce-code">{n.prefix}</code> <Badge tone={n.state === "verified" ? "success" : "warning"}>{n.state === "verified" ? "verified" : "waiting for verification"}</Badge>
              {n.state === "pending" && n.challenge && <div class="ce-note">Publish <code class="ce-code" data-testid="challenge">{n.challenge}</code> as a DNS TXT record at <code class="ce-code">_nebula-center.{n.domain}</code> or in <code class="ce-code">https://{n.domain}/.well-known/nebula-center.txt</code>, then check it. An administrator can also verify it by hand.</div>}
              {n.state === "pending" && n.domain && <div><Button size="sm" variant="outline" loading={busy === "c" + n.prefix} onClick={() => void run("c" + n.prefix, () => api.checkClaim(n.prefix), setNsErr)} aria-label={`Check the proof for ${n.prefix}`} data-testid={`check-${n.prefix}`}>Check proof</Button></div>}</li>))}</ul>)}
        <Input label="Claim a namespace" hint={`Starts with your publisher id and ends in a dot, for example ${me.id}.`} value={prefix} onInput={(e: Event) => setPrefix((e.target as HTMLInputElement).value)} data-testid="claim-prefix" />
        <Input label="Domain for the proof (optional)" hint="A domain you control, to prove the claim without an administrator." value={domain} onInput={(e: Event) => setDomain((e.target as HTMLInputElement).value)} data-testid="claim-domain" />
        {nsErr && <p class="ce-err" role="alert" data-testid="ns-error">{nsErr}</p>}
        {note && <p class="ce-note" role="status">{note}</p>}
        <div><Button size="sm" variant="outline" loading={busy === "n"} onClick={() => { const bad = checkClaim(prefix.trim(), me.id); if (bad) { setNsErr(bad); return; } void run("n", () => api.claim(prefix.trim(), domain.trim() || undefined), setNsErr).then(() => setNote("Claim sent. It waits for verification.")); }} data-testid="claim-go">Claim namespace</Button></div>
      </section>
    </div>
  );
}

export function MyAccount({ api, me, loaded, onChange, standalone }: { api: Api; me: Publisher | null; loaded: boolean; onChange: (p: Publisher) => void; standalone: boolean }) {
  if (!loaded) return <Skeleton lines={3} />;
  if (!me) return <JoinForm api={api} onJoined={onChange} />;
  const st = publisherStatus(me.status);
  return (
    <section class="ce-pane" aria-labelledby="ce-me" data-testid="my-account">
      <h2 class="ce-h3" id="ce-me">{standalone ? "Your publisher account" : "Your own publisher account"}</h2>
      <dl class="ce-facts">
        <div><dt>Publisher</dt><dd>{me.displayName} <span class="ce-id">{me.id}</span></dd></div>
        <div><dt>Status</dt><dd><Badge tone={st.tone} dot>{st.label}</Badge> <span data-testid="my-status-text">{me.statusReason ? me.statusReason : st.text}</span></dd></div>
        <div><dt>Joined</dt><dd>{stamp(me.createdAt)}</dd></div>
      </dl>
      <KeysAndNamespaces api={api} me={me} onChange={onChange} />
    </section>
  );
}
