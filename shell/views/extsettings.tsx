// Extension settings (Settings tab, lazy chunk, G9.2): a form generated from the schema an extension declares in `contributes.settings` (G9.1,
// GET/PUT /v1/ext-settings/{extId}). The schema is DATA from a third party: every title and description is drawn as text (never as HTML), no
// value is evaluated, and the server decides what is valid and who may write (the form only reads `writable`). A value that looks like a
// credential is never shown. Plain words for every refusal; keyboard and screen reader friendly (labels, descriptions, one alert).
import { useMemo, useState } from "preact/hooks";
import { Badge, Button, FormField, Input, Select, Switch } from "@nebula/ui";
import { ApiError, type Api } from "./api";
import { Alert, Loading, useAsync } from "./kit";
import { LoadError } from "./loaderror";
import { ops } from "./ops";

export type Scope = "tenant" | "user" | "datasource";
export interface SettingProp {
  key: string; type: "string" | "integer" | "number" | "boolean" | "array"; scope: Scope; writable: boolean;
  title?: string; description?: string; default?: unknown; enum?: unknown[]; minimum?: number; maximum?: number; minLength?: number; maxLength?: number; maxItems?: number; uniqueItems?: boolean;
  itemType?: string; // the scalar type of an array's items, as the server serialises it
  items?: { type?: string };
}
export interface Settings { extId: string; datasource?: string; schema: SettingProp[]; values: Record<string, unknown>; set: string[]; stale: string[] }
interface Ds { id: string; name?: string; type?: string }

const enc = encodeURIComponent;
const SAFE_KEY = /^[A-Za-z][A-Za-z0-9]{0,39}$/;

/** What the person is told about who changes a setting (the server's `writable` decides whether it is true for them now). */
export function whoText(scope: Scope, writable: boolean, needsDatasource = false): string {
  const base = scope === "tenant" ? "Everyone in this workspace shares this value. Administrators change it."
    : scope === "user" ? "Each person has their own value. You change yours."
    : "Set separately for each data source. Administrators change it.";
  if (writable) return base;
  return base + (scope === "datasource" && needsDatasource ? " Choose a data source first." : " You can read it here but not change it.");
}

/** A value that has the shape of a credential is never drawn (the server refuses to store one; an old row or a default could still hold it). */
const CREDENTIAL = /AKIA[0-9A-Z]{16}|eyJ[A-Za-z0-9_-]{10,}\.|\bsk-[A-Za-z0-9_-]{16,}|\bgh[pousr]_[A-Za-z0-9]{20,}|-----BEGIN|[A-Za-z][A-Za-z0-9+.-]*:\/\/[^/\s:@]+:[^/\s@]+@|\b(?:password|passwd|secret|token|api[_-]?key)\s*[=:]\s*\S{4,}|\bBearer\s+\S{12,}/i;
export const looksSecret = (v: unknown): boolean => (typeof v === "string" ? CREDENTIAL.test(v) : Array.isArray(v) ? v.some(looksSecret) : false);

type Draft = string | boolean;
const toDraft = (p: SettingProp, v: unknown): Draft => (p.type === "boolean" ? v === true : p.type === "array" ? (Array.isArray(v) ? v.map(String).join("\n") : "") : v === undefined || v === null ? "" : String(v));
function scalar(type: string | undefined, t: string): { ok: true; v: unknown } | { ok: false; msg: string } {
  if (type === "integer") {
    if (!/^-?\d{1,16}$/.test(t)) return { ok: false, msg: "Enter a whole number." };
    // R177-07: a JavaScript number holds a whole number exactly only up to 2^53 - 1; beyond it the figure typed would be sent as a different one
    return Number.isSafeInteger(Number(t)) ? { ok: true, v: Number(t) } : { ok: false, msg: "Enter a whole number between -9007199254740991 and 9007199254740991; larger ones cannot be kept exactly here." };
  }
  if (type === "number") return t !== "" && Number.isFinite(Number(t)) ? { ok: true, v: Number(t) } : { ok: false, msg: "Enter a number." };
  if (type === "boolean") return t === "true" || t === "false" ? { ok: true, v: t === "true" } : { ok: false, msg: "Write true or false." };
  return { ok: true, v: t };
}
/** The value the draft stands for, or a plain sentence about what to fix before it can be sent. */
export function fromDraft(p: SettingProp, d: Draft): { ok: true; v: unknown } | { ok: false; msg: string } {
  if (p.type === "boolean") return { ok: true, v: d === true };
  const t = String(d);
  if (p.type === "array") {
    const out: unknown[] = [];
    for (const line of t.split("\n").map((x) => x.trim()).filter(Boolean)) { const r = scalar(p.itemType ?? p.items?.type, line); if (!r.ok) return { ok: false, msg: `Each line is one item. ${r.msg}` }; out.push(r.v); }
    return { ok: true, v: out };
  }
  if (p.type === "string") return { ok: true, v: t };
  return scalar(p.type, t);
}

