// X25.p21-5: remove a person (admin only). The server needs the administrator's own password again; the first press only checks (a dry run, nothing is erased),
// the second does it. What is erased and what is kept follows docs/PRIVACY.md. The shell session ends nothing; the list is read again afterwards.
import { useEffect, useState } from "preact/hooks";
import { lockLeft, useConfirmLock } from "./confirm-lock";
import { Alert, Button, Dialog, Input, Select } from "@nebula/ui";
import type { Actor, Directory, Subject } from "./model";
import type { RemovalCounts, Store } from "./store";

const KINDS: [keyof RemovalCounts, string, string][] = [
  ["sessions", "sign-in", "sign-ins"], ["tokens", "API token", "API tokens"], ["agentConversations", "assistant conversation", "assistant conversations"], ["feedbackItems", "feedback item", "feedback items"],
  ["personalStorage", "saved query or setting", "saved queries and settings"], ["privateDashboards", "private dashboard", "private dashboards"], ["privateObjects", "private object of an extension", "private objects of extensions"], ["serviceIdentitiesRevoked", "service identity (revoked)", "service identities (revoked)"],
  ["channelRecipientEntries", "notification recipient", "notification recipients"], ["sharedDashboardsHandedOver", "shared dashboard handed over", "shared dashboards handed over"], ["otherObjectsHandedOver", "other object handed over", "other objects handed over"],
];
/** The counts the server gave for the removal, as plain phrases. Zero kinds are left out. */
export function countPhrases(c: RemovalCounts): string[] { return KINDS.filter(([k]) => c[k]).map(([k, one, many]) => `${c[k]} ${c[k] === 1 ? one : many}`); }

export function RemovePerson({ x, dir, actor, subject, busy, onRemoved, routes }: { routes?: () => Promise<boolean>; x: Store; dir: Directory; actor: Actor; subject: Subject; busy: boolean; onRemoved: (name: string) => void }) {
  const [open, setOpen] = useState(false);
  const [pw, setPw] = useState("");
  const [successor, setSuccessor] = useState("");
  const [step, setStep] = useState<"ask" | "sure">("ask");
  const [wait, setWait] = useState(false);
  const [counts, setCounts] = useState<RemovalCounts | null>(null);
  const { err, setErr, lock, fail } = useConfirmLock();
  const [mailTo, setMailTo] = useState(false); // X25.p26-3: how many addresses the alert routes hold; the note about them shows only when there are some
  useEffect(() => { if (open && routes) routes().then(setMailTo, () => 0); }, [open]);
  const me = actor.me ?? "";
  if (subject.kind !== "user") return null;
  const self = subject.id === me;
  const others = dir.people.filter((p) => p.id !== subject.id && !p.disabled);
  const person = dir.people.find((p) => p.id === subject.id);
  const groups = (person?.groups ?? []).length, roles = (person?.roles ?? []).length;
  const leaves = [groups ? `leave ${groups} ${groups === 1 ? "group" : "groups"}` : "", roles ? `lose ${roles} ${roles === 1 ? "role" : "roles"}` : ""].filter(Boolean).join(" and ");
  const close = () => { setOpen(false); setPw(""); setSuccessor(""); setStep("ask"); setErr(""); setCounts(null); };
  const chosen = successor || me;
  const phrases = counts ? countPhrases(counts) : [];
  const check = async () => {
    setErr(""); setWait(true);
    try { setCounts(await x.removePerson(subject.id, pw, chosen, true)); setStep("sure"); } catch (e) { fail(e); } finally { setWait(false); }
  };
  const remove = async () => {
    setErr(""); setWait(true);
    try { await x.removePerson(subject.id, pw, chosen, false); const n = subject.name; close(); onRemoved(n); } catch (e) { fail(e); setStep("ask"); } finally { setWait(false); }
  };
  return (
    <div class="ac-remove" data-testid="remove-person">
      <h3 class="ac-h3">Remove this person</h3>
      {self ? <p class="ac-note" data-testid="remove-self">You cannot remove your own account here. Another administrator can do it.</p>
        : <><p class="ac-note">Removes {subject.name} from this workspace and erases what Nebula stores about them. It cannot be undone.</p>
          <Button variant="danger" size="sm" disabled={busy} data-testid="remove-open" onClick={() => { setOpen(true); setStep("ask"); }}>Remove person</Button></>}
      <Dialog open={open} onClose={close} title={`Remove ${subject.name}?`} description="This cannot be undone.">
        <div data-testid="remove-dialog" class="ac-remove-body">
          <p class="ac-note"><strong>Erased:</strong> their sign-ins and sessions, API tokens, assistant conversations, feedback, journeys, saved queries and personal settings, and their name and contact.{leaves ? ` They also ${leaves}.` : ""}</p>
          <p class="ac-note"><strong>Handed over:</strong> things they own that other people use, such as a shared dashboard, go to the person you choose below. <strong>Kept:</strong> the audit log, which holds only an anonymous id for them, and the publisher keys other workspaces already trust. {mailTo && <><b data-testid="remove-routes">Alert routes:</b> addresses in a route's "Mail to" stay until you change them under Notifications.</>}</p>
          <Select label="Hand shared content to" value={chosen} data-testid="remove-successor" onChange={(e: Event) => { setSuccessor((e.target as HTMLSelectElement).value); setStep("ask"); setErr(""); }}
            options={others.map((p) => ({ value: p.id, label: p.id === me ? `${p.username} (you)` : p.username }))} />
          <Input label="Your own password" type="password" autocomplete="current-password" value={pw} data-testid="remove-password" hint="Enter the password you sign in with, to confirm it is you."
            onInput={(e) => { setPw((e.target as HTMLInputElement).value); setStep("ask"); setErr(""); }} />
          {step === "sure" && <Alert tone="warning"><span data-testid="remove-checked">Your password is right and {subject.name} can be removed. Nothing has been erased yet.</span></Alert>}
          {step === "sure" && counts && <p class="ac-note" data-testid="remove-counts">{phrases.length ? `This will erase or hand over: ${phrases.join(", ")}. Shared content goes to the person you chose.` : "There is nothing stored about them to erase or hand over."}</p>}
          {err && <p class="ac-err" role="alert" data-testid="remove-error">{err}</p>}
          {lock > 0 && <p class="ac-note" aria-hidden="true" data-testid="remove-lock-left">Checks are available again in {lockLeft(lock)}.</p>}
          <div class="nb-dialog-actions">
            <Button variant="ghost" data-testid="remove-cancel" onClick={close}>Cancel</Button>
            {step === "ask" ? <Button variant="outline" loading={wait} disabled={!pw || wait || !chosen || lock > 0} data-testid="remove-check" onClick={() => void check()}>Check and continue</Button>
              : <Button variant="danger" loading={wait} disabled={lock > 0} data-testid="remove-confirm" onClick={() => void remove()}>{`Remove ${subject.name} for good`}</Button>}
          </div>
        </div>
      </Dialog>
    </div>
  );
}
