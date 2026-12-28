// Run tab (start with parameters, follow the run, per step status and output, cancel) and the run history.
import { useEffect, useRef, useState } from "preact/hooks";
import { Alert, Badge, Button, Checkbox, Dialog, EmptyState, Icon, Input, Select, Skeleton } from "@nebula/ui";
import { ago } from "../../../_shared/src/ago";
import { buildParams, duration, errorClass, initialValues, isDone, personName, runAsText, runState, said, startFields, triggerText, stepState, type Def, type Said } from "./model";
import { useDirectory } from "./names";
import type { Api, RunRec, StepOut, StepRec } from "./store";

export const RunBadge = ({ state }: { state?: string }) => { const s = runState(state); return <Badge tone={s.tone} dot>{s.label}</Badge>; };

// ---------- start form ----------

export function StartForm({ def, canRun, busy, onStart, why, going }: { def: Def; canRun: boolean; busy: boolean; going?: boolean; onStart: (params: Record<string, unknown>) => void; why: string }) {
  const fields = startFields(def);
  const [vals, setVals] = useState(() => initialValues(fields));
  const [errs, setErrs] = useState<Record<string, string>>({});
  const submit = (e: Event) => {
    e.preventDefault();
    const r = buildParams(fields, vals);
    setErrs(r.errors);
    if (!Object.keys(r.errors).length) onStart(r.params);
  };
  const set = (n: string, v: string | boolean) => setVals((o) => ({ ...o, [n]: v }));
  return (
    <form class="wf-start" onSubmit={submit} data-testid="start-form" noValidate>
      <p class="wf-note">This run acts as {runAsText(def)}.</p>
      {!fields.length && <p class="wf-note" data-testid="no-params">This workflow needs nothing from you to start.</p>}
      <div class="wf-fields">
        {fields.map((f) => {
          const id = `wf-p-${f.name}`, label = f.name + (f.required ? " (required)" : ""), err = errs[f.name], hint = f.description || f.hint || undefined;
          if (f.type === "boolean") return <Checkbox key={f.name} label={f.name} checked={vals[f.name] === true} data-testid={`param-${f.name}`} onChange={(e: Event) => set(f.name, (e.target as HTMLInputElement).checked)} />;
          if (f.options) return <Select key={f.name} id={id} label={label} value={String(vals[f.name])} error={err} hint={hint} data-testid={`param-${f.name}`} options={[...(f.required ? [] : [{ value: "", label: "(none)" }]), ...f.options.map((o) => ({ value: o, label: o }))]} onChange={(e: Event) => set(f.name, (e.target as HTMLSelectElement).value)} />;
          if (f.type === "string[]" || f.type === "object") {
            return (
              <div class="nb-field wf-wide" key={f.name}><label class="nb-label" for={id}>{label}</label>
                <textarea id={id} class="nb-input wf-area" rows={3} value={String(vals[f.name])} data-testid={`param-${f.name}`} aria-invalid={err ? "true" : undefined} aria-describedby={`${id}-d`} onInput={(e: Event) => set(f.name, (e.target as HTMLTextAreaElement).value)} />
                <span id={`${id}-d`} class={err ? "nb-error" : "nb-hint"} role={err ? "alert" : undefined}>{err ?? hint ?? ""}</span></div>
            );
          }
          return <Input key={f.name} id={id} label={label} value={String(vals[f.name])} error={err} hint={hint} data-testid={`param-${f.name}`} inputMode={f.type === "number" || f.type === "integer" ? "decimal" : undefined} autocomplete="off" onInput={(e: Event) => set(f.name, (e.target as HTMLInputElement).value)} />;
        })}
      </div>
      <div class="wf-row">
        <Button type="submit" loading={busy} disabled={!canRun || !!going} data-testid="run-start"><Icon name="send" size={14} />Run now</Button>
        {going && canRun && <span class="wf-note" data-testid="run-going">A run is already going. Wait for it to finish, or cancel it.</span>}
        {!canRun && <span class="wf-note" data-testid="run-why">{why}</span>}
      </div>
    </form>
  );
}

