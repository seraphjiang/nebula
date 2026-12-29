// Groups: local groups (made here, members are people of this workspace) and groups the identity provider named at login (read only, but they can
// be given a role). Members and roles are changed in the side panel; every refusal of the server is shown beside the control it came from.
import { useEffect, useRef, useState } from "preact/hooks";
import { Alert, Badge, Button, Dialog, EmptyState, Icon, Input, Select } from "@nebula/ui";
import { missing, nameProblem, roleSummary, type Actor, type Directory, type Group, type Plain } from "./model";
import { FieldError, Warnings, plural } from "./common";
import { roleWarnings } from "./model";
import type { Store } from "./store";

export function Groups({ x, dir, actor, busy, selected, onSelect }: { x: Store; dir: Directory; actor: Actor; busy: boolean; selected: string; onSelect: (id: string) => void }) {
  const [making, setMaking] = useState(false);
  const group = dir.groups.find((g) => g.id === selected);
  return (
    <section class="ac-groups" aria-label="Groups" data-testid="groups">
      <div class="ac-bar ac-bar-end">
        <p class="ac-lead">A group gives the same roles to everyone in it. Local groups are made here; identity provider groups come from sign-in and are read only.</p>
        <Button data-testid="new-group" onClick={() => setMaking(true)}><Icon name="plus" size={15} />New group</Button>
      </div>
      <div class="ac-split">
        <div>
          {dir.groups.length === 0 ? (
            <EmptyState icon="user" title="No groups yet" description="Create a group for a team, add its members, then give the group a role once." actions={<Button onClick={() => setMaking(true)} data-testid="new-group-empty">New group</Button>} />
          ) : (
            <div class="ac-scroll" tabIndex={0} role="region" aria-label="Groups, scroll sideways for more">
              <table class="nb-table ac-table" data-testid="group-table">
                <caption class="nb-sr">Groups</caption>
                <thead><tr><th scope="col">Group</th><th scope="col">Source</th><th scope="col">Members</th><th scope="col">Roles</th></tr></thead>
                <tbody>{dir.groups.map((g) => (
                  <tr key={g.id} data-testid={`group-${g.name}`}>
                    <th scope="row" class="ac-who"><button type="button" class="ac-who-btn" aria-pressed={g.id === selected} data-testid={`open-${g.name}`} onClick={() => onSelect(g.id)}><span class="ac-who-name">{g.name}</span></button></th>
                    <td><Badge tone={g.source === "idp" ? "info" : "neutral"}>{g.source === "idp" ? "Identity provider" : "Local"}</Badge></td>
                    <td>{g.source === "idp" ? <span class="ac-note">Set at sign-in</span> : g.memberCount}</td>
                    <td>{g.roles.length ? g.roles.join(", ") : <span class="ac-note">No role</span>}</td>
                  </tr>
                ))}</tbody>
              </table>
            </div>
          )}
        </div>
        {group && <GroupPanel key={group.id} x={x} dir={dir} actor={actor} group={group} busy={busy} onClose={() => onSelect("")} />}
      </div>
      <NewGroup open={making} x={x} onClose={() => setMaking(false)} onMade={(name) => { setMaking(false); onSelect("local:" + name); }} />
    </section>
  );
}

