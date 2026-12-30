// The Workflows page: the list with the last run of each workflow, and one workflow with Edit, Run, Runs and Who can run it.
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { Alert, Badge, Button, Dialog, EmptyState, Icon, PageHeader, Skeleton, Tabs } from "@nebula/ui";
import { ErrorState } from "@nebula/ui/data";
import { HelpLink } from "../../../_shared/src/help-link";
import { ago } from "../../../_shared/src/ago";
import { Editor } from "./editor";
import { History, RunBadge, RunView, StartForm } from "./run";
import { Who } from "./who";
import { wfPath, blankWorkflow, can, clone, plainProblem, said, slugify, tidyProblems, type Access, type Def, type Path, type Plain, type Said } from "./model";
import type { Api, DataSourceRef, RunRec, WorkflowRow } from "./store";

export type Tab = "edit" | "run" | "runs" | "who";
/** Edits that are not saved yet, kept while the person moves between the tabs (each tab is its own route and mounts the page again). */
export interface Draft { def: Def; version: number; saved: string }
export type Drafts = Map<string, Draft>;
export interface Nav { go: (path: string) => void }

// ---------- list ----------

export function WorkflowList({ api, nav }: { api: Api; nav: Nav }) {
  const [rows, setRows] = useState<WorkflowRow[] | null>(null);
  const [last, setLast] = useState<Record<string, RunRec | null>>({});
  const [err, setErr] = useState<Said | null>(null);
  const [loading, setLoading] = useState(false);
  const load = async () => {
    setLoading(true); setErr(null);
    try {
      const list = await api.list(); setRows(list);
      // the last run of each workflow, a few at a time
      for (let i = 0; i < list.length; i += 6) {
        const part = list.slice(i, i + 6);
        const got = await Promise.all(part.map((w) => api.lastRun(w.id).catch(() => null)));
        setLast((o) => ({ ...o, ...Object.fromEntries(part.map((w, k) => [w.id, got[k]])) }));
      }
    } catch (e) { setErr(said(e)); } finally { setLoading(false); }
  };
  useEffect(() => { void load(); }, []);
  const create = <Button onClick={() => nav.go("/workflows/new")} data-testid="wf-new"><Icon name="plus" size={14} />New workflow</Button>;
  return (
    <div class="wf-page" data-testid="workflows">
      <PageHeader title="Workflows" description="Chain queries, reshaping, writes and refreshes into steps that run on their own, and follow how each run went." actions={<><HelpLink topic="workflows" section="list" />{rows && rows.length > 0 && create}</>} />
      {err ? <ErrorState title="Could not load workflows" message={err.text} retryAfter={err.retryAfter} onRetry={() => void load()} retrying={loading} testId="load-error" />
        : !rows ? <div data-testid="loading"><Skeleton lines={5} /></div>
        : !rows.length ? <div data-testid="empty"><EmptyState icon="bolt" title="No workflows yet" description="A workflow is a list of steps: ask a data source a question, reshape the rows, save them, then refresh a dashboard. Start with one step and add more." actions={create} /></div>
        : (
          <div class="wf-scroll wf-cards" tabIndex={0} role="region" aria-label="Workflows">
            <table class="wf-table" data-testid="wf-table"><caption class="nb-sr">Workflows and how their last run went</caption>
              <thead><tr><th scope="col">Workflow</th><th scope="col">Runs as</th><th scope="col">Last run</th><th scope="col"><span class="nb-sr">Actions</span></th></tr></thead>
              <tbody>{rows.map((w) => { const r = last[w.id]; return (
                <tr key={w.id} data-testid="wf-row" data-id={w.id}>
                  <th scope="row" class="wf-name"><a href={wfPath(w.id)} onClick={(e) => { e.preventDefault(); nav.go(wfPath(w.id)); }} data-testid={`wf-open-${w.id}`}>{w.title || w.id}</a><span class="wf-id">{w.id}</span></th>
                  <td data-label="Runs as">{w.runAs === "creator" ? "Its creator" : w.runAs === "service" ? "A service" : "Whoever starts it"}</td>
                  <td data-label="Last run" data-testid={`wf-last-${w.id}`}>{r === undefined ? <span class="wf-note">Checking...</span> : r ? <><RunBadge state={r.state} /> <span class="wf-note">{ago(r.startedAt ?? r.createdAt)}</span></> : <span class="wf-note">Not run yet</span>}</td>
                  <td class="wf-acts" data-label=""><Button size="sm" variant="outline" onClick={() => nav.go(wfPath(w.id, "run"))} aria-label={`Run ${w.title || w.id}`} data-testid={`wf-run-${w.id}`}>Run</Button><Button size="sm" variant="ghost" onClick={() => nav.go(wfPath(w.id))} aria-label={`Edit ${w.title || w.id}`}>Edit</Button></td>
                </tr>); })}</tbody>
            </table>
          </div>
        )}
    </div>
  );
}