// ---------- one run ----------

const SHOW_MAX = 20000;
function Output({ api, runId, s }: { api: Api; runId: string; s: StepRec }) {
  const [out, setOut] = useState<StepOut | null>(null);
  const [err, setErr] = useState<Said | null>(null);
  const [busy, setBusy] = useState(false);
  const load = async (more = false) => {
    setBusy(true); setErr(null);
    try { const r = await api.stepOutput(runId, s.key, more ? out?.nextCursor : null); setOut(more && out ? { ...r, output: [].concat((out.output as never[]) ?? [], (r.output as never[]) ?? []) as unknown } : r); } catch (e) { setErr(said(e)); } finally { setBusy(false); }
  };
  if (!out && !err) return <Button size="sm" variant="outline" loading={busy} onClick={() => void load()} data-testid={`out-show-${s.stepId}`}>Show output</Button>;
  const text = out ? (typeof out.output === "string" ? out.output : JSON.stringify(out.output, null, 2) ?? "") : "";
  return (
    <div class="wf-out" data-testid={`out-${s.stepId}`}>
      {err && <p class="wf-err" role="alert">{err.text}</p>}
      {out && <>
        <pre class="wf-pre" tabIndex={0} aria-label={`Output of ${s.stepId}`}>{text.length > SHOW_MAX ? text.slice(0, SHOW_MAX) + "\n... (cut here)" : text || "(no output)"}</pre>
        <p class="wf-hint">Secrets and personal values are hidden in what is stored.{out.truncated ? " The stored output was cut at its size limit." : ""}</p>
        {out.nextCursor && <Button size="sm" variant="outline" loading={busy} onClick={() => void load(true)}>Show more</Button>}
      </>}
    </div>
  );
}

