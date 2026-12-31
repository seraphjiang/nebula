// The Alerting page: Alerts (what is firing now, acknowledge, history), Rules (groups with their approval state, rules, a rule editor that checks before it creates)
// and Silences (mute notifications for a limited time, with the reach shown first). What a person sees is a convenience: the host checks the granted
// permissions and the server checks the signed-in person on every call.
import { useEffect, useState } from "preact/hooks";
import { Alert, Badge, Button, Dialog, EmptyState, Input, PageHeader, Select, Skeleton, Tabs } from "@nebula/ui";
import { ErrorState } from "@nebula/ui/data";
import { HelpLink } from "../../../_shared/src/help-link";
import { ago } from "../../../_shared/src/ago";
import { ChangesStrip } from "../../../_shared/src/changes-strip";
import { windowAround } from "../../../_shared/src/changes";
import { logsLink, tracesLink } from "../../../_shared/src/links-lite";
import {
  ATTENTION, FOR_CHOICES, OP_CHOICES, REDUCE_CHOICES, SEVERITY, SILENCE_HOURS, WINDOW_CHOICES, checkPause, checkRule, checkSilence, conditionText, emptyRule, groupState, instanceState, whyNotChecked, keepsRunning, coverage, cannotQuery, groupChecks, groupKind, groupLine, INTERVALS, alertIdentities, checkGroup, newRuleOff, identityLabel, alertService, beganAt, onsetOf, type Identity,
  labelsText, needsApproval, prefill, queryText, ruleInput, ruleState, said, stamp, until, type AlertEvent, type Can, type Group, type Instance, type Rule, type RuleForm, type Said, type Silence,
} from "./model";
import type { Api } from "./store";

export type Tab = "alerts" | "rules" | "silences";
const TABS = ["alerts", "rules", "silences"];

const Err = ({ e, id }: { e: string; id: string }) => (e ? <p class="al-err" role="alert" data-testid={id}>{e}</p> : null);
/** X25.p17-5: offer only what the server's access model allows (a host without `access` keeps the old rule). */
const mayEdit = (g: Group) => !g.access || g.access.mine.includes("write");
const nameOf = (rules: Rule[], id: string) => rules.find((r) => r.id === id)?.name ?? id;

// ---------- one hook: everything the page shows, reloaded on a timer ----------

interface Data { groups: Group[]; rules: Rule[]; instances: Instance[]; silences: Silence[]; /** X25.p17-2: ids of jobs this person may not read: no sentence sends them to Jobs for those */ hidden: Set<string> }
function useData(api: Api, can: Can) {
  const [d, setD] = useState<Data | null>(null);
  const [err, setErr] = useState<Said | null>(null);
  const [loading, setLoading] = useState(false);
  const load = async (quiet = false) => {
    if (!quiet) { setLoading(true); setErr(null); }
    try {
      const [groups, rules, silences] = await Promise.all([api.groups(), api.rules(), api.silences()]);
      const ids = [...new Set(groups.filter((g) => g.schedule?.jobId && g.schedule.state !== "scheduled" && g.schedule.canReadJob === undefined).map((g) => g.schedule!.jobId!))];
      const seen = await Promise.all(ids.map((i) => api.jobSeen(i)));
      setD({ groups, rules, silences, instances: await api.instances(rules), hidden: new Set(ids.filter((_, i) => !seen[i])) }); setErr(null);
    } catch (e) { if (!quiet || !d) setErr(said(e)); } finally { setLoading(false); }
  };
  useEffect(() => { if (!can.read) return; void load(); const t = setInterval(() => void load(true), 30000); return () => clearInterval(t); }, [can.read]);
  return { d, err, loading, reload: load };
}

// ---------- history ----------

function HistoryDialog({ rule, api, onClose }: { rule: Rule; api: Api; onClose: () => void }) {
  const [ev, setEv] = useState<AlertEvent[] | null>(null);
  const [err, setErr] = useState<Said | null>(null);
  useEffect(() => { api.history(rule.id).then(setEv, (e) => setErr(said(e))); }, [rule.id]);
  return (
    <Dialog open onClose={onClose} title={`History of "${rule.name}"`} description="Every change of state, newest first. A value or label is shown only to a person who may query the data source."
      actions={<Button onClick={onClose} data-testid="history-close">Close</Button>}>
      {err ? <p class="al-err" role="alert" data-testid="history-error">{err.text}</p> : !ev ? <Skeleton lines={3} /> : !ev.length ? <p class="al-note" data-testid="history-empty">Nothing has changed state yet.</p> : (
        <ul class="al-plain" data-testid="history">{ev.map((x) => (
          <li key={x.id} data-testid="history-row"><Badge tone={instanceState(x.to).tone}>{instanceState(x.to).label}</Badge> <span class="al-note">from {instanceState(x.from).label.toLowerCase()}, {stamp(x.at)}</span>
            {x.sample?.value != null && <span class="al-note"> Value {x.sample.value}.</span>}{x.masked && <span class="al-note"> Value hidden: you may not query this data source.</span>}
            {x.silenceIds?.length ? <span class="al-note"> Notices were muted by a silence.</span> : null}</li>))}</ul>
      )}
    </Dialog>
  );
}

// ---------- alerts ----------

/** When the condition began to hold (X25.dr-5): read from the rule's own query over the hours before the alert fired; when that cannot be read, the firing time less the wait the rule asks for. */
function Began({ api, rule, since, fallback }: { api: Api; rule: Rule; since: string; fallback: number | null }) {
  const [t, setT] = useState<number | null | undefined>(undefined);
  useEffect(() => { let live = true; const s = Date.parse(since); (Number.isFinite(s) ? api.samples(rule, s).then((x) => onsetOf(x, rule.condition), () => null) : Promise.resolve(null)).then((v) => { if (live) setT(v); }); return () => { live = false; }; }, [rule.id, since]);
  const at = t ?? fallback;
  if (t === undefined || at === null) return null;
  const word = t !== null ? "from the rule's own query" : `the rule waits ${rule.for} before it fires`;
  return <span class="al-sub" data-testid="began">{`Condition true from about ${stamp(new Date(at).toISOString()).replace(" UTC", "")} UTC (${word})`}</span>;
}

