// Roles: the list, the template gallery and the role editor. A role is a set of abilities plus the data sources it reaches. The editor offers
// only what the signed-in administrator holds: `approve:auto` and `run` appear as controls only for someone who holds them, a data source the
// administrator cannot use is not in the list, and a role that carries more than they hold opens read only.
import { useEffect, useState } from "preact/hooks";
import { Alert, Badge, Button, Checkbox, Dialog, Icon, Input, Radio } from "@nebula/ui";
import { CAPS, EXPLICIT, accountHolders, dsSummary, missing, nameProblem, roleSummary, roleWarnings, type Actor, type Directory, type Plain, type Role, type Template } from "./model";
import { FieldError, Warnings, plural } from "./common";
import type { Store } from "./store";

/** "Given to": the bindings made here and the people who hold the role on their account, so an administrator by account is not "0". */
const givenTo = (bindings: number, onAccount: number) => [plural(bindings, "binding", "bindings"), onAccount ? `${plural(onAccount, "person", "people")} on the account` : ""].filter(Boolean).join(", ");

interface Draft { name: string; isNew: boolean; scopes: string[]; all: boolean; ds: string[]; source?: string }

export function Roles({ x, dir, actor, busy }: { x: Store; dir: Directory; actor: Actor; busy: boolean }) {
  const [draft, setDraft] = useState<Draft | null>(null);
  const [del, setDel] = useState<Role | null>(null);
  // the admin scope does not widen the data source list (R86-01): a limited administrator role stays limited when it is opened and saved
  const edit = (r: Role) => setDraft({ name: r.name, isNew: false, scopes: [...r.scopes], all: r.datasources.includes("*"), ds: r.datasources.filter((d) => d !== "*") });
  const fromTemplate = (t: Template) => setDraft({ name: freeName(t.name + "-copy", dir), isNew: true, scopes: [...t.scopes], all: t.datasources.includes("*"), ds: t.datasources.filter((d) => d !== "*"), source: t.title });
  const blank = () => setDraft({ name: "", isNew: true, scopes: ["read", "query"], all: false, ds: [] });
  return (
    <section class="ac-roles" aria-label="Roles" data-testid="roles">
      <div class="ac-bar ac-bar-end">
        <p class="ac-lead">A role is a set of things people may do. Give roles to people and groups on the other tabs. The four built-in roles cannot be changed; copy a template to make your own.</p>
        <Button data-testid="new-role" onClick={blank}><Icon name="plus" size={15} />New role</Button>
      </div>
      <div class="ac-scroll" tabIndex={0} role="region" aria-label="Roles, scroll sideways for more">
        <table class="nb-table ac-table" data-testid="role-table">
          <caption class="nb-sr">Roles</caption>
          <thead><tr><th scope="col">Role</th><th scope="col">They can</th><th scope="col">Data sources</th><th scope="col">Given to</th><th scope="col"><span class="nb-sr">Actions</span></th></tr></thead>
          <tbody>{dir.roles.map((r) => (
            <tr key={r.name} data-testid={`role-${r.name}`}>
              <th scope="row">{r.name} {r.builtin && <Badge tone="neutral">Built in</Badge>}</th>
              <td>{roleSummary(r)}</td><td>{dsSummary(r)}</td><td data-testid={`given-${r.name}`}>{givenTo(r.bindings, accountHolders(r.name, dir))}</td>
              <td class="ac-acts">
                <Button variant="ghost" size="sm" data-testid={`view-${r.name}`} aria-label={`${r.builtin ? "View" : "Edit"} the role ${r.name}`} onClick={() => edit(r)}>{r.builtin ? "View" : "Edit"}</Button>
                {!r.builtin && <Button variant="ghost" size="sm" data-testid={`delete-${r.name}`} aria-label={`Delete the role ${r.name}`} onClick={() => setDel(r)}>Delete</Button>}
              </td>
            </tr>
          ))}</tbody>
        </table>
      </div>

      <h2 class="ac-h2" id="ac-tpl-h">Role templates</h2>
      <p class="ac-lead">Start from a template; you can change everything before saving.</p>
      <ul class="ac-gallery" aria-labelledby="ac-tpl-h" data-testid="templates">{dir.templates.map((t) => {
        const m = missing(actor, t.scopes, t.datasources, dir);
        return (
          <li key={t.name} class="ac-tpl" data-testid={`template-${t.name}`}>
            <h3 class="ac-tpl-title">{t.title}</h3>
            <p class="ac-tpl-desc">{t.description}</p>
            <p class="ac-note">{roleSummary(t)}. {dsSummary(t)}.</p>
            <Button size="sm" variant="outline" data-testid={`use-${t.name}`} disabled={m.length > 0} aria-label={`Use this template: ${t.title}`} onClick={() => fromTemplate(t)}>Use this template</Button>
            {m.length > 0 && <p class="ac-note" data-testid={`tpl-blocked-${t.name}`}>You cannot use this: you do not hold {m[0]}.</p>}
          </li>
        );
      })}</ul>
      {draft && <Editor key={draft.name + draft.isNew} x={x} dir={dir} actor={actor} draft={draft} busy={busy} onClose={() => setDraft(null)} />}
      {del && <DeleteRole x={x} role={del} busy={busy} onClose={() => setDel(null)} />}
    </section>
  );
}

