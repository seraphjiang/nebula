// Extension centers in the Store (X45.3b): subscribe to a center (no trust on first use), see what a center offers, and the one review block the
// install and update dialogs show for a version that comes from a center. Subscribing installs nothing and enables nothing.
import { useState } from "preact/hooks";
import { Badge, Button, Dialog, Input } from "@nebula/ui";
import { describeError } from "./api";
import { Alert, Loading, NoClickActions, PermList, useAsync, type Async } from "./kit";
import { keyFingerprint, parseNamespaces, validRegistryName, centerOffers } from "./centerlogic";
import { isFirstPartyId } from "./logic";
import { scanLine } from "./scan";
import type { Ops } from "./ops";
import type { CenterOffer, Registry, RegistryReview } from "./types";

/** Every center subscription of this workspace and the extensions each offers: which extension comes from which center. A failing center is skipped, never fatal. */
export function useCenters(o: Ops, version: number): Async<{ centers: Registry[]; offers: Map<string, CenterOffer> }> {
  return useAsync(async () => {
    const centers = (await o.registries()).filter((r) => r.type === "center");
    const subs = await Promise.all(centers.map((c) => o.registryExtensions(c.name).then((items) => ({ registry: c.name, items }), () => ({ registry: c.name, items: [] }))));
    return { centers, offers: centerOffers(subs) };
  }, [version]);
}

/** Styles of this file only (kept out of kit.tsx, which the sign-in page shares). */
const CSS = `/* X45.3b: centers in the Store, the center review block of the install dialog */
.nbv-centers{margin:0 0 14px;padding:10px 14px;border:1px solid var(--nb-border);border-radius:var(--nb-radius-lg);background:var(--nb-card)}
.nbv-centers h3{margin:0;font-size:var(--nb-text-base,1rem)}.nbv-centers .nbv-bar{margin:0 0 6px}.nbv-centers .nbv-list{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:6px}
.nbv-centers .nbv-list li{display:flex;flex-wrap:wrap;align-items:center;gap:4px 10px;overflow-wrap:anywhere}
.nbv-fp{font-family:var(--nb-font-mono,monospace);font-size:var(--nb-text-xs);overflow-wrap:anywhere;margin-right:4px}
.nbv-facts{display:grid;grid-template-columns:repeat(auto-fill,minmax(14rem,1fr));gap:6px 14px;margin:0 0 10px;font-size:var(--nb-text-sm)}.nbv-facts>div{display:flex;flex-direction:column;min-width:0}.nbv-facts dt{color:var(--nb-muted-fg);font-size:var(--nb-text-xs)}.nbv-facts dd{margin:0;overflow-wrap:anywhere}
.nbv-form{display:flex;flex-direction:column;gap:10px}.nbv-key{width:100%;box-sizing:border-box;font-family:var(--nb-font-mono,monospace);font-size:var(--nb-text-xs);resize:vertical}
.nbv-review{display:flex;flex-direction:column;gap:6px;margin:0 0 8px}.nbv-review p{margin:0}.nbv-review .nbv-list{margin:0;padding-left:18px}
@media (max-width:640px){.nbv-centers .nb-btn{min-height:40px}}`;
const CenterStyle = () => <style>{CSS}</style>;
const hostOf = (u: string) => { try { return new URL(u).host; } catch { return u; } };