/** The service an alert is about, with the pages that show it (X25.dr-2): what the rule watches is one click from its traces, metrics and logs. */
function Related({ svc, since, query, go }: { svc: string; since: string; query?: string; go: (path: string) => void }) {
  const t = Date.parse(since), range = Number.isFinite(t) ? windowAround(t, 36e5, 30 * 6e4) : undefined;
  const link = (label: string, href: string, id: string) => <a class="al-link" href={href} data-testid={`al-${id}`} aria-label={`${label} for ${svc}`} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return; e.preventDefault(); go(href); }}>{label}</a>;
  return <span class="al-sub" data-testid="al-service">Service {svc}: {link("Traces", tracesLink(svc, range), "traces")} {query && link("Metrics", `/metrics?${new URLSearchParams({ q: query, ...(range ?? { from: "now-1h", to: "now" }) })}`, "metrics")} {link("Logs", logsLink(svc, range), "logs")}</span>;
}

function AckDialog({ inst, rules, api, onClose, onDone }: { inst: Instance; rules: Rule[]; api: Api; onClose: () => void; onDone: () => void }) {
  const [note, setNote] = useState(""); const [busy, setBusy] = useState(false); const [err, setErr] = useState("");
  const go = async () => {
    if ([...note].length > 200) { setErr("Keep the note under 200 characters."); return; }
    setBusy(true); setErr("");
    try { await api.ack(inst.rule, inst.fingerprint, note.trim() || undefined); onDone(); } catch (e) { setErr(said(e).text); } finally { setBusy(false); }
  };
  return (
    <Dialog open onClose={onClose} title={`Acknowledge "${nameOf(rules, inst.rule)}"?`} description="This tells your team you are looking at it. It does not mute anything: people are still notified, and the alert stays firing until the condition clears."
      actions={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button loading={busy} onClick={() => void go()} data-testid="ack-confirm">Acknowledge</Button></>}>
      <div class="al-form"><div class="nb-field"><label class="nb-label" for="al-note">Note (optional)</label>
        <textarea id="al-note" class="nb-input al-area" value={note} maxLength={200} onInput={(e: Event) => setNote((e.target as HTMLTextAreaElement).value)} data-testid="ack-note" /></div>
        <Err e={err} id="ack-error" /></div>
    </Dialog>
  );
}