/** What Administer carries with it (the server reads these as held by an administrator): shown ticked and locked in the editor so it agrees with the matrix (P11-06). */
const IMPLIED = ["read", "write", "query", "agent"];
const freeName = (base: string, dir: Directory) => { let n = base, i = 2; while (dir.roles.some((r) => r.name === n)) n = `${base}-${i++}`; return n; };

function Editor({ x, dir, actor, draft, busy, onClose }: { x: Store; dir: Directory; actor: Actor; draft: Draft; busy: boolean; onClose: () => void }) {
  const orig = dir.roles.find((r) => r.name === draft.name && !draft.isNew);
  const readOnly = !!orig?.builtin;
  const lack = orig ? missing(actor, orig.scopes, orig.datasources, dir) : [];
  const locked = readOnly || lack.length > 0;
  const [name, setName] = useState(draft.name);
  const [scopes, setScopes] = useState<string[]>(draft.scopes);
  const [all, setAll] = useState(draft.all);
  const [ds, setDs] = useState<string[]>(draft.ds);
  const [err, setErr] = useState<{ at: string; p: Plain } | null>(null);
  const [saving, setSaving] = useState(false);
  useEffect(() => { setErr(null); }, [name, scopes, all, ds]);
  // controls the actor does not hold are not drawn at all (approve:auto and run), and an unusable data source is not listed
  const offered = CAPS.filter((c) => !EXPLICIT.includes(c.scope) || actor.scopes.has(c.scope) || scopes.includes(c.scope));
  const dsList = dir.datasources.filter((d) => actor.allDs || actor.ds.has(d.id) || ds.includes(d.id));
  const effectiveDs = all ? ["*"] : ds;
  const toggle = (s: string, on: boolean) => setScopes(on ? [...new Set([...scopes, s])] : scopes.filter((x2) => x2 !== s));
  const bad = draft.isNew ? nameProblem("role", name) : "";
  const nameTaken = draft.isNew && dir.roles.some((r) => r.name === name);
  const save = async (e: Event) => {
    e.preventDefault();
    if (bad || nameTaken) { setErr({ at: "name", p: { code: "name", field: "name", text: nameTaken ? "That name is taken. Choose another." : bad } }); return; }
    setSaving(true); setErr(null);
    try { await x.putRole(name, scopes.includes("admin") ? [...new Set([...scopes, ...IMPLIED])] : scopes, effectiveDs); /* what Administer includes is saved as ticked, so the role list and the matrix agree (P11-06) */ onClose(); } catch (er) { const p = er as Plain; setErr({ at: p.field === "datasources" ? "datasources" : p.field === "name" ? "name" : p.code === "escalation_refused" ? "scopes" : "form", p }); } finally { setSaving(false); }
  };
  return (
    <Dialog open onClose={onClose} title={readOnly ? `Role ${draft.name}` : draft.isNew ? "New role" : `Edit ${draft.name}`}
      description={draft.source ? `Started from the template ${draft.source}.` : readOnly ? "Built-in roles cannot be changed." : undefined}>
      <form class="ac-form" data-testid="role-form" onSubmit={(e) => void save(e)}>
        {draft.isNew ? <Input label="Name" value={name} data-testid="role-name" required maxLength={128} error={err?.at === "name" ? err.p.text : name ? bad || (nameTaken ? "That name is taken. Choose another." : undefined) : undefined}
          hint="Letters, digits and . _ - @ : only." onInput={(e: Event) => setName((e.target as HTMLInputElement).value)} /> : <p class="ac-sub">Name: <strong>{draft.name}</strong></p>}
        {lack.length > 0 && !readOnly && <Alert tone="warning">This role holds access you do not have yourself ({lack.join(", ")}), so you can look at it but not change it.</Alert>}
        <fieldset class="ac-set" disabled={locked}>
          <legend>What people with this role can do</legend>
          {offered.map((c) => { const inc = scopes.includes("admin") && c.scope !== "admin" && IMPLIED.includes(c.scope); return (
            <Checkbox key={c.scope} label={c.label} description={inc ? `${c.plain} Included with Administer.` : c.plain} checked={inc || scopes.includes(c.scope)} disabled={inc || undefined}
              data-testid={`scope-${c.scope}`} onChange={(e: Event) => toggle(c.scope, (e.target as HTMLInputElement).checked)} />
          ); })}
          <FieldError err={err} at="scopes" />
        </fieldset>
        <fieldset class="ac-set" disabled={locked}>
          <legend>Data sources they can query</legend>
          {scopes.includes("admin") && <p class="ac-note" data-testid="ds-admin-note">Administrator rights apply to the data sources you pick, and only those. They include changing shared content and using the assistant. Choose Every data source for all of them.</p>}
          <Radio name="ds-mode" label="Every data source" description={actor.allDs ? "Including ones added later." : "You cannot give this: you do not reach every data source yourself."} checked={all} disabled={!actor.allDs} data-testid="ds-all" onChange={() => setAll(true)} />
          <Radio name="ds-mode" label="Only the ones I pick" checked={!all} data-testid="ds-some" onChange={() => setAll(false)} />
          {!all && (dsList.length === 0 ? <p class="ac-note">There are no data sources you can give.</p> : dsList.map((d) => (
            <Checkbox key={d.id} label={d.name || d.id} checked={ds.includes(d.id)} data-testid={`ds-${d.id}`} onChange={(e: Event) => setDs((e.target as HTMLInputElement).checked ? [...ds, d.id] : ds.filter((z) => z !== d.id))} />
          )))}
          <FieldError err={err} at="datasources" />
        </fieldset>
        <Warnings list={roleWarnings(scopes, effectiveDs)} />
        {err?.at === "form" && <p class="ac-err" role="alert" data-testid="err-form" data-code={err.p.code}><Icon name="alert-circle" size={14} /><span>{err.p.text}</span></p>}
        <div class="nb-dialog-actions">
          <Button variant="ghost" onClick={onClose}>{locked ? "Close" : "Cancel"}</Button>
          {!locked && <Button type="submit" loading={saving} disabled={busy || (draft.isNew && (!name || !!bad))} data-testid="role-save">Save role</Button>}
        </div>
      </form>
    </Dialog>
  );
}

function DeleteRole({ x, role, busy, onClose }: { x: Store; role: Role; busy: boolean; onClose: () => void }) {
  const [err, setErr] = useState<{ at: string; p: Plain } | null>(null);
  const [work, setWork] = useState(false);
  const go = async () => { setWork(true); setErr(null); try { await x.deleteRole(role.name); onClose(); } catch (e) { setErr({ at: "delete", p: e as Plain }); } finally { setWork(false); } };
  return (
    <Dialog open onClose={onClose} title={`Delete the role ${role.name}?`}
      description={role.bindings ? `${plural(role.bindings, "person or group holds", "people or groups hold")} this role and will lose what it gives (${roleSummary(role).toLowerCase()}). This cannot be undone.` : "Nobody holds this role. This cannot be undone."}>
      <FieldError err={err} at="delete" />
      <div class="nb-dialog-actions"><Button variant="ghost" onClick={onClose}>Keep it</Button><Button variant="danger" loading={work} disabled={busy} data-testid="role-delete-confirm" onClick={() => void go()}>Delete role</Button></div>
    </Dialog>
  );
}
