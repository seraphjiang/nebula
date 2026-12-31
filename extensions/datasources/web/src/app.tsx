import { HelpLink } from "../../../_shared/src/help-link";
import { ErrText } from "../../../_shared/src/errdetails";
import { FriendlyError } from "../../../_shared/src/errdetails";
// Settings > Data sources (extension nebula.datasources): list, add, test, edit, delete and set the default, many per type. The add/edit form
// is generated from the type's configSchema and credentialSchema (GET /v1/datasource-types). Every change goes through ./service, the
// same functions the extension's commands use. Secret fields are write-only: they sit in a data-nebula-redact container, are never
// prefilled and never leave the form.
import { useEffect, useMemo, useState } from "preact/hooks";
import { Button, Checkbox, Dialog, EmptyState, Icon, Input, PageHeader, Select, Switch, Table, ToastProvider, useToast } from "@nebula/ui";
import { ErrorState, RowMenu, StatusDot } from "@nebula/ui/data";
import type { ComponentChildren } from "preact";
import { describeError, type Api } from "./api";
import { Alert, Confirm, Loading, useAsync } from "./kit";
import { createService, type Ds, type DsType, type Service } from "./service";
import { describeHealth, type HealthItem, type HealthView } from "./health";
import { takePrefill, type Prefill } from "./prefill";
import { buildSecrets, buildValue, conditionalRequired, fieldsOf, initialValues, type Field, type Values } from "./schemaform";


const cfgSummary = (c: Record<string, unknown> | undefined) => {
  const v = c?.baseUrl ?? c?.url ?? c?.endpoint ?? c?.region ?? c?.bucket;
  return typeof v === "string" ? v : "";
};

function FieldInput(p: { f: Field; value: string | boolean; required: boolean; error?: string; secret?: boolean; disabled?: boolean; placeholder?: string; onChange(v: string | boolean): void }) {
  const { f } = p;
  const id = (p.secret ? "dsc-" : "dsf-") + f.key;
  const hint = f.description;
  const label = f.label + (p.required ? " *" : "");
  if (f.kind === "boolean") return <Switch label={f.label} checked={p.value === true} data-testid={id} onChange={(e) => p.onChange((e.target as HTMLInputElement).checked)} />;
  if (f.kind === "enum") {
    return <Select label={label} id={id} data-testid={id} hint={hint} error={p.error} disabled={p.disabled} value={String(p.value)} onChange={(e) => p.onChange((e.target as HTMLSelectElement).value)}
      options={[...(p.required ? [] : [{ value: "", label: "(default)" }]), ...(f.options ?? []).map((o) => ({ value: o, label: o }))]} />;
  }
  if (f.kind === "textarea" || f.kind === "list" || f.kind === "json") {
    return (
      <label class="nb-field" for={id}>
        <span class="nb-label">{label}{f.kind === "list" ? " (one per line)" : ""}</span>
        <textarea id={id} data-testid={id} disabled={p.disabled} class="nb-input nbv-ta" rows={f.kind === "textarea" ? 4 : 3} value={String(p.value)} placeholder={p.placeholder} autocomplete="off" spellcheck={false}
          aria-invalid={p.error ? "true" : undefined} onInput={(e) => p.onChange((e.target as HTMLTextAreaElement).value)} />
        {(p.error || hint) && <span class={p.error ? "nb-error" : "nb-hint"} role={p.error ? "alert" : undefined}>{p.error ?? hint}</span>}
      </label>
    );
  }
  const num = f.kind === "integer" || f.kind === "number";
  return <Input label={label} id={id} data-testid={id} hint={hint} error={p.error} disabled={p.disabled} type={p.secret ? "password" : num ? "number" : "text"} min={f.min} max={f.max}
    autocomplete={p.secret ? "new-password" : "off"} placeholder={p.placeholder} value={String(p.value)} onInput={(e) => p.onChange((e.target as HTMLInputElement).value)} />;
}

