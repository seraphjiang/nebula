// The Notifications tab (X25.p12-03 = X34.3b): where alerts and reports can be sent (webhook, Slack, email) and where alerts go. Administrators only, session only:
// the server asks for the identity again where the level needs it. A secret is typed once, goes to the vault and is never shown or kept by this page.
import { useEffect, useRef, useState } from "preact/hooks";
import { Alert, Badge, Button, Dialog, EmptyState, Input, Select, Skeleton } from "@nebula/ui";
import { ErrorState } from "@nebula/ui/data";
import { HelpLink } from "../../../_shared/src/help-link";
import { ago } from "../../../_shared/src/ago";
import {
  CHANNEL_TYPES, EXPIRY_DAYS, addRecipient, channelState, checkChannel, createBody, deliveryText, describeEscalation, describeRoute, emptyChannel, recipientCount, recipientsOf, refusalText, removeRecipient, said, splitList, typeLabel, typeOf, withDefaultChannel,
  type Channel, type ChannelForm, type Delivery, type NotifyApi, type Policy, type RecipientSet,
} from "./notifications-model";

const Err = ({ e, id }: { e: string; id: string }) => (e ? <p class="ac-err" role="alert" data-testid={id}>{e}</p> : null);

function AddDialog({ api, nav, onClose, onDone }: { api: NotifyApi; nav?: (path: string) => void; onClose: () => void; onDone: (c: Channel, note: string) => void }) {
  const [f, setF] = useState<ChannelForm>(emptyChannel());
  const [err, setErr] = useState<{ field: string; text: string } | null>(null);
  const [busy, setBusy] = useState(false); const [step, setStep] = useState("");
  const [kinds, setKinds] = useState<Set<string> | null>(null); // the kinds that are installed; null while unknown
  useEffect(() => { let live = true; void api.kinds().then((k) => { if (!live) return; setKinds(k); if (k) { const first = CHANNEL_TYPES.find((x) => k.has(x.id)); if (first && !k.has(f.type)) setF((x) => ({ ...x, type: first.id })); } }); return () => { live = false; }; }, []);
  const offered = kinds ? CHANNEL_TYPES.filter((x) => kinds.has(x.id)) : CHANNEL_TYPES; // a kind whose extension is not installed is not offered
  const t = typeOf(f.type)!;
  const set = (k: keyof ChannelForm, v: string) => setF((x) => ({ ...x, [k]: v }));
  const at = (k: string) => (err?.field === k ? err.text : undefined);
  const go = async () => {
    const bad = checkChannel(f); if (bad) { setErr(bad); return; } // the message shows at the field and again beside the button, so it is seen whatever part of the dialog is on screen
    setBusy(true); setErr(null);
    let made: Channel | null = null;
    try {
      setStep("Checking the settings"); await api.checkCreate(createBody(f));
      setStep("Creating the channel"); made = await api.create(createBody(f));
      if (t.domains) { setStep("Saving the allowed domains"); made = await api.recipients(made.id, made.version, splitList(f.domains)); }
      setStep("Storing the secret"); made = await api.setSecret(made.id, t.slot, f.secret.trim());
      setF((x) => ({ ...x, secret: "" })); // the secret is not kept
      setStep("Approving what you entered"); made = await api.approve(made.id, (await api.channel(made.id)).hash);
      onDone(made, "");
    } catch (x) {
      if (made) setF((v) => ({ ...v, secret: "" })); // once the channel exists the secret is the vault's, not the form's; before that what was typed stays, so a failed try is not typed again
      if (made) onDone(made, `The channel was created but not finished: ${said(x).text} It stays off until you finish it from its row.`);
      else setErr({ field: "", text: said(x).text });
    } finally { setBusy(false); setStep(""); }
  };
  return (
    <Dialog open onClose={onClose} title="Add a channel" description="A channel is a place alerts and reports can be sent. Adding one does not send anything: you choose where alerts go afterwards."
      actions={<><Button variant="ghost" onClick={onClose} disabled={busy}>Cancel</Button><Button loading={busy} disabled={kinds !== null && offered.length === 0} hidden={kinds !== null && offered.length === 0} onClick={() => void go()} data-testid="channel-create">Add channel</Button></>}>
      {kinds !== null && offered.length === 0 ? (
        <div data-testid="channel-no-kinds"><p class="ac-note">No channel extension is installed, so there is nowhere to send to yet. Install Webhook, Slack or Email from the Store, then come back.</p>
          {nav && <Button onClick={() => nav("/admin/extensions?q=" + encodeURIComponent("notify"))} data-testid="channel-store">Open the Store</Button>}</div>
      ) : (
      <div class="ac-n-form" data-testid="channel-form">
        <Select label="Kind" value={f.type} onChange={(e: Event) => set("type", (e.target as HTMLSelectElement).value)} options={offered.map((x) => ({ value: x.id, label: x.label }))} data-testid="channel-type" />
        {kinds !== null && offered.length > 0 && offered.length < CHANNEL_TYPES.length && <p class="ac-note" data-testid="channel-missing">Not installed, so not offered here: {CHANNEL_TYPES.filter((x) => !kinds.has(x.id)).map((x) => x.label).join(", ")}.</p>}
        <p class="ac-note" data-testid="channel-note">{t.note}</p>
        <Input label="Name" value={f.name} maxLength={80} onInput={(e: Event) => set("name", (e.target as HTMLInputElement).value)} error={at("name")} data-testid="channel-name" />
        {t.host && <Input label={t.id === "nebula.notify.email" ? "SMTP relay" : "Host"} hint={t.id === "nebula.notify.email" ? "For example smtp.example.com" : "Only the name, for example hooks.example.com"} value={f.host} onInput={(e: Event) => set("host", (e.target as HTMLInputElement).value)} error={at("host")} data-testid="channel-host" />}
        {t.port && <Select label="Port" value={f.port} onChange={(e: Event) => set("port", (e.target as HTMLSelectElement).value)} options={[{ value: "465", label: "465 (TLS)" }, { value: "587", label: "587 (STARTTLS)" }]} error={at("port")} data-testid="channel-port" />}
        {t.from && <Input label="Send from" hint="The address the mail comes from" value={f.from} onInput={(e: Event) => set("from", (e.target as HTMLInputElement).value)} error={at("from")} data-testid="channel-from" />}
        {t.domains && <Input label="Allowed domains" hint="Only addresses at these domains are mailed, for example example.com, corp.example" value={f.domains} onInput={(e: Event) => set("domains", (e.target as HTMLInputElement).value)} error={at("domains")} data-testid="channel-domains" />}
        <Input label={t.secretLabel} type="password" autoComplete="off" hint={t.secretHint} value={f.secret} onInput={(e: Event) => set("secret", (e.target as HTMLInputElement).value)} error={at("secret")} data-testid="channel-secret" />
        {step && <p class="ac-note" role="status" data-testid="channel-step">{step}...</p>}
        <Err e={err ? err.text : ""} id="channel-error" />
      </div>
      )}
    </Dialog>
  );
}