function AlertsTab({ data, can, api, reload, go, toTab }: { data: Data; can: Can; api: Api; reload: () => void; go: (path: string) => void; toTab: (t: string) => void }) {
  const [all, setAll] = useState(false);
  const [dsCount, setDsCount] = useState<number | null>(null); // X25.p23-4: with no data source, connecting one is the first step
  useEffect(() => { void api.datasources().then((l) => setDsCount(l.length)); }, []);
  const [ack, setAck] = useState<Instance | null>(null);
  const [hist, setHist] = useState<Rule | null>(null);
  const shown = data.instances.filter((i) => all || ATTENTION.has(i.state));
  const firing = data.instances.filter((i) => i.state === "firing").length;
  const firingFirst = data.instances.filter((i) => i.state === "firing" && Number.isFinite(Date.parse(i.since))).sort((a, b) => Date.parse(a.since) - Date.parse(b.since))[0];
  const cov = coverage(data.groups, data.rules, data.instances);
  const stopped = new Set(data.groups.filter((g) => !groupChecks(g)).map((g) => g.id)); // X25.p15-3: rows of a group nothing checks are from its last check
  const aff = data.groups.find((g) => groupKind(g) === cov.kind) ?? data.groups.find((g) => ["jobwaits", "jobpaused", "unscheduled", "unknown"].includes(groupKind(g))); // X25.p16-2: the shared sentence of the group a job does not check
  const noJobs = (g?: Group) => g?.schedule?.canReadJob === false || (!!g?.schedule?.jobId && data.hidden.has(g.schedule.jobId));
  const affLine = aff ? groupLine(aff, aff.name, { onJobs: noJobs(aff) }) : null;
  const quiet = cov.kind === "ok" ? "Nothing is firing." : cov.kind === "failing" ? "Nothing is firing among the rules that could be checked." : cov.kind === "partial" ? "Nothing is firing among the rules that are checked." : cov.kind === "unknown" ? "You cannot see whether the groups are being checked." : "Nothing is being checked yet.";
  // X25.p18-4: alerts and rules are visible but no group is: the groups are not shared with this person. That is not "no rule group exists".
  const hiddenGroups = cov.kind === "none" && (data.instances.length > 0 || data.rules.length > 0);
  const noDs = dsCount === 0 && !can.roleLimited && can.write;
  if (cov.kind === "none" && !hiddenGroups) return ( // X25.p16-5: the first screen says it once, with the three first steps, and offers no filter for a list that is empty
    <div class="al-stack" data-testid="tab-alerts">
      <section class="al-first" data-testid="coverage" data-kind="none" aria-labelledby="al-first-h">
        <h2 id="al-first-h" class="al-first-h">No alerts to watch yet</h2>
        <p class="al-first-lead">{can.roleLimited || !can.write ? "No rule group is shared with you, so this page cannot say whether anything is being checked. Rule groups are seen by the people they are shared with." : `Nothing is being checked because there is no rule group. ${noDs ? "Four" : "Three"} steps set it up, one after the other.`}</p>
        <ol class="al-steps" data-testid="coverage-text">
          {noDs && <li class="al-step" data-testid="coverage-ds-step"><h3>Connect a data source</h3>
            <p>{can.admin ? "Rules read their numbers from a data source, and none is connected yet. Connect one first." : "Rules read their numbers from a data source, and none is connected yet. Ask an administrator to connect one first."}</p>
            {can.admin && <Button size="sm" onClick={() => go("/settings/datasources")} data-testid="coverage-datasource">Connect a data source</Button>}</li>}
          <li class="al-step"><h3>Make a service identity</h3>
            <p>{can.admin ? "The checks run as a service identity made for alerts, with the right to run queries on the data sources the rules read. It is made in Access." : "Ask an administrator for a service identity for alerts that may run queries."}</p>
            {can.admin && <Button size="sm" onClick={() => go("/access/identities")} data-testid="coverage-identity">Make an identity in Access</Button>}</li>
          <li class="al-step"><h3>Make a group and a rule</h3>
            <p>Make a rule group that runs as that identity, then add a rule to it: a query, a limit, and how long it must hold before it fires.</p>
            <Button size="sm" variant="outline" onClick={() => toTab("rules")} data-testid="coverage-rules">Go to the Rules tab</Button></li>
          <li class="al-step"><h3>Approve the group</h3>
            <p>{can.admin ? "Approving lets the queries run on their own. It is decided in Access, with the exact queries in front of you." : "An administrator approves the group in Access, with the exact queries in front of them."}</p>
            {can.admin && <Button size="sm" variant="outline" onClick={() => go("/access/approvals")} data-testid="coverage-approvals">Open Approvals</Button>}</li>
        </ol>
      </section>
    </div>
  );
  return (
    <div class="al-stack" data-testid="tab-alerts">
      {(cov.kind !== "ok" || cov.failing > 0) && (
        <div data-testid="coverage" data-kind={cov.kind}>
          <Alert tone={hiddenGroups ? "info" : "warning"} title={hiddenGroups ? "You can see these alerts, but not the rule groups behind them" : cov.kind === "none" ? "No rule group exists, so nothing is being checked" : cov.kind === "waiting" ? `${cov.waiting.length === 1 ? "A group waits" : cov.waiting.length + " groups wait"} for approval, so nothing is being checked` : cov.kind === "partial" ? (keepsRunning(cov.waiting, cov.failingGroups) ? `${cov.waiting.length === 1 ? "A change waits" : cov.waiting.length + " changes wait"} for approval; the approved version keeps running` : `${cov.waiting.length === 1 ? "A group waits" : cov.waiting.length + " groups wait"} for approval; its rules are not checked yet`) : cov.kind === "paused" ? "Every group is paused, so nothing is being checked until the pause ends" : cov.kind === "jobpaused" ? "The checks are paused, so nothing is being checked and the alerts shown may be out of date" : cov.kind === "unknown" ? "You cannot see whether a group is being checked" : cov.kind === "jobwaits" ? "The job that checks a group waits for approval, so nothing is being checked" : cov.kind === "unscheduled" ? "A group is approved but nothing checks it yet, so nothing is being checked" : cov.kind === "failing" ? `${cov.failing === 1 ? "A rule" : cov.failing + " rules"} could not be checked` : "No rule is being checked yet"}
            actions={hiddenGroups ? undefined : cov.kind === "none" || cov.kind === "empty" ? <Button size="sm" variant="outline" onClick={() => toTab("rules")} data-testid="coverage-rules">{cov.kind === "none" ? "Create a group on the Rules tab" : "Go to Rules"}</Button>
              : cov.kind === "jobpaused" && !noJobs(aff) && aff?.schedule?.canWriteJob !== false ? <Button size="sm" onClick={() => go("/jobs")} data-testid="coverage-resume">Resume on the Jobs page</Button>
              : (cov.kind === "jobwaits" || cov.kind === "unscheduled") && !noJobs(aff) ? <Button size="sm" onClick={() => go("/jobs")} data-testid="coverage-jobs">Open Jobs</Button>
              : cov.waiting.length ? (can.admin ? <Button size="sm" onClick={() => go(`/access/approvals?group=${encodeURIComponent(cov.waiting[0].id)}`)} data-testid="coverage-approve">Review and approve in Access</Button> : <Button size="sm" variant="outline" onClick={() => toTab("rules")} data-testid="coverage-rules">See the groups</Button>) : <Button size="sm" variant="outline" onClick={() => toTab("rules")} data-testid="coverage-rules">Go to Rules</Button>}>
            <span data-testid="coverage-text">{cov.failing > 0 && cov.kind !== "failing" ? `${cov.failing === 1 ? "One rule" : cov.failing + " rules"} could not be checked; see the rows below. ` : ""}{hiddenGroups ? "The groups that run these checks are not shared with you, so this page cannot say what is being checked. The alerts below are real. To see or change the groups, ask the person who made them to share them with you." : cov.kind === "none" ? "Alert rules live in groups, and a group has to be approved before it runs. Create a group, add a rule, then have an administrator approve it." : cov.waiting.length ? `${cov.waiting.map((g) => groupLine(g, g.name).text).slice(0, 3).join(" ")}${cov.waiting.length > 3 ? ` ${cov.waiting.length - 3} more groups wait too.` : ""} ${can.admin ? "" : "Only an administrator can approve: ask one."}`: cov.kind === "paused" ? "Resume a group on the Rules tab to start checking again." : cov.kind === "jobpaused" || cov.kind === "unscheduled" || cov.kind === "jobwaits" || cov.kind === "unknown" ? (affLine?.text ?? "")  : cov.kind === "failing" ? "The query failed or was refused. The rows below say what to check; what they show is from the last check that worked." : "Add a rule to a group on the Rules tab. Rules in drafts are never checked."}</span>
          </Alert>
        </div>)}
      {firingFirst && (() => { // X25.p14-9: with alerts of several services firing, the strip asks every service and offers each one; one service when only one fires
        const firingNow = data.instances.filter((i) => i.state === "firing"), svcs = [...new Set(firingNow.map((i) => alertService(i, data.rules.find((x) => x.id === i.rule))).filter(Boolean))];
        return <ChangesStrip ctx={api.ctx} range={windowAround(Date.parse(firingFirst.since))} at={Date.parse(firingFirst.since)} service={svcs.length === 1 ? svcs[0] : undefined} choices={svcs} go={go} />;
      })()}
      <div class="al-bar">
        <p class="al-note" role="status" data-testid="alerts-summary">{firing ? `${firing} alert${firing === 1 ? " is" : "s are"} firing.` : quiet}{data.silences.some((s) => s.active) ? ` ${data.silences.filter((s) => s.active).length} silence${data.silences.filter((s) => s.active).length === 1 ? " is" : "s are"} muting notifications.` : ""}</p>
        <Select aria-label="Show" value={all ? "all" : "attention"} onChange={(e: Event) => setAll((e.target as HTMLSelectElement).value === "all")} options={[{ value: "attention", label: "Needs attention" }, { value: "all", label: "Everything, recently resolved too" }]} data-testid="alerts-filter" />
      </div>
      {!shown.length ? <div data-testid="alerts-empty"><EmptyState icon="alert-triangle" title={cov.kind === "unknown" ? "Not known whether anything is checked" : cov.kind !== "ok" && cov.kind !== "partial" ? "Nothing is being checked" : data.rules.length ? "Nothing needs attention" : "No alert rules yet"} description={cov.kind === "unknown" ? "You cannot see the job that checks these groups, so nothing is shown as checked here." : cov.kind !== "ok" && cov.kind !== "partial" ? "There is nothing to show until a group is approved and running." : data.rules.length ? "Every rule that is checked is quiet or back to normal." : "A rule watches a query and tells people when it crosses a limit. Create one on the Rules tab."} /></div> : (
        <div class="al-scroll al-cards" tabIndex={0} role="region" aria-label="Alerts">
          <table class="al-table" data-testid="al-table"><caption class="nb-sr">Alerts, their state and since when</caption>
            <thead><tr><th scope="col">Rule</th><th scope="col">State</th><th scope="col">Labels</th><th scope="col">Since</th><th scope="col"><span class="nb-sr">Actions</span></th></tr></thead>
            <tbody>{shown.map((i) => { const r = data.rules.find((x) => x.id === i.rule); const st = instanceState(i.state); const svc = alertService(i, r); const began = r && i.state === "firing" ? beganAt(i.since, r.for) : null; const muted = data.silences.some((s) => s.active && (s.scope ?? s.ruleIds ?? []).includes(i.rule)); return (
              <tr key={i.rule + i.fingerprint} data-testid="al-row" data-state={i.state} data-rule={i.rule}>
                <th scope="row" class="al-name">{r?.name ?? i.rule}{r && <span class="al-sub">{conditionText(r)}</span>}{svc && <Related svc={svc} since={i.since} query={r?.expr?.kind === "query" ? r.expr.query : undefined} go={go} />}</th>
                <td data-label="State"><Badge tone={st.tone} dot>{st.label}</Badge>{muted && <> <Badge>Notices muted</Badge></>}<span class="al-sub">{i.ack ? <span data-testid="acked">Acknowledged by {i.ack.by}{i.ack.note ? `: ${i.ack.note}` : ""}</span> : <span data-testid="state-text">{st.text}{whyNotChecked(i.state, r?.expr)}</span>}{r && stopped.has(r.group) && <span class="al-sub" data-testid="row-stopped">Nothing checks its group now, so this is from the last check.</span>}</span></td>
                <td data-label="Labels">{i.masked ? <span class="al-note">Hidden: you may not query this data source</span> : labelsText(i.labels) || <span class="al-note">None</span>}</td>
                <td data-label="Since"><span title={stamp(i.since)} data-testid="since">{stamp(i.since)}</span><span class="al-sub" data-testid="since-ago">{ago(i.since)}</span>{r && i.state === "firing" && <Began api={api} rule={r} since={i.since} fallback={began} />}</td>
                <td class="al-acts">
                  {can.write && i.state === "firing" && !i.ack && <Button size="sm" variant="outline" onClick={() => setAck(i)} aria-label={`Acknowledge ${r?.name ?? i.rule}`} data-testid={`ack-${i.fingerprint}`}>Acknowledge</Button>}
                  {r && <> <Button size="sm" variant="ghost" onClick={() => setHist(r)} aria-label={`History of ${r.name}`} data-testid={`history-${r.id}`}>History</Button></>}
                </td>
              </tr>); })}</tbody>
          </table>
        </div>
      )}
      {ack && <AckDialog inst={ack} rules={data.rules} api={api} onClose={() => setAck(null)} onDone={() => { setAck(null); reload(); }} />}
      {hist && <HistoryDialog rule={hist} api={api} onClose={() => setHist(null)} />}
    </div>
  );
}

