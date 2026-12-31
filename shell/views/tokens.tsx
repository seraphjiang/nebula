// API tokens (Settings tab, lazy chunk): list, create, rotate and revoke the signed-in user's scoped tokens. The secret is shown
// once, in a redacted field (never in page context or text), and is dropped from memory when the dialog closes.
import { useMemo, useState } from "preact/hooks";
import { Badge, Button, Dialog, EmptyState, Input, Select, Table } from "@nebula/ui";
import { ApiError, type Api } from "./api";
import { Alert, Confirm, Loading, useAsync } from "./kit";
import { LoadError } from "./loaderror";

export interface TokenInfo { id: string; label?: string; scopes: string[]; datasources?: string[]; createdAt?: string; expiresAt: string; revoked?: boolean; lastUsedAt?: string; replacedBy?: string; canRevoke?: boolean; owner?: string }
interface Created extends TokenInfo { token: string }
const TTLS: [string, number][] = [["1 hour", 3600], ["1 day", 86400], ["7 days", 604800], ["30 days", 2592000], ["90 days", 7776000]];
const ALL_SCOPES = ["read", "query", "write", "agent", "admin"];
const when = (s?: string) => (s ? new Date(s).toLocaleString() : "never");
const state = (t: TokenInfo, now: number) => (t.revoked ? "revoked" : Date.parse(t.expiresAt) <= now ? "expired" : "active");

function Secret(p: { token: Created; onClose(): void }) {
  return (
    <Dialog open onClose={p.onClose} title="Copy your token now" description="This is the only time it is shown. Store it in a secret manager or a file with mode 0600 (nebula provision --token-file)."
      actions={<Button data-testid="token-done" onClick={p.onClose}>I have stored it</Button>}>
      <div data-nebula-redact>
        <Input label="API token" readOnly value={p.token.token} data-testid="token-secret" onFocus={(e) => (e.target as HTMLInputElement).select()} />
      </div>
    </Dialog>
  );
}

function CreateDialog(p: { api: Api; allowed: string[]; onClose(): void; onCreated(t: Created): void }) {
  const [label, setLabel] = useState("");
  const [ttl, setTtl] = useState(3600);
  const [scopes, setScopes] = useState<string[]>(["read"]);
  const [ds, setDs] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string>();
  const run = async () => {
    setBusy(true); setErr(undefined);
    try {
      const datasources = ds.split(",").map((x) => x.trim()).filter(Boolean);
      p.onCreated(await p.api.request<Created>("POST", "/v1/tokens", { body: { scopes, datasources, ttlSeconds: ttl, label: label || undefined } }));
    } catch (e) { setErr((e as Error).message); setBusy(false); }
  };
  return (
    <Dialog open onClose={p.onClose} title="New API token" description="A token can carry only scopes and data sources you have yourself."
      actions={<Confirm busy={busy} onCancel={p.onClose} ok="Create token" disabled={scopes.length === 0} onOk={run} />}>
      {err && <Alert>{err}</Alert>}
      <Input label="Label" value={label} onInput={(e) => setLabel((e.target as HTMLInputElement).value)} placeholder="ci, notebook, agent" />
      <Select label="Expires after" value={String(ttl)} onChange={(e) => setTtl(Number((e.target as HTMLSelectElement).value))} data-testid="token-ttl"
        options={TTLS.map(([l, v]) => ({ value: String(v), label: l }))} />
      <fieldset class="nbv-fieldset"><legend>Scopes</legend>
        {ALL_SCOPES.filter((s) => p.allowed.includes(s)).map((s) => (
          <label key={s} class="nbv-check"><input type="checkbox" data-testid={`scope-${s}`} checked={scopes.includes(s)}
            onClick={(e) => { e.preventDefault(); setScopes((cur) => (cur.includes(s) ? cur.filter((x) => x !== s) : [...cur, s])); }} /> {s}</label>))}
      </fieldset>
      <Input label="Data sources (ids, comma separated; empty means none)" value={ds} onInput={(e) => setDs((e.target as HTMLInputElement).value)} />
    </Dialog>
  );
}