function SecretDialog({ ch, api, onClose, onDone }: { ch: Channel; api: NotifyApi; onClose: () => void; onDone: () => void }) {
  const t = typeOf(ch.type); const [v, setV] = useState(""); const [busy, setBusy] = useState(false); const [err, setErr] = useState("");
  const go = async () => {
    if (!v.trim()) { setErr(`${t?.secretLabel ?? "The secret"} is needed.`); return; }
    setBusy(true); setErr("");
    try { await api.setSecret(ch.id, t?.slot ?? "target", v.trim()); setV(""); onDone(); } catch (x) { setErr(said(x).text); } finally { setBusy(false); }
  };
  return (
    <Dialog open onClose={onClose} title={`Set the ${t?.secretLabel.toLowerCase() ?? "secret"} of "${ch.name}"`} description="The old value is replaced and is never shown. A channel with a new secret needs approval before it sends again."
      actions={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button loading={busy} onClick={() => void go()} data-testid="secret-save">Store secret</Button></>}>
      <Input label={t?.secretLabel ?? "Secret"} type="password" autoComplete="off" hint={t?.secretHint} value={v} onInput={(e: Event) => setV((e.target as HTMLInputElement).value)} data-testid="secret-value" />
      <Err e={err} id="secret-error" />
    </Dialog>
  );
}