// X25.7: the type picker is tiles, most used first: the type used last, then the common ones, then the rest in server order.
const COMMON = ["prometheus", "opensearch", "clickhouse"];
const LAST_KEY = "nebula.ds.lastType";
const lastType = () => { try { return localStorage.getItem(LAST_KEY) ?? ""; } catch { return ""; } };
const rememberType = (id: string) => { try { localStorage.setItem(LAST_KEY, id); } catch { /* private window: no memory */ } };
export function orderTypes(types: DsType[], last = ""): DsType[] {
  const rank = (t: DsType) => (t.id === last ? -1 : COMMON.includes(t.id) ? COMMON.indexOf(t.id) : COMMON.length);
  return types.map((t, i) => ({ t, i })).sort((a, b) => rank(a.t) - rank(b.t) || a.i - b.i).map((x) => x.t);
}
/** Name used when the person leaves the name empty: the type's label, numbered when taken. */
export function defaultName(label: string, taken: string[]): string {
  if (!taken.includes(label)) return label;
  for (let n = 2; ; n++) if (!taken.includes(`${label} ${n}`)) return `${label} ${n}`;
}

function DatasourceDialog(p: { svc: Service; types: DsType[]; names?: string[]; edit?: Ds; type?: string; prefill?: Prefill; onClose(): void; onDone(msg: string, saved?: { id: string; test?: { ok: boolean; message?: string } | { error: string } }): void }) {
  const editing = !!p.edit;
  const ordered = useMemo(() => orderTypes(p.types, lastType()), [p.types]);
  const [typeId, setTypeId] = useState(p.edit?.type ?? (p.type && p.types.some((t) => t.id === p.type) ? p.type : undefined) ?? (p.prefill && p.types.some((t) => t.id === p.prefill!.type) ? p.prefill.type : ordered[0]?.id) ?? "");
  const type = p.types.find((t) => t.id === typeId);
  const cfgFields = useMemo(() => fieldsOf(type?.configSchema), [type]);
  const credFields = useMemo(() => fieldsOf(type?.credentialSchema, { basic: 99 }), [type]);
  const defName = defaultName(type?.label ?? "", p.names ?? []);
  const [name, setName] = useState(p.edit?.name ?? p.prefill?.name ?? "");
  const [cfg, setCfgRaw] = useState<Values>(() => initialValues(fieldsOf(p.types.find((t) => t.id === typeId)?.configSchema), p.edit?.config ?? p.prefill?.config));
  const setCfg = (v: Values) => { if (cfgFields.some((f) => f.endpoint && v[f.key] !== cfg[f.key])) setConfirmed(false); setCfgRaw(v); };
  const [cred, setCred] = useState<Values>({});
  const [remove, setRemove] = useState<Record<string, boolean>>({});
  const [makeDefault, setMakeDefault] = useState(p.prefill?.default === true);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<string>();
  const [showAdv, setShowAdv] = useState(false);
  const [showCreds, setShowCreds] = useState(!!p.prefill);
  // R9-02: a form filled in by a script or the assistant could aim a credential at a host of someone else's choosing. The person must see
  // the address and confirm it before the credential fields work; changing the address asks again.
  const preEndpoints = p.prefill ? cfgFields.filter((f) => f.endpoint && cfg[f.key] !== undefined && String(cfg[f.key]) !== "") : [];
  const [confirmed, setConfirmed] = useState(false);
  const locked = !!p.prefill && !confirmed;

  const pick = (id: string) => {
    setTypeId(id); setCred({}); setRemove({}); setErrors({});
    setCfgRaw(initialValues(fieldsOf(p.types.find((t) => t.id === id)?.configSchema)));
  };
  const needs = conditionalRequired(type?.configSchema, cfg);
  const credNeeds = conditionalRequired(type?.credentialSchema, cred);
  // only what the connection needs is shown first: required fields, fields a script pre-filled, and (on edit) fields that hold a value
  const given = (f: Field) => (p.prefill || editing) && String(cfg[f.key] ?? "") !== "" && cfg[f.key] !== false && String(cfg[f.key]) !== String(f.default ?? "");
  const basic = cfgFields.filter((f) => f.required || needs.has(f.key) || given(f));
  const adv = cfgFields.filter((f) => !basic.includes(f));

  const submit = async (test = !editing && type?.testConnection !== false) => {
    const errs: Record<string, string> = {};
    const finalName = name.trim() || (editing ? "" : defName);
    if (!finalName) errs.name = "Required.";
    const c = buildValue(cfgFields, cfg, type?.configSchema);
    const s = buildSecrets(credFields, cred, remove, type?.credentialSchema, editing);
    if (locked && Object.keys(s.secrets).length > 0) { setFailure("Confirm the address first: this form was pre-filled."); return; }
    Object.assign(errs, Object.fromEntries(Object.entries(c.errors).map(([k, v]) => ["c:" + k, v])), Object.fromEntries(Object.entries(s.errors).map(([k, v]) => ["s:" + k, v])));
    setErrors(errs);
    if (Object.keys(errs).length) {
      if (Object.keys(c.errors).some((k) => adv.some((f) => f.key === k))) setShowAdv(true);
      if (Object.keys(s.errors).length) setShowCreds(true);
      return;
    }
    setBusy(true); setFailure(undefined);
    try {
      const hasSecrets = Object.keys(s.secrets).length > 0;
      if (editing) {
        await p.svc.update(p.edit!.id, { name: finalName, config: c.value, ...(hasSecrets ? { secrets: s.secrets } : {}), ...(makeDefault ? { default: true } : {}) });
        p.onDone(`${finalName} saved.`);
      } else {
        const made = await p.svc.create({ name: finalName, type: typeId, config: c.value, ...(hasSecrets ? { secrets: s.secrets } : {}), ...(makeDefault ? { default: true } : {}) });
        rememberType(typeId);
        // Save and test: the saved record is tested through the stored credentials (the test call carries none); a failed test keeps the source and says why.
        let tested: { ok: boolean; message?: string } | { error: string } | undefined;
        if (test) { try { tested = await p.svc.test(made.id); } catch (e) { tested = { error: describeError(e) }; } }
        p.onDone(`${finalName} added.`, { id: made.id, test: tested });
      }
    } catch (e) { setFailure(describeError(e)); } finally { setBusy(false); }
  };

  return (
    <Dialog open onClose={p.onClose} title={editing ? `Edit ${p.edit!.name}` : "Add a data source"}
      description={editing ? `${type?.label ?? p.edit!.type}. Leave a credential empty to keep the stored one.` : "Choose a type, name it and fill in how to connect."}
      actions={<>
        <Button variant="outline" data-testid="dialog-cancel" onClick={p.onClose} disabled={busy}>Cancel</Button>
        {!editing && type?.testConnection !== false && <Button variant="outline" data-testid="ds-save-only" onClick={() => void submit(false)} disabled={busy}>Save only</Button>}
        <Button variant="primary" data-testid="dialog-confirm" onClick={() => void submit()} disabled={busy}>{busy ? "Working..." : editing ? "Save" : type?.testConnection === false ? "Add data source" : "Save and test"}</Button>
      </>}>
      <form class="nbv-form" onSubmit={(e) => { e.preventDefault(); void submit(); }} autocomplete="off" data-testid="datasource-form">
        {!editing && (
          <div class="nb-field" role="radiogroup" aria-label="Type" id="ds-type" data-testid="ds-type">
            <span class="nb-label">Type</span>
            <div class="nbv-tiles">
              {ordered.map((t) => (
                <button type="button" key={t.id} role="radio" aria-checked={t.id === typeId} class="nbv-tile" data-testid={`ds-type-${t.id}`} onClick={() => pick(t.id)}>
                  {t.label}{t.source && t.source !== "builtin" ? <span class="nbv-sub">{t.source}</span> : null}
                </button>
              ))}
            </div>
          </div>
        )}
        <Input label={editing ? "Name *" : "Name"} id="ds-name" data-testid="ds-name" value={name} error={errors.name} onInput={(e) => setName((e.target as HTMLInputElement).value)} placeholder={editing ? "e.g. Production logs" : defName} hint={editing ? undefined : "Leave empty to use the placeholder."} />
        {p.prefill && (
          <div class="nbv-prefill" role="alert" data-testid="ds-prefill-banner">
            <strong>This form was pre-filled by the assistant or a script.</strong> Check the address before you enter any credentials: they are sent to it.
            <ul>{(preEndpoints.length ? preEndpoints : cfgFields.filter((f) => f.endpoint && f.required)).map((f) => <li key={f.key}><span class="nbv-muted">{f.label}:</span> <code data-testid={`ds-prefill-${f.key}`}>{String(cfg[f.key] ?? "")}</code></li>)}</ul>
            <Checkbox data-testid="ds-confirm-endpoint" checked={confirmed} label="I checked the address. It is the server I mean." onChange={(e) => setConfirmed((e.target as HTMLInputElement).checked)} />
          </div>
        )}
        {type && basic.map((f) => <FieldInput key={typeId + f.key} f={f} value={cfg[f.key] ?? ""} required={f.required || needs.has(f.key)} error={errors["c:" + f.key]} onChange={(v) => setCfg({ ...cfg, [f.key]: v })} />)}
        {adv.length > 0 && (
          <details open={showAdv} onToggle={(e) => setShowAdv((e.target as HTMLDetailsElement).open)} class="nbv-detail" data-testid="ds-advanced">
            <summary>Advanced ({adv.length})</summary>
            <div class="nbv-form">{adv.map((f) => <FieldInput key={typeId + f.key} f={f} value={cfg[f.key] ?? ""} required={false} error={errors["c:" + f.key]} onChange={(v) => setCfg({ ...cfg, [f.key]: v })} />)}</div>
          </details>
        )}
        {credFields.length > 0 && (
          <details open={showCreds || credFields.some((f) => f.required) || credNeeds.size > 0} onToggle={(e) => setShowCreds((e.target as HTMLDetailsElement).open)} class="nbv-detail" data-testid="ds-credentials">
          <summary data-testid="ds-creds-toggle"><Icon name="lock" size={13} /> Add credentials <span class="nbv-muted">optional</span></summary>
          <fieldset class="nbv-secrets" data-nebula-redact="" data-testid="ds-secrets">
            <legend><Icon name="lock" size={13} /> Credentials <span class="nbv-muted">write-only, encrypted at rest, never shown again</span></legend>
            {credFields.map((f) => (
              <div key={typeId + f.key} class="nbv-secret">
                <FieldInput f={f} secret disabled={locked} value={cred[f.key] ?? ""} required={f.required || credNeeds.has(f.key)} error={errors["s:" + f.key]} placeholder={editing ? "unchanged" : undefined}
                  onChange={(v) => setCred({ ...cred, [f.key]: v })} />
                {editing && <Checkbox class="nbv-inline" checked={remove[f.key] === true} label={`Remove the stored ${f.label.toLowerCase()}`} onChange={(e) => setRemove({ ...remove, [f.key]: (e.target as HTMLInputElement).checked })} />}
              </div>
            ))}
          </fieldset>
          </details>
        )}
        {(!editing || !p.edit!.default) && <Switch label={editing ? "Make this the default of its type" : "Use as the default of its type"} checked={makeDefault} data-testid="ds-default" onChange={(e) => setMakeDefault((e.target as HTMLInputElement).checked)} />}
        {failure && <Alert><ErrText error={failure} /></Alert>}
        <button type="submit" hidden aria-hidden="true" tabIndex={-1} />
      </form>
    </Dialog>
  );
}

