// X25.p18-1: "Who can use it" in the service identity panel. A group of alert rules, a job or a workflow runs as an identity only for a person who may use it;
// the owner hands that right on to one person or group at a time, never to everyone: only a holder of both `use` and `share` can (a plain `use` grant lends the identity to a job or
// group, it cannot be handed on). The server decides every call (docs/SERVICE-IDENTITIES.md 4): the form is shown only when the server's answer for this person (`mine`) holds both,
// never by role, and a refusal is shown as a plain sentence. An administrator governs identities but holds no use right, so they see who has it and are told to ask the owner.
import { useEffect, useState } from "preact/hooks";
import { Button, Input, Select } from "@nebula/ui";
import type { Plain } from "./model";
import type { IdentityUse, Store } from "./store";

/** `owner`: the owner's name where the page already knows it (the people list an administrator loads); empty says "someone else". */
export function IdentityUsePanel({ x, id, name, owner = "" }: { x: Store; id: string; name: string; owner?: string }) {
  const [a, setA] = useState<IdentityUse | null>(null);
  const [err, setErr] = useState<Plain | null>(null);
  const [busy, setBusy] = useState(false);
  const [kind, setKind] = useState<"user" | "group">("user");
  const [who, setWho] = useState("");
  useEffect(() => { let live = true; setA(null); setErr(null); x.identityUse(id).then((r) => live && setA(r), (e) => live && setErr(e as Plain)); return () => { live = false; }; }, [x, id]);
  const run = async (f: () => Promise<IdentityUse>) => { setBusy(true); setErr(null); try { setA(await f()); return true; } catch (e) { setErr(e as Plain); return false; } finally { setBusy(false); } };
  const canShare = !!a?.mine.includes("share") && !!a?.mine.includes("use"); // the server's answer, not the role: an administrator holds share but never use
  const users = (a?.grants ?? []).filter((g) => g.kind !== "everyone" && g.level === "use");
  return (
    <section data-testid="identity-use" aria-labelledby="ac-use-h">
      <h3 class="ac-h3" id="ac-use-h">Who can use it</h3>
      <p class="ac-note">Lending an identity to a group of alert rules, a job or a workflow needs the right to use it. It is given to one person or group at a time, never to everyone, and approving a group needs it too.</p>
      {!a && !err && <p class="ac-note" role="status">Loading who can use it...</p>}
      {a && (
        <>
          <ul class="ac-plain" aria-label={`Who can use ${name}`} data-testid="identity-use-list">
            <li data-testid="identity-use-owner">{a.ownedByMe ? "You" : a.workspace ? "The workspace" : owner || "Someone else"} <span class="ac-note">owner</span></li>
            {users.map((g) => (
              <li key={g.kind + g.id} data-testid={`identity-use-${g.kind}-${g.id}`}>{g.kind === "group" ? `Group ${g.id.replace(/^local:/, "")}` : g.name || g.id}
                {canShare && <Button variant="ghost" size="sm" disabled={busy} aria-label={`Remove ${g.name || g.id} from the people who can use ${name}`} data-testid={`identity-use-remove-${g.kind}-${g.id}`} onClick={() => void run(() => x.revokeUse(id, g.kind as "user" | "group", g.id))}>Remove</Button>}</li>))}
          </ul>
          {!canShare && <p class="ac-note" data-testid="identity-use-readonly">{`You cannot change who may use this identity: only ${a.ownedByMe ? "you" : owner ? owner : "its owner"} can lend it${a.ownedByMe || owner ? "" : ", and this page does not know who that is"}. As an administrator you can still disable or revoke it below.`}</p>}
          {canShare && (
            <form class="ac-add" onSubmit={(e) => { e.preventDefault(); if (who.trim()) void run(() => x.grantUse(id, kind, who.trim())).then((ok) => ok && setWho("")); }}>
              <Select label="Person or group" value={kind} data-testid="identity-use-kind" onChange={(e: Event) => setKind((e.target as HTMLSelectElement).value as "user" | "group")} options={[{ value: "user", label: "Person" }, { value: "group", label: "Group" }]} />
              <Input label={kind === "user" ? "Sign-in name" : "Group name"} value={who} data-testid="identity-use-who" onInput={(e: Event) => setWho((e.target as HTMLInputElement).value)} />
              <Button type="submit" size="sm" variant="outline" disabled={busy || !who.trim()} data-testid="identity-use-add">Let them use it</Button>
            </form>
          )}
        </>
      )}
      {err && <p class="ac-err" role="alert" data-testid="identity-use-error">{err.text}</p>}
    </section>
  );
}