// ---------- one workflow ----------

function RunOnly({ api, id, runId, nav }: { api: Api; id: string; runId: string; nav: Nav }) {
  const [text, setText] = useState("{}");
  const [err, setErr] = useState<Said | null>(null);
  const [busy, setBusy] = useState(false);
  const go = async (e: Event) => {
    e.preventDefault(); setErr(null);
    let params: Record<string, unknown>;
    try { const v = JSON.parse(text || "{}"); if (!v || typeof v !== "object" || Array.isArray(v)) throw new Error("x"); params = v; } catch { setErr({ code: "", status: 0, text: "Parameters are a JSON object, like {\"service\": \"api\"}." }); return; }
    setBusy(true);
    try { const r = await api.start(id, params); nav.go(wfPath(id, "run", r.id)); } catch (x) { setErr(said(x)); } finally { setBusy(false); }
  };
  return (
    <div class="wf-page" data-testid="run-only">
      <PageHeader title={id} description="You can run this workflow but not open its steps." actions={<><Button variant="ghost" size="sm" onClick={() => nav.go("/workflows")}><Icon name="chevron-left" size={14} />All workflows</Button><HelpLink topic="workflows" section="who" /></>} />
      <form class="wf-start" onSubmit={(e) => void go(e)} noValidate>
        <div class="nb-field wf-wide"><label class="nb-label" for="wf-ro-p">Parameters (optional, JSON)</label>
          <textarea id="wf-ro-p" class="nb-input wf-area wf-mono" rows={3} value={text} onInput={(e: Event) => setText((e.target as HTMLTextAreaElement).value)} data-testid="run-only-params" />
          <span class="nb-hint">Ask the person who owns the workflow which parameters it takes.</span></div>
        {err && <p class="wf-err" role="alert" data-testid="start-error">{err.text}</p>}
        <div class="wf-row"><Button type="submit" loading={busy} data-testid="run-start"><Icon name="send" size={14} />Run now</Button></div>
      </form>
      {runId && <RunView api={api} runId={runId} canCancel />}
    </div>
  );
}

