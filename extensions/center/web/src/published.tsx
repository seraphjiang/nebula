// Published versions: yank, unyank, deprecate and revoke, with the difference between yank and revoke said first.
import { useEffect, useState } from "preact/hooks";
import { Badge, Button, EmptyState, Skeleton } from "@nebula/ui";
import { ErrorState } from "@nebula/ui/data";
import { ago } from "../../../_shared/src/ago";
import { ReasonDialog } from "./common";
import { said, shortDigest, stamp, versionActions, versionState, type CenterExt, type Said, type VersionInfo } from "./model";
import type { Api } from "./store";

type Ask = { kind: "yank" | "revoke" | "deprecate"; ext: string; v: VersionInfo } | null;

export function YankVsRevoke() {
  return (
    <section class="ce-pane ce-vs" aria-labelledby="ce-vs" data-testid="yank-vs-revoke">
      <h2 class="ce-h3" id="ce-vs">Yank or revoke?</h2>
      <div class="ce-two">
        <div><h3 class="ce-h4"><Badge tone="warning">Yank</Badge> hide it</h3><p class="ce-note">The version disappears from new installs and from "latest". Copies already installed keep running. You can bring it back (unyank). Use it for a mistake or a bad release.</p></div>
        <div><h3 class="ce-h4"><Badge tone="danger">Revoke</Badge> block it</h3><p class="ce-note">A security action. The signed index lists the version as revoked and instances that follow this center block the installed copies. There is no undo; fix it with a new version. Use it when the version is unsafe.</p></div>
      </div>
    </section>
  );
}

export function PublishedView({ api, admin }: { api: Api; admin: boolean }) {
  const [list, setList] = useState<CenterExt[] | null>(null);
  const [err, setErr] = useState<Said | null>(null);
  const [loading, setLoading] = useState(false);
  const [ask, setAsk] = useState<Ask>(null);
  const [note, setNote] = useState<Said | null>(null);
  const [busy, setBusy] = useState("");
  const load = async () => { setLoading(true); setErr(null); try { setList(await api.extensions()); } catch (e) { setErr(said(e)); } finally { setLoading(false); } };
  useEffect(() => { void load(); }, []);
  const replace = (x: CenterExt) => setList((l) => (l ?? []).map((e) => (e.id === x.id ? x : e)));
  const direct = async (key: string, fn: () => Promise<CenterExt>) => { setBusy(key); setNote(null); try { replace(await fn()); } catch (e) { setNote(said(e)); } finally { setBusy(""); } };
  return (
    <div class="ce-stack" data-testid="published">
      <YankVsRevoke />
      {note && <p class="ce-err" role="alert" data-testid="version-error">{note.text}</p>}
      {err ? <ErrorState title="Could not load published versions" message={err.text} retryAfter={err.retryAfter} onRetry={() => void load()} retrying={loading} testId="load-error" />
        : !list ? <Skeleton lines={4} />
        : !list.length ? <div data-testid="no-published"><EmptyState icon="store" title="Nothing is published yet" description={admin ? "Approved submissions appear here once you publish them." : "Your versions appear here once a reviewer approves and publishes them."} /></div>
        : list.map((x) => (
          <section class="ce-pane" key={x.id} aria-label={x.id} data-testid="ext" data-id={x.id}>
            <div class="ce-head"><h2 class="ce-h3">{x.id}</h2><span class="ce-meta">publisher {x.publisherId}</span></div>
            <div class="ce-scroll ce-cards" tabIndex={0} role="region" aria-label={`Versions of ${x.id}`}>
              <table class="ce-table"><caption class="nb-sr">Versions of {x.id}</caption>
                <thead><tr><th scope="col">Version</th><th scope="col">State</th><th scope="col">Notes</th><th scope="col">Published</th><th scope="col">Actions</th></tr></thead>
                <tbody>{[...x.versions].reverse().map((v) => { const s = versionState(v); const a = versionActions(v, admin); const key = x.id + "@" + v.version; return (
                  <tr key={v.version} data-testid="ver-row" data-version={v.version} data-state={v.revoked ? "revoked" : v.yanked ? "yanked" : "available"}>
                    <th scope="row" class="ce-name"><span>{v.version}</span><span class="ce-id" title={v.digest}>{shortDigest(v.digest)}</span></th>
                    <td data-label="State"><Badge tone={s.tone} dot>{s.label}</Badge></td>
                    <td data-label="Notes"><span class="ce-note" data-testid="ver-text">{s.text}</span>{v.deprecated ? <div class="ce-note" data-testid="ver-deprecated"><Badge tone="neutral">Deprecated</Badge> {v.deprecated}</div> : null}</td>
                    <td data-label="Published" title={stamp(v.publishedAt)}>{ago(v.publishedAt)}</td>
                    <td data-label="" class="ce-acts">
                      {a.yank && <Button size="sm" variant="outline" onClick={() => setAsk({ kind: "yank", ext: x.id, v })} aria-label={`Yank ${key}`} data-testid={`yank-${key}`}>Yank</Button>}
                      {a.unyank && <Button size="sm" variant="outline" loading={busy === "u" + key} onClick={() => void direct("u" + key, () => api.unyank(x.id, v.version))} aria-label={`Unyank ${key}`} data-testid={`unyank-${key}`}>Unyank</Button>}
                      {a.deprecate && <Button size="sm" variant="outline" onClick={() => setAsk({ kind: "deprecate", ext: x.id, v })} aria-label={`${v.deprecated ? "Change the deprecation of" : "Deprecate"} ${key}`} data-testid={`deprecate-${key}`}>{v.deprecated ? "Edit deprecation" : "Deprecate"}</Button>}
                      {a.revoke && <Button size="sm" variant="danger" onClick={() => setAsk({ kind: "revoke", ext: x.id, v })} aria-label={`Revoke ${key}`} data-testid={`revoke-${key}`}>Revoke</Button>}
                      {!a.yank && !a.unyank && !a.revoke && !a.deprecate && <span class="ce-meta">No action left</span>}
                    </td>
                  </tr>); })}</tbody>
              </table>
            </div>
          </section>))}
      <ReasonDialog open={ask?.kind === "yank"} testId="yank" confirm="Yank version" title={ask ? `Yank ${ask.ext}@${ask.v.version}?` : ""} onClose={() => setAsk(null)}
        description="Hidden from new installs and from latest. Installed copies keep running, and you can unyank it. This is not a revocation."
        onConfirm={async (r) => { if (ask) { replace(await api.yank(ask.ext, ask.v.version, r)); setAsk(null); } }} />
      <ReasonDialog open={ask?.kind === "revoke"} testId="revoke" danger confirm="Revoke version" title={ask ? `Revoke ${ask.ext}@${ask.v.version}?` : ""} onClose={() => setAsk(null)}
        description="A security action. Instances that follow this center will block installed copies. There is no undo."
        ack="I understand that this blocks installed copies and cannot be undone."
        onConfirm={async (r) => { if (ask) { replace(await api.revoke(ask.ext, ask.v.version, r)); setAsk(null); } }} />
      <ReasonDialog open={ask?.kind === "deprecate"} testId="deprecate" optional label="Message" initial={ask?.v.deprecated ?? ""} confirm="Save" title={ask ? `Deprecate ${ask.ext}@${ask.v.version}?` : ""} onClose={() => setAsk(null)}
        description="Shown next to the version, which stays installable. Leave empty to clear an earlier message."
        onConfirm={async (m) => { if (ask) { replace(await api.deprecate(ask.ext, ask.v.version, m)); setAsk(null); } }} />
    </div>
  );
}