// ---------- rules ----------

function PauseDialog({ group, api, onClose, onDone }: { group: Group; api: Api; onClose: () => void; onDone: () => void }) {
  const [reason, setReason] = useState(""); const [hours, setHours] = useState(24); const [err, setErr] = useState(""); const [busy, setBusy] = useState(false);
  const go = async () => {
    const bad = checkPause(reason, hours); if (bad) { setErr(bad); return; }
    setBusy(true); setErr("");
    try { await api.pause(group.id, new Date(Date.now() + hours * 3600_000).toISOString(), reason.trim()); onDone(); } catch (e) { setErr(said(e).text); } finally { setBusy(false); }
  };
  return (
    <Dialog open onClose={onClose} title={`Pause "${group.name}"?`} description="Its rules are not checked until the end time, or until someone resumes it. Nobody is notified while it is paused."
      actions={<><Button variant="ghost" onClick={onClose}>Keep running</Button><Button loading={busy} onClick={() => void go()} data-testid="pause-confirm">Pause group</Button></>}>
      <div class="al-form">
        <div class="nb-field"><label class="nb-label" for="al-pr">Why</label><textarea id="al-pr" class="nb-input al-area" value={reason} maxLength={200} onInput={(e: Event) => setReason((e.target as HTMLTextAreaElement).value)} data-testid="pause-reason" /></div>
        <Select label="For" value={String(hours)} onChange={(e: Event) => setHours(Number((e.target as HTMLSelectElement).value))} options={SILENCE_HOURS.map(([h, l]) => ({ value: String(h), label: l }))} data-testid="pause-hours" />
        <Err e={err} id="pause-error" />
      </div>
    </Dialog>
  );
}