function NewGroup({ open, x, onClose, onMade }: { open: boolean; x: Store; onClose: () => void; onMade: (name: string) => void }) {
  const [name, setName] = useState(""); const [desc, setDesc] = useState(""); const [err, setErr] = useState<Plain | null>(null); const [busy, setBusy] = useState(false);
  useEffect(() => { if (!open) { setName(""); setDesc(""); setErr(null); } }, [open]); // reset on close: an effect on open could run after the person has started typing
  const bad = name ? nameProblem("group", name) : "";
  const submit = async (e: Event) => {
    e.preventDefault();
    const p = nameProblem("group", name);
    if (p) { setErr({ code: "name", field: "name", text: p }); return; }
    setBusy(true); setErr(null);
    try { await x.createGroup(name, desc); onMade(name); } catch (er) { setErr(er as Plain); } finally { setBusy(false); }
  };
  return (
    <Dialog open={open} onClose={onClose} title="New group" description="A group is a team. Give it a role afterwards so that being in it means something.">
      <form onSubmit={(e) => void submit(e)} data-testid="group-form" class="ac-form">
        <Input label="Name" value={name} data-testid="group-name" required maxLength={64} error={bad || (err && err.field === "name" ? err.text : undefined)} hint="Use letters, digits and . _ - only, for example platform-team. Create is available once the name is valid."
          onInput={(e: Event) => setName((e.target as HTMLInputElement).value)} />
        <Input label="Description (optional)" value={desc} data-testid="group-desc" maxLength={300} onInput={(e: Event) => setDesc((e.target as HTMLInputElement).value)} />
        {err && err.field !== "name" && <p class="ac-err" role="alert" data-testid="err-form" data-code={err.code}><Icon name="alert-circle" size={14} /><span>{err.text}</span></p>}
        <div class="nb-dialog-actions"><Button variant="ghost" onClick={onClose}>Cancel</Button><Button type="submit" loading={busy} data-testid="group-create" disabled={!name || !!bad}>Create group</Button></div>
      </form>
    </Dialog>
  );
}