export function WorkflowPage({ api, id, tab, runId, nav, drafts }: { api: Api; id: string; tab: Tab; runId: string; nav: Nav; drafts: Drafts }) {
  const isNew = id === "new";
  const key = id;
  const [def, setDef] = useState<Def | null>(() => drafts.get(key)?.def ?? (isNew ? blankWorkflow() : null));
  const [version, setVersion] = useState(() => drafts.get(key)?.version ?? 0);
  const [saved, setSaved] = useState(() => drafts.get(key)?.saved ?? (isNew ? JSON.stringify(blankWorkflow()) : ""));
  const [access, setAccess] = useState<Access | null>(null);
  const [loadErr, setLoadErr] = useState<Said | null>(null);
  const [problems, setProblems] = useState<Plain[]>([]);
  const [checking, setChecking] = useState(false);
  const [sel, setSel] = useState<Path | null>(null);
  const [etab, setEtab] = useState("steps");
  const [saveErr, setSaveErr] = useState<Said | null>(null);
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const [del, setDel] = useState(false);
  const [starting, setStarting] = useState(false);
  const [startErr, setStartErr] = useState<Said | null>(null);
  const [tick, setTick] = useState(0);
  const [going, setGoing] = useState(false);
  const [ds, setDs] = useState<DataSourceRef[]>([]);
  const dirty = !!def && JSON.stringify(def) !== saved;
  useEffect(() => { if (def) drafts.set(key, { def, version, saved }); }, [def, version, saved]);

  const load = async () => {
    setLoadErr(null);
    try {
      const w = await api.get(id);
      const d = clone((w.definition ?? {}) as Def);
      setVersion(w.version);
      if (!drafts.get(key)) { setDef(d); setSaved(JSON.stringify(d)); }
    } catch (e) { setLoadErr(said(e)); }
  };
  useEffect(() => {
    if (!isNew) { void load(); api.access(id).then(setAccess).catch(() => setAccess({ mine: [] })); }
    else setAccess({ mine: ["read", "write"] });
    void api.datasources().then(setDs);
  }, [id]);

  // validation as you type (after a short pause), by the server
  const seq = useRef(0);
  useEffect(() => {
    if (!def) return;
    const my = ++seq.current; setChecking(true);
    const t = setTimeout(() => { api.validate(def).then((ps) => { if (my === seq.current) { setProblems(tidyProblems(ps.map((p) => plainProblem(p, def)), def)); setChecking(false); } }).catch((e) => { if (my === seq.current) { setChecking(false); setProblems([{ code: "", text: said(e).text, detail: "", path: "/", step: null, field: "" }]); } }); }, 400);
    return () => clearTimeout(t);
  }, [def]);

  const canWrite = isNew || can(access, "write"), canRun = can(access, "execute");
  const change = (d: Def) => { setNote(""); setSaveErr(null); setDef(d); };
  const save = async () => {
    if (!def) return;
    setBusy(true); setSaveErr(null); setNote("");
    try {
      if (isNew) {
        const w = await api.create(def); drafts.delete(key); drafts.delete(w.id); nav.go(wfPath(w.id));
      } else {
        const w = await api.update(id, def, version);
        const d = clone((w.definition ?? def) as Def);
        setVersion(w.version); setDef(d); setSaved(JSON.stringify(d));
        const as = ((d.run as Record<string, unknown> | undefined)?.as ?? {}) as { kind?: string };
        setNote(as.kind === "creator" ? "Saved. If the steps changed, the stored approval needs approving again (Who can run it)." : "Saved.");
        setTick((n) => n + 1);
      }
    } catch (e) { setSaveErr(said(e)); } finally { setBusy(false); }
  };
  const remove = async () => {
    setBusy(true); setSaveErr(null);
    try { await api.remove(id); drafts.delete(key); nav.go("/workflows"); } catch (e) { setSaveErr(said(e)); setDel(false); } finally { setBusy(false); }
  };
  const start = async (params: Record<string, unknown>) => {
    setStarting(true); setStartErr(null);
    try { const r = await api.start(id, params); nav.go(wfPath(id, "run", r.id)); } catch (e) { setStartErr(said(e)); } finally { setStarting(false); }
  };

  // someone who may run it but not open it (the Run permission does not include reading the definition): a plain start box
  if (loadErr && loadErr.status === 404 && !isNew && canRun) return <RunOnly api={api} id={id} runId={runId} nav={nav} />;
  if (loadErr) return <div class="wf-page"><PageHeader title="Workflow" /><ErrorState title="Could not open this workflow" message={loadErr.text} retryAfter={loadErr.retryAfter} onRetry={() => void load()} testId="load-error" /><Button variant="outline" onClick={() => nav.go("/workflows")}>Back to the list</Button></div>;
  if (!def) return <div class="wf-page" data-testid="loading"><Skeleton lines={6} /></div>;

  const blocking = problems.length > 0;
  // a new workflow does not open red: problems show once the person has typed something (P9-02)
  const hideProblems = isNew && !dirty;
  const title = String(def.title || (isNew ? "New workflow" : id));
  const why = canRun ? "" : isNew ? "Save the workflow first." : "You cannot run this workflow. Someone who can share it needs to give you \"Can run it\" (see Who can run it).";
  const toTab = (t: string) => { if (t === "edit") nav.go(isNew ? "/workflows/new" : wfPath(id)); else nav.go(wfPath(id, t)); };
  const tabs = isNew ? [{ id: "edit", label: "Edit", content: null as unknown }] : [
    { id: "edit", label: "Edit" }, { id: "run", label: "Run" }, { id: "runs", label: "Runs" }, { id: "who", label: "Who can run it" },
  ];
  const body = tab === "edit" ? (
    <Editor def={def} onChange={change} problems={hideProblems ? [] : problems} hidden={hideProblems} checking={checking} readOnly={!canWrite} isNew={isNew} datasources={ds} sel={sel} onSel={setSel} tab={etab} onTab={setEtab} />
  ) : tab === "run" ? (
    <div class="wf-runtab">
      {dirty && <Alert tone="info">You have unsaved changes. A run uses the last saved version.</Alert>}
      {startErr && <Alert tone="danger"><span data-testid="start-error">{startErr.text}</span></Alert>}
      <StartForm key={String(version)} going={going} def={def} canRun={canRun} busy={starting} onStart={(p) => void start(p)} why={why} />
      {runId && <RunView api={api} runId={runId} canCancel onState={setGoing} onChanged={() => setTick((n) => n + 1)} />}
    </div>
  ) : tab === "runs" ? (
    runId ? <RunView api={api} runId={runId} canCancel onBack={() => nav.go(wfPath(id, "runs"))} onChanged={() => setTick((n) => n + 1)} /> : <History api={api} id={id} refresh={tick} onOpen={(r) => nav.go(wfPath(id, "runs", r))} />
  ) : <Who api={api} id={id} def={def} access={access} onAccess={setAccess} canWrite={canWrite} version={version} dirty={dirty} />;
  return (
    <div class="wf-page" data-testid="workflow" data-id={id}>
      <PageHeader title={title}
        description={isNew ? "Name it, add steps, and save." : String(def.description || "")}
        actions={<><Button variant="ghost" size="sm" onClick={() => nav.go("/workflows")} data-testid="wf-back"><Icon name="chevron-left" size={14} />All workflows</Button><HelpLink topic="workflows" section="editor" />
          {tab === "edit" && canWrite && <>
            {dirty && <Badge tone="warning" dot><span data-testid="dirty">Unsaved changes</span></Badge>}
            <Button onClick={() => void save()} loading={busy} disabled={blocking || (!dirty && !isNew)} data-testid="wf-save" title={blocking ? "Fix the problems listed below first" : undefined}>{isNew ? "Create workflow" : "Save"}</Button>
            {!isNew && can(access, "delete") && <Button variant="danger" onClick={() => setDel(true)} data-testid="wf-delete"><Icon name="trash" size={14} />Delete</Button>}
          </>}</>} />
      {saveErr && <Alert tone="danger"><span data-testid="save-error">{saveErr.text}</span>{saveErr.status === 409 && <> <Button size="sm" variant="outline" onClick={() => { drafts.delete(key); setDef(null); void load(); }}>Reload</Button></>}</Alert>}
      {note && <Alert tone="success"><span data-testid="save-note">{note}</span></Alert>}
      {tab === "edit" && blocking && canWrite && (hideProblems ? <p class="wf-note" data-testid="save-blocked">Give the workflow a title to begin.{etab !== "settings" && <> <Button size="sm" variant="ghost" onClick={() => setEtab("settings")} data-testid="go-settings">Open Settings</Button></>}</p> : <p class="wf-note" data-testid="save-blocked">Saving is off until the problems below are fixed.</p>)}
      <Tabs label="Workflow" value={tab} onChange={toTab} tabs={tabs.map((t) => ({ id: t.id, label: t.label, content: t.id === tab ? <div class="wf-body">{body}</div> : null }))} />
      <Dialog open={del} onClose={() => setDel(false)} title="Delete this workflow?" description={`"${title}" is removed for everyone. Runs in progress are cancelled. Past runs are kept for a while, then removed.`}
        actions={<><Button variant="ghost" onClick={() => setDel(false)}>Keep it</Button><Button variant="danger" loading={busy} onClick={() => void remove()} data-testid="wf-delete-confirm">Delete workflow</Button></>} />
    </div>
  );
}
export { slugify };