function RuleDialog({ groups, api, start, admin, go, onClose, onDone }: { groups: Group[]; api: Api; start: Partial<RuleForm>; admin: boolean; go: (path: string) => void; onClose: () => void; onDone: (r: Rule) => void }) {
  const [f, setF] = useState<RuleForm>({ ...emptyRule(groups[0]?.id), ...start });
  const [checked, setChecked] = useState<{ ok: true; group: string } | null>(null);
  const [err, setErr] = useState<{ field: string; text: string } | null>(null);
  const [busy, setBusy] = useState<"" | "check" | "create">("");
  const [ds, setDs] = useState<{ id: string; name: string }[]>([]);
  useEffect(() => { void api.datasources().then(setDs); }, []);
  const set = <K extends keyof RuleForm>(k: K, v: RuleForm[K]) => { setF((x) => ({ ...x, [k]: v })); setChecked(null); }; // another rule is not the one that was checked
  const group = groups.find((g) => g.id === f.group);
  const run = async (kind: "check" | "create") => {
    const bad = checkRule(f); if (bad) { setErr(bad); return; }
    setBusy(kind); setErr(null);
    try {
      if (kind === "check") { await api.checkRule(ruleInput(f)); setChecked({ ok: true, group: group?.name ?? "" }); }
      else onDone(await api.createRule(ruleInput(f)) as unknown as Rule);
    } catch (e) { setErr({ field: "", text: said(e).text }); } finally { setBusy(""); }
  };
  const at = (k: string) => (err?.field === k ? err.text : undefined);
  return (
    <Dialog open onClose={onClose} title="New alert rule" description="A rule watches one query and says when it is bad. Check it first: the server looks it over and nothing is saved. Who gets told is decided by the routing policy, not by the rule."
      actions={<><Button variant="ghost" onClick={onClose} disabled={!!busy}>Cancel</Button><Button variant="outline" loading={busy === "check"} onClick={() => void run("check")} data-testid="rule-check">Check rule</Button>{!checked && <span class="al-note" id="al-create-why" data-testid="rule-create-why">Check the rule first.</span>}<Button loading={busy === "create"} disabled={!checked} aria-describedby={!checked ? "al-create-why" : undefined} onClick={() => void run("create")} data-testid="rule-create">Create rule</Button></>}>
      <div class="al-form" data-testid="rule-form">
        <Select label="Group" value={f.group} onChange={(e: Event) => set("group", (e.target as HTMLSelectElement).value)} error={at("group")} options={groups.map((g) => ({ value: g.id, label: g.name }))} data-testid="rule-group" />
        <Input label="Name" value={f.name} onInput={(e: Event) => set("name", (e.target as HTMLInputElement).value)} error={at("name")} maxLength={80} data-testid="rule-name" />
        {ds.length ? <Select label="Data source" value={f.datasource} onChange={(e: Event) => set("datasource", (e.target as HTMLSelectElement).value)} error={at("datasource")} options={[{ value: "", label: "Choose..." }, ...ds.map((d) => ({ value: d.name, label: d.name }))]} data-testid="rule-datasource" />
          : <Input label="Data source" value={f.datasource} onInput={(e: Event) => set("datasource", (e.target as HTMLInputElement).value)} error={at("datasource")} data-testid="rule-datasource" />}
        <div class="nb-field"><label class="nb-label" for="al-q">Query</label>
          <textarea id="al-q" class="nb-input al-area al-mono" rows={3} value={f.query} onInput={(e: Event) => set("query", (e.target as HTMLTextAreaElement).value)} aria-invalid={at("query") ? "true" : undefined} data-testid="rule-query" />
          {at("query") && <span class="nb-error" role="alert">{at("query")}</span>}</div>
        <fieldset class="al-set"><legend>Alert when</legend>
          <div class="al-row">
            {f.op !== "absent" && <Select label="Measure" value={f.reduce} onChange={(e: Event) => set("reduce", (e.target as HTMLSelectElement).value)} options={REDUCE_CHOICES.map(([v, l]) => ({ value: v, label: l }))} data-testid="rule-reduce" />}
            <Select label="Condition" value={f.op} onChange={(e: Event) => set("op", (e.target as HTMLSelectElement).value)} options={OP_CHOICES.map(([v, l]) => ({ value: v, label: l }))} data-testid="rule-op" />
            {f.op !== "absent" && <Input label="Limit" inputMode="decimal" value={f.value} onInput={(e: Event) => set("value", (e.target as HTMLInputElement).value)} error={at("value")} data-testid="rule-value" />}
          </div>
          <div class="al-row">
            {f.op !== "absent" && <Select label="Over" value={f.window} onChange={(e: Event) => set("window", (e.target as HTMLSelectElement).value)} options={WINDOW_CHOICES.map(([v, l]) => ({ value: v, label: l }))} data-testid="rule-window" />}
            <Select label="Wait before alerting" value={f.for} onChange={(e: Event) => set("for", (e.target as HTMLSelectElement).value)} options={FOR_CHOICES.map(([v, l]) => ({ value: v, label: l }))} data-testid="rule-for" />
            <Select label="Severity" value={f.severity} onChange={(e: Event) => set("severity", (e.target as HTMLSelectElement).value)} options={[{ value: "info", label: "Info" }, { value: "warning", label: "Warning" }, { value: "critical", label: "Critical" }]} data-testid="rule-severity" />
          </div>
        </fieldset>
        <label class="al-check"><input type="checkbox" checked={f.draft} onChange={(e) => set("draft", (e.target as HTMLInputElement).checked)} data-testid="rule-draft" /><span>Save as a draft: it is never checked until you turn it on.</span></label>
        <p class="al-note" data-testid="rule-routing-note">Who gets told is decided by the routing, not by the rule. {admin ? <Button variant="ghost" size="sm" onClick={() => go("/access/notifications")} data-testid="rule-go-notifications">Channels and routing in Access</Button> : "An administrator sets the channels and the routing."}</p>
        {checked && <div data-testid="rule-checked"><Alert tone="success" title="The server accepts this rule"><span>{f.draft ? "It would be saved as a draft." : `It would be added to "${checked.group}" and wait for that group to be approved before it is ever checked.`} Nothing was saved and no query was run. {conditionText({ condition: ruleInput(f).condition, for: f.for })}.</span></Alert></div>}
        {err && !err.field && <p class="al-err" role="alert" data-testid="rule-error">{err.text}</p>}
      </div>
    </Dialog>
  );
}

