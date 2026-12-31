import { HelpLink } from "../../../_shared/src/help-link";
import { ErrText } from "../../../_shared/src/errdetails";
import { FriendlyError } from "../../../_shared/src/errdetails";
import { useEffect, useState } from "preact/hooks";
import { Alert, Badge, Button, Checkbox, Dialog, EmptyState, Icon, Input, PageHeader, Radio, Select, Skeleton } from "@nebula/ui";
import { ErrorState, StatusDot } from "@nebula/ui/data";
import type { Install, State, Store } from "./store";

function useStore(x: Store): State {
  const [, bump] = useState(0);
  // Subscribe, then render once more: the store may have changed between the first render and this effect.
  useEffect(() => { const off = x.subscribe(() => bump((n) => n + 1)); bump((n) => n + 1); return off; }, [x]);
  return x.get();
}
const dotTone = (s: string) => (s === "installed" ? "success" : s === "failed" || s === "remove_failed" ? "danger" : s === "installing" || s === "removing" ? "warning" : "neutral") as "success" | "danger" | "warning" | "neutral";
const when = (t?: string) => (t ? new Date(t).toLocaleString() : "");

function Progress({ i }: { i: Install }) {
  const { stage, done, total } = i.progress;
  const busy = i.state === "installing" || i.state === "removing";
  if (!busy) return null;
  const pct = total ? Math.min(100, Math.round((done / total) * 100)) : 0;
  const what = `${i.state === "removing" ? "Removing" : "Installing"} sample data in ${i.datasourceName}`;
  return (
    <div data-testid={`progress-${i.datasourceId}`} class="sd-progress">
      <div class="sd-bar" role="progressbar" aria-label={what} aria-valuemin={0} aria-valuemax={Math.max(total, 1)} aria-valuenow={done}><i style={{ width: `${total ? pct : 8}%` }} data-indeterminate={total ? undefined : "true"} /></div>
      <span class="nb-hint">{stage}{total ? `: ${done.toLocaleString()} of ${total.toLocaleString()} rows` : ""}</span>
    </div>
  );
}

/** One numbered step: a card with its number, title and a one line purpose. `state` colours the number (done, current, todo). */
function Step(p: { n: number; title: string; hint: string; state: "done" | "current" | "todo"; children?: preact.ComponentChildren; testId?: string }) {
  return (
    <section class="sd-step" data-state={p.state} aria-labelledby={`sd-s${p.n}`} data-testid={p.testId}>
      <header class="sd-step-head">
        <span class="sd-num" aria-hidden="true">{p.state === "done" ? <Icon name="check" size={14} /> : p.n}</span>
        <div><h2 id={`sd-s${p.n}`} class="sd-h2">{p.title}</h2><p class="sd-hint">{p.hint}</p></div>
      </header>
      <div class="sd-step-body">{p.children}</div>
    </section>
  );
}