function RouteDialog({ api, channels, policy, onClose, onDone }: { api: NotifyApi; channels: Channel[]; policy: Policy | null; onClose: () => void; onDone: () => void }) {
  const cur = policy && !policy.builtin ? policy.receivers.find((r) => r.id === policy.default) : undefined;
  const [channel, setChannel] = useState(cur?.channel ?? ""); const [rec, setRec] = useState((cur?.recipients ?? []).join(", ")); const [resolved, setResolved] = useState(cur ? !!cur.sendResolved : true);
  const [report, setReport] = useState<{ changed: number } | null>(null); const [err, setErr] = useState(""); const [busy, setBusy] = useState<"" | "check" | "save">("");
  const ch = channels.find((c) => c.id === channel); const mail = ch?.type === "nebula.notify.email";
  const esc = describeEscalation(policy, (id) => channels.find((c) => c.id === policy?.receivers.find((r) => r.id === id)?.channel)?.name ?? (policy?.receivers.find((r) => r.id === id)?.channel ? "a channel" : "show on the page only"));
  const next = () => withDefaultChannel(policy, channel, mail ? splitList(rec) : [], resolved);
  const run = async (k: "check" | "save") => {
    if (channel && mail && !splitList(rec).length) { setErr("Name who gets the mail: at least one address."); return; }
    setBusy(k); setErr("");
    try { if (k === "check") setReport(await api.checkPolicy(next())); else { await api.savePolicy(next()); onDone(); } } catch (x) { setErr(said(x).text); } finally { setBusy(""); }
  };
  const change = (f: () => void) => { f(); setReport(null); };
  return (
    <Dialog open onClose={onClose} title="Where alerts go" description="Every alert that no other route catches goes to the channel you choose. Choosing nothing keeps alerts on the page only."
      actions={<><Button variant="ghost" onClick={onClose} disabled={!!busy}>Cancel</Button><Button variant="outline" loading={busy === "check"} onClick={() => void run("check")} data-testid="route-check">See what changes</Button><Button loading={busy === "save"} disabled={!report} onClick={() => void run("save")} data-testid="route-save">Save</Button></>}>
      <div class="ac-n-form" data-testid="route-form">
        <Select label="Send alerts to" value={channel} onChange={(e: Event) => change(() => setChannel((e.target as HTMLSelectElement).value))} options={[{ value: "", label: "Nowhere: show on the page only" }, ...channels.filter((c) => c.state === "active").map((c) => ({ value: c.id, label: `${c.name} (${typeLabel(c.type)})` }))]} data-testid="route-channel" />
        {mail && <Input label="Mail to" hint="Addresses, separated by commas. They must be at the channel's allowed domains." value={rec} onInput={(e: Event) => change(() => setRec((e.target as HTMLInputElement).value))} data-testid="route-recipients" />}
        <label class="ac-n-check"><input type="checkbox" checked={resolved} onChange={(e) => change(() => setResolved((e.target as HTMLInputElement).checked))} data-testid="route-resolved" /><span>Also tell when an alert is back to normal</span></label>
        {esc.length > 0 && <div data-testid="route-escalation"><p class="ac-note">This policy also escalates. These steps are kept as they are; this page does not change them:</p><ul class="ac-plain">{esc.map((t, i) => <li key={i}>{t}</li>)}</ul></div>}
        {report && <div data-testid="route-report"><Alert tone="info" title={report.changed ? `${report.changed} current alert${report.changed === 1 ? "" : "s"} would be sent somewhere else` : "No current alert would be sent somewhere else"}><span>Nothing is saved yet. Other routes of the policy stay as they are.</span></Alert></div>}
        <Err e={err} id="route-error" />
      </div>
    </Dialog>
  );
}