function GroupDialog({ api, go, admin, onClose, onDone }: { api: Api; go: (path: string) => void; admin?: boolean; onClose: () => void; onDone: (g: Group) => void }) {
  const [name, setName] = useState(""); const [interval, setInterval_] = useState("1m"); const [identity, setIdentity] = useState(""); const [shared, setShared] = useState(false);
  const [ids, setIds] = useState<Identity[] | null>(null);
  const [err, setErr] = useState<{ field: string; text: string } | null>(null); const [busy, setBusy] = useState(false);
  useEffect(() => { api.identities().then((l) => { const a = alertIdentities(l); setIds(a); if (a.length === 1) setIdentity(a[0].id); }, () => setIds([])); }, []);
  const at = (k: string) => (err?.field === k ? err.text : undefined);
  const run = async () => {
    const bad = checkGroup(name, interval, identity); if (bad) { setErr(bad); return; }
    setBusy(true); setErr(null);
    try { const g = { name: name.trim(), interval, identity, ...(shared ? { shared: true } : {}) }; await api.checkGroup(g); onDone(await api.createGroup(g)); }
    catch (e) { setErr({ field: "", text: said(e).text }); } finally { setBusy(false); }
  };
  return (
    <Dialog open onClose={onClose} title="New rule group" description="A group holds rules that are checked together, on one schedule, as one service identity. Nothing runs until an administrator approves the group."
      actions={<><Button variant="ghost" onClick={onClose} disabled={busy}>Cancel</Button><Button loading={busy} disabled={!!ids && !ids.length} onClick={() => void run()} data-testid="group-create">Create group</Button></>}>
      <div class="al-form" data-testid="group-form">
        <Input label="Name" value={name} maxLength={80} onInput={(e: Event) => setName((e.target as HTMLInputElement).value)} error={at("name")} data-testid="group-name" />
        <Select label="Check" value={interval} onChange={(e: Event) => setInterval_((e.target as HTMLSelectElement).value)} options={INTERVALS.map(([v, l]) => ({ value: v, label: l }))} error={at("interval")} data-testid="group-interval" />
        {!ids ? <Skeleton lines={1} /> : ids.length ? <Select label="Runs as" hint="The checks use this identity's rights to read data, not yours." value={identity} onChange={(e: Event) => setIdentity((e.target as HTMLSelectElement).value)} error={at("identity")} options={[{ value: "", label: "Choose..." }, ...ids.map((i) => ({ value: i.id, label: i.name }))]} data-testid="group-identity" />
          : <div data-testid="group-no-identity"><Alert tone="warning" title="There is no service identity for alerts yet"><span>A group runs as a service identity made for alerts, with only the data sources its rules read. An administrator creates one in Access, with the purpose "alert". <Button variant="ghost" size="sm" onClick={() => go("/access/identities")} data-testid="group-go-access">Open Access</Button></span></Alert></div>}
        {cannotQuery(ids?.find((i) => i.id === identity)) && <Alert tone="warning" title="This identity could never check a rule"><span data-testid="group-identity-cannot-query">{cannotQuery(ids?.find((i) => i.id === identity))}, so the rules of this group could never be checked. In Access, give it "Run queries" and the data sources its rules read, or choose another identity.</span></Alert>}
        {admin && <label class="al-check"><input type="checkbox" checked={shared} onChange={(e) => setShared((e.target as HTMLInputElement).checked)} data-testid="group-shared" /> Share with every administrator: a workspace group, so another administrator sees it, its alerts and its approval. This does not share the service identity it runs as: to approve the group, another administrator must also be allowed to use that identity (its owner shares it under Access).</label>}
        {err && !err.field && <p class="al-err" role="alert" data-testid="group-error">{err.text}</p>}
      </div>
    </Dialog>
  );
}

function RulesTab({ data, can, api, reload, openNew, go }: { data: Data; can: Can; api: Api; reload: () => void; openNew?: Partial<RuleForm>; go: (path: string) => void }) {
  const [editor, setEditor] = useState<Partial<RuleForm> | null>(openNew ?? null);
  const [pause, setPause] = useState<Group | null>(null);
  const [newGroup, setNewGroup] = useState(false);
  const [idents, setIdents] = useState<Identity[] | null>(null);
  useEffect(() => { api.identities().then(setIdents, () => setIdents([])); }, [data.groups.length]);
  const [hist, setHist] = useState<Rule | null>(null);
  const [last, setLast] = useState<Record<string, string>>({}); // X25.p14-7, R101-03: job id -> when that job last ran successfully
  const jobKey = data.groups.map((g) => (g.schedule?.state === "scheduled" ? g.schedule.jobId ?? "" : "")).join(",");
  useEffect(() => { let live = true; const ids = new Set(data.groups.filter((g) => g.schedule?.state === "scheduled" && g.schedule.jobId).map((g) => g.schedule!.jobId!)); setLast((m) => Object.fromEntries(Object.entries(m).filter(([k]) => ids.has(k)))); for (const id of ids) void api.lastChecked(id).then((t) => { if (live && t) setLast((m) => ({ ...m, [id]: t })); }); return () => { live = false; }; }, [jobKey]);
  const [msg, setMsg] = useState(""); const [err, setErr] = useState("");
  const resume = async (g: Group) => { setErr(""); try { await api.resume(g.id); reload(); } catch (e) { setErr(said(e).text); } };
  return (
    <div class="al-stack" data-testid="tab-rules">
      <div class="al-bar"><p class="al-note">Rules are checked in groups. A group runs as a service identity and is approved by a person before any of its rules runs.</p>
        {can.write && <div class="al-acts">{can.admin && <Button variant="ghost" onClick={() => go("/access/notifications")} data-testid="go-notifications">Where alerts go</Button>}<Button variant="outline" onClick={() => { setMsg(""); setNewGroup(true); }} data-testid="group-new">New group</Button><Button onClick={() => { setMsg(""); setEditor({}); }} disabled={!data.groups.length} aria-describedby={data.groups.length ? undefined : "al-rule-off"} data-testid="rule-new">New rule</Button></div>}</div>
      {can.write && !data.groups.length && <p class="al-note" id="al-rule-off" data-testid="rule-off">{newRuleOff(data.groups)}</p>}
      {msg && <p class="al-ok" role="status" data-testid="rule-done">{msg}</p>}
      <Err e={err} id="rules-error" />
      {!data.groups.length ? <div data-testid="rules-empty"><EmptyState icon="alert-triangle" title="No rule groups yet" description={can.write ? "A group holds rules that are checked together on one schedule, as one service identity. Create the first one with New group." : "A group holds rules that are checked together on one schedule. A person with the right to change alerts creates it."} /></div> : data.groups.map((g) => {
        const gs = groupState(g.state, g.schedule, g, g.name, { onJobs: !!g.schedule?.jobId && data.hidden.has(g.schedule.jobId) }), rs = data.rules.filter((r) => r.group === g.id), need = needsApproval(g);
        return (
          <section class="al-group" key={g.id} data-testid="group" data-id={g.id} data-state={g.state} aria-label={`Group ${g.name}`}>
            <div class="al-ghead">
              <div><h3 class="al-h3">{g.name}</h3><span class="al-sub">Every {g.interval}, runs as {identityLabel(idents, g.identity)}</span>{g.access && <span class="al-sub" data-testid="group-scope"><Badge>{g.access.workspace ? "Shared with every administrator" : g.access.ownedByMe ? "Private to you" : "Shared with you"}</Badge></span>}</div>
              <div class="al-acts"><Badge tone={gs.tone} dot>{gs.label}</Badge>
                {can.admin && need && mayEdit(g) && !g.hiddenRules && <Button size="sm" onClick={() => go(`/access/approvals?group=${encodeURIComponent(g.id)}`)} aria-label={`Review and approve in Access: ${g.name}`} data-testid={`approve-${g.id}`}>Review and approve in Access</Button>}
                {can.write && mayEdit(g) && groupChecks(g) && <Button size="sm" variant="outline" onClick={() => setPause(g)} aria-label={`Pause ${g.name}`} data-testid={`pause-${g.id}`}>Pause</Button>}
                {can.write && mayEdit(g) && g.state === "paused" && <Button size="sm" variant="outline" onClick={() => void resume(g)} aria-label={`Resume ${g.name}`} data-testid={`resume-${g.id}`}>Resume</Button>}</div>
            </div>
            <p class="al-note" data-testid="group-text">{gs.text}{g.lagging ? " The last check skipped queries because the workspace was over its evaluation budget." : ""}{need && !can.admin ? " An administrator has to approve." : ""}{g.hiddenRules ? ` ${g.hiddenRules} of its ${rs.length + g.hiddenRules} rule${rs.length + g.hiddenRules === 1 ? "" : "s"} ${g.hiddenRules === 1 ? "is" : "are"} not shared with you.` : ""}{!mayEdit(g) ? " You can look at this group but not change it." : ""}</p>
            {g.schedule?.state === "scheduled" && g.schedule.jobId && last[g.schedule.jobId] && <p class="al-note" data-testid="last-checked">Last checked {stamp(last[g.schedule.jobId])}.</p>}
            {need && can.admin && <p class="al-note" data-testid="approve-why">Approving is decided in Access, not here: it sets who the checks run as and lets the queries run on their own, so it needs you signed in as an administrator.</p>}
            {!rs.length ? <p class="al-note" data-testid="group-empty">No rules in this group yet.</p> : (
              <div class="al-scroll al-cards" tabIndex={0} role="region" aria-label={`Rules of ${g.name}`}>
                <table class="al-table"><caption class="nb-sr">Rules of {g.name}</caption>
                  <thead><tr><th scope="col">Rule</th><th scope="col">State</th><th scope="col">Severity</th><th scope="col"><span class="nb-sr">Actions</span></th></tr></thead>
                  <tbody>{rs.map((r) => { const s = !groupChecks(g) && (r.state === "active") ? { label: "Not checked", tone: "warning" as const } : ruleState(r.state); return ( // X25.p15-3: "Active" only while something checks the group
                    <tr key={r.id} data-testid="rule-row" data-id={r.id}>
                      <th scope="row" class="al-name">{r.name}<span class="al-sub">{conditionText(r)}</span></th>
                      <td data-label="State"><Badge tone={s.tone} dot>{s.label}</Badge></td>
                      <td data-label="Severity"><Badge tone={(SEVERITY[r.severity ?? "warning"] ?? "neutral") as never}>{r.severity ?? "warning"}</Badge></td>
                      <td class="al-acts"><Button size="sm" variant="ghost" onClick={() => setHist(r)} aria-label={`History of ${r.name}`} data-testid={`rule-history-${r.id}`}>History</Button></td>
                    </tr>); })}</tbody>
                </table>
              </div>)}
          </section>);
      })}
      {newGroup && <GroupDialog api={api} go={go} admin={can.admin} onClose={() => setNewGroup(false)} onDone={(g) => { setNewGroup(false); setMsg(`Group "${g.name}" was created. It waits for an administrator to approve it before anything is checked.`); reload(); }} />}
      {editor && <RuleDialog groups={data.groups} api={api} start={editor} admin={can.admin} go={go} onClose={() => setEditor(null)} onDone={(r) => { setEditor(null); setMsg(`Rule "${r.name}" was created. ${r.state === "draft" ? "It is a draft." : "It runs once its group is approved."}`); reload(); }} />}
      {pause && <PauseDialog group={pause} api={api} onClose={() => setPause(null)} onDone={() => { setPause(null); reload(); }} />}
      {hist && <HistoryDialog rule={hist} api={api} onClose={() => setHist(null)} />}
    </div>
  );
}