export function RunView({ api, runId, onChanged, canCancel, onBack, onState }: { api: Api; runId: string; onChanged?: () => void; onState?: (running: boolean) => void; canCancel: boolean; onBack?: () => void }) {
  const [run, setRun] = useState<RunRec | null>(null);
  const [err, setErr] = useState<Said | null>(null);
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [actErr, setActErr] = useState<Said | null>(null);
  const alive = useRef(true);
  const dir = useDirectory(api);
  const [mine, setMine] = useState(false);
  useEffect(() => { onState?.(!!run && !isDone(run.state)); return () => onState?.(false); }, [run?.state]);
  useEffect(() => {
    alive.current = true; setRun(null); setErr(null);
    let timer: ReturnType<typeof setTimeout> | undefined, n = 0;
    const tick = async () => {
      try {
        const r = await api.run(runId);
        if (!alive.current) return;
        setRun(r); setErr(null);
        if (isDone(r.state)) { onChanged?.(); return; }
      } catch (e) { if (!alive.current) return; setErr(said(e)); if ((e as { status?: number }).status === 404) return; }
      n++; timer = setTimeout(() => void tick(), n < 20 ? 1000 : 3000);
    };
    void tick();
    return () => { alive.current = false; if (timer) clearTimeout(timer); };
  }, [api, runId]);
  const cancel = async () => {
    setBusy(true); setActErr(null);
    try { setRun(await api.cancel(runId)); setMine(true); setConfirm(false); onChanged?.(); } catch (e) { setActErr(said(e)); } finally { setBusy(false); }
  };
  if (err && !run) return <div data-testid="run-error"><Alert tone="danger">{err.text}</Alert>{onBack && <Button variant="outline" onClick={onBack}>Back to the runs</Button>}</div>;
  if (!run) return <div data-testid="run-loading"><Skeleton lines={4} /></div>;
  const st = runState(run.state), steps = run.steps ?? [], pr = run.progress;
  return (
    <section class="wf-run" data-testid="run-view" data-state={run.state} aria-label="Run details">
      <div class="wf-run-head">
        <RunBadge state={run.state} />
        <span class="wf-note" aria-live="polite" data-testid="run-progress">{!st.done && pr?.stepsTotal ? `${pr.stepsDone ?? 0} of ${pr.stepsTotal} steps done` : st.done ? `Finished ${ago(run.finishedAt)}, took ${duration(run.startedAt ?? run.createdAt, run.finishedAt)}` : "Working..."}</span>
        {!st.done && canCancel && <Button size="sm" variant="danger" onClick={() => setConfirm(true)} data-testid="run-cancel"><Icon name="stop" size={14} />Cancel run</Button>}
      </div>
      {err && <p class="wf-err" role="alert">{err.text}</p>}
      {run.state === "cancelled" ? <Alert tone="info"><span data-testid="run-cancelled">{cancelledText(run, dir, mine)}</span></Alert>
        : run.error && <Alert tone="danger" title={errorClass(run.error.class)}><span data-testid="run-err">{run.error.message}{run.error.stepId ? ` (step ${run.error.stepId})` : ""}</span></Alert>}
      <dl class="wf-facts">
        <div><dt>Started by</dt><dd>{personName(run.trigger?.by, dir)} ({triggerText(run.trigger?.type)})</dd></div>
        <div><dt>Acted as</dt><dd>{run.identity?.kind === "service" ? `service ${run.identity.id ?? ""}` : run.identity?.kind === "creator" ? "its creator" : "the person who started it"}</dd></div>
        <div><dt>Started</dt><dd>{ago(run.startedAt ?? run.createdAt)}</dd></div>
        <div><dt>Rows read, written</dt><dd>{run.rowsRead ?? 0}, {run.rowsWritten ?? 0}</dd></div>
      </dl>
      <h3 class="wf-h4">Steps</h3>
      {!steps.length ? <p class="wf-note" data-testid="steps-none">{st.done ? "No step details were kept for this run, or you do not have access to them." : "No step has started yet."}</p> : (
        <ol class="wf-steps" data-testid="run-steps">
          {steps.map((s) => { const ss = stepState(s.state); return (
            <li key={s.key} data-testid={`rstep-${s.stepId}`} data-state={s.state}>
              <div class="wf-rstep"><Badge tone={ss.tone} dot>{ss.label}</Badge><strong>{s.key}</strong>
                <span class="wf-note">{s.attempts && s.attempts > 1 ? `${s.attempts} tries. ` : ""}{s.finishedAt ? duration(s.startedAt, s.finishedAt) : s.startedAt ? "running" : ""}{s.rowsWritten ? `, wrote ${s.rowsWritten} rows` : ""}</span></div>
              {/* a cancelled run says so once, in the note above; its steps do not repeat it (P10-17) */}
              {s.error && !(run.state === "cancelled" && (s.state === "cancelled" || s.error.class === "cancelled")) && <p class={s.state === "cancelled" || s.error.class === "cancelled" ? "wf-neutral" : "wf-err"}>{errorClass(s.error.class)}: {s.error.message}</p>}
              {(s.state === "ok" || s.state === "succeeded" || s.state === "failed") && <Output api={api} runId={run.id} s={s} />}
            </li>); })}
        </ol>
      )}
      {run.output !== undefined && run.output !== null && Object.keys(run.output as object).length > 0 && (
        <><h3 class="wf-h4">Result</h3><pre class="wf-pre" tabIndex={0} data-testid="run-output" aria-label="Result of the run">{JSON.stringify(run.output, null, 2)}</pre>{run.outputTruncated && <p class="wf-hint">The result was cut at its size limit.</p>}</>
      )}
      <Dialog open={confirm} onClose={() => setConfirm(false)} title="Cancel this run?" description="The run stops at the next step. Steps that already finished, and anything they wrote, stay as they are."
        actions={<><Button variant="ghost" onClick={() => setConfirm(false)}>Keep running</Button><Button variant="danger" loading={busy} onClick={() => void cancel()} data-testid="run-cancel-confirm">Cancel run</Button></>}>
        {actErr && <p class="wf-err" role="alert">{actErr.text}</p>}
      </Dialog>
    </section>
  );
}

