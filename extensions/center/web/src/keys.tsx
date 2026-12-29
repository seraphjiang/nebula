// Key rotation and key revoke. Rotation: the publisher hands over from an active key to a new one with a statement per extension signed by the OLD key
// (made offline: the secret key never enters this page). Revoke: the key is lost or stolen, every version it signed is revoked and it can sign nothing again.
import { useEffect, useMemo, useState } from "preact/hooks";
import { Alert, Badge, Button, Dialog, Select } from "@nebula/ui";
import { ReasonDialog } from "./common";
import { ROTATION_DAYS, checkRotation, keyIdOf, rotationExpiry, rotationMessage, said, type CenterExt, type Publisher } from "./model";
import type { Api } from "./store";

export function RotateDialog(p: { api: Api; me: Publisher; keyId: string; onClose(): void; onDone(p: Publisher): void }) {
  const [exts, setExts] = useState<CenterExt[] | null>(null);
  const [newKey, setNewKey] = useState("");
  const [days, setDays] = useState("90");
  const [sigs, setSigs] = useState<Record<string, string>>({});
  const [err, setErr] = useState<{ field: string; text: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const [exp, setExp] = useState(() => rotationExpiry(90));
  useEffect(() => { void p.api.extensions().then((l) => setExts(l.filter((x) => x.publisherId === p.me.id)), () => setExts([])); }, []);
  useEffect(() => { setExp(rotationExpiry(Number(days))); setSigs({}); }, [days]); // another end date is another message: the signatures made for the first one no longer fit
  const to = keyIdOf(newKey);
  const rows = useMemo(() => (exts ?? []).map((x) => ({ extension: x.id, message: to ? rotationMessage(x.id, p.keyId, to, exp) : "" })), [exts, to, exp, p.keyId]);
  const go = async () => {
    const e = checkRotation({ newKey, from: p.keyId, expires: exp, rows: rows.map((r) => ({ extension: r.extension, signature: sigs[r.extension] ?? "" })) });
    setErr(e); if (e) return;
    setBusy(true);
    try { p.onDone(await p.api.rotateKey(p.keyId, newKey.trim(), rows.filter((r) => (sigs[r.extension] ?? "").trim()).map((r) => ({ extension: r.extension, expires: exp, signature: sigs[r.extension].trim() })))); }
    catch (x) { setErr({ field: "", text: said(x).text }); } finally { setBusy(false); }
  };
  return (
    <Dialog open onClose={p.onClose} title={`Hand over from key ${p.keyId}`} description="Switch to a new signing key without breaking the instances that follow your extensions. The old key stops signing new versions but keeps vouching for what it signed."
      actions={<><Button variant="ghost" onClick={p.onClose} disabled={busy}>Cancel</Button><Button loading={busy} onClick={() => void go()} data-testid="rotate-go">Hand over to the new key</Button></>}>
      <div class="ce-form" data-testid="rotate-form">
        <div class="nb-field"><label class="nb-label" for="ce-rot-key">New public key</label>
          <textarea id="ce-rot-key" class="nb-input ce-area ce-mono" value={newKey} maxLength={512} onInput={(e: Event) => setNewKey((e.target as HTMLTextAreaElement).value)} data-testid="rotate-key" />
          <span class={err?.field === "key" ? "nb-error" : "nb-hint"} role={err?.field === "key" ? "alert" : undefined}>{err?.field === "key" ? err.text : to ? `Key id ${to}` : "The .pub file of a new key from `nebula ext keygen`."}</span></div>
        <Select label="Statements are valid for" value={days} onChange={(e: Event) => setDays(((e.target as HTMLSelectElement).value))} options={ROTATION_DAYS.map((d) => ({ value: String(d), label: `${d} days` }))} data-testid="rotate-days" />
        <p class="ce-note">Instances that pinned your old key accept the new one only through a statement the OLD key signed. Sign the text below for each extension, with the old key and the trusted comment <code class="ce-code">key-rotation</code>, and paste each whole signature. The secret key never enters this page.</p>
        {exts === null ? <p class="ce-note">Loading your extensions.</p> : exts.length === 0 ? <Alert tone="warning" title="You have nothing published yet"><span data-testid="rotate-none">There is nothing to hand over: register the new key as another key instead, and sign new versions with it.</span></Alert> : (
          <ul class="ce-plain ce-stmts" data-testid="rotate-statements">{rows.map((r) => (
            <li key={r.extension} data-ext={r.extension}>
              <strong>{r.extension}</strong>
              {to ? <pre class="ce-pre" data-testid={`rotate-msg-${r.extension}`} tabIndex={0} aria-label={`Text to sign for ${r.extension}`}>{r.message}</pre> : <span class="ce-meta"> Paste the new key to see the text to sign.</span>}
              <label class="nb-label" for={`ce-sig-${r.extension}`}>Signature for {r.extension}</label>
              <textarea id={`ce-sig-${r.extension}`} class="nb-input ce-area ce-mono" value={sigs[r.extension] ?? ""} maxLength={2000} disabled={!to}
                onInput={(e: Event) => { const v = (e.target as HTMLTextAreaElement).value; setSigs((s) => ({ ...s, [r.extension]: v })); }} data-testid={`rotate-sig-${r.extension}`} />
            </li>))}</ul>)}
        {err?.field === "sig" && <p class="ce-err" role="alert" data-testid="rotate-sig-error">{err.text}</p>}
        {err && !err.field && <p class="ce-err" role="alert" data-testid="rotate-error">{err.text}</p>}
      </div>
    </Dialog>
  );
}

/** Revoke a lost or stolen key (the key's publisher, or an administrator for any key). Says what it does before it asks for a reason. */
export function RevokeKeyDialog(p: { api: Api; keyId: string; whose?: string; onClose(): void; onDone(p: Publisher): void }) {
  return (
    <ReasonDialog open testId="revoke-key" danger confirm="Revoke this key" title={`Revoke key ${p.keyId}?`}
      description={`Use this when the key was lost or stolen. It blocks every version signed with this key${p.whose ? ` (publisher ${p.whose})` : ""}, on every instance that follows this center, and the key can sign nothing again. There is no undo.`}
      ack={`I understand: every version signed with ${p.keyId} is blocked and the key can never be used again.`}
      onClose={p.onClose} onConfirm={async (r) => { p.onDone(await p.api.revokeKey(p.keyId, r)); }}>
      <p class="ce-note" data-testid="revoke-key-note">Only for a compromised key. To switch keys in good order, hand over to a new key instead: your versions stay available. <Badge tone="danger">Revoke</Badge> is the security action; retiring a key is not.</p>
    </ReasonDialog>
  );
}
