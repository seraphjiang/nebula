// Service identities (X35.3e): accounts for unattended work. The list, a three step form to make one, the detail with its stop buttons, the
// credential dialog (only when the server allows credentials; the secret is shown once and kept nowhere) and a lookup of what a workflow or job
// is bound to. Binding itself is done from the workflow or job page. Every refusal of the server is shown beside the control it came from.
import { useEffect, useRef, useState } from "preact/hooks";
import { Alert, Badge, Button, Dialog, EmptyState, Icon, Input, Select } from "@nebula/ui";
import { missing, svcDate, svcDefaultScopes, svcNameProblem, svcScopeChoices, svcScopeText, svcStateText, SVC_PURPOSES, type Actor, type Directory, type Plain, type SvcBinding, type SvcIdentity } from "./model";
import { FieldError } from "./common";
import type { Store } from "./store";
import { IdentityUsePanel } from "./identity-use";

export function Identities({ x, actor, dir, identities, busy, selected, onSelect, svc }: { x: Store; actor?: Actor; dir: Directory; identities: SvcIdentity[]; busy: boolean; svc?: { createBlocked: string; credentials: boolean }; selected: string; onSelect: (id: string) => void }) {
  const [making, setMaking] = useState(false);
  useEffect(() => { void x.probeIdentities?.(); }, [x, identities.length]);
  const blocked = svc?.createBlocked ?? "";
  const one = identities.find((i) => i.id === selected);
  const dsName = (id: string) => (id === "*" ? "Every data source" : dir.datasources.find((d) => d.id === id)?.name ?? id);
  return (
    <section class="ac-identities" aria-label="Service identities" data-testid="identities">
      <div class="ac-bar ac-bar-end">
        <p class="ac-lead">A service identity is an account for unattended work, such as a nightly report. It cannot sign in, it owns nothing, and it can only do what you list here. It is lent to a workflow or job from that workflow or job.</p>
        <Button data-testid="new-identity" disabled={!!blocked} aria-describedby={blocked ? "ac-new-blocked" : undefined} onClick={() => setMaking(true)}><Icon name="plus" size={15} />New service identity</Button>
      </div>
      {blocked && <Alert tone="warning"><span id="ac-new-blocked" data-testid="new-identity-blocked">{blocked}</span></Alert>}
      <div class="ac-split">
        <div>
          {identities.length === 0 ? (
            <EmptyState icon="shield" title="No service identities yet" description="Make one when a report, alert or workflow has to run without a person. Most workspaces need only a few." />
          ) : (
            <div class="ac-scroll" tabIndex={0} role="region" aria-label="Service identities, scroll sideways for more">
              <table class="nb-table ac-table" data-testid="identity-table">
                <caption class="nb-sr">Service identities</caption>
                <thead><tr><th scope="col">Name</th><th scope="col">State</th><th scope="col">Can</th><th scope="col">Ends</th></tr></thead>
                <tbody>{identities.map((i) => { const st = svcStateText(i); return (
                  <tr key={i.id} data-testid={`identity-${i.name}`}>
                    <th scope="row" class="ac-who"><button type="button" class="ac-who-btn" aria-pressed={i.id === selected} data-testid={`open-identity-${i.name}`} onClick={() => onSelect(i.id)}><span class="ac-who-name">{i.name}</span></button></th>
                    <td><Badge tone={st.tone}>{st.text}</Badge></td>
                    <td>{i.scopes.length ? i.scopes.map(svcScopeText).join("; ") : <span class="ac-note">Nothing</span>}</td>
                    <td class="ac-date">{svcDate(i.expiresAt)}</td>
                  </tr>); })}</tbody>
              </table>
            </div>
          )}
        </div>
        {one && <IdentityPanel key={one.id} x={x} actor={actor} credentials={svc?.credentials ?? true} identity={one} dir={dir} dsName={dsName} busy={busy} onClose={() => onSelect("")} />}
      </div>
      <NewIdentity open={making} x={x} dir={dir} onClose={() => setMaking(false)} onMade={() => setMaking(false)} />
    </section>
  );
}

