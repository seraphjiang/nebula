import { useCallback, useEffect, useState } from "preact/hooks";
import type { ExtensionContext } from "@nebula/sdk";
import { Alert, Button, Dialog, Input, Select, Skeleton } from "@nebula/ui";
import { errText } from "../../../_shared/src/hooks";
import { humanError } from "../../../_shared/src/plain";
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

export async function readAccess(ctx: ExtensionContext, id: string): Promise<Access> {
  const r = await ctx.api.fetch(accessPath(id) + "/access");
  if (!r.ok) throw new Error(((await r.json().catch(() => ({}))) as { message?: string }).message ?? `status ${r.status}`);
  return (await r.json()) as Access;
}

async function call(ctx: ExtensionContext, method: string, url: string, body?: unknown): Promise<Access> {
  const r = await ctx.api.fetch(url, { method, headers: body === undefined ? {} : { "Content-Type": "application/json" }, body: body === undefined ? undefined : JSON.stringify(body) });
  const j = (await r.json().catch(() => ({}))) as Access & { message?: string };
  if (!r.ok) throw new Error(j.message ?? `status ${r.status}`);
  return j;
}

const LEVELS = [{ value: "read", label: "Can view" }, { value: "write", label: "Can edit" }];
const ROW_LEVELS = [{ value: "visible", label: "Can find" }, ...LEVELS, { value: "manage", label: "Can manage" }];
const levelLabel = (l: string) => ROW_LEVELS.find((x) => x.value === l)?.label ?? l;
/** The strongest level of the rows we know, for the "who has access" select when a person holds several. */
const rowLevel = (l: string) => (l === "delete" || l === "share" ? "manage" : l);

export function ShareDialog({ ctx, id, name, onClose, onChanged }: { ctx: ExtensionContext; id: string; name: string; onClose: () => void; onChanged?: (a: Access) => void }) {
  const [a, setA] = useState<Access | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [kind, setKind] = useState<"user" | "group">("user");
  const [who, setWho] = useState("");
  const [level, setLevel] = useState("read");
  const url = accessPath(id);
  useEffect(() => { void readAccess(ctx, id).then(setA, (e) => setErr(errText(e))); }, [ctx, id]);
  const run = useCallback(async (fn: () => Promise<Access>) => {
    setBusy(true); setErr("");
    try { const n = await fn(); setA(n); onChanged?.(n); return true; } catch (e) { setErr(errText(e)); return false; } finally { setBusy(false); }
  }, [onChanged]);
  const grant = (k: string, principal: string | undefined, l: string) => run(() => call(ctx, "PUT", url + "/grants", { kind: k, ...(principal ? { principal } : {}), level: l }));
  const revoke = (k: string, principal?: string) => run(() => call(ctx, "DELETE", url + "/grants?kind=" + k + (principal ? "&principal=" + encodeURIComponent(principal) : "")));
  const everyone = a?.grants?.find((g) => g.kind === "everyone");
  const general = !everyone ? "none" : everyone.level === "write" ? "write" : "read";
  const canShare = !!a?.mine.includes("share") || !!a?.mine.includes("admin");
  const add = async () => {
    if (!who.trim()) return;
    if (await grant(kind, who.trim(), level)) setWho("");
  };
  return (
    <Dialog open onClose={onClose} title={`Share ${name}`} description="Only you can open it until you add people here. People also need access to the data sources the panels use, or those panels stay empty for them."
      actions={<Button data-testid="share-done" onClick={onClose}>Done</Button>}>
      <div data-testid="share-dialog">
        {a === null && !err && <div role="status" aria-label="Loading who has access"><Skeleton lines={3} /></div>}
        {err && <Alert tone="danger"><span data-testid="share-error">{humanError(err).summary}</span></Alert>}
        {a && !canShare && <p class="nb-hint" data-testid="share-readonly">You can open this dashboard but not change who has access. Ask the owner.</p>}
        {a && canShare && (
          <>
            <Select label="General access" data-testid="share-general" disabled={busy} value={general}
              hint={a.policy.everyoneWrite ? undefined : "Your administrator does not allow giving everyone edit access."}
              onChange={(e) => { const v = (e.currentTarget as HTMLSelectElement).value; void (v === "none" ? revoke("everyone") : grant("everyone", undefined, v)); }}
              options={[{ value: "none", label: "Only the people listed below" }, { value: "read", label: "Everyone in this workspace can view" },
                { value: "write", label: "Everyone in this workspace can edit", disabled: !a.policy.everyoneWrite && general !== "write" }]} />
            <h3 class="nb-h3 sh-h">Who has access</h3>
            <ul class="sh-list" aria-label="Who has access">
              <li class="sh-row" data-testid="share-row-owner"><span class="sh-who">{a.ownedByMe ? "You" : a.workspace ? "The workspace" : "The owner"}</span><span class="nb-hint">Owner</span></li>
              {(a.grants ?? []).filter((g) => g.kind !== "everyone").map((g) => (
                <li class="sh-row" key={g.kind + g.id} data-testid={`share-row-${g.kind}-${g.id}`}>
                  <span class="sh-who">{g.kind === "group" ? `Group ${g.id}` : g.name || g.id}</span>
                  <Select aria-label={`Access for ${g.name || g.id}`} data-testid={`share-level-${g.kind}-${g.id}`} disabled={busy} value={rowLevel(g.level)} options={ROW_LEVELS}
                    onChange={(e) => void grant(g.kind, g.id, (e.currentTarget as HTMLSelectElement).value)} />
                  <Button variant="ghost" size="sm" disabled={busy} data-testid={`share-remove-${g.kind}-${g.id}`} aria-label={`Remove ${g.name || g.id}`} onClick={() => void revoke(g.kind, g.id)}>Remove</Button>
                </li>
              ))}
            </ul>
            <h3 class="nb-h3 sh-h">Add a person or a group</h3>
            <form class="sh-add" onSubmit={(e) => { e.preventDefault(); void add(); }}>
              <Select aria-label="Person or group" data-testid="share-add-kind" value={kind} onChange={(e) => setKind((e.currentTarget as HTMLSelectElement).value as "user" | "group")} options={[{ value: "user", label: "Person" }, { value: "group", label: "Group" }]} />
              <Input aria-label={kind === "user" ? "User name" : "Group name"} data-testid="share-add-name" placeholder={kind === "user" ? "User name" : "Group name, for example viewer"} value={who} onInput={(e) => setWho((e.currentTarget as HTMLInputElement).value)} />
              <Select aria-label="Access" data-testid="share-add-level" value={level} onChange={(e) => setLevel((e.currentTarget as HTMLSelectElement).value)} options={LEVELS} />
              <Button type="submit" disabled={busy || !who.trim()} data-testid="share-add">Add</Button>
            </form>
          </>
        )}
      </div>
    </Dialog>
  );
}

export { levelLabel };
