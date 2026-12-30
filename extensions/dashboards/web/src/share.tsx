import { useCallback, useEffect, useState } from "preact/hooks";
import type { ExtensionContext } from "@nebula/sdk";
import { Alert, Button, Dialog, Input, Select, Skeleton } from "@nebula/ui";
import { ErrorState } from "@nebula/ui/data";
import { errText } from "../../../_shared/src/hooks";
import { failedRequest, humanError, rateLimited } from "../../../_shared/src/plain";
import { DASH_PREFIX } from "../../../_shared/src/models";

// The Share dialog (X36.5a, docs/SHARING.md section 3). It only talks to the access API; who may open it, add people and how far is the
// server's decision (the engine), never the dialog's: the controls here are a convenience and a wrong one is refused with a plain sentence.
// Until the shell draws this dialog for every extension (`ctx.access.openShareDialog`, X36.3c) it lives with its first user.

export type Access = {
  ownedByMe: boolean; workspace: boolean; mine: string[];
  grants?: { kind: "user" | "group" | "everyone"; id: string; name?: string; level: string }[];
  policy: { everyoneWrite: boolean };
};

const TYPE = "nebula.dashboards.dashboard";
export const accessPath = (id: string) => `/v1/resources/${TYPE}/${encodeURIComponent(DASH_PREFIX + id)}`;

/** The dialog builds its own sentence (and its own hint for an add that was refused), so the server's hint is not carried: the status and the Retry-After still are. */
const noHint = (j: { message?: string; code?: string }) => ({ message: j.message, code: j.code });

export async function readAccess(ctx: ExtensionContext, id: string): Promise<Access> {
  const r = await ctx.api.fetch(accessPath(id) + "/access");
  if (!r.ok) throw failedRequest(r, noHint((await r.json().catch(() => ({}))) as { message?: string }));
  return (await r.json()) as Access;
}

async function call(ctx: ExtensionContext, method: string, url: string, body?: unknown): Promise<Access> {
  const r = await ctx.api.fetch(url, { method, headers: body === undefined ? {} : { "Content-Type": "application/json" }, body: body === undefined ? undefined : JSON.stringify(body) });
  const j = (await r.json().catch(() => ({}))) as Access & { message?: string };
  if (!r.ok) throw failedRequest(r, noHint(j));
  return j;
}

/** Sentence case, a full stop, and what to check: one answer covers an unknown name and a name of the other kind (on purpose), so the hint names both. */
/** One plain sentence for a failed call of this dialog (X25.p20-3): the shared rate sentence for a 429, a plain line for a server fault, never a pointer to details this dialog does not have. */
function failureSentence(e: unknown): string {
  const rl = rateLimited(e); if (rl) return rl.text;
  if (((e as { status?: number })?.status ?? 0) >= 500) return "Nebula had a problem answering. Try again in a moment.";
  const h = humanError(errText(e));
  return /^Something went wrong/.test(h.summary) ? "Something went wrong. Try again in a moment." : h.summary;
}
function addMessage(raw: string, kind: "user" | "group"): string {
  const s = humanError(raw).summary.trim().replace(/^./, (c) => c.toUpperCase()).replace(/\.?$/, ".");
  return /cannot be added/i.test(s) ? `${s} Check the spelling, and that ${kind === "user" ? "Person" : "Group"} is the right kind: a group name needs Group, a user name needs Person.` : s;
}
const LEVELS = [{ value: "read", label: "Can view" }, { value: "write", label: "Can edit" }];
const ROW_LEVELS = [{ value: "visible", label: "Can find" }, ...LEVELS, { value: "manage", label: "Can manage" }];
const levelLabel = (l: string) => ROW_LEVELS.find((x) => x.value === l)?.label ?? l;
/** A group as people read it: "a (local group)", never the internal id `local:a`. A bare name is a role the grant was made to before local groups existed. */
export function groupLabel(id: string): string {
  if (id.startsWith("local:")) return `${id.slice(6)} (local group)`;
  if (id.startsWith("idp:")) return `${id.slice(4)} (identity provider group)`;
  return id;
}
/** The strongest level of the rows we know, for the "who has access" select when a person holds several. */
const rowLevel = (l: string) => (l === "delete" || l === "share" ? "manage" : l);