/** "Add a center": URL, the index key the admin got from the center's owner, and the namespaces to grant. Two steps: fill in, then compare the fingerprint and confirm. */
export function AddCenterDialog(p: { o: Ops; onClose(): void; onDone(name: string, extensions: number): void }) {
  const [name, setName] = useState(""), [url, setUrl] = useState(""), [key, setKey] = useState(""), [ns, setNs] = useState("");
  const [step, setStep] = useState<"form" | "confirm">("form");
  const [sure, setSure] = useState(false);
  const [err, setErr] = useState<{ field: string; text: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const fp = keyFingerprint(key);
  const spaces = parseNamespaces(ns);
  const check = () => {
    if (!validRegistryName(name)) return { field: "name", text: "Use lower case letters, digits, dots, dashes or underscores, starting with a letter or digit." };
    if (!/^https:\/\/[^\s/]+/.test(url.trim())) return { field: "url", text: "The address of a center starts with https://." };
    if (!fp) return { field: "key", text: "That is not a minisign public key. Paste the key the center's owner gave you: the .pub file, or its one line of letters and digits." };
    if (spaces.ok.length === 0 || spaces.bad.length > 0) return { field: "ns", text: spaces.bad.length ? `These are not id prefixes: ${spaces.bad.join(", ")}. A prefix ends with a dot, for example acme. (nebula. is never granted).` : "Grant at least one namespace, for example acme." };
    return null;
  };
  const next = () => { const e = check(); setErr(e); if (e) { (document.getElementById("cn-" + e.field) ?? undefined)?.focus?.(); return; } setStep("confirm"); setSure(false); };
  const go = async () => {
    setBusy(true); setErr(null);
    try {
      const r = await p.o.addCenter(name, { url: url.trim(), indexKey: key.trim(), namespaces: spaces.ok });
      if (!r.check.ok) { setErr({ field: "", text: `The center was saved but could not be read: ${r.check.error ?? "unknown error"}. Check the address and the key, then remove and add it again.` }); setStep("form"); return; }
      p.onDone(name, r.check.extensions);
    } catch (e) { setErr({ field: "", text: describeError(e) }); setStep("form"); } finally { setBusy(false); }
  };
  const at = (f: string) => (err?.field === f ? err.text : undefined);
  return (
    <Dialog open onClose={p.onClose} title={step === "form" ? "Add a center" : "Check the key before you subscribe"}
      description={step === "form" ? "A center is a store run by someone else. Subscribing only lets you see what it offers: nothing is installed and nothing is turned on." : undefined}
      actions={step === "form"
        ? <><Button variant="outline" data-testid="center-cancel" onClick={p.onClose}>Cancel</Button><Button data-testid="center-next" onClick={next}>Continue</Button></>
        : <><Button variant="outline" data-testid="center-back" onClick={() => setStep("form")} disabled={busy}>Back</Button><Button data-testid="center-subscribe" onClick={() => void go()} disabled={busy || !sure}>{busy ? "Working..." : "Subscribe"}</Button></>}>
      {step === "form" ? (
        <div class="nbv-form" data-testid="center-form">
          <CenterStyle />
          <Input id="cn-name" label="Name" hint="How it appears here, for example acme-center." value={name} error={at("name")} onInput={(e) => setName((e.target as HTMLInputElement).value)} data-testid="center-name" autoComplete="off" />
          <Input id="cn-url" label="Address" hint="https://, the address of the center's public tree." value={url} error={at("url")} onInput={(e) => setUrl((e.target as HTMLInputElement).value)} data-testid="center-url" autoComplete="off" />
          <div class="nb-field"><label class="nb-label" for="cn-key">Index key</label>
            <textarea id="cn-key" class="nb-input nbv-key" rows={3} value={key} onInput={(e) => setKey((e.target as HTMLTextAreaElement).value)} aria-invalid={at("key") ? "true" : undefined} data-testid="center-key" />
            <span class={at("key") ? "nb-error" : "nb-hint"} role={at("key") ? "alert" : undefined}>{at("key") ?? "The center's public key, from its owner (the .pub file). Nebula never fetches it from the center itself: a key that arrives with the thing it protects proves nothing."}</span></div>
          <Input id="cn-ns" label="Namespaces to grant" hint="Id prefixes, separated by commas: only extensions whose id starts with one of them are shown. Example: acme." value={ns} error={at("ns")} onInput={(e) => setNs((e.target as HTMLInputElement).value)} data-testid="center-ns" autoComplete="off" />
          {err && !err.field && <Alert>{err.text}</Alert>}
        </div>
      ) : (
        <div data-testid="center-confirm">
          <CenterStyle />
          <dl class="nbv-facts">
            <div><dt>Center</dt><dd>{name} <span class="nbv-muted">{hostOf(url)}</span></dd></div>
            <div><dt>Key fingerprint</dt><dd><code class="nbv-fp" data-testid="center-fingerprint">{fp}</code></dd></div>
            <div><dt>Granted namespaces</dt><dd data-testid="center-granted">{spaces.ok.map((x) => <code key={x} class="nbv-fp">{x}</code>)}</dd></div>
          </dl>
          <p class="nbv-note">Compare the fingerprint with the one the center shows on its own Extension center page, or ask its owner. A key someone else could have swapped is the whole risk of subscribing.</p>
          <ul class="nbv-list" data-testid="center-promises">
            <li>Nothing is installed and nothing is turned on. You choose each extension later, with its permissions in front of you.</li>
            <li>Only extensions inside the namespaces above are shown, and only versions the center approved.</li>
          </ul>
          <label class="nbv-check"><input type="checkbox" checked={sure} data-testid="center-sure" onChange={(e) => setSure((e.target as HTMLInputElement).checked)} /><span>The fingerprint {fp} is the one the center's owner gave me.</span></label>
          {err && <Alert>{err.text}</Alert>}
        </div>
      )}
    </Dialog>
  );
}

/** The centers this workspace follows, with a way to stop following one (installed extensions keep running). */
export function CentersPanel(p: { centers: Registry[]; o: Ops; onRemoved(): void; onAdd(): void }) {
  const [gone, setGone] = useState<Registry | null>(null);
  const [busy, setBusy] = useState(false), [err, setErr] = useState("");
  return (
    <section class="nbv-centers" aria-label="Centers you follow" data-testid="centers">
      <CenterStyle />
      <div class="nbv-bar"><h3 class="nbv-grow">Centers you follow</h3><Button size="sm" variant="outline" data-testid="add-center" onClick={p.onAdd}>Add a center</Button></div>
      {p.centers.length === 0
        ? <p class="nbv-muted" data-testid="no-centers">None yet. A center is a store run by a publisher or your own organisation; you pin its key, so only what it signs is shown.</p>
        : <ul class="nbv-list">{p.centers.map((c) => {
            const s = (c.settings ?? {}) as { url?: string; namespaces?: string[]; indexKey?: string };
            const fp = s.indexKey ? keyFingerprint(s.indexKey) : null;
            return (
              <li key={c.name} data-testid="center-row" data-name={c.name}>
                <strong>{c.name}</strong> <span class="nbv-muted">{s.url ? hostOf(s.url) : ""}</span> {fp && <code class="nbv-fp" title="Key fingerprint">{fp}</code>} {(s.namespaces ?? []).map((n) => <Badge key={n}>{n}</Badge>)}
                {c.scope === "tenant" && <> <Button size="sm" variant="ghost" aria-label={`Stop following ${c.name}`} data-testid={`remove-center-${c.name}`} onClick={() => { setErr(""); setGone(c); }}>Stop following</Button></>}
              </li>);
          })}</ul>}
      {gone && (
        <Dialog open onClose={() => setGone(null)} title={`Stop following ${gone.name}?`} description="Extensions you installed from it keep running. They will no longer be offered or updated from there, and its revocations stop reaching you."
          actions={<><Button variant="outline" onClick={() => setGone(null)} disabled={busy}>Keep following</Button>
            <Button variant="danger" data-testid="remove-center-confirm" disabled={busy} onClick={async () => { setBusy(true); try { await p.o.removeRegistry(gone.name); setGone(null); p.onRemoved(); } catch (e) { setErr(describeError(e)); } finally { setBusy(false); } }}>Stop following</Button></>}>
          {err && <Alert>{err}</Alert>}
        </Dialog>)}
    </section>
  );
}

/** What the install and update dialogs show for a version of a center: the review the server computed (stores nothing), and the one decision it needs: trusting a new signer. */
export function useCenterReview(o: Ops, offer: CenterOffer | undefined, id: string, version?: string): Async<RegistryReview | undefined> {
  return useAsync(() => (offer ? o.reviewExtension(offer.registry, id, version ?? offer.version) : Promise.resolve(undefined)), [offer?.registry, id, version ?? offer?.version]);
}

export function CenterReview(p: { review: Async<RegistryReview | undefined>; center: string; trust: boolean; onTrust(v: boolean): void; scanMode?: string }) {
  const { data: r, loading, error } = p.review;
  if (loading && !r) return <div data-testid="center-review-loading"><Loading rows={2} /></div>;
  if (error || !r) return <Alert>{error ?? "The center could not be reviewed."}</Alert>;
  const scan = scanLine(r.scan);
  return (
    <section class="nbv-review" aria-label={`Review from the center ${p.center}`} data-testid="center-review">
      <CenterStyle />
      <p><Badge tone="success">Offered by {p.center}</Badge> {r.attested ? <Badge tone="success">Approved by the center</Badge> : <Badge tone="danger">Not approved by the center</Badge>} {r.verified && <Badge tone="success">Verified publisher</Badge>}</p>
      <dl class="nbv-facts">
        <div><dt>Publisher</dt><dd>{r.publisher || "unknown"}</dd></div>
        <div><dt>Signed with key</dt><dd><code class="nbv-fp" data-testid="signer-fingerprint">{r.signerFingerprint}</code> <span data-testid="signer-state" class="nbv-muted">{r.signerTrusted ? "You already trust this key." : "New to you: you decide below."}</span></dd></div>
      </dl>
      <p class="nbv-note" data-testid="center-scan" data-tone={scan?.tone ?? "neutral"}>{scan ? scan.text : "No scan result was stored for this version."}</p>
      <h3>Permissions it will be granted</h3>
      <PermList perms={r.permissions} firstParty={isFirstPartyId(r.id)} fold={4} />
      <NoClickActions ids={r.safeActions ?? []} />
      {r.dependencies.length > 0 && <>
        <h3>It needs</h3>
        <ul class="nbv-list" data-testid="center-deps">{r.dependencies.map((d) => <li key={d.id}><code>{d.id}</code> {d.range} {d.optional && <Badge>optional</Badge>}</li>)}</ul></>}
      {!r.signerTrusted && (
        <label class="nbv-check"><input type="checkbox" checked={p.trust} data-testid="trust-signer" onChange={(e) => p.onTrust((e.target as HTMLInputElement).checked)} />
          <span>I trust the key {r.signerFingerprint} to sign extensions from {p.center}. It is added to this workspace's trusted keys.</span></label>)}
      {!r.signerTrusted && !p.trust && <p class="nbv-muted" role="status" data-testid="trust-needed">Tick the box above to continue: the buttons stay off until you do.</p>}
    </section>
  );
}

/** Update path: fetch a newer version from the center and hold it as pending. The usual "Review update" dialog follows; nothing changes for users before that approval. */
export function CenterUpdateDialog(p: { id: string; name: string; current: string; offer: CenterOffer; o: Ops; onClose(): void; onDone(msg: string): void }) {
  const review = useCenterReview(p.o, p.offer, p.id);
  const [trust, setTrust] = useState(false), [busy, setBusy] = useState(false), [err, setErr] = useState("");
  const r = review.data;
  const need = !!r && !r.signerTrusted;
  const go = async () => {
    setBusy(true); setErr("");
    try { await p.o.stageUpdate(p.id, { registry: p.offer.registry, version: p.offer.version, ...(need && trust ? { trustSigner: r!.signerFingerprint } : {}) }); p.onDone(`${p.name} ${p.offer.version} was fetched. Review it to approve the update.`); }
    catch (e) { setErr(describeError(e)); } finally { setBusy(false); }
  };
  return (
    <Dialog open onClose={p.onClose} title={`Update ${p.name} to ${p.offer.version}`} description={`Currently ${p.current}. This fetches the new version from ${p.offer.registry} and holds it. Users keep the current version until you approve it on the next screen.`}
      actions={<><Button variant="outline" data-testid="center-update-cancel" onClick={p.onClose} disabled={busy}>Cancel</Button>
        <Button data-testid="center-update-fetch" onClick={() => void go()} disabled={busy || !r || !r.attested || (need && !trust)}>{busy ? "Working..." : "Fetch update"}</Button></>}>
      <CenterReview review={review} center={p.offer.registry} trust={trust} onTrust={setTrust} />
      {err && <Alert>{err}</Alert>}
    </Dialog>
  );
}