function Installs({ x, st }: { x: Store; st: State }) {
  const target = st.installs.find((i) => i.datasourceId === st.removing);
  const [typed, setTyped] = useState("");
  useEffect(() => setTyped(""), [st.removing]);
  if (!st.installs.length) return <p class="sd-hint" data-testid="no-installs">Nothing is installed yet. After you install, the sample data is listed here, can be refreshed with a new time window, and removed again.</p>;
  return (
    <div data-testid="status">
      <ul class="sd-list">
        {st.installs.map((i) => {
          const busy = i.state === "installing" || i.state === "removing";
          return (
            <li key={i.id} class="sd-card" data-testid={`install-${i.datasourceId}`} data-state={i.state}>
              <div class="sd-row">
                <strong>{i.datasourceName}</strong><span class="nb-hint">{i.type}</span>
                <StatusDot tone={dotTone(i.state)}>{i.state.replace("_", " ")}</StatusDot>
                <Badge tone={i.mode === "random" ? "warning" : "neutral"}>{i.mode}</Badge>
                <span class="nb-hint" data-testid={`seed-${i.datasourceId}`}>seed {i.seed}</span>
              </div>
              {i.state === "installed" && (
                <div class="sd-success" data-testid={`success-${i.datasourceId}`}>
                  <span class="sd-ok"><Icon name="check-circle" size={18} /></span>
                  <div>
                    <p class="sd-ok-title">Sample data is ready</p>
                    <p class="sd-hint">{i.rows ? `${i.rows.toLocaleString()} rows` : "Rows"} in {i.targets.length} {i.targets.length === 1 ? "object" : "objects"}{i.from ? `, from ${when(i.from)} to ${when(i.to)}` : ""}. Explore it:</p>
                    <div class="sd-row">
                      {(i.type === "prometheus" || i.datasets.includes("logs")) && <Button size="sm" data-testid="go-dashboards" onClick={() => x.go("/dashboards")}>Open dashboards</Button>}
                      <Button size="sm" variant="outline" data-testid="go-explorer" onClick={() => x.go("/explorer")}>Explorer</Button>
                      {i.type === "prometheus" && <Button size="sm" variant="outline" data-testid="go-metrics" onClick={() => x.go("/metrics")}>Metrics</Button>}
                      {i.datasets.includes("traces") && <Button size="sm" variant="outline" data-testid="go-traces" onClick={() => x.go("/traces")}>Traces</Button>}
                    </div>
                  </div>
                </div>
              )}
              <p class="sd-hint">{i.datasets.join(", ")}, {i.preset} size{i.rows ? `, ${i.rows.toLocaleString()} rows` : ""}. Installed by {i.installedBy}.{i.signing ? ` Signed for ${i.signing}.` : ""}</p>
              <Progress i={i} />
              {i.error && <Alert tone="danger" title="Last job failed"><span data-testid={`error-${i.datasourceId}`}><ErrText error={i.error} /></span></Alert>}
              <ul class="sd-targets" aria-label={`Created in ${i.datasourceName}`}>{i.targets.map((t) => <li key={t.name}><code>{t.name}</code> <span class="nb-hint">{t.kind}</span></li>)}</ul>
              <div class="sd-row">
                <Button variant="secondary" size="sm" data-testid={`refresh-${i.datasourceId}`} disabled={busy} onClick={() => { x.select(i.datasourceId); x.setDatasets(i.datasets); x.setPreset(i.preset); x.setMode(i.mode); x.setSeed(i.mode === "random" ? String(i.seed) : ""); void x.install().catch(() => undefined); }}>Refresh</Button>
                <Button variant="ghost" size="sm" class="nb-btn-quiet-danger" data-testid={`remove-${i.datasourceId}`} disabled={busy} onClick={() => x.askRemove(i.datasourceId)}>Remove</Button>
                {i.state === "remove_failed" && <Button variant="outline" size="sm" data-testid={`forget-${i.datasourceId}`} onClick={() => void x.remove(i.datasourceId, true).catch(() => undefined)}>Stop tracking</Button>}
              </div>
            </li>
          );
        })}
      </ul>
      <Dialog open={!!target} onClose={() => x.cancelRemove()} title="Remove sample data?" description={target ? `This deletes ${target.targets.length} sample ${target.targets.length === 1 ? "object" : "objects"} from ${target.datasourceName}: ${target.targets.map((t) => t.name).join(", ")}. Data that is not sample data is never touched.` : ""}
        actions={<>
          <Button variant="ghost" data-testid="remove-cancel" onClick={() => x.cancelRemove()}>Cancel</Button>
          <Button variant="danger" data-testid="remove-confirm" disabled={!target || typed !== target.datasourceName || st.busy === "remove"} onClick={() => target && void x.remove(target.datasourceId).catch(() => undefined)}>Delete sample data</Button>
        </>}>
        {target && <Input label={`Type ${target.datasourceName} to confirm`} data-testid="remove-type" value={typed} onInput={(e) => setTyped((e.currentTarget as HTMLInputElement).value)} autocomplete="off" />}
      </Dialog>
    </div>
  );
}

// a function, not a shared element: the Help link inside keeps state, and one vnode object must not sit in several places
const Head = () => <PageHeader title="Sample data" description="Fill a data source with example logs, traces and metrics of a small online shop, so a new workspace has something to explore. Everything is marked as sample data and can be removed again." actions={<HelpLink topic="sample-data" section="target" />} />;