export function Tokens(p: { api: Api; scopes: string[]; isAdmin?: boolean }) {
  const [all, setAll] = useState(false);
  // A server build without token support answers 501: say so in plain words instead of showing the raw API error.
  const list = useAsync(() => p.api.get<{ items: TokenInfo[] }>("/v1/tokens", all ? { all: "true" } : {}).then((r) => ({ items: r.items, unavailable: false }), (e) => {
    if (e instanceof ApiError && (e.status === 501 || e.code === "not_implemented")) return { items: [] as TokenInfo[], unavailable: true };
    throw e;
  }), [all]);
  const [dlg, setDlg] = useState<{ kind: "new" } | { kind: "revoke" | "rotate"; t: TokenInfo } | null>(null);
  const [secret, setSecret] = useState<Created | null>(null);
  const [msg, setMsg] = useState<string>();
  const now = useMemo(() => Date.now(), [list.data]);
  const done = (m: string) => { setDlg(null); setMsg(m); list.reload(); };
  if (list.data?.unavailable) return (
    <div data-testid="settings-tokens" data-unavailable="true">
      <EmptyState icon="shield" title="Per-user API tokens are not available on this server" description="This build of Nebula does not issue API tokens, so there is nothing to create or revoke here. Sign-in and every other setting work as usual." />
      <section class="nbv-howto" aria-label="What you can use instead" data-testid="tokens-alternatives">
        <h3 class="nbv-howto-h">What you can use instead</h3>
        <dl class="nbv-howto-list">
          <div><dt>Scripts and the CLI</dt><dd>Start the server with a tokens file (<code>auth.tokens_file</code>, <code>NEBULA_TOKENS_FILE</code> or <code>--tokens-file</code>): a JSON file, mode 0600, that maps each bearer token to a principal. An administrator manages it on the server.</dd></div>
          <div><dt>MCP clients and agents</dt><dd>Use the same bearer token against <code>/mcp</code>; the scopes of the principal decide which tools it can call.</dd></div>
          <div><dt>When tokens arrive</dt><dd>This tab will list your tokens with scopes, expiry and last use, and let you create, rotate and revoke them. A token will never carry more than you can do yourself.</dd></div>
        </dl>
      </section>
    </div>
  );
  // flake-27: until the first answer is in, do not draw the controls. A server without token support answers 501 and the whole area becomes the notice above,
  // so a checkbox and a New token button that were on screen a moment earlier would be pulled away from under the pointer.
  if (!list.data && !list.error) return <div data-testid="settings-tokens" aria-busy="true"><Loading rows={3} /></div>;
  const items = list.data?.items;
  return (
    <div data-testid="settings-tokens">
      <p>Tokens let scripts, the CLI and MCP clients call Nebula as you, with fewer rights. They expire, can be rotated or revoked at any time, and never exceed what you can do.</p>
      {msg && <Alert tone="info">{msg}</Alert>}
      {list.error && <LoadError a={list} />}
      <div class="nbv-row">
        <Button data-testid="token-new" onClick={() => setDlg({ kind: "new" })}>New token</Button>
        {p.isAdmin && <label class="nbv-check"><input type="checkbox" data-testid="token-all" checked={all} onChange={(e) => setAll((e.target as HTMLInputElement).checked)} /> Show everyone's tokens</label>}
      </div>
      {items && items.length > 0 && (() => { const c = { active: 0, expired: 0, revoked: 0 }; for (const t of items) c[state(t, now) as keyof typeof c]++; return (
        <dl class="nbv-stats" data-testid="token-summary" aria-label="Token summary">
          <div><dt>Active</dt><dd>{c.active}</dd></div><div><dt>Expired</dt><dd>{c.expired}</dd></div><div><dt>Revoked</dt><dd>{c.revoked}</dd></div>
        </dl>); })()}
      {items && items.length === 0 && <EmptyState icon="shield" title="No tokens yet" description="Create one for a script, the CLI or an MCP client." />}
      {items && items.length > 0 && (
        <div class="nbv-wrap"><Table caption="API tokens">
          <thead><tr><th scope="col">Label</th><th scope="col">Scopes</th><th scope="col">Data sources</th><th scope="col">Expires</th><th scope="col">Last used</th><th scope="col">Status</th><th scope="col"><span class="nbv-sr">Actions</span></th></tr></thead>
          <tbody>{items.map((t) => {
            const st = state(t, now);
            return (
              <tr key={t.id} data-token={t.id}>
                <th scope="row">{t.label || t.id}{all && t.owner ? <span class="nbv-muted"> ({t.owner})</span> : null}</th>
                <td>{t.scopes.join(", ")}</td><td>{(t.datasources ?? []).join(", ") || "none"}</td><td>{when(t.expiresAt)}</td><td>{when(t.lastUsedAt)}</td>
                <td><Badge tone={st === "active" ? "success" : "neutral"}>{st}</Badge></td>
                <td>{st === "active" && <>
                  {(!all || t.owner === undefined) && <Button variant="outline" data-testid={`rotate-${t.id}`} onClick={() => setDlg({ kind: "rotate", t })}>Rotate</Button>}
                  <Button variant="outline" data-testid={`revoke-${t.id}`} disabled={t.canRevoke === false} aria-describedby={t.canRevoke === false ? `why-${t.id}` : undefined} onClick={() => setDlg({ kind: "revoke", t })}>Revoke</Button>
                  {t.canRevoke === false && <span class="nbv-muted" id={`why-${t.id}`} data-testid={`why-${t.id}`}> You hold fewer scopes or data sources than this token.</span>}</>}</td>
              </tr>);
          })}</tbody>
        </Table></div>)}
      {dlg?.kind === "new" && <CreateDialog api={p.api} allowed={p.scopes} onClose={() => setDlg(null)} onCreated={(t) => { setDlg(null); setSecret(t); list.reload(); }} />}
      {dlg?.kind === "revoke" && <RevokeOrRotate api={p.api} kind="revoke" t={dlg.t} onClose={() => setDlg(null)} onDone={() => done("Token revoked.")} />}
      {dlg?.kind === "rotate" && <RevokeOrRotate api={p.api} kind="rotate" t={dlg.t} onClose={() => setDlg(null)} onDone={(t) => { setDlg(null); if (t) setSecret(t); list.reload(); }} />}
      {secret && <Secret token={secret} onClose={() => setSecret(null)} />}
    </div>
  );
}

function RevokeOrRotate(p: { api: Api; kind: "revoke" | "rotate"; t: TokenInfo; onClose(): void; onDone(t?: Created): void }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string>();
  const rot = p.kind === "rotate";
  return (
    <Dialog open onClose={p.onClose} title={`${rot ? "Rotate" : "Revoke"} ${p.t.label || p.t.id}?`}
      description={rot ? "A new secret replaces the old one. Anything using the old secret stops working immediately." : "Anything using this token stops working immediately."}
      actions={<Confirm busy={busy} danger={!rot} ok={rot ? "Rotate" : "Revoke"} onCancel={p.onClose} onOk={async () => {
        setBusy(true); setErr(undefined);
        try {
          if (rot) p.onDone(await p.api.request<Created>("POST", `/v1/tokens/${encodeURIComponent(p.t.id)}/rotate`));
          else { await p.api.request("DELETE", `/v1/tokens/${encodeURIComponent(p.t.id)}`); p.onDone(); }
        } catch (e) { setErr((e as Error).message); setBusy(false); }
      }} />}>
      {err && <Alert>{err}</Alert>}
    </Dialog>
  );
}
