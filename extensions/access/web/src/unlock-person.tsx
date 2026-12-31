// X25.p23-3: an administrator clears a person's sign-in lock from the person panel. The server needs the administrator's own password again (step-up) and
// refuses a person the administrator may not manage. The user list does not say who is locked (no lockedUntil field), so the action is always there and says what it found.
import { useState } from "preact/hooks";
import { Button, Dialog, Input } from "@nebula/ui";
import { lockedLine, type Subject } from "./model";
import type { Store } from "./store";
import { lockLeft, useConfirmLock } from "./confirm-lock";

export function UnlockPerson({ x, subject, self }: { x: Store; subject: Subject; self: boolean }) {
  const [open, setOpen] = useState(false);
  const [pw, setPw] = useState("");
  const [wait, setWait] = useState(false);
  const [done, setDone] = useState("");
  const line = lockedLine(subject.lockedUntil); // absent when the person is not locked, or when this administrator may not see it: the action stays reachable either way
  const { err, setErr, lock, fail } = useConfirmLock();
  if (subject.kind !== "user" || self) return null;
  const close = () => { setOpen(false); setPw(""); setErr(""); };
  const go = async () => {
    setErr(""); setWait(true);
    try {
      const r = await x.unlockPerson(subject.id, pw);
      setDone(r.signInLocked || r.stepUpLocked ? `The lock is cleared. ${subject.name} can sign in again.` : `No lock was holding for ${subject.name}; nothing changed.`);
      close();
    } catch (e) { fail(e); } finally { setWait(false); }
  };
  return (
    <div class="ac-remove" data-testid="unlock-person">
      <h3 class="ac-h3">Sign-in lock</h3>
      {line
        ? <p class="ac-note ac-warn" role="status" data-testid="unlock-locked">{line} Clearing the lock lets {subject.name} sign in again; their password does not change.</p>
        : <p class="ac-note" data-testid="unlock-not-locked">Sign-in is not locked. Five wrong passwords lock a sign-in name for 15 minutes, whoever typed them.</p>}
      <Button variant={line ? "outline" : "ghost"} size="sm" data-testid="unlock-open" onClick={() => { setDone(""); setOpen(true); }}>{line ? "Unlock sign-in" : "Clear a lock anyway"}</Button>
      {done && <p class="ac-ok" role="status" data-testid="unlock-done">{done}</p>}
      <Dialog open={open} onClose={close} title={`Unlock ${subject.name}?`} description="Enter your own password to confirm it is you.">
        <div data-testid="unlock-dialog" class="ac-remove-body">
          <Input label="Your own password" type="password" autocomplete="current-password" value={pw} data-testid="unlock-password" hint="Enter the password you sign in with."
            onInput={(e) => { setPw((e.target as HTMLInputElement).value); setErr(""); }} />
          {err && <p class="ac-err" role="alert" data-testid="unlock-error">{err}</p>}
          {lock > 0 && <p class="ac-note" aria-hidden="true" data-testid="unlock-lock-left">Checks are available again in {lockLeft(lock)}.</p>}
          <div class="nb-dialog-actions">
            <Button variant="ghost" data-testid="unlock-cancel" onClick={close}>Cancel</Button>
            <Button variant="primary" loading={wait} disabled={!pw || wait || lock > 0} data-testid="unlock-confirm" onClick={() => void go()}>Unlock sign-in</Button>
          </div>
        </div>
      </Dialog>
    </div>
  );
}