export function SampleData({ x }: { x: Store }) {
  const st = useStore(x);
  if (st.loading) return <div class="sd-page" data-testid="sample-data" data-loading="true"><Head /><Skeleton lines={5} /></div>;
  if (!st.isAdmin) return <div class="sd-page" data-testid="sample-data"><Head /><Alert tone="warning" title="Administrators only">Installing sample data writes into a data source, so only an administrator can use this page.</Alert></div>;
  if (st.setupError) return <div class="sd-page" data-testid="sample-data"><Head /><FriendlyError title="Could not load sample data" error={st.setupError} retryAfter={st.setupWait} onRetry={() => void x.init()} /></div>;
  const d = x.ds(), sink = x.sink(), cat = st.catalog!, ex = x.existing();
  const can = sink?.datasets ?? [];
  const writeChoices = st.datasources.filter((o) => o.type === d?.type && o.id !== d?.id);
  const busy = st.installs.some((i) => i.datasourceId === st.dsId && (i.state === "installing" || i.state === "removing"));
  const mode = cat.modes.find((m) => m.id === st.mode);
  const hasDs = st.datasources.length > 0;
  const s2 = hasDs && st.datasets.length > 0;
  const installed = st.installs.some((i) => i.state === "installed");
  const running = st.installs.some((i) => i.state === "installing" || i.state === "removing");
  const cur = !hasDs ? 1 : !s2 ? 2 : !st.plan ? 3 : 4;
  const stateOf = (n: number) => (n < cur ? "done" : n === cur ? "current" : "todo") as "done" | "current" | "todo";
  return (
    <div class="sd-page" data-testid="sample-data">
      <Head />
      {!hasDs ? (
        <EmptyState icon="layers" title="No supported data source" description="Sample data goes into OpenSearch, ClickHouse or Prometheus. Add one first; its network address must be allowed by the operator."
          actions={<Button onClick={() => x.go("/settings/datasources")}>Add a data source</Button>} />
      ) : (
        <form class="sd-form" onSubmit={(e) => e.preventDefault()} aria-label="Install sample data">
          <Step n={1} title="Choose where it goes" hint="Only data in this source is written, under sample names." state={stateOf(1)}>
            <div class="sd-grid">
              <Select label="Data source" data-testid="ds-select" value={st.dsId} onChange={(e) => x.select((e.currentTarget as HTMLSelectElement).value)} options={st.datasources.map((o) => ({ value: o.id, label: `${o.name} (${o.type})` }))} />
              {writeChoices.length > 0 && <Select label="Write credential" hint="Use another source of the same type at the same address and port if this one's credential is read only." data-testid="write-select" value={st.writeDsId} onChange={(e) => x.setWrite((e.currentTarget as HTMLSelectElement).value)} options={[{ value: "", label: "The same data source" }, ...writeChoices.map((o) => ({ value: o.id, label: o.name }))]} />}
              {(sink?.options ?? []).map((o) => <Input key={o.name} label={o.label} data-testid={`opt-${o.name}`} value={st.options[o.name] ?? o.default} hint={o.description} onInput={(e) => x.setOption(o.name, (e.currentTarget as HTMLInputElement).value)} />)}
            </div>
          </Step>
          <Step n={2} title="Choose the datasets" hint="What to generate, how much, and whether it repeats exactly." state={stateOf(2)}>
            <fieldset class="sd-fs"><legend class="sd-legend">Datasets</legend>
              <div class="sd-choices">{cat.datasets.map((o) => (
                <Checkbox key={o.id} label={o.label} description={can.includes(o.id) ? o.description : `Not stored by ${d?.type}.`} data-testid={`dataset-${o.id}`} checked={st.datasets.includes(o.id)} disabled={!can.includes(o.id)} onChange={() => x.toggleDataset(o.id)} />
              ))}</div>
            </fieldset>
            <div class="sd-grid">
              <Select label="Size" data-testid="preset-select" value={st.preset} onChange={(e) => x.setPreset((e.currentTarget as HTMLSelectElement).value)} options={cat.presets.map((p) => ({ value: p.id, label: p.label }))} />
              <Input label="Seed (optional)" data-testid="seed" inputMode="numeric" value={st.seed} placeholder={st.mode === "random" ? "empty: a new random seed" : `empty: ${cat.defaultSeed}`} hint={st.mode === "random" ? "Enter the seed of an earlier run to replay it exactly." : "A different seed gives different, still repeatable data."} onInput={(e) => x.setSeed((e.currentTarget as HTMLInputElement).value)} />
            </div>
            <fieldset class="sd-fs"><legend class="sd-legend">Data mode</legend>
              <div class="sd-choices">{cat.modes.map((m) => (
                <Radio key={m.id} name="sd-mode" label={m.id === "deterministic" ? `${m.label} (default)` : m.label} description={m.description} data-testid={`mode-${m.id}`} checked={st.mode === m.id} onChange={() => x.setMode(m.id)} />
              ))}</div>
              <p class="sd-note" data-testid="mode-note">{mode?.label}: {mode?.description}</p>
            </fieldset>
          </Step>
          <Step n={3} title="Preview" hint="See exactly what would be created. Nothing is written yet." state={stateOf(3)}>
            {!st.plan ? <p class="sd-hint">Press Preview to check names and row counts, and to see if anything would collide with existing data.</p> : (
              <div data-testid="plan" data-blocked={st.plan.blocked}>
                <p class="sd-hint">{st.plan.mode} mode, seed {st.plan.seed}, {st.plan.preset} size, data from {when(st.plan.from)} to {when(st.plan.to)} (moves to the current time on every refresh).</p>
                {(st.plan.warnings ?? []).map((w) => <Alert key={w} tone="warning">{w}</Alert>)}
                <div class="sd-tablewrap"><table class="nb-table"><caption class="nb-sr">Targets of the install</caption>
                  <thead><tr><th scope="col">Target</th><th scope="col">Action</th><th scope="col" class="sd-r">Rows</th></tr></thead>
                  <tbody>{st.plan.targets.map((t) => (
                    <tr key={t.name} data-testid={`plan-${t.name}`}><td><code>{t.name}</code> <span class="nb-hint">{t.kind}</span></td>
                      <td><StatusDot tone={t.action === "refuse" ? "danger" : t.action === "replace" ? "warning" : "success"}>{t.action}</StatusDot> {t.note && <span class="nb-hint">{t.note}</span>}</td>
                      <td class="sd-r nb-num">{t.rows.toLocaleString()}</td></tr>))}</tbody>
                </table></div>
              </div>
            )}
          </Step>
          <Step n={4} title={ex ? "Refresh" : "Install"} hint={ex ? "Writes a new time window into the same sample objects." : "Runs in the background; you can leave this page."} state={installed && !running && cur === 4 ? "done" : stateOf(4)}>
            <div aria-live="polite" class="sd-live">
              {st.error && <Alert tone="danger" title="Problem"><span data-testid="error"><ErrText error={st.error} /></span>{st.hint && <p class="nb-hint">{st.hint}</p>}</Alert>}
              {st.notice && <Alert tone="success"><span data-testid="notice">{st.notice}</span></Alert>}
            </div>
            <Installs x={x} st={st} />
          </Step>
          <div class="sd-actions" data-testid="actions">
            <span class="sd-summary">{st.datasets.length} {st.datasets.length === 1 ? "dataset" : "datasets"} <i aria-hidden="true">·</i> {st.preset} <i aria-hidden="true">·</i> {st.mode} <i aria-hidden="true">→</i> {d?.name}</span>
            {d?.type === "prometheus" && <Button variant="ghost" data-testid="download" onClick={() => void x.download().catch(() => undefined)}>Download series file</Button>}
            <Button variant="outline" data-testid="preview" loading={st.busy === "plan"} disabled={busy} onClick={() => void x.preview().catch(() => undefined)}>Preview</Button>
            <Button data-testid="install" loading={st.busy === "install"} disabled={busy || !!st.plan?.blocked} onClick={() => void x.install().catch(() => undefined)}>{ex ? "Refresh sample data" : "Install sample data"}</Button>
          </div>
        </form>
      )}
    </div>
  );
}
