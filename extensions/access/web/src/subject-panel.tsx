// The side panel of one person or group: why each ability is held, the roles behind it, and one-click changes (an access level preset, one more
// role, taking a role away). A change is previewed with its warnings first; the server's refusals are shown under the control they belong to.
import { useEffect, useRef, useState } from "preact/hooks";
import { Button, Dialog, Icon, Radio, Select } from "@nebula/ui";
import { CAPS, LEVELS, accountLevel, currentLevels, describeVia, dsLabel, groupName, has, levelWarnings, lostByUnbind, mayGive, missing, planLevel, reachOf, roleWarnings, whyText, type Directory, type Actor, type Plain, type Subject } from "./model";
import { FieldError, Warnings } from "./common";
import { RemovePerson } from "./remove-person";
import { UnlockPerson } from "./unlock-person";
import type { Store } from "./store";

export function SubjectPanel({ x, dir, actor, subject, onClose, busy, go, onRemoved, routes }: { routes?: () => Promise<boolean>; onRemoved?: (name: string) => void; go?: (path: string) => void; x: Store; dir: Directory; actor: Actor; subject: Subject; onClose: () => void; busy: boolean }) {
  const reach = reachOf(subject, dir);
  const head = useRef<HTMLHeadingElement>(null);
  const doneLine = useRef<HTMLParagraphElement>(null);
  const [want, setWant] = useState<string | null | undefined>(undefined); // undefined: nothing chosen yet; null: no level
  const [extra, setExtra] = useState("");
  const [err, setErr] = useState<{ at: string; p: Plain } | null>(null);
  const [done, setDone] = useState("");
  const [takeaway, setTakeaway] = useState<string | null>(null);
  useEffect(() => { head.current?.focus(); head.current?.scrollIntoView?.({ block: "nearest" }); setWant(undefined); setErr(null); setDone(""); setExtra(""); setTakeaway(null); }, [subject.kind, subject.id]);

  const levels = currentLevels(subject, dir);
  const acct = accountLevel(subject, dir);
  const steps = want === undefined ? [] : planLevel(subject, want, dir);
  const warn = want === undefined ? [] : levelWarnings(subject, want, dir);
  const roleOpts = dir.roles.filter((r) => !LEVELS.some((l) => l.role === r.name)).map((r) => {
    const m = missing(actor, r.scopes, r.datasources, dir);
    return { value: r.name, label: m.length ? `${r.name} (you do not hold ${m[0]})` : r.name, disabled: m.length > 0 };
  });
  const lackLevel = LEVELS.map((l) => { const r = dir.roles.find((x2) => x2.name === l.role); return r ? missing(actor, r.scopes, r.datasources, dir)[0] : undefined; }).find(Boolean) ?? "";
  const bound = dir.bindings.filter((b) => b.kind === subject.kind && b.principal === subject.id);
  const canNote = subject.kind === "user" && !!dir.people.find((p) => p.id === subject.id)?.roles?.length;

  const run = async (at: string, f: () => Promise<void>, ok: string) => {
    setErr(null); setDone("");
    try {
      await f(); setDone(ok); setWant(undefined); setExtra("");
      // P11-11: the result line is in view (the panel is long), and a change to the person's own roles is told to the shell so the chip and navigation follow
      setTimeout(() => doneLine.current?.scrollIntoView?.({ block: "nearest" }), 0);
      if (subject.kind === "user" && actor.me === subject.id) document.dispatchEvent(new CustomEvent("nebula:session-changed"));
    } catch (e) { setErr({ at, p: e as Plain }); }
  };
  const levelRole = (r: string) => dir.roles.find((x2) => x2.name === r);

  return (
    <aside class="ac-panel" aria-labelledby="ac-panel-h" data-testid="subject-panel">
      <div class="ac-panel-head">
        <h2 id="ac-panel-h" tabIndex={-1} ref={head} class="ac-panel-title">{subject.name}</h2>
        <Button variant="ghost" size="sm" onClick={onClose} data-testid="panel-close" aria-label={`Close the panel for ${subject.name}`}><Icon name="x" size={14} />Close</Button>
      </div>
      <p class="ac-sub">{subject.kind === "group" ? (subject.source === "idp" ? "A group from your identity provider" : "A group") : "A person"}{subject.disabled ? ", disabled" : ""}</p>

      <h3 class="ac-h3">What they can do</h3>
      <ul class="ac-list" data-testid="panel-caps">
        {CAPS.map((c) => (
          <li key={c.scope} data-on={has(reach, c.scope) ? "yes" : "no"} data-testid={`why-${c.scope}`}>
            <Icon name={has(reach, c.scope) ? "check" : "x"} size={14} />
            <span><strong>{c.label}</strong>: {has(reach, c.scope) ? "yes" : "no"}<span class="ac-why"> {has(reach, c.scope) ? "through " + whyText(reach, c.scope, dir) : "no role gives it"}</span></span>
          </li>
        ))}
        <li data-testid="why-ds"><Icon name="key" size={14} /><span><strong>Data sources</strong>: {reach.allDs ? "all of them" : reach.ds.size ? [...reach.ds.keys()].map((d) => dsLabel(d, dir)).join(", ") : "none"}</span></li>
      </ul>

      <h3 class="ac-h3">Roles</h3>
      {reach.roles.length === 0 ? <p class="ac-note" data-testid="no-roles">No roles yet, so nothing is allowed.</p> : (
        <ul class="ac-list" data-testid="panel-roles">
          {reach.roles.map((v) => {
            const b = v.how === "binding" ? bound.find((x2) => x2.role === v.role) : undefined;
            return (
              <li key={v.role + v.how + (v.group ?? "")}>
                <span><strong>{v.role}</strong> <span class="ac-why">{describeVia(v, dir).replace(/^role \S+ /, "")}</span></span>
                {b && <Button variant="ghost" size="sm" data-testid={`unbind-${v.role}`} disabled={busy} aria-label={`Take away the role ${v.role} from ${subject.name}`}
                  onClick={() => { setErr(null); setDone(""); setTakeaway(v.role); }}>Take away</Button>}
              </li>
            );
          })}
        </ul>
      )}
      {canNote && <p class="ac-note" data-testid="account-note">Roles set on the account itself are set by the identity provider or the workspace configuration, so they are not changed here. </p>}
      {canNote && go && <Button variant="ghost" size="sm" data-testid="account-link" onClick={() => go("/settings/me")}>See your own account</Button>}
      <FieldError err={err} at="roles" />

      <h3 class="ac-h3" id="ac-level-h">Access level</h3>
      {acct && <p class="ac-note" data-testid="account-level">{acct.label}, set on the account. A level chosen here is added as a binding on top of it; it does not replace the account role.</p>}
      {lackLevel && <p class="ac-note" data-testid="levels-lack">You cannot give the levels marked as not available: you do not hold {lackLevel}.</p>}
      <div role="radiogroup" aria-labelledby="ac-level-h" class="ac-levels" data-testid="levels">
        {LEVELS.map((l) => {
          const r = levelRole(l.role);
          const m = r ? missing(actor, r.scopes, r.datasources, dir) : ["this role"];
          return <Radio key={l.role} name="ac-level" label={l.label} description={m.length ? `${l.plain} Not available to you.` : l.plain} data-testid={`level-${l.role}`}
            checked={want === undefined ? levels.includes(l.role) : want === l.role} disabled={busy || m.length > 0} onChange={() => { setWant(l.role); setErr(null); setDone(""); }} />;
        })}
        <Radio name="ac-level" label="No preset level" description="Remove the built-in level; other roles stay." data-testid="level-none" checked={want === undefined ? levels.length === 0 : want === null} disabled={busy} onChange={() => { setWant(null); setErr(null); setDone(""); }} />
      </div>
      {want !== undefined && (
        <div class="ac-preview" data-testid="level-preview">
          {steps.length === 0 ? <p class="ac-note">Nothing would change.</p> : (
            <ul class="ac-list">{steps.map((s, i) => <li key={i}><Icon name={s.op === "put" ? "plus" : "x"} size={14} /><span>{s.op === "put" ? `Give the ${s.role} level` : `Take the ${s.role} level away`}</span></li>)}</ul>
          )}
          <Warnings list={warn} />
          <div class="ac-row">
            <Button size="sm" data-testid="level-apply" disabled={busy || steps.length === 0} loading={busy} onClick={() => void run("level", () => x.applySteps(steps), "Saved.")}>Apply</Button>
            <Button size="sm" variant="ghost" onClick={() => { setWant(undefined); setErr(null); }}>Cancel</Button>
          </div>
        </div>
      )}
      <FieldError err={err} at="level" />

      {roleOpts.length > 0 && (
        <div class="ac-add" data-testid="add-role">
          <Select label="Give another role" value={extra} data-testid="extra-role" onChange={(e: Event) => { setExtra((e.target as HTMLSelectElement).value); setErr(null); }}
            options={[{ value: "", label: "Choose a role" }, ...roleOpts.filter((o) => !reach.roles.some((v) => v.role === o.value && v.how !== "group"))]} />
          <Button size="sm" variant="outline" data-testid="extra-role-add" disabled={!extra || busy || !mayGive(actor, dir.roles.find((r) => r.name === extra)?.scopes ?? [], dir.roles.find((r) => r.name === extra)?.datasources ?? [])}
            onClick={() => void run("extra", () => x.bind(subject.kind, subject.id, extra), `Gave ${extra}.`)}>Give role</Button>
          <FieldError err={err} at="extra" />
        </div>
      )}
      {extra && <Warnings list={(() => { const r = dir.roles.find((x2) => x2.name === extra); return r ? roleWarnings(r.scopes, r.datasources) : []; })()} />}
      {takeaway && (() => {
        const mine = subject.kind === "user" && actor.me === subject.id;
        const r = dir.roles.find((q) => q.name === takeaway);
        const isAdmin = !!r?.scopes.includes("admin");
        const lost = lostByUnbind(subject, takeaway, dir);
        const who = mine ? "you" : subject.name;
        const effect = lost.length ? `${mine ? "You" : subject.name} will lose: ${lost.join(", ")}.` : `${mine ? "You" : subject.name} will keep every ability, because another role still gives it.`;
        const head = mine && isAdmin ? "You will stop being an administrator. Another administrator can give it back." : isAdmin ? `${subject.name} will stop being an administrator.` : "";
        return (
          <Dialog open onClose={() => setTakeaway(null)} title={mine ? `Take away your own ${takeaway} role?` : `Take away ${takeaway} from ${subject.name}?`} description={[head, effect].filter(Boolean).join(" ")}>
            <div class="nb-dialog-actions" data-testid="takeaway-dialog">
              <Button variant="ghost" data-testid="takeaway-cancel" onClick={() => setTakeaway(null)}>Cancel</Button>
              <Button variant="danger" loading={busy} data-testid="takeaway-confirm" onClick={() => { const role = takeaway; setTakeaway(null); void run("roles", () => x.unbind(subject.kind, subject.id, role), mine ? `You no longer have ${role}.` : `Took ${role} away from ${subject.name}.`); }}>{mine ? "Take away my role" : "Take away"}</Button>
            </div>
          </Dialog>
        );
      })()}
      {subject.kind === "user" && <UnlockPerson x={x} subject={subject} self={subject.id === actor.me} />}
      {subject.kind === "user" && <RemovePerson routes={routes} x={x} dir={dir} actor={actor} subject={subject} busy={busy} onRemoved={(n) => { onClose(); onRemoved?.(n); }} />}
      {done && <p class="ac-ok" role="status" data-testid="panel-done" ref={doneLine}><Icon name="check" size={14} />{done}</p>}
      {subject.kind === "group" && <p class="ac-note">{groupName(subject.id, dir)} has {dir.groups.find((g) => g.id === subject.id)?.memberCount ?? 0} members. Add or remove members on the Groups tab.</p>}
    </aside>
  );
}

