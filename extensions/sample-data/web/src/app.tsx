import { useEffect, useState } from "preact/hooks";
import { Alert, Badge, Button, Dialog, EmptyState, Input, Select, Skeleton } from "@nebula/ui";
import type { Install, State, Store } from "./store";

function useStore(x: Store): State {
  const [, bump] = useState(0);
  // Subscribe, then render once more: the store may have changed between the first render and this effect.
  useEffect(() => { const off = x.subscribe(() => bump((n) => n + 1)); bump((n) => n + 1); return off; }, [x]);
  return x.get();
}
const tone = (s: string) => (s === "installed" ? "success" : s === "failed" || s === "remove_failed" ? "danger" : s === "installing" || s === "removing" ? "info" : "neutral") as "success" | "danger" | "info" | "neutral";
const when = (t?: string) => (t ? new Date(t).toLocaleString() : "");

function Progress({ i }: { i: Install }) {
  const { stage, done, total } = i.progress;
  const busy = i.state === "installing" || i.state === "removing";
  if (!busy) return null;
  return (
    <div data-testid={`progress-${i.datasourceId}`} class="sd-progress">
      <progress max={Math.max(total, 1)} value={done} aria-label={`${i.state === "removing" ? "Removing" : "Installing"} sample data in ${i.datasourceName}`} />
      <span class="nb-hint">{stage}{total ? `: ${done.toLocaleString()} of ${total.toLocaleString()} rows` : ""}</span>
    </div>
  );
}

function Installs({ x, st }: { x: Store; st: State }) {
  const target = st.installs.find((i) => i.datasourceId === st.removing);
  const [typed, setTyped] = useState("");
  useEffect(() => setTyped(""), [st.removing]);
  if (!st.installs.length) return <EmptyState title="No sample data installed" description="Choose a datasource above, preview, and install. Everything that gets created is listed here and can be removed again." />;
  return (
    <section aria-labelledby="sd-status-h" data-testid="status">
      <h2 id="sd-status-h" class="sd-h2">Installed sample data</h2>
      <ul class="sd-list">
        {st.installs.map((i) => (
          <li key={i.id} class="sd-card" data-testid={`install-${i.datasourceId}`} data-state={i.state}>
            <div class="sd-row">
              <strong>{i.datasourceName}</strong> <span class="nb-hint">({i.type})</span>
              <Badge tone={tone(i.state)}>{i.state.replace("_", " ")}</Badge>
              <Badge tone={i.mode === "random" ? "warning" : "primary"}>{i.mode}</Badge>
              <span data-testid={`seed-${i.datasourceId}`}>seed {i.seed}</span>
            </div>
            <p class="nb-hint">{i.datasets.join(", ")}, {i.preset} preset{i.rows ? `, ${i.rows.toLocaleString()} rows` : ""}{i.from ? `, data from ${when(i.from)} to ${when(i.to)}` : ""}. Installed by {i.installedBy}.</p>
            <Progress i={i} />
            {i.error && <Alert tone="danger" title="Last job failed"><span data-testid={`error-${i.datasourceId}`}>{i.error}</span></Alert>}
            <ul class="sd-targets" aria-label={`Created in ${i.datasourceName}`}>{i.targets.map((t) => <li key={t.name}><code>{t.name}</code> <span class="nb-hint">{t.kind}</span></li>)}</ul>
            <div class="sd-row">
              <Button variant="secondary" data-testid={`refresh-${i.datasourceId}`} disabled={i.state === "installing" || i.state === "removing"} onClick={() => { x.select(i.datasourceId); x.setDatasets(i.datasets); x.setPreset(i.preset); x.setMode(i.mode); x.setSeed(i.mode === "random" ? String(i.seed) : ""); void x.install().catch(() => undefined); }}>Refresh</Button>
              <Button variant="danger" data-testid={`remove-${i.datasourceId}`} disabled={i.state === "installing" || i.state === "removing"} onClick={() => x.askRemove(i.datasourceId)}>Remove</Button>
              {i.state === "remove_failed" && <Button variant="outline" data-testid={`forget-${i.datasourceId}`} onClick={() => void x.remove(i.datasourceId, true).catch(() => undefined)}>Stop tracking</Button>}
            </div>
          </li>
        ))}
      </ul>
      <Dialog open={!!target} onClose={() => x.cancelRemove()} title="Remove sample data?" description={target ? `This deletes ${target.targets.length} sample ${target.targets.length === 1 ? "object" : "objects"} from ${target.datasourceName}: ${target.targets.map((t) => t.name).join(", ")}. Data that is not sample data is never touched.` : ""}
        actions={<>
          <Button variant="ghost" data-testid="remove-cancel" onClick={() => x.cancelRemove()}>Cancel</Button>
          <Button variant="danger" data-testid="remove-confirm" disabled={!target || typed !== target.datasourceName || st.busy === "remove"} onClick={() => target && void x.remove(target.datasourceId).catch(() => undefined)}>Delete sample data</Button>
        </>}>
        {target && <Input label={`Type ${target.datasourceName} to confirm`} data-testid="remove-type" value={typed} onInput={(e) => setTyped((e.currentTarget as HTMLInputElement).value)} autocomplete="off" />}
      </Dialog>
    </section>
  );
}