const fieldOf = (path?: string): string | undefined => (path && path.startsWith("values.") ? path.slice(7) : undefined);

/** X25.p33-2: the limit of a setting in words, shown beside its field ("Allowed: 5 to 3600."). */
export function limitText(p: SettingProp): string {
  if (p.type === "integer" || p.type === "number") {
    if (p.minimum !== undefined && p.maximum !== undefined) return `Allowed: ${p.minimum} to ${p.maximum}.`;
    if (p.minimum !== undefined) return `Allowed: ${p.minimum} or more.`;
    if (p.maximum !== undefined) return `Allowed: ${p.maximum} or less.`;
  } else if (p.type === "string" && !p.enum?.length) {
    if (p.minLength !== undefined && p.maxLength !== undefined) return `Allowed: ${p.minLength} to ${p.maxLength} characters.`;
    if (p.maxLength !== undefined) return `Allowed: up to ${p.maxLength} characters.`;
    if (p.minLength !== undefined) return `Allowed: at least ${p.minLength} characters.`;
  } else if (p.type === "array" && p.maxItems !== undefined) return `Allowed: up to ${p.maxItems} items.`;
  return "";
}
/** X25.p33-2: the problem with a draft, found while typing (the server stays the authority; this only says what it would refuse for the limits it declared). */
export function problemOf(p: SettingProp, d: Draft): string | undefined {
  const r = fromDraft(p, d);
  if (!r.ok) return r.msg;
  const v = r.v;
  if (typeof v === "number") {
    if (p.minimum !== undefined && v < p.minimum) return `must be at least ${p.minimum}; you entered ${v}`;
    if (p.maximum !== undefined && v > p.maximum) return `must be at most ${p.maximum}; you entered ${v}`;
  } else if (typeof v === "string" && p.type === "string") {
    const n = [...v].length;
    if (p.maxLength !== undefined && n > p.maxLength) return `${n} characters, the limit is ${p.maxLength}`;
    if (p.minLength !== undefined && n < p.minLength) return `${n} characters, at least ${p.minLength} are needed`;
  } else if (Array.isArray(v) && p.maxItems !== undefined && v.length > p.maxItems) return `${v.length} ${v.length === 1 ? "item" : "items"}, the limit is ${p.maxItems}`;
  return undefined;
}
/** "<label>: <problem>." for a plural or a singular name alike (X25.p33-3); a server issue such as "has 6 items" or "is below 5" loses its leading verb. */
export const problemLine = (label: string, msg: string): string => {
  const t = msg.replace(/^(is|has) /, "").replace(/\.$/, "");
  return `${label}: ${t.charAt(0).toLowerCase()}${t.slice(1)}.`;
};