/** X25.11: one line of facts above the table (how many, health, defaults) and the types beside it (counts per type, query languages). */
function Summary(p: { rows: Ds[]; types: DsType[]; health: (d: Ds) => HealthView }) {
  const h = { success: 0, danger: 0, warning: 0, neutral: 0 };
  for (const d of p.rows) h[p.health(d).tone]++;
  const tiles: [string, string, string][] = [["Data sources", String(p.rows.length), "connected"], ["Healthy", String(h.success), "last check passed"], ["Failing", String(h.danger), h.danger ? "needs attention" : "none"], ["Not checked", String(h.neutral + h.warning), "use Test on a row"], ["Defaults", String(p.rows.filter((d) => d.default).length), "one per type"]];
  return (
    <ul class="ds-strip" data-testid="ds-summary" aria-label="Summary">
      {tiles.map(([k, v, sub]) => <li key={k} class="ds-tile" data-tone={k === "Failing" && h.danger ? "danger" : undefined}><span class="ds-k">{k}</span><span class="ds-v">{v}</span><span class="ds-s">{sub}</span></li>)}
    </ul>
  );
}
// X25.31: the Types panel is a list of ways to add a source (one button per type, the count of sources next to it) and the health glossary is
// behind a closed "What do the states mean?" disclosure, so the right column is a place to act and not a page of reference text.
function TypesPanel(p: { rows: Ds[]; types: DsType[]; onAdd(type: string): void }) {
  const n = (t: DsType) => p.rows.filter((d) => d.type === t.id).length;
  const sorted = [...p.types].sort((a, b) => n(b) - n(a) || a.label.localeCompare(b.label));
  return (
    <aside class="ds-side" aria-label="Types" data-testid="ds-types">
      <h2 class="ds-sh">Types</h2>
      <ul class="ds-tl">{sorted.map((t) => <li key={t.id}><button type="button" class="ds-tb nb-focus" data-testid={`ds-side-type-${t.id}`} title={`Add a ${t.label} data source`} onClick={() => p.onAdd(t.id)}><span class="ds-tn">{t.label}</span><span class="nbv-sub">{(t.queryLanguages ?? []).join(", ") || "no query language"}</span><span class="ds-tc nb-num">{n(t) || <Icon name="plus" size={14} />}</span></button></li>)}</ul>
      <details class="ds-help" data-testid="ds-health-help"><summary>What do the health states mean?</summary>
        <ul class="ds-tl"><li><span class="ds-tn">Healthy</span><span class="nbv-sub">The last check passed.</span></li><li><span class="ds-tn">Failing</span><span class="nbv-sub">Unreachable, refused or blocked. Open Test for the reason.</span></li><li><span class="ds-tn">Not checked</span><span class="nbv-sub">No check yet, or billed per call.</span></li></ul>
      </details>
      <p class="nbv-sub">Each type can have several sources and one default. Explorer, Metrics and Traces use the default unless you pick another.</p>
    </aside>
  );
}