export function SampleData({ x }: { x: Store }) {
  const st = useStore(x);
  if (st.loading) return <div class="sd-page" data-testid="sample-data" data-loading="true"><h1 class="sd-h">Sample data</h1><Skeleton lines={4} /></div>;
  if (!st.isAdmin) return <div class="sd-page" data-testid="sample-data"><h1 class="sd-h">Sample data</h1><Alert tone="warning" title="Administrators only">Installing sample data writes into a datasource, so only an administrator can use this page.</Alert></div>;
  if (st.setupError) return <div class="sd-page" data-testid="sample-data"><h1 class="sd-h">Sample data</h1><Alert tone="danger" title="Could not load">{st.setupError}</Alert></div>;
  const d = x.ds(), sink = x.sink(), cat = st.catalog!, ex = x.existing();
  const can = sink?.datasets ?? [];
  const writeChoices = st.datasources.filter((o) => o.type === d?.type && o.id !== d?.id);
  const busy = st.installs.some((i) => i.datasourceId === st.dsId && (i.state === "installing" || i.state === "removing"));
  const mode = cat.modes.find((m) => m.id === st.mode);
  return (
    <div class="sd-page" data-testid="sample-data">
      <h1 class="sd-h">Sample data</h1>
      <p class="nb-hint sd-lead">Install OpenTelemetry example data (logs, traces and metrics of a small online shop) so a new workspace has something to explore. It is written only into the datasource you pick, only under a sample name, and every object carries a <code>nebula-sample</code> marker, so it can be refreshed or removed later.</p>
      {st.datasources.length === 0 ? (
        <EmptyState title="No supported datasource" description="Add an OpenSearch, ClickHouse or Prometheus datasource first (Settings, Datasources). Its network address must be allowed by the operator." />
      ) : (
        <form class="sd-form" onSubmit={(e) => e.preventDefault()} aria-label="Install sample data">
          <div class="sd-grid">
            <Select label="Datasource" data-testid="ds-select" value={st.dsId} onChange={(e) => x.select((e.currentTarget as HTMLSelectElement).value)} options={st.datasources.map((o) => ({ value: o.id, label: `${o.name} (${o.type})` }))} />
            {writeChoices.length > 0 && <Select label="Write credential" hint="Use another datasource with the same URL if this one's credential is read only." data-testid="write-select" value={st.writeDsId} onChange={(e) => x.setWrite((e.currentTarget as HTMLSelectElement).value)} options={[{ value: "", label: "The same datasource" }, ...writeChoices.map((o) => ({ value: o.id, label: o.name }))]} />}
            <Select label="Size" data-testid="preset-select" value={st.preset} onChange={(e) => x.setPreset((e.currentTarget as HTMLSelectElement).value)} options={cat.presets.map((p) => ({ value: p.id, label: p.label }))} />
          </div>
          <fieldset class="sd-fieldset"><legend>Datasets</legend>
            {cat.datasets.map((o) => (
              <label key={o.id} class="sd-check"><input type="checkbox" data-testid={`dataset-${o.id}`} checked={st.datasets.includes(o.id)} disabled={!can.includes(o.id)} onChange={() => x.toggleDataset(o.id)} /> <span><strong>{o.label}</strong> <span class="nb-hint">{can.includes(o.id) ? o.description : `Not stored by ${d?.type}.`}</span></span></label>
            ))}
          </fieldset>
          <fieldset class="sd-fieldset"><legend>Data mode</legend>
            {cat.modes.map((m) => (
              <label key={m.id} class="sd-check"><input type="radio" name="sd-mode" data-testid={`mode-${m.id}`} checked={st.mode === m.id} onChange={() => x.setMode(m.id)} /> <span><strong>{m.label}</strong>{m.id === "deterministic" ? " (default)" : ""} <span class="nb-hint">{m.description}</span></span></label>
            ))}
            <Input label="Seed (optional)" data-testid="seed" inputMode="numeric" value={st.seed} placeholder={st.mode === "random" ? "empty: a new random seed" : `empty: ${cat.defaultSeed}`} hint={st.mode === "random" ? "Enter the seed of an earlier run to replay it exactly." : "Changing the seed gives a different but still repeatable data set."} onInput={(e) => x.setSeed((e.currentTarget as HTMLInputElement).value)} />
            <p class="nb-hint" data-testid="mode-note">{mode?.label}: {mode?.description}</p>
          </fieldset>
          {(sink?.options ?? []).length > 0 && (
            <div class="sd-grid">
              {sink!.options.map((o) => <Input key={o.name} label={o.label} data-testid={`opt-${o.name}`} value={st.options[o.name] ?? o.default} hint={o.description} onInput={(e) => x.setOption(o.name, (e.currentTarget as HTMLInputElement).value)} />)}
            </div>
          )}
          <div class="sd-row">
            <Button variant="secondary" data-testid="preview" loading={st.busy === "plan"} disabled={busy} onClick={() => void x.preview().catch(() => undefined)}>Preview</Button>
            <Button data-testid="install" loading={st.busy === "install"} disabled={busy || !!st.plan?.blocked} onClick={() => void x.install().catch(() => undefined)}>{ex ? "Refresh sample data" : "Install sample data"}</Button>
            {d?.type === "prometheus" && <Button variant="outline" data-testid="download" onClick={() => void x.download().catch(() => undefined)}>Download series file</Button>}
          </div>
        </form>
      )}
      <div aria-live="polite" class="sd-live">
        {st.error && <Alert tone="danger" title="Problem"><span data-testid="error">{st.error}</span>{st.hint && <p class="nb-hint">{st.hint}</p>}</Alert>}
        {st.notice && <Alert tone="success"><span data-testid="notice">{st.notice}</span></Alert>}
      </div>
      {st.plan && (
        <section aria-labelledby="sd-plan-h" data-testid="plan" data-blocked={st.plan.blocked}>
          <h2 id="sd-plan-h" class="sd-h2">What would happen</h2>
          <p class="nb-hint">{st.plan.mode} mode, seed {st.plan.seed}, {st.plan.preset} preset, data from {when(st.plan.from)} to {when(st.plan.to)} (moves to the current time on every refresh).</p>
          {(st.plan.warnings ?? []).map((w) => <Alert key={w} tone="warning">{w}</Alert>)}
          <table class="sd-table"><caption class="sd-sr">Targets of the install</caption>
            <thead><tr><th scope="col">Target</th><th scope="col">Action</th><th scope="col">Rows</th></tr></thead>
            <tbody>{st.plan.targets.map((t) => (
              <tr key={t.name} data-testid={`plan-${t.name}`}><td><code>{t.name}</code> <span class="nb-hint">{t.kind}</span></td>
                <td><Badge tone={t.action === "refuse" ? "danger" : t.action === "replace" ? "warning" : "success"}>{t.action}</Badge> {t.note && <span class="nb-hint">{t.note}</span>}</td>
                <td>{t.rows.toLocaleString()}</td></tr>))}</tbody>
          </table>
        </section>
      )}
      <Installs x={x} st={st} />
    </div>
  );
}