function NewIdentity({ open, x, dir, onClose, onMade }: { open: boolean; x: Store; dir: Directory; onClose: () => void; onMade: () => void }) {
  const [step, setStep] = useState(1);
  const [name, setName] = useState(""); const [purpose, setPurpose] = useState(""); const [kind, setKind] = useState("report");
  const [scopes, setScopes] = useState<string[]>(["read"]); const [ds, setDs] = useState<string[]>([]);
  const [err, setErr] = useState<Plain | null>(null); const [busy, setBusy] = useState(false);
  useEffect(() => { if (!open) { setStep(1); setName(""); setPurpose(""); setKind("report"); setScopes(["read"]); setDs([]); setErr(null); } }, [open]);
  useEffect(() => { if (open && dir.datasources.length === 1) setDs([dir.datasources[0].id]); }, [open]); // X25.p17-13: the only data source is ticked, the person can untick it
  const bad = name ? svcNameProblem(name) : "";
  const choices = svcScopeChoices(kind);
  const toggle = (list: string[], v: string) => (list.includes(v) ? list.filter((s) => s !== v) : [...list, v]);
  const ok1 = !!name && !bad && purpose.trim().length >= 3;
  const submit = async () => {
    setBusy(true); setErr(null);
    try { await x.createIdentity({ name, purpose: purpose.trim(), purposeKind: kind, scopes: scopes.filter((s) => choices.includes(s)), datasources: ds }); onMade(); } catch (e) { setErr(e as Plain); } finally { setBusy(false); }
  };
  return (
    <Dialog open={open} onClose={onClose} title="New service identity" description={`Step ${step} of 3`}>
      <div class="ac-form" data-testid="identity-form" data-step={step}>
        {step === 1 && (
          <>
            <Input label="Name" value={name} required maxLength={40} data-testid="identity-name" error={bad || undefined} hint="Required. For example nightly-report. It cannot be changed later." onInput={(e: Event) => setName((e.target as HTMLInputElement).value)} />
            <Select label="What is it for" value={kind} data-testid="identity-kind" onChange={(e: Event) => { const k = (e.target as HTMLSelectElement).value; setKind(k); setScopes((s) => [...new Set([...s, ...svcDefaultScopes(k)])].filter((v) => svcScopeChoices(k).includes(v))); }} options={SVC_PURPOSES.map((p) => ({ value: p.id, label: p.label }))} />
            <Input label="Why does it exist" value={purpose} required maxLength={500} data-testid="identity-purpose" hint="Required, at least 3 characters. Shown to whoever reviews it later." onInput={(e: Event) => setPurpose((e.target as HTMLInputElement).value)} />
          </>
        )}
        {step === 2 && (
          <>
            <fieldset class="ac-fieldset"><legend>What it may do</legend>
              {choices.map((s) => <label key={s} class="ac-check-row"><input type="checkbox" checked={scopes.includes(s)} data-testid={`identity-scope-${s}`} onChange={() => setScopes((l) => toggle(l, s))} /> <span>{svcScopeText(s)}</span></label>)}
            </fieldset>
            <FieldError err={err && err.field === "scopes" ? { at: "scopes", p: err } : null} at="scopes" />
            <fieldset class="ac-fieldset"><legend>Which data sources it may use</legend>
              {dir.datasources.length === 0 ? <p class="ac-note" data-testid="identity-no-sources">There are no data sources yet, so it will have none. {kind === "alert" ? "An identity for alerts needs one: " : ""}<a class="nb-link" href="/settings/datasources" target="_blank" rel="noopener" data-testid="identity-add-ds">connect a data source (opens in a new tab, this form stays open)</a>, then <Button size="sm" variant="ghost" data-testid="identity-ds-again" onClick={() => void x.load()}>look again</Button>.</p> : dir.datasources.map((d) => <label key={d.id} class="ac-check-row"><input type="checkbox" checked={ds.includes(d.id)} data-testid={`identity-ds-${d.name}`} onChange={() => setDs((l) => toggle(l, d.id))} /> <span>{d.name}</span></label>)}
              {ds.length === 0 && <p class="ac-note ac-warn" data-testid="identity-no-ds">{kind === "alert" ? "None chosen: an identity for alerts that may not read a data source can never check a rule. Choose the data sources its rules read." : "None chosen: it will not be able to read any data source."}</p>}
              {kind === "alert" && !scopes.includes("query") && <p class="ac-note ac-warn" data-testid="identity-no-query">Without \"Run queries\" its rules can never be checked. Tick it above.</p>}
            </fieldset>
            <FieldError err={err && err.field === "datasources" ? { at: "datasources", p: err } : null} at="datasources" />
          </>
        )}
        {step === 3 && (
          <>
            <dl class="ac-dl" data-testid="identity-review">
              <dt>Name</dt><dd>{name}</dd><dt>For</dt><dd>{SVC_PURPOSES.find((p) => p.id === kind)?.label}</dd><dt>May</dt><dd>{scopes.length ? scopes.map(svcScopeText).join("; ") : "Nothing"}</dd>
              <dt>Data sources</dt><dd>{ds.length ? ds.map((id) => dir.datasources.find((d) => d.id === id)?.name ?? id).join(", ") : "None"}</dd>
            </dl>
            <Alert tone="info">It starts without a credential and ends on a date set by the security level. You can only give what you hold yourself.</Alert>
          </>
        )}
        {err && err.field !== "scopes" && err.field !== "datasources" && <p class="ac-err" role="alert" data-testid="err-identity" data-code={err.code}><Icon name="alert-circle" size={14} /><span>{err.text}</span></p>}
        {step === 1 && !ok1 && <p class="ac-note" id="ac-next-why" data-testid="identity-next-why">{!name ? "Give it a name" : bad ? "Fix the name" : "Say why it exists, in at least 3 characters"} to continue.</p>}
        {step === 3 && ds.length === 0 && <p class="ac-note ac-warn" role="note" data-testid="identity-review-no-ds">No data source is chosen, so it will not be able to read any data source. Go back to add one if it needs data.</p>}
        <div class="nb-dialog-actions">
          <Button variant="ghost" onClick={step === 1 ? onClose : () => { setErr(null); setStep(step - 1); }}>{step === 1 ? "Cancel" : "Back"}</Button>
          {step < 3 ? <Button data-testid="identity-next" disabled={step === 1 && !ok1} aria-describedby={step === 1 && !ok1 ? "ac-next-why" : undefined} onClick={() => setStep(step + 1)}>Next</Button>
            : <Button loading={busy} data-testid="identity-create" onClick={() => void submit()}>Create service identity</Button>}
        </div>
      </div>
    </Dialog>
  );
}

function IdentityPanel({ x, actor, dir, identity, dsName, busy, onClose, credentials }: { credentials: boolean; dir: Directory; x: Store; actor?: Actor; identity: SvcIdentity; dsName: (id: string) => string; busy: boolean; onClose: () => void }) {
  const head = useRef<HTMLHeadingElement>(null);
  const [err, setErr] = useState<{ at: string; p: Plain } | null>(null);
  const [done, setDone] = useState(""); const [confirm, setConfirm] = useState<"" | "revoke" | "disable">("");
  const [secret, setSecret] = useState<{ token: string; expiresAt: string } | null>(null);
  const [kind, setKind] = useState<"workflow" | "job">("workflow"); const [subject, setSubject] = useState(""); const [bound, setBound] = useState<SvcBinding | null | undefined>(undefined);
  const [choices, setChoices] = useState<{ id: string; name: string }[]>([]);
  useEffect(() => { let live = true; void x.bindableSubjects?.(kind).then((c) => { if (live) setChoices(c); }); return () => { live = false; }; }, [x, kind]);
  useEffect(() => { head.current?.focus(); head.current?.scrollIntoView?.({ block: "nearest" }); }, []);
  const [warnClose, setWarnClose] = useState(false); const [copied, setCopied] = useState(false);
  useEffect(() => () => setSecret(null), []); // leaving the panel forgets the secret
  const st = svcStateText(identity);
  const run = async (at: string, f: () => Promise<void>, ok: string) => { setErr(null); setDone(""); try { await f(); setDone(ok); } catch (e) { setErr({ at, p: e as Plain }); } };
  const live = identity.state === "active";
  // R87-01: stopping an identity that is not yours needs its scopes and data sources (run and approve:auto are never implied by admin and are left out)
  const lack = actor && identity.owner !== actor.me ? missing(actor, identity.scopes.filter((s) => s !== "run" && s !== "approve:auto"), identity.datasources, dir) : [];
  const cannotStop = lack.length > 0;
  return (
    <aside class="ac-panel" aria-labelledby="ac-identity-h" data-testid="identity-panel">
      <div class="ac-panel-head">
        <h2 id="ac-identity-h" class="ac-panel-title" tabIndex={-1} ref={head}>{identity.name}</h2>
        <Button variant="ghost" size="sm" onClick={onClose} aria-label={`Close the panel for ${identity.name}`} data-testid="identity-close"><Icon name="x" size={14} />Close</Button>
      </div>
      <p class="ac-sub"><Badge tone={st.tone}>{st.text}</Badge> {identity.purpose}</p>
      <h3 class="ac-h3">What it can do</h3>
      <p class="ac-note" data-testid="identity-scopes">{identity.scopes.length ? identity.scopes.map(svcScopeText).join("; ") : "Nothing"}</p>
      <h3 class="ac-h3">Data sources</h3>
      <p class="ac-note" data-testid="identity-datasources">{identity.datasources.length ? identity.datasources.map(dsName).join(", ") : "None"}</p>
      <p class="ac-note">Ends {identity.expiresAt ? svcDate(identity.expiresAt) : "never"}. {identity.credentialMode === "none" ? "No credential has been issued (jobs and workflows do not need one)." : `Credential: version ${identity.credentialVersion}.`}</p>

      <IdentityUsePanel x={x} id={identity.id} name={identity.name} owner={dir.people.find((p) => p.id === identity.owner)?.username ?? ""} />

      <h3 class="ac-h3">Where it is used</h3>
      <div class="ac-add">
        <Select label="Kind" value={kind} data-testid="binding-kind" onChange={(e: Event) => { setKind((e.target as HTMLSelectElement).value as "workflow" | "job"); setSubject(""); setBound(undefined); }} options={[{ value: "workflow", label: "Workflow" }, { value: "job", label: "Scheduled job" }]} />
        {choices.length > 0
          ? <Select label={kind === "workflow" ? "Workflow" : "Scheduled job"} value={subject} data-testid="binding-subject" onChange={(e: Event) => { setSubject((e.target as HTMLSelectElement).value); setBound(undefined); }} options={[{ value: "", label: "Choose one" }, ...choices.map((c) => ({ value: c.id, label: c.name }))]} />
          : <Input label="Id" value={subject} data-testid="binding-subject" onInput={(e: Event) => { setSubject((e.target as HTMLInputElement).value); setBound(undefined); }} />}
        <Button size="sm" variant="outline" disabled={!subject.trim() || busy} data-testid="binding-look" onClick={() => void run("binding", async () => { setBound(await x.identityBinding(kind, subject.trim())); }, "")}>Look up</Button>
      </div>
      <FieldError err={err} at="binding" />
      {bound === null && <p class="ac-note" data-testid="binding-none">Nothing of that name is bound to an identity.</p>}
      {bound && <p class="ac-note" data-testid="binding-found">{bound.identity === identity.id ? "Bound to this identity" : "Bound to another identity"}: {bound.state === "active" ? "active" : `waiting for review (${bound.reason ?? bound.state})`}, can {bound.scopes.join(", ") || "nothing"}.</p>}

      <h3 class="ac-h3">Stop it</h3>
      {cannotStop && <p class="ac-note" id="ac-stop-why" data-testid="identity-stop-why">You cannot stop this identity because it holds more than you do ({lack[0]}). Ask its owner or an administrator who holds the same.</p>}
      {identity.state === "revoked" ? <p class="ac-note">Revoked for good.</p> : (
        <div class="ac-add">
          {live && <Button size="sm" variant="outline" disabled={busy || cannotStop} aria-describedby={cannotStop ? "ac-stop-why" : undefined} data-testid="identity-disable" onClick={() => setConfirm("disable")}>Disable</Button>}
          {identity.state === "disabled" && <Button size="sm" variant="outline" disabled={busy} data-testid="identity-enable" onClick={() => void run("state", () => x.stopIdentity(identity.id, "enable"), "Enabled.")}>Enable</Button>}
          <Button size="sm" variant="outline" disabled={busy || cannotStop} aria-describedby={cannotStop ? "ac-stop-why" : undefined} data-testid="identity-revoke" onClick={() => setConfirm("revoke")}>Revoke for good</Button>
        </div>
      )}
      <FieldError err={err} at="state" />
      {identity.credentialMode !== "none" || live ? (
        <>
          <h3 class="ac-h3">Credential</h3>
          <p class="ac-note">Only for a caller outside Nebula (for example CI). Off unless an operator allows it. Jobs and workflows never need one.</p>
          <Button size="sm" variant="outline" disabled={busy || !live || !credentials || cannotStop} aria-describedby={!credentials ? "ac-cred-off" : cannotStop ? "ac-stop-why" : undefined} data-testid="identity-issue" onClick={() => void run("credential", async () => { setSecret(await x.issueCredential(identity.id)); }, "")}>{identity.credentialMode === "none" ? "Issue a credential" : "Rotate the credential"}</Button>
          {!credentials && <p class="ac-note" id="ac-cred-off" data-testid="credentials-off">Credentials are switched off on this server, so none can be issued. An operator can turn them on.</p>}
          <FieldError err={err} at="credential" />
        </>
      ) : null}
      {done && <p class="ac-ok" role="status" data-testid="identity-done">{done}</p>}
      <Dialog open={confirm !== ""} onClose={() => setConfirm("")} title={confirm === "revoke" ? `Revoke ${identity.name}?` : `Disable ${identity.name}?`}
        description={confirm === "revoke" ? "This is final. Every credential ends and every workflow or job bound to it stops at its next run." : "Everything that uses it stops at its next run. You can enable it again."}>
        <div class="nb-dialog-actions"><Button variant="ghost" onClick={() => setConfirm("")}>Cancel</Button>
          <Button data-testid="identity-confirm" loading={busy} onClick={() => { const c = confirm as "revoke" | "disable"; setConfirm(""); void run("state", () => x.stopIdentity(identity.id, c), c === "revoke" ? "Revoked." : "Disabled."); }}>{confirm === "revoke" ? "Revoke for good" : "Disable"}</Button></div>
      </Dialog>
      <Dialog open={secret !== null} onClose={() => setWarnClose(true)} title="Your credential" description="Copy it now. It is shown once and Nebula keeps only a check value, so it cannot be shown again.">
        <div class="ac-form"><code class="ac-secret ac-secret-line" tabIndex={0} data-testid="identity-secret">{secret?.token}</code>
          <div class="ac-row"><Button size="sm" variant="outline" data-testid="identity-secret-copy" onClick={() => { void (async () => { try { await navigator.clipboard.writeText(secret?.token ?? ""); setCopied(true); } catch { setCopied(false); } })(); }}><Icon name="copy" size={14} />{copied ? "Copied" : "Copy"}</Button>
            <span role="status" class="ac-ok" data-testid="identity-secret-copied">{copied ? "Copied to the clipboard." : ""}</span></div>
          <p class="ac-note ac-warn" data-testid="identity-secret-warn">{warnClose ? "You will not see it again. Close anyway? Use the button below if you have copied it." : "You will not see it again after you close this."}</p>
          <p class="ac-note">Valid until {secret ? svcDate(secret.expiresAt) : ""}. It works only on the routes marked for service use.</p>
          <div class="nb-dialog-actions"><Button data-testid="identity-secret-done" onClick={() => { setSecret(null); setWarnClose(false); setCopied(false); }}>{copied ? "Close" : "Close without copying"}</Button></div></div>
      </Dialog>
    </aside>
  );
}