export function ShareDialog({ ctx, id, name, onClose, onChanged }: { ctx: ExtensionContext; id: string; name: string; onClose: () => void; onChanged?: (a: Access) => void }) {
  const [a, setA] = useState<Access | null>(null);
  const [err, setErr] = useState("");
  const [wait, setWait] = useState(0);
  const [tries, setTries] = useState(0);
  const [busy, setBusy] = useState(false);
  const [kind, setKind] = useState<"user" | "group">("user");
  const [who, setWho] = useState("");
  const [level, setLevel] = useState("read");
  const [addErr, setAddErr] = useState("");
  const [names, setNames] = useState<{ users: string[]; groups: string[]; usersListed: boolean }>({ users: [], groups: [...ctx.user.roles], usersListed: false });
  const url = accessPath(id);
  const admin = !!ctx.user?.scopes?.includes("admin") || !!ctx.user?.roles?.includes("admin");
  const canShareNow = !!a?.mine.includes("share") || !!a?.mine.includes("admin");
  // Suggestions (P6-07). Groups: the person's own roles, plus the workspace roles when listRoles answers. People: only for an administrator and only
  // when listUsers answers (both answer 501 on a server without sign-in; the directory is not opened to everyone, a lookup is rate limited and audited).
  // A failed list says so under the field (P8-05); the field still takes a typed name.
  useEffect(() => {
    if (!canShareNow) return;
    let live = true;
    const list = async (path: string, pick: (j: any) => string[]): Promise<string[] | null> => { try { const r = await ctx.api.fetch(path); return r.ok ? pick(await r.json()) : null; } catch { return null; } };
    // the group box lists the groups an administrator can read (local and identity provider ones, by name); others still get their own roles
    void Promise.all([admin ? list("/v1/access/groups", (j) => (j.items ?? []).map((x: { name: string }) => x.name)) : Promise.resolve(null as string[] | null), admin ? list("/v1/auth/users", (j) => (j.items ?? []).filter((x: { disabled?: boolean }) => !x.disabled).map((x: { username: string }) => x.username)) : Promise.resolve(null as string[] | null)])
      .then(([groups, users]) => { if (live) setNames({ groups: [...new Set([...ctx.user.roles, ...(groups ?? [])])].slice(0, 200), users: (users ?? []).slice(0, 200), usersListed: users !== null }); });
    return () => { live = false; };
  }, [ctx, admin, canShareNow]);
  useEffect(() => { setErr(""); setWait(0); void readAccess(ctx, id).then(setA, (e) => { setErr(failureSentence(e)); setWait(rateLimited(e)?.retryAfter ?? 0); }); }, [ctx, id, tries]);
  const run = useCallback(async (fn: () => Promise<Access>) => {
    setBusy(true); setErr(""); setWait(0);
    try { const n = await fn(); setA(n); onChanged?.(n); return true; } catch (e) { setErr(failureSentence(e)); setWait(rateLimited(e)?.retryAfter ?? 0); return false; } finally { setBusy(false); }
  }, [onChanged]);
  const grant = (k: string, principal: string | undefined, l: string) => run(() => call(ctx, "PUT", url + "/grants", { kind: k, ...(principal ? { principal } : {}), level: l }));
  const revoke = (k: string, principal?: string) => run(() => call(ctx, "DELETE", url + "/grants?kind=" + k + (principal ? "&principal=" + encodeURIComponent(principal) : "")));
  const everyone = a?.grants?.find((g) => g.kind === "everyone");
  const general = !everyone ? "none" : everyone.level === "write" ? "write" : "read";
  const canShare = !!a?.mine.includes("share") || !!a?.mine.includes("admin");
  const add = async () => {
    if (!who.trim()) return;
    setBusy(true); setErr(""); setAddErr("");
    try { const n = await call(ctx, "PUT", url + "/grants", { kind, principal: who.trim(), level }); setA(n); onChanged?.(n); setWho(""); } catch (e) { setAddErr(addMessage(errText(e), kind)); } finally { setBusy(false); }
  };
  const mode = !a ? "" : general === "write" ? "Everyone in this workspace can view and edit it, and so can the people listed below." : general === "read" ? "Everyone in this workspace can open it. The people listed below can do more." : "Only you and the people listed below can open it.";
  const datalist = kind === "user" ? names.users : names.groups;
  return (
    <Dialog open onClose={onClose} title={`Share ${name}`} description={`${a && canShare ? mode : "Who can open this dashboard."} People also need access to the data sources the panels use, or those panels stay empty for them.`}
      actions={<Button data-testid="share-done" onClick={onClose}>Close</Button>}>
      <div data-testid="share-dialog">
        {a === null && !err && <div role="status" aria-label="Loading who has access"><Skeleton lines={3} /></div>}
        {err && a === null && <ErrorState compact title="Could not load who has access" message={err} retryAfter={wait} onRetry={() => setTries((n) => n + 1)} testId="share-error-general" />}
        {err && a !== null && <Alert tone="danger"><span data-testid="share-error-general">{err}</span></Alert>}
        {a && !canShare && <p class="nb-hint" data-testid="share-readonly">You can open this dashboard but not change who has access. Ask the owner.</p>}
        {a && canShare && (
          <>
            <Select label="General access" data-testid="share-general" disabled={busy} value={general}
              hint={[general === "write" ? "Anyone in this workspace can change this dashboard." : general === "read" ? "Anyone in this workspace can open it, nobody else can change it." : "", a.policy.everyoneWrite ? "" : "Your administrator does not allow giving everyone edit access."].filter(Boolean).join(" ") || undefined}
              onChange={(e) => { const v = (e.currentTarget as HTMLSelectElement).value; void (v === "none" ? revoke("everyone") : grant("everyone", undefined, v)); }}
              options={[{ value: "none", label: "Only the people listed below" }, { value: "read", label: "Everyone in this workspace can view" },
                { value: "write", label: "Everyone in this workspace can edit", disabled: !a.policy.everyoneWrite && general !== "write" }]} />
            <h3 class="nb-h3 sh-h">Who has access</h3>
            <ul class="sh-list" aria-label="Who has access">
              <li class="sh-row" data-testid="share-row-owner"><span class="sh-who">{a.ownedByMe ? "You" : a.workspace ? "The workspace" : "The owner"}</span><span class="nb-hint">Owner</span></li>
              {(a.grants ?? []).filter((g) => g.kind !== "everyone").map((g) => (
                <li class="sh-row" key={g.kind + g.id} data-testid={`share-row-${g.kind}-${g.id}`}>
                  <span class="sh-who">{g.kind === "group" ? `Group ${groupLabel(g.id)}` : g.name || g.id}</span>
                  <Select aria-label={`Access for ${g.kind === "group" ? groupLabel(g.id) : g.name || g.id}`} data-testid={`share-level-${g.kind}-${g.id}`} disabled={busy} value={rowLevel(g.level)} options={ROW_LEVELS}
                    onChange={(e) => void grant(g.kind, g.id, (e.currentTarget as HTMLSelectElement).value)} />
                  <Button variant="ghost" size="sm" disabled={busy} data-testid={`share-remove-${g.kind}-${g.id}`} aria-label={`Remove ${g.kind === "group" ? groupLabel(g.id) : g.name || g.id}`} onClick={() => void revoke(g.kind, g.id)}>Remove</Button>
                </li>
              ))}
            </ul>
            <h3 class="nb-h3 sh-h">Add a person or a group</h3>
            <form class="sh-add" onSubmit={(e) => { e.preventDefault(); void add(); }}>
              <Select aria-label="Person or group" data-testid="share-add-kind" value={kind} onChange={(e) => { setKind((e.currentTarget as HTMLSelectElement).value as "user" | "group"); setAddErr(""); }} options={[{ value: "user", label: "Person" }, { value: "group", label: "Group" }]} />
              <Input aria-label={kind === "user" ? "User name" : "Group name"} data-testid="share-add-name" hint={kind === "user" && !names.usersListed ? (admin ? "People cannot be listed on this server; type the exact sign-in name." : "Type the exact sign-in name. Only administrators can browse the list of people.") : undefined} placeholder={kind === "user" ? "User name" : "Group name"} list="sh-names" autocomplete="off"
                aria-invalid={addErr ? "true" : undefined} aria-describedby={addErr ? "sh-add-err" : undefined} value={who} onInput={(e) => { setWho((e.currentTarget as HTMLInputElement).value); setAddErr(""); }} />
              <datalist id="sh-names">{datalist.map((n) => <option key={n} value={n} />)}</datalist>
              <Select aria-label="Access" data-testid="share-add-level" value={level} onChange={(e) => setLevel((e.currentTarget as HTMLSelectElement).value)} options={LEVELS} />
              <Button type="submit" disabled={busy || !who.trim()} data-testid="share-add">{kind === "user" ? "Add person" : "Add group"}</Button>
              {/* the refusal sits under the field it is about, in its own row: nothing above it moves */}
              {addErr && <span id="sh-add-err" class="nb-error sh-add-err" role="alert" data-testid="share-error">{addErr}</span>}
            </form>
          </>
        )}
      </div>
    </Dialog>
  );
}

export { levelLabel };