function Prop(p: { prop: SettingProp; value: unknown; stored: boolean; stale: boolean; draft: Draft; error?: string; busy: boolean; needsDatasource: boolean; onDraft(v: Draft): void; onReset(): void }) {
  const pr = p.prop, id = "xs-" + pr.key, label = (pr.title ?? pr.key).slice(0, 80);
  const secret = looksSecret(p.value) || (typeof p.draft === "string" && looksSecret(p.draft));
  const can = pr.writable && !p.busy;
  const dflt = pr.default === undefined ? undefined : looksSecret(pr.default) ? "hidden" : Array.isArray(pr.default) ? pr.default.join(", ") : String(pr.default);
  const hint = [pr.description ? String(pr.description).slice(0, 300) : "", limitText(pr), whoText(pr.scope, pr.writable, p.needsDatasource), dflt !== undefined ? `Default: ${dflt === "" ? "empty" : dflt}.` : ""].filter(Boolean).join(" ");
  let control: preact.JSX.Element;
  if (secret) control = <FormField label={label} hint="This value looks like a credential, so it is not shown. Reset it to the default, or replace it." htmlFor={id}><input id={id} class="nb-input" value="" placeholder="hidden" readOnly /></FormField>;
  else if (pr.type === "boolean") control = <div class="nb-field"><Switch id={id} label={label} checked={p.draft === true} disabled={!can} onChange={(e) => p.onDraft((e.target as HTMLInputElement).checked)} aria-describedby={id + "-d" + (p.error ? " " + id + "-e" : "")} aria-invalid={p.error ? "true" : undefined} /></div>;
  else if (pr.type === "string" && pr.enum?.length) control = <Select id={id} label={label} value={String(p.draft)} disabled={!can} aria-describedby={id + "-d" + (p.error ? " " + id + "-e" : "")} aria-invalid={p.error ? "true" : undefined} onChange={(e) => p.onDraft((e.target as HTMLSelectElement).value)}
    options={[...(String(p.draft) === "" ? [{ value: "", label: "Choose..." }] : []), ...pr.enum.slice(0, 50).map((x) => ({ value: String(x), label: String(x) }))]} />;
  else if (pr.type === "array") control = <FormField label={label + " (one per line)"} htmlFor={id}><textarea id={id} class="nb-input nbx-area" rows={4} value={String(p.draft)} disabled={!can} aria-describedby={id + "-d" + (p.error ? " " + id + "-e" : "")} aria-invalid={p.error ? "true" : undefined}
    onInput={(e) => p.onDraft((e.target as HTMLTextAreaElement).value)} /></FormField>;
  else control = <Input id={id} label={label} type={pr.type === "string" ? "text" : "number"} inputMode={pr.type === "integer" ? "numeric" : pr.type === "number" ? "decimal" : undefined} step={pr.type === "integer" ? 1 : pr.type === "number" ? "any" : undefined}
    min={pr.minimum} max={pr.maximum} maxLength={pr.maxLength} value={String(p.draft)} disabled={!can} aria-describedby={id + "-d" + (p.error ? " " + id + "-e" : "")} aria-invalid={p.error ? "true" : undefined} onInput={(e) => p.onDraft((e.target as HTMLInputElement).value)} />;
  return (
    <div class="nbx-prop" data-testid={"xs-prop-" + pr.key} data-scope={pr.scope} data-writable={pr.writable ? "1" : "0"}>
      {control}
      <p class="nbv-muted nbx-hint" id={id + "-d"}>{hint}</p>
      {p.error && <p class="nb-error" id={id + "-e"} role="alert" data-testid={"xs-error-" + pr.key}>{problemLine(label, p.error)}</p>}
      <p class="nbx-meta">
        <Badge tone="neutral">{pr.scope === "tenant" ? "Workspace" : pr.scope === "user" ? "You" : "Data source"}</Badge>{" "}
        {!pr.writable && (pr.scope === "datasource" && p.needsDatasource ? <Badge tone="info">Choose a data source first</Badge> : <Badge tone="warning">read only</Badge>)}{" "}
        {p.stale && <span data-testid={"xs-stale-" + pr.key}><Badge tone="warning">saved value no longer valid</Badge></span>}{" "}
        {p.stored && !p.stale && <Badge tone="info">changed from the default</Badge>}{" "}
        {pr.writable && (p.stored || p.stale) && <Button variant="ghost" size="sm" data-testid={"xs-reset-" + pr.key} disabled={p.busy} aria-label={`Reset to default: ${label}`} onClick={p.onReset}>Reset to default</Button>}
      </p>
      {p.stale && <p class="nbv-muted nbx-hint">The saved value does not fit what the extension asks for now, so the default is in use. Save a new value or reset it.</p>}
    </div>
  );
}