function GroupPanel({ x, dir, actor, group, busy, onClose }: { x: Store; dir: Directory; actor: Actor; group: Group; busy: boolean; onClose: () => void }) {
  const head = useRef<HTMLHeadingElement>(null);
  const [err, setErr] = useState<{ at: string; p: Plain } | null>(null);
  const [person, setPerson] = useState(""); const [role, setRole] = useState(""); const [desc, setDesc] = useState(group.description ?? "");
  const [confirm, setConfirm] = useState(false); const [done, setDone] = useState("");
  useEffect(() => { head.current?.focus(); }, []);
  const local = group.source === "local";
  const members = group.members ?? [];
  const candidates = dir.people.filter((p) => !p.disabled && !members.some((m) => m.id === p.id));
  // adding someone to a group hands them its roles: only offer it when the actor holds those roles
  const groupLack = group.roles.flatMap((n) => { const r = dir.roles.find((r2) => r2.name === n); return r ? missing(actor, r.scopes, r.datasources, dir) : []; });
  const roleOpts = dir.roles.filter((r) => !group.roles.includes(r.name)).map((r) => { const m = missing(actor, r.scopes, r.datasources, dir); return { value: r.name, label: m.length ? `${r.name} (you do not hold ${m[0]})` : r.name, disabled: m.length > 0 }; });
  const sel = dir.roles.find((r) => r.name === role);
  const run = async (at: string, f: () => Promise<void>, ok: string) => { setErr(null); setDone(""); try { await f(); setDone(ok); return true; } catch (e) { setErr({ at, p: e as Plain }); return false; } };

  return (
    <aside class="ac-panel" aria-labelledby="ac-group-h" data-testid="group-panel">
      <div class="ac-panel-head">
        <h2 id="ac-group-h" class="ac-panel-title" tabIndex={-1} ref={head}>{group.name}</h2>
        <Button variant="ghost" size="sm" onClick={onClose} aria-label={`Close the panel for ${group.name}`} data-testid="group-close"><Icon name="x" size={14} />Close</Button>
      </div>
      <p class="ac-sub">{local ? "Local group" : "Identity provider group"}{group.description ? `: ${group.description}` : ""}</p>
      {!local && <Alert tone="info">This group comes from your identity provider, so its members are set there and change when people sign in. You can still give it a role.</Alert>}

      {local && (
        <>
          <h3 class="ac-h3">Description</h3>
          <div class="ac-add">
            <Input label="Description" value={desc} maxLength={300} data-testid="group-edit-desc" onInput={(e: Event) => setDesc((e.target as HTMLInputElement).value)} />
            <Button size="sm" variant="outline" disabled={busy || desc === (group.description ?? "")} data-testid="group-save-desc" onClick={() => void run("desc", () => x.updateGroup(group.id, desc), "Saved.")}>Save</Button>
          </div>
          <FieldError err={err} at="desc" />

          <h3 class="ac-h3">Members ({members.length})</h3>
          {members.length === 0 ? <p class="ac-note" data-testid="no-members">Nobody is in this group yet.</p> : (
            <ul class="ac-list" data-testid="members">{members.map((m) => (
              <li key={m.id}><span>{m.name}</span><Button variant="ghost" size="sm" disabled={busy} data-testid={`remove-${m.name}`} aria-label={`Remove ${m.name} from ${group.name}`}
                onClick={() => void run("members", () => x.removeMember(group.id, m.id), `Removed ${m.name}.`)}>Remove</Button></li>
            ))}</ul>
          )}
          <FieldError err={err} at="members" />
          {groupLack.length > 0 ? <p class="ac-note" data-testid="member-blocked">You cannot add people to this group: it carries access you do not hold yourself ({groupLack[0]}).</p> : (
            <div class="ac-add">
              <Select label="Add a person" value={person} data-testid="member-select" onChange={(e: Event) => { setPerson((e.target as HTMLSelectElement).value); setErr(null); }}
                options={[{ value: "", label: candidates.length ? "Choose a person" : "Everyone is already in" }, ...candidates.map((p) => ({ value: p.id, label: p.username }))]} />
              <Button size="sm" variant="outline" data-testid="member-add" disabled={!person || busy} onClick={() => void run("member", async () => { await x.addMember(group.id, person); setPerson(""); }, "Added.")}>Add</Button>
              <FieldError err={err} at="member" />
            </div>
          )}
          {group.roles.length > 0 && person && <Warnings list={group.roles.flatMap((n) => { const r = dir.roles.find((r2) => r2.name === n); return r ? roleWarnings(r.scopes, r.datasources) : []; })} />}
        </>
      )}

      <h3 class="ac-h3">Roles of this group</h3>
      {group.roles.length === 0 ? <p class="ac-note" data-testid="group-no-roles">No role yet: being in this group changes nothing.</p> : (
        <ul class="ac-list" data-testid="group-roles">{group.roles.map((n) => (
          <li key={n}><span><strong>{n}</strong> <span class="ac-why">{(() => { const r = dir.roles.find((r2) => r2.name === n); return r ? roleSummary(r) : ""; })()}</span></span>
            <Button variant="ghost" size="sm" disabled={busy} data-testid={`group-unbind-${n}`} aria-label={`Take away the role ${n} from ${group.name}`}
              onClick={() => void run("roles", () => x.unbind("group", group.id, n), `Took ${n} away.`)}>Take away</Button></li>
        ))}</ul>
      )}
      <FieldError err={err} at="roles" />
      <div class="ac-add">
        <Select label="Give a role to the group" value={role} data-testid="group-role-select" onChange={(e: Event) => { setRole((e.target as HTMLSelectElement).value); setErr(null); }}
          options={[{ value: "", label: "Choose a role" }, ...roleOpts]} />
        <Button size="sm" variant="outline" data-testid="group-role-add" disabled={!role || busy} onClick={() => void run("role", async () => { await x.bind("group", group.id, role); setRole(""); }, `Gave ${role}.`)}>Give role</Button>
        <FieldError err={err} at="role" />
      </div>
      {sel && <Warnings list={roleWarnings(sel.scopes, sel.datasources)} />}
      {done && <p class="ac-ok" role="status" data-testid="group-done"><Icon name="check" size={14} />{done}</p>}

      {local && (
        <div class="ac-danger">
          <Button variant="danger" size="sm" data-testid="group-delete" disabled={busy} onClick={() => { setConfirm(true); setErr(null); }}>Delete group</Button>
        </div>
      )}
      <Dialog open={confirm} onClose={() => setConfirm(false)} title={`Delete ${group.name}?`} description={`${plural(members.length, "person", "people")} will lose what this group gave them${group.roles.length ? ` (${group.roles.join(", ")})` : ""}. Items shared with the group stop being shared with it. This cannot be undone.`}>
        <FieldError err={err} at="delete" />
        <div class="nb-dialog-actions">
          <Button variant="ghost" onClick={() => setConfirm(false)}>Keep it</Button>
          <Button variant="danger" loading={busy} data-testid="group-delete-confirm" onClick={() => void (async () => { if (await run("delete", () => x.deleteGroup(group.id), "")) { setConfirm(false); onClose(); } })()}>Delete group</Button>
        </div>
      </Dialog>
    </aside>
  );
}