// ---------- history ----------

export function History({ api, id, onOpen, refresh }: { api: Api; id: string; onOpen: (runId: string) => void; refresh: number }) {
  const [items, setItems] = useState<RunRec[] | null>(null);
  const [next, setNext] = useState<string | null>(null);
  const [state, setState] = useState("");
  const [err, setErr] = useState<Said | null>(null);
  const [busy, setBusy] = useState(false);
  const dir = useDirectory(api);
  const load = async (more: boolean) => {
    setBusy(true); setErr(null);
    try { const r = await api.runs(id, { state, cursor: more ? next : null }); setItems(more ? [...(items ?? []), ...(r.items ?? [])] : r.items ?? []); setNext(r.nextCursor ?? null); } catch (e) { setErr(said(e)); } finally { setBusy(false); }
  };
  useEffect(() => { void load(false); }, [id, state, refresh]);
  return (
    <div class="wf-history" data-testid="history">
      <div class="wf-row">
        <Select label="Show" value={state} onChange={(e: Event) => setState((e.target as HTMLSelectElement).value)} data-testid="history-filter"
          options={[{ value: "", label: "All runs" }, { value: "succeeded", label: "Succeeded" }, { value: "failed", label: "Failed" }, { value: "running", label: "Running" }, { value: "cancelled", label: "Cancelled" }]} />
        <Button size="sm" variant="outline" onClick={() => void load(false)} loading={busy}><Icon name="refresh" size={14} />Refresh</Button>
      </div>
      {err ? <div data-testid="history-error"><Alert tone="danger" actions={<Button size="sm" variant="outline" onClick={() => void load(false)}>Try again</Button>}>{err.text}</Alert></div>
        : !items ? <Skeleton lines={4} />
        : !items.length ? <div data-testid="history-empty"><EmptyState icon="clock" title={state ? "No runs match" : "Not run yet"} description={state ? "Try another filter." : "When this workflow runs, each run is listed here with how it went."} /></div>
        : (
          <div class="wf-scroll" tabIndex={0} role="region" aria-label="Runs">
            <table class="wf-table" data-testid="history-table"><caption class="nb-sr">Runs of this workflow, newest first</caption>
              <thead><tr><th scope="col">Result</th><th scope="col">Started</th><th scope="col">Took</th><th scope="col">Started by</th><th scope="col"><span class="nb-sr">Open</span></th></tr></thead>
              <tbody>{items.map((r) => (
                <tr key={r.id} data-testid="history-row" data-state={r.state}>
                  <td><RunBadge state={r.state} /></td><td>{ago(r.startedAt ?? r.createdAt)}</td><td>{duration(r.startedAt ?? r.createdAt, r.finishedAt) || "-"}</td><td>{r.trigger?.by ? personName(r.trigger.by, dir) : "-"}</td>
                  <td><Button size="sm" variant="outline" onClick={() => onOpen(r.id)} aria-label={`Open the run from ${ago(r.startedAt ?? r.createdAt)}, ${runState(r.state).label}`} data-testid="history-open">Open</Button></td>
                </tr>))}</tbody>
            </table>
          </div>
        )}
      {next && <Button variant="outline" loading={busy} onClick={() => void load(true)} data-testid="history-more">Show older runs</Button>}
    </div>
  );
}

/** "You cancelled this run at 14:52." for the person's own cancel (not an error); someone else's is named. */
export function cancelledText(run: RunRec, dir: { me: string; byId: Record<string, string> } | null, mine: boolean): string {
  const at = run.finishedAt ? new Date(run.finishedAt).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }) : "";
  const by = run.trigger?.by, who = by ? personName(by, dir) : "";
  return mine ? `You cancelled this run${at ? " at " + at : ""}.` : `This run was cancelled${at ? " at " + at : ""}.${who && who !== "another person" && who !== "unknown" ? " It was started by " + who + "." : ""}`;
}