let REV = 0;
function Form(p: { mine?: boolean; api: Api; extId: string; name: string; isAdmin: boolean; emit?(topic: string, v: unknown): void }) {
  const [ds, setDs] = useState("");
  const [saved, setSaved] = useState(false); // kept here: a save reloads the form (new key), which would drop it
  const dss = useAsync(() => p.api.get<{ items: Ds[] }>("/v1/datasources", { limit: 200 }).then((r) => r.items).catch(() => [] as Ds[]), []);
  const cur = useAsync(() => p.api.get<Settings>(`/v1/ext-settings/${enc(p.extId)}`, ds ? { datasource: ds } : undefined), [p.extId, ds]);
  const rev = useMemo(() => ++REV, [cur.data]); // a fresh load (after a save or a reset) starts the form from what the server now holds
  if (cur.error) return <LoadError a={cur} />;
  if (!cur.data) return <Loading rows={3} />;
  return <FormBody key={p.extId + "|" + (cur.data.datasource ?? "") + "|" + rev} {...p} s={cur.data} saved={saved} setSaved={setSaved} ds={ds} setDs={(v: string) => { setSaved(false); setDs(v); }} /* R177-07: "Saved." was for the other source */ datasources={dss.data ?? []} reload={cur.reload} />;
}

function FormBody(p: { mine?: boolean; saved: boolean; setSaved(v: boolean): void; api: Api; extId: string; name: string; s: Settings; ds: string; setDs(v: string): void; datasources: Ds[]; reload(): void; emit?(topic: string, v: unknown): void }) {
  const s = p.s, props = useMemo(() => s.schema.filter((x) => SAFE_KEY.test(x.key) && (!p.mine || x.scope === "user")), [s, p.mine]); // X25.p33-1: on My extensions only the settings that belong to the person
  const [drafts, setDrafts] = useState<Record<string, Draft>>(() => Object.fromEntries(props.map((x) => [x.key, toDraft(x, s.values[x.key])])));
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [top, setTop] = useState<string>();
  const [busy, setBusy] = useState(false);
  const { saved, setSaved } = p;
  const hasDs = props.some((x) => x.scope === "datasource");
  const dirty = props.filter((x) => x.writable && drafts[x.key] !== toDraft(x, s.values[x.key]));
  // X25.p33-2: a field that was changed and breaks its limit says so while the person types, and Save waits until every one is right; a server refusal stays until the field is edited
  const live: Record<string, string> = {};
  for (const x of dirty) { const m = problemOf(x, drafts[x.key]!); if (m) live[x.key] = m; }
  const shown: Record<string, string> = { ...live, ...errors };
  const invalid = Object.keys(live).length > 0;
  const say = (e: unknown) => {
    const err = e as ApiError, per: Record<string, string> = {};
    for (const d of err.details ?? []) { const k = fieldOf(d.path); if (k) per[k] = d.issue; }
    setErrors(per);
    setTop(err.status === 403 ? "You may not change these settings. An administrator can." : err.status === 0 ? "Cannot reach the server. Nothing was saved. Check the connection and try again."
      : Object.keys(per).length ? "Some settings were refused, so nothing was saved. Correct the marked ones and save again." : [err.message, err.hint].filter(Boolean).join(" "));
  };
  const send = async (values: Record<string, unknown>, dry: boolean) => {
    const needDs = Object.keys(values).some((k) => props.find((x) => x.key === k)?.scope === "datasource");
    return p.api.request<Settings>("PUT", `/v1/ext-settings/${enc(p.extId)}`, { body: needDs ? { values, datasource: p.ds } : { values }, query: dry ? { dryRun: "true" } : undefined });
  };
  const save = async (values: Record<string, unknown>) => {
    setBusy(true); setTop(undefined); setErrors({}); setSaved(false);
    try {
      await send(values, true); // the server checks it all first (nothing is stored); then the same request is sent for real
      const out = await send(values, false);
      setSaved(true);
      p.emit?.(p.extId + ".settings.changed", Object.freeze({ ...out.values })); // ctx.settings.onChange of the extension hears this window's change
      p.reload();
    } catch (e) { say(e); } finally { setBusy(false); }
  };
  const submit = async (ev: Event) => {
    ev.preventDefault();
    const values: Record<string, unknown> = {}, bad: Record<string, string> = {};
    for (const x of dirty) { const r = fromDraft(x, drafts[x.key]!); if (r.ok) values[x.key] = r.v; else bad[x.key] = r.msg; }
    if (Object.keys(bad).length || invalid) { setErrors(bad); setTop("Some settings are not valid, so nothing was saved. Correct the marked ones and save again."); return; }
    if (!Object.keys(values).length) return;
    await save(values);
  };
  return (
    <form onSubmit={submit} noValidate data-testid="xs-form" aria-label={`Settings of ${p.name}`}>
      {hasDs && !p.mine && (
        <Select label="Data source" value={p.ds} data-testid="xs-datasource" onChange={(e) => p.setDs((e.target as HTMLSelectElement).value)}
          hint="Some settings are kept separately for each data source."
          options={[{ value: "", label: "Choose a data source..." }, ...p.datasources.map((d) => ({ value: d.id, label: (d.name ?? d.id) + (d.type ? ` (${d.type})` : "") }))]} />
      )}
      {p.mine && props.length > 0 && props.some((x) => !x.writable) && <p class="nbv-muted" data-testid="xs-readonly-note">{props.every((x) => !x.writable) ? "This sign-in may read these settings but not change them. Sign in as yourself in the browser to change yours." : "Some of these settings may be read here but not changed with this sign-in."}</p>}
      {top && <div role="alert" data-testid="xs-top-error"><Alert>{top}</Alert></div>}
      {props.map((x) => (
        <Prop key={x.key} prop={x} value={s.values[x.key]} stored={s.set.includes(x.key)} stale={s.stale.includes(x.key)} draft={drafts[x.key] ?? ""} error={shown[x.key]} busy={busy}
          needsDatasource={x.scope === "datasource" && !p.ds} onDraft={(v) => { setSaved(false); setErrors((e) => { if (!(x.key in e)) return e; const { [x.key]: _gone, ...rest } = e; return rest; }); setDrafts((d) => ({ ...d, [x.key]: v })); }}
          onReset={() => { void (async () => { await save({ [x.key]: null }); })(); }} />
      ))}
      {props.some((x) => x.writable) && <div class="nbx-actions">
        <Button type="submit" data-testid="xs-save" loading={busy} disabled={busy || dirty.length === 0 || invalid}>Save changes</Button>
        {saved && <span role="status" class="nbx-ok" style="margin:0" data-testid="xs-saved">Saved.</span>}{/* X25.p36-2: beside the button that was pressed, not above a long form; still announced */}
        {dirty.length > 0 && <Button variant="outline" data-testid="xs-revert" disabled={busy} onClick={() => { setDrafts(Object.fromEntries(props.map((x) => [x.key, toDraft(x, s.values[x.key])]))); setErrors({}); setTop(undefined); }}>Discard changes</Button>}
        {dirty.length > 0 && <span class="nbv-muted" aria-live="polite">{dirty.length} unsaved{invalid ? ". Correct the marked settings to save." : ""}</span>}
      </div>}
      {props.length === 0 && <p class="nbv-muted">This extension declares no settings you can change here.</p>}
    </form>
  );
}