function Datasources(p: { api: Api }) {
  const svc = useMemo(() => createService(p.api), [p.api]);
  const { toast } = useToast();
  const types = useAsync(() => p.api.get<{ items: DsType[] }>("/v1/datasource-types").then((r) => r.items), []);
  const list = useAsync(async () => {
    const out: Ds[] = [];
    let cursor: string | undefined;
    for (let i = 0; i < 20; i++) {
      const pg = await p.api.get<{ items: Ds[]; nextCursor?: string }>("/v1/datasources", { limit: 200, cursor });
      out.push(...pg.items);
      if (!pg.nextCursor) break;
      cursor = pg.nextCursor;
    }
    return out;
  }, []);
  const [pre, setPre] = useState<Prefill | null>(() => takePrefill()); // one-shot hand-off from datasource.create, never from the URL
  const prefill = pre;
  const [dlg, setDlg] = useState<{ kind: "add"; type?: string } | { kind: "edit" | "delete"; ds: Ds } | null>(prefill ? { kind: "add" } : null);
  useEffect(() => { if (!dlg) setPre(null); }, [dlg]); // the prefill is for the first open only
  const [testing, setTesting] = useState<string>();
  const [results, setResults] = useState<Record<string, HealthItem>>({});
  const [delErr, setDelErr] = useState<string>();
  const [delBusy, setDelBusy] = useState(false);
  // The server's health record (read only, no backend traffic). Failing to read it is not worth an error: rows then say "Not checked yet".
  const health = useAsync(() => p.api.get<{ items: HealthItem[] }>("/v1/datasources/health").then((r) => Object.fromEntries(r.items.map((i) => [i.id, i])), () => ({} as Record<string, HealthItem>)), []);
  const typeOf = (id: string) => types.data?.find((t) => t.id === id);
  const reload = () => { list.reload(); types.reload(); health.reload(); };

  const test = async (d: Ds) => {
    setTesting(d.id);
    const now = new Date().toISOString();
    try { const r = await svc.test(d.id); setResults((x) => ({ ...x, [d.id]: r.ok ? { id: d.id, status: "ok", checkedAt: now } : { id: d.id, status: "error", reason: "failed", message: r.message ?? "Failed.", checkedAt: now } })); }
    catch (e) { setResults((x) => ({ ...x, [d.id]: { id: d.id, status: "error", reason: "failed", message: describeError(e), checkedAt: now } })); }
    finally { setTesting(undefined); }
  };
  const makeDefault = async (d: Ds) => {
    try { await svc.setDefault(d.id); toast({ title: `${d.name} is now the default ${typeOf(d.type)?.label ?? d.type}`, variant: "success" }); reload(); }
    catch (e) { toast({ title: "Could not change the default", description: describeError(e), variant: "error" }); }
  };
  const copyId = async (d: Ds) => {
    try { await navigator.clipboard.writeText(d.id); toast({ title: "ID copied", description: d.id, variant: "success" }); } catch { toast({ title: "Could not copy", description: d.id, variant: "error" }); }
  };
  const remove = async (d: Ds) => {
    setDelBusy(true); setDelErr(undefined);
    try { await svc.remove(d.id); setDlg(null); toast({ title: `${d.name} deleted`, variant: "success" }); reload(); }
    catch (e) { setDelErr(describeError(e)); } finally { setDelBusy(false); }
  };

  const rows = list.data ?? [];
  const ready = !!types.data && !list.loading;
  const failed = list.error ?? types.error;
  const addBtn = <Button data-testid="ds-add" disabled={!types.data?.length} onClick={() => setDlg({ kind: "add" })}><Icon name="plus" size={14} />Add data source</Button>;
  return (
    <div class="nbv" data-view="datasources">
      <PageHeader title="Data sources" description="Connect the systems Nebula reads from. Mark one source per type as the default." actions={<>{<HelpLink topic="datasources" section="add" />}{rows.length > 0 ? addBtn : undefined}</>} />
      {failed ? <FriendlyError title="Could not load data sources" error={failed} onRetry={reload} />
        : !ready ? <Loading />
        : rows.length === 0 ? (
          <EmptyState icon="layers" title="Connect your first data source" description="Add OpenSearch, Prometheus, ClickHouse or any type an extension provides. Then query it from Explorer, Metrics and Traces."
            actions={addBtn} />
        ) : (
          <>
          <Summary rows={rows} types={types.data ?? []} health={(d) => describeHealth(results[d.id] ?? health.data?.[d.id], { noTest: typeOf(d.type)?.testConnection === false })} />
          <div class="ds-cols"><div class="ds-main">
          <div class="nbv-wrap"><Table caption="Data sources" class="nbv-table">
            <thead><tr><th scope="col">Name</th><th scope="col">Type</th><th scope="col">Connection</th><th scope="col">Health</th><th scope="col"><span class="nb-sr">Actions</span></th></tr></thead>
            <tbody>
              {rows.map((d) => {
                const t = typeOf(d.type);
                const hv = describeHealth(results[d.id] ?? health.data?.[d.id], { noTest: t?.testConnection === false });
                const caps = (d.queryLanguages ?? t?.queryLanguages ?? []).join(", ");
                return (
                  <tr key={d.id} data-ds={d.id} data-testid={`ds-row-${d.name}`}>
                    <td data-label="Name"><span class="nbv-title">{d.name}</span>{d.default && <span class="nbv-default" title={`The default ${t?.label ?? d.type}`}>Default</span>}{d.provisioned && <span class="nbv-default" data-testid={`ds-managed-${d.name}`} title="Managed by provisioning: change it in the provisioning file and run nebula provision">Read only (provisioned)</span>}{d.provisioned && <span class="nbv-sub">Change it in the provisioning file, then run <code>nebula provision</code>.</span>}</td>
                    <td data-label="Type">{t?.label ?? d.type}{caps && <span class="nbv-sub">{caps}</span>}</td>
                    <td data-label="Connection"><span class="nbv-conn" title={cfgSummary(d.config)}>{cfgSummary(d.config) || "-"}</span></td>
                    <td data-label="Health" data-testid={`ds-health-${d.name}`}>
                      <span role="status" data-testid={`ds-test-result-${d.name}`}><StatusDot tone={testing === d.id ? "warning" : hv.tone}>{testing === d.id ? "Testing" : hv.label}</StatusDot>{hv.detail && testing !== d.id && <span class="nbv-sub" title={hv.detail}>{hv.detail}</span>}</span>
                    </td>
                    <td class="nbv-act"><div class="nbv-actions">
                      <Button size="sm" variant="outline" data-testid={`ds-test-${d.name}`} aria-label={`Test ${d.name}`} loading={testing === d.id} onClick={() => test(d)}>Test</Button>
                      <RowMenu label={`More actions for ${d.name}`} testId={`ds-menu-${d.name}`} items={[
                        // X25.p33-7: a provisioned data source cannot be changed or deleted here (the server answers 409); nothing is offered that would fail
                        ...(d.provisioned ? [] : [{ id: "edit", label: "Edit", icon: "settings", testId: `ds-edit-${d.name}`, onSelect: () => setDlg({ kind: "edit", ds: d }) }]),
                        ...(!d.default && !d.provisioned ? [{ id: "default", label: "Make default", icon: "check", testId: `ds-default-${d.name}`, onSelect: () => void makeDefault(d) }] : []),
                        { id: "copy", label: "Copy ID", icon: "copy", testId: `ds-copy-${d.name}`, onSelect: () => void copyId(d) },
                        ...(d.provisioned ? [] : ["separator" as const, { id: "delete", label: "Delete", icon: "trash", danger: true, testId: `ds-delete-${d.name}`, onSelect: () => { setDelErr(undefined); setDlg({ kind: "delete", ds: d }); } }]),
                      ]} />
                    </div></td>
                  </tr>
                );
              })}
            </tbody>
          </Table></div>
          </div><TypesPanel rows={rows} types={types.data ?? []} onAdd={(t) => setDlg({ kind: "add", type: t })} /></div>
          </>
        )}
      {dlg?.kind === "add" && types.data && <DatasourceDialog svc={svc} types={types.data} names={rows.map((r) => r.name)} type={dlg.type} prefill={prefill ?? undefined} onClose={() => setDlg(null)} onDone={(m, saved) => {
        setDlg(null);
        const now = new Date().toISOString();
        const t = saved?.test;
        if (saved && t) setResults((x) => ({ ...x, [saved.id]: "error" in t ? { id: saved.id, status: "error", reason: "failed", message: t.error, checkedAt: now } : t.ok ? { id: saved.id, status: "ok", checkedAt: now } : { id: saved.id, status: "error", reason: "failed", message: t.message ?? "Failed.", checkedAt: now } }));
        const bad = t && ("error" in t || !t.ok);
        toast(bad ? { title: `${m} The connection test failed.`, description: "error" in t ? t.error : t.message, variant: "error" } : saved && !t ? { title: `${m} Not tested yet.`, variant: "success" } : { title: t ? `${m} The connection is healthy.` : m, variant: "success" });
        reload();
      }} />}
      {dlg?.kind === "edit" && types.data && <DatasourceDialog svc={svc} types={types.data} edit={dlg.ds} onClose={() => setDlg(null)} onDone={(m) => { setDlg(null); toast({ title: m, variant: "success" }); setResults((x) => { const { [dlg.ds.id]: _, ...rest } = x; return rest; }); reload(); }} />}
      {dlg?.kind === "delete" && (
        <Dialog open onClose={() => setDlg(null)} title={`Delete ${dlg.ds.name}?`}
          description={`Dashboards and saved queries that use it stop working.${dlg.ds.default ? " It is the default of its type: the oldest remaining one takes over." : ""}`}
          actions={<Confirm busy={delBusy} danger ok="Delete" onCancel={() => setDlg(null)} onOk={() => remove(dlg.ds)} />}>
          {delErr && <Alert><ErrText error={delErr} /></Alert>}
        </Dialog>
      )}
    </div>
  );
}

export function DatasourcesPage(p: { api: Api }) {
  return <ToastProvider><Datasources {...p} /></ToastProvider>;
}

/** The page is for administrators: the server decides every request, the client only shows a notice. */
export function AdminGate(p: { admin: boolean; children?: ComponentChildren }) {
  if (!p.admin) return <p role="alert" data-testid="admin-only" class="ds-missing">This page is for administrators.</p>;
  return <>{p.children}</>;
}