// X25.p51-1: who an email channel may mail. The allowlist belongs to the channel; an empty one sends to nobody, which is what the notice after a removal says.
function Recipients({ c, busy, save, clear }: { c: Channel; busy: boolean; clear(): void; save: (set: RecipientSet, done: string) => Promise<boolean> }) {
  const [kind, setKind] = useState<"domain" | "address">("domain"); const [v, setV] = useState(""); const [days, setDays] = useState(String(EXPIRY_DAYS[1])); const [err, setErr] = useState("");
  const set = recipientsOf(c); const n = recipientCount(c);
  const add = async () => {
    clear(); // X25.p53-1: the earlier "can now receive mail" line goes as soon as a new add is tried, also when it is refused here
    const r = addRecipient(set, kind, v, Number(days));
    if ("error" in r && r.error) { setErr(r.error); return; }
    setErr(""); if (await save((r as { set: RecipientSet }).set, `${v.trim().toLowerCase()} can now receive mail from "${c.name}".`)) setV("");
  };
  const row = (key: string, text: string, what: string, go: () => void) => (
    <li key={key} class="ac-n-rec-row"><span class="ac-n-grow">{text}</span><Button size="sm" variant="ghost" disabled={busy} onClick={go} aria-label={`Remove ${what} from ${c.name}`} data-testid="recipient-remove">Remove</Button></li>);
  return (
    <div class="ac-n-rec" data-testid={`recipients-${c.id}`} data-count={n}>
      <h4 class="ac-h4" id={`rec-${c.id}`}>Recipients <span data-testid="recipients-count">({n})</span></h4>
      {n === 0 && <p class="ac-note" data-testid="recipients-none"><Badge tone="warning" dot>No recipients</Badge> Nothing is mailed until you allow a domain or an address below.</p>}
      {n > 0 && <ul class="ac-plain" aria-labelledby={`rec-${c.id}`} data-testid="recipients-list">
        {set.domains.map((d) => row("d" + d, `Anyone at ${d}`, d, () => void save(removeRecipient(set, "domain", d), `${d} is removed from "${c.name}".`)))}
        {set.external.map((e) => row("a" + e.address, `${e.address}, until ${e.until.slice(0, 10)}`, e.address, () => void save(removeRecipient(set, "address", e.address), `${e.address} is removed from "${c.name}".`)))}
        {set.users.map((u, i) => row("u" + u, u.includes("@") ? u : `A person in this workspace (${u})`, u.includes("@") ? u : `person ${i + 1}`, () => void save(removeRecipient(set, "user", u), `A person is removed from "${c.name}".`)))}
      </ul>}
      <div class="ac-n-rec-add">
        <Select label="Allow" value={kind} onChange={(e: Event) => { setKind((e.target as HTMLSelectElement).value as "domain" | "address"); setErr(""); }} options={[{ value: "domain", label: "A domain" }, { value: "address", label: "One address" }]} data-testid="recipient-kind" />
        <Input label={kind === "domain" ? "Domain" : "Mail address"} hint={kind === "domain" ? "For example example.com" : "For example ops@example.com"} value={v} onInput={(e: Event) => { setV((e.target as HTMLInputElement).value); setErr(""); }} error={err || undefined} data-testid="recipient-value" />
        {kind === "address" && <Select label="Allowed for" value={days} onChange={(e: Event) => setDays((e.target as HTMLSelectElement).value)} options={EXPIRY_DAYS.map((d) => ({ value: String(d), label: d === 365 ? "1 year" : `${d} days` }))} data-testid="recipient-days" />}
        <Button size="sm" variant="outline" disabled={busy} onClick={() => void add()} aria-label={`Add a recipient to ${c.name}`} data-testid="recipient-add">Add</Button>
      </div>
    </div>
  );
}