/** The tab: pick an extension that declares settings, then its form. */
export function ExtSettings(p: { api: Api; isAdmin?: boolean; /** X25.p33-1: on My extensions: only the settings that belong to the person (scope user), for every extension that has any */ mine?: boolean; emit?(topic: string, v: unknown): void }) {
  const list = useAsync(async () => {
    const all = await ops(p.api).extensions();
    return all.filter((e) => { const st = (e.manifest?.contributes as { settings?: { properties?: Record<string, { scope?: string }> } } | undefined)?.settings; return !!st && (e.state === "enabled" || e.state === "approved") && (!p.mine || Object.values(st.properties ?? {}).some((x) => x?.scope === "user")); }).map((e) => ({ id: e.id, name: e.name ?? e.id }));
  }, []);
  const [pick, setPick] = useState("");
  if (list.error) return <LoadError a={list} />;
  if (!list.data) return <Loading rows={2} />;
  if (list.data.length === 0 && p.mine) return null; // nothing of the person's own to set: no section
  if (list.data.length === 0) return <p class="nbv-muted" data-testid="xs-none">No installed extension declares settings. An extension adds them with contributes.settings in its manifest.</p>;
  const id = list.data.some((e) => e.id === pick) ? pick : list.data[0]!.id, ext = list.data.find((e) => e.id === id)!;
  return (
    <div data-testid="ext-settings" class="nbx">
      <Select label="Extension" value={id} data-testid="xs-extension" onChange={(e) => setPick((e.target as HTMLSelectElement).value)} options={list.data.map((e) => ({ value: e.id, label: `${e.name} (${e.id})` }))} />
      <Form key={id} mine={p.mine} api={p.api} extId={id} name={ext.name} isAdmin={p.isAdmin === true} emit={p.emit} />
    </div>
  );
}
