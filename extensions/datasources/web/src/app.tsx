// Settings > Data sources (extension nebula.datasources): list, add, test, edit, delete and set the default, many per type. The add/edit form
// is generated from the type's configSchema and credentialSchema (GET /v1/datasource-types). Every change goes through ./service, the
// same functions the extension's commands use. Secret fields are write-only: they sit in a data-nebula-redact container, are never
// prefilled and never leave the form.
import { useEffect, useMemo, useState } from "preact/hooks";
import { Badge, Button, Dialog, EmptyState, Input, PageHeader, Select, Switch, Table, ToastProvider, useToast } from "@nebula/ui";
import type { ComponentChildren } from "preact";
import { ApiError, describeError, type Api } from "./api";
import { Alert, Confirm, Loading, useAsync } from "./kit";
import { createService, type Ds, type DsType, type Service } from "./service";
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

function DatasourceDialog(p: { svc: Service; types: DsType[]; edit?: Ds; prefill?: Prefill; onClose(): void; onDone(msg: string): void }) {
  const editing = !!p.edit;
  const [typeId, setTypeId] = useState(p.edit?.type ?? (p.prefill && p.types.some((t) => t.id === p.prefill!.type) ? p.prefill.type : p.types[0]?.id) ?? "");
  const type = p.types.find((t) => t.id === typeId);
  const cfgFields = useMemo(() => fieldsOf(type?.configSchema), [type]);
  const credFields = useMemo(() => fieldsOf(type?.credentialSchema, { basic: 99 }), [type]);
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
  const basic = cfgFields.filter((f) => !f.advanced || needs.has(f.key));
  const adv = cfgFields.filter((f) => !basic.includes(f));

  const submit = async () => {
    const errs: Record<string, string> = {};
    if (!name.trim()) errs.name = "Required.";
    const c = buildValue(cfgFields, cfg, type?.configSchema);
    const s = buildSecrets(credFields, cred, remove, type?.credentialSchema, editing);
    if (locked && Object.keys(s.secrets).length > 0) { setFailure("Confirm the address first: this form was pre-filled."); return; }
    Object.assign(errs, Object.fromEntries(Object.entries(c.errors).map(([k, v]) => ["c:" + k, v])), Object.fromEntries(Object.entries(s.errors).map(([k, v]) => ["s:" + k, v])));
    setErrors(errs);
    if (Object.keys(errs).length) { if (Object.keys(c.errors).some((k) => adv.some((f) => f.key === k))) setShowAdv(true); return; }
    setBusy(true); setFailure(undefined);
    try {
      const hasSecrets = Object.keys(s.secrets).length > 0;
      if (editing) {
        await p.svc.update(p.edit!.id, { name: name.trim(), config: c.value, ...(hasSecrets ? { secrets: s.secrets } : {}), ...(makeDefault ? { default: true } : {}) });
        p.onDone(`${name.trim()} saved.`);
      } else {
        await p.svc.create({ name: name.trim(), type: typeId, config: c.value, ...(hasSecrets ? { secrets: s.secrets } : {}), ...(makeDefault ? { default: true } : {}) });
        p.onDone(`${name.trim()} added.`);
      }
    } catch (e) { setFailure(describeError(e)); } finally { setBusy(false); }
  };

  return (
    <Dialog open onClose={p.onClose} title={editing ? `Edit ${p.edit!.name}` : "Add a data source"}
      description={editing ? `Type ${type?.label ?? p.edit!.type}. Leave a secret empty to keep the stored value.` : "Pick a type, then fill in the connection. Secrets are encrypted at rest and never shown again."}
      actions={<Confirm busy={busy} ok={editing ? "Save" : "Add data source"} onCancel={p.onClose} onOk={submit} />}>
      <form class="nbv-form" onSubmit={(e) => { e.preventDefault(); void submit(); }} autocomplete="off" data-testid="datasource-form">
        {!editing && (
          <Select label="Type" id="ds-type" data-testid="ds-type" value={typeId} onChange={(e) => pick((e.target as HTMLSelectElement).value)}
            options={p.types.map((t) => ({ value: t.id, label: t.source && t.source !== "builtin" ? `${t.label} (${t.source})` : t.label }))} />
        )}
        <Input label="Name *" id="ds-name" data-testid="ds-name" value={name} error={errors.name} onInput={(e) => setName((e.target as HTMLInputElement).value)} placeholder="e.g. Production logs" />
        {p.prefill && (
          <div class="nbv-prefill" role="alert" data-testid="ds-prefill-banner">
            <strong>This form was pre-filled by the assistant or a script.</strong> Check the address before you enter any credentials: they are sent to it.
            <ul>{(preEndpoints.length ? preEndpoints : cfgFields.filter((f) => f.endpoint && f.required)).map((f) => <li key={f.key}><span class="nbv-muted">{f.label}:</span> <code data-testid={`ds-prefill-${f.key}`}>{String(cfg[f.key] ?? "")}</code></li>)}</ul>
            <label class="nbv-check"><input type="checkbox" data-testid="ds-confirm-endpoint" checked={confirmed} onChange={(e) => setConfirmed((e.target as HTMLInputElement).checked)} />
              <span>I checked the address. It is the server I mean.</span></label>
          </div>
        )}
        {type && basic.map((f) => <FieldInput key={typeId + f.key} f={f} value={cfg[f.key] ?? ""} required={f.required || needs.has(f.key)} error={errors["c:" + f.key]} onChange={(v) => setCfg({ ...cfg, [f.key]: v })} />)}
        {adv.length > 0 && (
          <details open={showAdv} onToggle={(e) => setShowAdv((e.target as HTMLDetailsElement).open)} class="nbv-detail">
            <summary>Advanced ({adv.length})</summary>
            <div class="nbv-form">{adv.map((f) => <FieldInput key={typeId + f.key} f={f} value={cfg[f.key] ?? ""} required={false} error={errors["c:" + f.key]} onChange={(v) => setCfg({ ...cfg, [f.key]: v })} />)}</div>
          </details>
        )}
        {credFields.length > 0 && (
          <fieldset class="nbv-secrets" data-nebula-redact="" data-testid="ds-secrets">
            <legend>Credentials <span class="nbv-muted">(write-only)</span></legend>
            {credFields.map((f) => (
              <div key={typeId + f.key} class="nbv-secret">
                <FieldInput f={f} secret disabled={locked} value={cred[f.key] ?? ""} required={f.required || credNeeds.has(f.key)} error={errors["s:" + f.key]} placeholder={editing ? "unchanged" : undefined}
                  onChange={(v) => setCred({ ...cred, [f.key]: v })} />
                {editing && <label class="nbv-check nbv-inline"><input type="checkbox" checked={remove[f.key] === true} onChange={(e) => setRemove({ ...remove, [f.key]: (e.target as HTMLInputElement).checked })} /><span>Remove stored {f.label.toLowerCase()}</span></label>}
              </div>
            ))}
          </fieldset>
        )}
        {(!editing || !p.edit!.default) && <Switch label={editing ? "Make this the default of its type" : "Use as the default of its type"} checked={makeDefault} data-testid="ds-default" onChange={(e) => setMakeDefault((e.target as HTMLInputElement).checked)} />}
        {failure && <Alert>{failure}</Alert>}
        <button type="submit" hidden aria-hidden="true" tabIndex={-1} />
      </form>
    </Dialog>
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
  const [dlg, setDlg] = useState<{ kind: "add" } | { kind: "edit" | "delete"; ds: Ds } | null>(prefill ? { kind: "add" } : null);
  useEffect(() => { if (!dlg) setPre(null); }, [dlg]); // the prefill is for the first open only
  const [testing, setTesting] = useState<string>();
  const [results, setResults] = useState<Record<string, { ok: boolean; message: string }>>({});
  const [delErr, setDelErr] = useState<string>();
  const [delBusy, setDelBusy] = useState(false);
  const typeOf = (id: string) => types.data?.find((t) => t.id === id);
  const reload = () => { list.reload(); types.reload(); };

  const test = async (d: Ds) => {
    setTesting(d.id);
    try { const r = await svc.test(d.id); setResults((x) => ({ ...x, [d.id]: { ok: r.ok, message: r.message ?? (r.ok ? "Connected." : "Failed.") } })); }
    catch (e) { setResults((x) => ({ ...x, [d.id]: { ok: false, message: describeError(e) } })); }
    finally { setTesting(undefined); }
  };
  const makeDefault = async (d: Ds) => {
    try { await svc.setDefault(d.id); toast({ title: `${d.name} is now the default ${typeOf(d.type)?.label ?? d.type}`, variant: "success" }); reload(); }
    catch (e) { toast({ title: "Could not change the default", description: describeError(e), variant: "error" }); }
  };
  const remove = async (d: Ds) => {
    setDelBusy(true); setDelErr(undefined);
    try { await svc.remove(d.id); setDlg(null); toast({ title: `${d.name} deleted`, variant: "success" }); reload(); }
    catch (e) { setDelErr(describeError(e)); } finally { setDelBusy(false); }
  };

  const rows = list.data ?? [];
  const ready = !!types.data && !list.loading;
  return (
    <div class="nbv" data-view="datasources">
      <PageHeader title="Data sources" description="Where Nebula reads logs, metrics and traces from. Add several of a type; one per type is the default."
        actions={<Button data-testid="ds-add" disabled={!types.data?.length} onClick={() => setDlg({ kind: "add" })}>Add data source</Button>} />
      {(list.error || types.error) && <Alert>{list.error ?? types.error}</Alert>}
      {!ready && !list.error && !types.error ? <Loading /> : rows.length === 0 && !list.error ? (
        <EmptyState icon="layers" title="No data sources yet" description="Add OpenSearch, Prometheus, ClickHouse or any type an extension provides, then query it from Explorer."
          actions={<Button onClick={() => setDlg({ kind: "add" })} disabled={!types.data?.length}>Add data source</Button>} />
      ) : rows.length > 0 && (
        <div class="nbv-wrap"><Table caption="Data sources">
          <thead><tr><th scope="col">Name</th><th scope="col">Type</th><th scope="col">Languages and capabilities</th><th scope="col">Connection</th><th scope="col">Health</th><th scope="col">Actions</th></tr></thead>
          <tbody>
            {rows.map((d) => {
              const r = results[d.id];
              return (
                <tr key={d.id} data-ds={d.id} data-testid={`ds-row-${d.name}`}>
                  <td><span class="nbv-title">{d.name}</span> {d.default && <Badge tone="primary">Default</Badge>}<span class="nbv-sub nbv-mono">{d.id}</span></td>
                  <td>{typeOf(d.type)?.label ?? d.type}</td>
                  <td><div class="nbv-actions">{(d.queryLanguages ?? typeOf(d.type)?.queryLanguages ?? []).map((l) => <Badge key={"l" + l}>{l}</Badge>)}
                    {(d.capabilities ?? typeOf(d.type)?.capabilities ?? []).filter((c) => c !== "query" && c !== "test").map((c) => <Badge key={"c" + c} tone="info">{c}</Badge>)}</div></td>
                  <td><span class="nbv-mono">{cfgSummary(d.config)}</span></td>
                  <td data-testid={`ds-health-${d.name}`}>{r ? <span role="status" data-testid={`ds-test-result-${d.name}`}><Badge tone={r.ok ? "success" : "danger"} dot>{r.ok ? "Healthy" : "Failing"}</Badge><span class="nbv-sub">{r.message}</span></span>
                    : <Badge>{typeOf(d.type)?.testConnection === false ? "No test available" : "Not tested"}</Badge>}</td>
                  <td><div class="nbv-actions">
                    <Button size="sm" variant="outline" data-testid={`ds-test-${d.name}`} aria-label={`Test ${d.name}`} loading={testing === d.id} onClick={() => test(d)}>Test</Button>
                    <Button size="sm" variant="outline" data-testid={`ds-edit-${d.name}`} aria-label={`Edit ${d.name}`} onClick={() => setDlg({ kind: "edit", ds: d })}>Edit</Button>
                    {!d.default && <Button size="sm" variant="outline" data-testid={`ds-default-${d.name}`} aria-label={`Make ${d.name} the default`} onClick={() => makeDefault(d)}>Make default</Button>}
                    <Button size="sm" variant="danger" data-testid={`ds-delete-${d.name}`} aria-label={`Delete ${d.name}`} onClick={() => { setDelErr(undefined); setDlg({ kind: "delete", ds: d }); }}>Delete</Button>
                  </div></td>
                </tr>
              );
            })}
          </tbody>
        </Table></div>
      )}
      {dlg?.kind === "add" && types.data && <DatasourceDialog svc={svc} types={types.data} prefill={prefill ?? undefined} onClose={() => setDlg(null)} onDone={(m) => { setDlg(null); toast({ title: m, variant: "success" }); reload(); }} />}
      {dlg?.kind === "edit" && types.data && <DatasourceDialog svc={svc} types={types.data} edit={dlg.ds} onClose={() => setDlg(null)} onDone={(m) => { setDlg(null); toast({ title: m, variant: "success" }); setResults((x) => { const { [dlg.ds.id]: _, ...rest } = x; return rest; }); reload(); }} />}
      {dlg?.kind === "delete" && (
        <Dialog open onClose={() => setDlg(null)} title={`Delete ${dlg.ds.name}?`}
          description={`Dashboards and saved queries that use it stop working.${dlg.ds.default ? " It is the default of its type: the oldest remaining one takes over." : ""}`}
          actions={<Confirm busy={delBusy} danger ok="Delete" onCancel={() => setDlg(null)} onOk={() => remove(dlg.ds)} />}>
          {delErr && <Alert>{delErr}</Alert>}
        </Dialog>
      )}
    </div>
  );
}

export function DatasourcesPage(p: { api: Api }) {
  return <ToastProvider><Datasources {...p} /></ToastProvider>;
}

/** The page is for administrators: the server decides (an admin-only read answers 403 to anyone else), the client only shows a notice. */
export function AdminGate(p: { api: Api; children?: ComponentChildren }) {
  const probe = useAsync(() => p.api.get("/v1/store/policy").then(() => true, (e) => { if (e instanceof ApiError && e.status === 403) return false; throw e; }), []);
  if (probe.loading) return <Loading />;
  if (probe.data === false) return <p role="alert" data-testid="admin-only" class="ds-missing">This page is for administrators.</p>;
  return <>{probe.error && <Alert>{probe.error}</Alert>}{p.children}</>;
}