// ---------- silences ----------

function SilenceDialog({ rules, api, onClose, onDone }: { rules: Rule[]; api: Api; onClose: () => void; onDone: () => void }) {
  const [rule, setRule] = useState(""); const [key, setKey] = useState(""); const [value, setValue] = useState("");
  const [reason, setReason] = useState(""); const [hours, setHours] = useState(4);
  const [scope, setScope] = useState<Silence | null>(null); const [err, setErr] = useState<{ field: string; text: string } | null>(null); const [busy, setBusy] = useState<"" | "check" | "create">("");
  const input = () => ({ reason: reason.trim(), startsAt: new Date().toISOString(), endsAt: new Date(Date.now() + hours * 3600_000).toISOString(), matchers: !rule && key.trim() ? [{ key: key.trim(), op: "=" as const, value: value.trim() }] : [], ...(rule ? { ruleIds: [rule] } : {}) });
  const run = async (kind: "check" | "create") => {
    const bad = checkSilence(reason, hours, rule ? [rule] : [], key, value); if (bad) { setErr(bad); return; }
    setBusy(kind); setErr(null);
    try { if (kind === "check") setScope(await api.checkSilence(input())); else { await api.createSilence(input()); onDone(); } }
    catch (e) { setErr({ field: "", text: said(e).text }); } finally { setBusy(""); }
  };
  const changed = (f: () => void) => { f(); setScope(null); };
  const at = (k: string) => (err?.field === k ? err.text : undefined);
  const reach = scope?.scope ?? scope?.ruleIds ?? [];
  return (
    <Dialog open onClose={onClose} title="Mute notifications" description="A silence stops people being notified for a while. The rule is still checked, the alert still shows here and its history is kept. It always has a reason and an end."
      actions={<><Button variant="ghost" onClick={onClose} disabled={!!busy}>Cancel</Button><Button variant="outline" loading={busy === "check"} onClick={() => void run("check")} data-testid="silence-check">See what it mutes</Button><Button loading={busy === "create"} disabled={!scope} onClick={() => void run("create")} data-testid="silence-create">Mute</Button></>}>
      <div class="al-form" data-testid="silence-form">
        <Select label="Rule" value={rule} onChange={(e: Event) => changed(() => setRule((e.target as HTMLSelectElement).value))} options={[{ value: "", label: "Choose by label instead" }, ...rules.map((r) => ({ value: r.id, label: r.name }))]} error={at("rule")} data-testid="silence-rule" />
        {!rule && <div class="al-row"><Input label="Label" value={key} onInput={(e: Event) => changed(() => setKey((e.target as HTMLInputElement).value))} data-testid="silence-key" /><Input label="Equals" value={value} onInput={(e: Event) => changed(() => setValue((e.target as HTMLInputElement).value))} data-testid="silence-value" /></div>}
        <Select label="For" value={String(hours)} onChange={(e: Event) => changed(() => setHours(Number((e.target as HTMLSelectElement).value)))} options={SILENCE_HOURS.map(([h, l]) => ({ value: String(h), label: l }))} data-testid="silence-hours" />
        <div class="nb-field"><label class="nb-label" for="al-sr">Why</label><textarea id="al-sr" class="nb-input al-area" value={reason} maxLength={200} onInput={(e: Event) => changed(() => setReason((e.target as HTMLTextAreaElement).value))} aria-invalid={at("reason") ? "true" : undefined} data-testid="silence-reason" />
          {at("reason") && <span class="nb-error" role="alert">{at("reason")}</span>}</div>
        {scope && <div data-testid="silence-scope"><Alert tone={scope.broad ? "warning" : "info"} title={reach.length ? `It would mute notifications of ${reach.length} rule${reach.length === 1 ? "" : "s"}` : "It would not mute any rule you can change"}>
          <span>{reach.slice(0, 5).map((id) => nameOf(rules, id)).join(", ")}{reach.length > 5 ? ` and ${reach.length - 5} more` : ""}. {scope.broad ? "This is a broad silence: it needs an alert administrator." : "Nothing is saved yet."}</span></Alert></div>}
        {err && !err.field && <p class="al-err" role="alert" data-testid="silence-error">{err.text}</p>}
      </div>
    </Dialog>
  );
}