export function Notifications({ api, go }: { api: NotifyApi; go?: (path: string) => void }) {
  const [chs, setChs] = useState<Channel[] | null>(null);
  const [policy, setPolicy] = useState<Policy | null>(null); const [policyErr, setPolicyErr] = useState("");
  const [err, setErr] = useState(""); const [wait, setWait] = useState(0); const [loading, setLoading] = useState(false);
  const [add, setAdd] = useState(false); const [secret, setSecret] = useState<Channel | null>(null); const [route, setRoute] = useState(false);
  const [note, setNote] = useState(""); const [rowErr, setRowErr] = useState<{ id: string; text: string } | null>(null); const [busy, setBusy] = useState("");
  const [tests, setTests] = useState<Record<string, { tone: "success" | "danger" | "info"; text: string }>>({});
  const live = useRef(true);
  useEffect(() => () => { live.current = false; }, []);
  const load = async () => {
    setLoading(true);
    try { setChs(await api.channels()); setErr(""); setWait(0); } catch (e) { const s = said(e); setErr(s.text); setWait(s.retryAfter ?? 0); }
    try { setPolicy(await api.policy()); setPolicyErr(""); } catch (e) { setPolicyErr(said(e).text); }
    setLoading(false);
  };
  useEffect(() => { void load(); }, []);
  const act = async (id: string, f: () => Promise<unknown>, done?: string) => {
    setBusy(id); setRowErr(null); setNote("");
    try { await f(); if (done) setNote(done); await load(); return true; } catch (e) { setRowErr({ id, text: said(e).text }); return false; } finally { setBusy(""); }
  };
  const test = async (c: Channel) => {
    setBusy(c.id); setRowErr(null); setTests((t) => ({ ...t, [c.id]: { tone: "info", text: "Sending the test..." } }));
    try {
      const r = await api.test(c.id);
      if (r.status === "refused" || !r.id) { setTests((t) => ({ ...t, [c.id]: { tone: "danger", text: refusalText(r.reason) } })); return; }
      let d: Delivery = { id: r.id, status: "queued" };
      for (let i = 0; i < 8 && live.current; i++) { d = await api.delivery(r.id); if (d.status !== "queued") break; await new Promise((x) => setTimeout(x, 700)); }
      setTests((t) => ({ ...t, [c.id]: deliveryText(d) })); await load();
    } catch (e) { setTests((t) => { const { [c.id]: _, ...rest } = t; return rest; }); setRowErr({ id: c.id, text: said(e).text }); } finally { setBusy(""); }
  };
  const name = (id: string) => chs?.find((c) => c.id === id)?.name ?? id;
  const recName = (rid: string) => { const r = policy?.receivers.find((x) => x.id === rid); return r?.channel ? `send to ${name(r.channel)}${r.recipients?.length ? " (" + r.recipients.join(", ") + ")" : ""}` : "show on the page only"; };
  const dflt = policy && !policy.builtin ? policy.receivers.find((r) => r.id === policy.default) : undefined;
  return (
    <div class="ac-stack" data-testid="tab-notifications">
      <div class="ac-leadrow"><p class="ac-lead">Where alerts and reports can be sent, and where alerts go. Nothing leaves Nebula until a channel has a secret, is approved, and the routing sends alerts to it.</p><HelpLink topic="access" section="notifications" /></div>
      {note && <p class="ac-ok" role="status" data-testid="notify-note">{note}</p>}
      <section aria-labelledby="ac-ch" class="ac-n-sec"><div class="ac-n-bar"><h3 class="ac-n-h3" id="ac-ch">Channels</h3><Button size="sm" onClick={() => { setNote(""); setAdd(true); }} data-testid="channel-add">Add a channel</Button></div>
        {err ? <ErrorState title="Could not load channels" message={err} retryAfter={wait} onRetry={() => void load()} retrying={loading} testId="channels-error" />
          : !chs ? <Skeleton lines={3} />
          : !chs.length ? <div data-testid="channels-empty"><EmptyState icon="send" title="No channels yet" description="Add a webhook, a Slack channel or an email relay. Adding one sends nothing by itself." /></div>
          : <ul class="ac-plain" data-testid="channels">{chs.map((c) => { const s = channelState(c.state); const set = (c.secretsSet ?? []).length > 0; const tr = tests[c.id]; return (
            <li key={c.id} data-testid="channel" data-id={c.id} data-state={c.state}>
              <div class="ac-n-grow"><strong>{c.name}</strong> <Badge>{typeLabel(c.type)}</Badge> <Badge tone={s.tone} dot>{s.label}</Badge>
                <p class="ac-note">{c.egressHost ? `Sends to ${c.egressHost}. ` : ""}{set ? "Secret stored." : "No secret yet."} {s.text}{c.health?.lastError ? ` Last error ${c.health.lastErrorAt ? ago(c.health.lastErrorAt) : ""}: ${c.health.lastError}.` : ""}{c.recipients?.domains?.length ? ` Mail only to ${c.recipients.domains.join(", ")}.` : ""}</p>
                {tr && <p class={tr.tone === "danger" ? "ac-err" : "ac-note"} role="status" data-testid={`test-result-${c.id}`}>{tr.text}</p>}
                {c.type === "nebula.notify.email" && <Recipients c={c} busy={busy === c.id} clear={() => setNote("")} save={(r, done) => act(c.id, () => api.setRecipients(c.id, c.version, r), done + (c.state === "active" ? " The channel needs approval before it sends again." : ""))} />}
                {rowErr?.id === c.id && <Err e={rowErr.text} id="channel-row-error" />}</div>
              <div class="ac-n-acts">
                {c.state === "active" && <Button size="sm" variant="outline" loading={busy === c.id} onClick={() => void test(c)} aria-label={`Send a test through ${c.name}`} data-testid={`test-${c.id}`}>Send a test</Button>}
                {c.state === "pending_review" && set && <Button size="sm" loading={busy === c.id} onClick={() => void act(c.id, () => api.approve(c.id, c.hash), `"${c.name}" is approved.`)} aria-label={`Approve ${c.name}`} data-testid={`review-${c.id}`}>Approve</Button>}
                <Button size="sm" variant="ghost" onClick={() => setSecret(c)} aria-label={`${set ? "Replace secret" : "Set secret"} of ${c.name}`} data-testid={`secret-${c.id}`}>{set ? "Replace secret" : "Set secret"}</Button>
                {c.state === "active" || c.state === "failing" ? <Button size="sm" variant="ghost" loading={busy === c.id} onClick={() => void act(c.id, () => api.state(c.id, "disable"), `"${c.name}" is off.`)} aria-label={`Turn off ${c.name}`} data-testid={`disable-${c.id}`}>Turn off</Button>
                  : c.state === "disabled" ? <Button size="sm" variant="ghost" loading={busy === c.id} onClick={() => void act(c.id, () => api.state(c.id, "enable"), `"${c.name}" is on.`)} aria-label={`Turn on ${c.name}`} data-testid={`enable-${c.id}`}>Turn on</Button> : null}
              </div>
            </li>); })}</ul>}
      </section>
      <section aria-labelledby="ac-rt" class="ac-n-sec"><div class="ac-n-bar"><h3 class="ac-n-h3" id="ac-rt">Where alerts go</h3>{chs && !policyErr && <Button size="sm" variant="outline" onClick={() => { setNote(""); setRoute(true); }} data-testid="route-edit">Change</Button>}</div>
        {policyErr ? <Err e={policyErr} id="policy-error" /> : !policy ? <Skeleton lines={2} /> : (
          <div data-testid="routing">
            {policy.builtin || !dflt?.channel ? <Alert tone="warning" title="Alerts stay on the page"><span data-testid="routing-text">{policy.builtin ? "No routing has been saved, so nothing leaves Nebula: alerts only show on the Alerting page." : "The default receiver has no channel, so alerts only show on the Alerting page."} Choose a channel with Change.</span></Alert>
              : <p class="ac-note" data-testid="routing-text">Alerts go to {recName(policy.default)}{dflt?.sendResolved ? ", and a message follows when they are back to normal" : ""}.</p>}
            {!policy.builtin && policy.routes.length > 0 && <><h4 class="ac-h4">Other routes</h4><ul class="ac-plain ac-n-routes" data-testid="routes">{policy.routes.map((r, i) => <li key={i}>{describeRoute(r, recName)}</li>)}</ul></>}
          </div>)}
      </section>
      {add && <AddDialog api={api} nav={go} onClose={() => setAdd(false)} onDone={(c, n) => { setAdd(false); setNote(n || `"${c.name}" is added and approved. Choose where alerts go to start using it.`); void load(); }} />}
      {secret && <SecretDialog ch={secret} api={api} onClose={() => setSecret(null)} onDone={() => { setNote(`The secret of "${secret.name}" is stored. ${secret.state === "pending_review" ? "Approve the channel to start sending." : "The channel needs approval again before it sends."}`); setSecret(null); void load(); }} />}
      {route && chs && <RouteDialog api={api} channels={chs} policy={policy} onClose={() => setRoute(false)} onDone={() => { setRoute(false); setNote("Routing is saved."); void load(); }} />}
    </div>
  );
}