function SilencesTab({ data, can, api, reload }: { data: Data; can: Can; api: Api; reload: () => void }) {
  const [open, setOpen] = useState(false); const [err, setErr] = useState(""); const [busy, setBusy] = useState("");
  const end = async (s: Silence) => { setBusy(s.id); setErr(""); try { await api.expireSilence(s.id); reload(); } catch (e) { setErr(said(e).text); } finally { setBusy(""); } };
  const list = [...data.silences].sort((a, b) => Number(b.active) - Number(a.active) || b.endsAt.localeCompare(a.endsAt));
  return (
    <div class="al-stack" data-testid="tab-silences">
      <div class="al-bar"><p class="al-note">A silence mutes notifications only. Checking, state and history carry on.</p>
        {can.silence && <Button onClick={() => setOpen(true)} data-testid="silence-new">Mute notifications</Button>}</div>
      <Err e={err} id="silences-error" />
      {!list.length ? <div data-testid="silences-empty"><EmptyState icon="alert-triangle" title="No silences" description="Nothing is muted. Expired silences stay in this list for 30 days." /></div> : (
        <ul class="al-plain al-silences" data-testid="silences">{list.map((s) => (
          <li key={s.id} data-testid="silence" data-active={String(s.active)}>
            <div><Badge tone={s.active ? "warning" : "neutral"} dot>{s.active ? `Muting, ends ${until(s.endsAt)}` : "Ended"}</Badge> {s.broad && <Badge tone="danger">Broad</Badge>}
              <p class="al-name2">{s.reason}</p>
              <p class="al-note">{(s.scope ?? s.ruleIds ?? []).map((id) => nameOf(data.rules, id)).join(", ") || s.matchers.map((m) => `${m.key}${m.op}${m.value}`).join(", ")} by {s.createdBy}, until {stamp(s.endsAt)}</p></div>
            {can.silence && s.active && <Button size="sm" variant="outline" loading={busy === s.id} onClick={() => void end(s)} aria-label={`End silence: ${s.reason}`} data-testid={`silence-end-${s.id}`}>End now</Button>}
          </li>))}</ul>)}
      {open && <SilenceDialog rules={data.rules} api={api} onClose={() => setOpen(false)} onDone={() => { setOpen(false); reload(); }} />}
    </div>
  );
}

// ---------- the page ----------

export function AlertingApp({ api, tab: first, query, go }: { api: Api; tab: string; query?: URLSearchParams; go: (path: string) => void }) {
  const [can, setCan] = useState<Can | null>(null);
  const [tab, setTab] = useState(TABS.includes(first) ? first : first === "new" ? "rules" : "alerts");
  useEffect(() => { void api.can().then(setCan); }, []);
  const { d, err, loading, reload } = useData(api, can ?? { read: false, write: false, silence: false, admin: false });
  const start = first === "new" && query ? prefill(query) : undefined;
  return (
    <div class="al-page" data-testid="alerting">
      <PageHeader title="Alerting" description="See what is firing, who is looking at it, and which rules watch your data." actions={<HelpLink topic="alerting" section="alerts" />} />
      {!can ? <div data-testid="loading"><Skeleton lines={4} /></div>
        : !can.read ? <div data-testid="no-access"><Alert tone="warning" title="This extension may not read alerts"><span>It was installed without the right to see alert rules and states. An administrator can change that under Extensions.</span></Alert></div>
        : err ? <ErrorState title="Could not load alerts" message={err.text} retryAfter={err.retryAfter} onRetry={() => void reload()} retrying={loading} testId="load-error" />
        : !d ? <div data-testid="loading"><Skeleton lines={5} /></div>
        : (
          <>
            {!can.write && <p class="al-note" data-testid="read-only">{can.roleLimited ? "You can see alerts here but not change anything: your role is read only. An administrator can give you a role that may acknowledge, mute and edit rules." : "You can see alerts here but not change anything: acknowledging, muting and editing rules are switched off for Alerting in this workspace. An administrator can switch them on under Extensions."}</p>}
            <Tabs label="Alerting" value={tab} onChange={setTab} tabs={[
              { id: "alerts", label: d.instances.some((i) => i.state === "firing") ? `Alerts (${d.instances.filter((i) => i.state === "firing").length})` : "Alerts", content: <AlertsTab data={d} can={can} api={api} reload={() => void reload(true)} go={go} toTab={setTab} /> },
              { id: "rules", label: "Rules", content: <RulesTab data={d} can={can} api={api} reload={() => void reload(true)} openNew={start} go={go} /> },
              { id: "silences", label: "Silences", content: <SilencesTab data={d} can={can} api={api} reload={() => void reload(true)} /> },
            ]} />
          </>
        )}
    </div>
  );
}
