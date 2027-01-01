// System notices for administrators (X25.p63a): GET /v1/notices, newest first. The bell in the top bar opens this page and Home lists the unread ones.
// The text is the server's own sentence; no path or id is shown. A resolved notice is quiet: muted, marked "Resolved", never counted as a problem.
import { useEffect, useState } from "preact/hooks";
import { Badge, Button, EmptyState, PageHeader } from "@nebula/ui";
import type { Api } from "./api";
import { ago, failure } from "./audit";
import { Loading } from "./kit";

// the styles ride with the lazy screen, not with the kit every page loads
const CSS = `.nbv-notices{list-style:none;margin:0 0 12px;padding:0;display:flex;flex-direction:column;gap:8px}.nbv-notice{border:1px solid var(--nb-border);border-radius:8px;padding:10px 12px}.nbv-notice-head{display:flex;flex-wrap:wrap;gap:6px 10px;align-items:center}.nbv-notice-text{margin:4px 0 8px}.nbv-notice-actions{display:flex;gap:12px;align-items:center}.nbv-notice[data-resolved="true"]{color:var(--nb-muted-fg)}`;
const Css = () => <style>{CSS}</style>;

export interface Notice { id: string; kind: string; title: string; text: string; link: string; createdAt: string; read: boolean; resolved: boolean }
interface Page { items: Notice[]; unread: number }
/** Told to the bell after a notice was marked read, so its count follows at once. */
import { NOTICES_CHANGED } from "./notices-event";
export { NOTICES_CHANGED };
/** A link the server gave is an own path of the shell; anything else is not followed. */
export const ownPath = (l: string): string => (/^\/(?!\/)[\w\-./?=&%#]*$/.test(l) ? l : "/");

/** Where "See details" goes. The audit notices come with the home page as their link, but the answer (the state and Check now) is the Security row in Settings. */
const MOVED: Record<string, string> = { "/store": "/admin/extensions", "/notifications": "/access/notifications", "/settings/notifications": "/access/notifications" }; // links that notices stored before X25.p27-1 carry; those pages are not there
const TAB: Record<string, string> = { "store.version_blocked": "/admin/extensions?tab=revocations", "store.source_unreachable": "/admin/extensions?tab=store" }; // X25.p29-2: the tab that answers the notice
const target = (n: { kind: string; link: string }): string => { const l = MOVED[ownPath(n.link)] ?? ownPath(n.link); return l === "/admin/extensions" && Object.hasOwn(TAB, n.kind) ? TAB[n.kind]! : l === "/" && n.kind.startsWith("audit.") ? "/settings?tab=workspace" : l; };
function useNotices(api: Api, limit: number) {
  const [page, setPage] = useState<Page | null>(null);
  const [err, setErr] = useState<{ text: string; wait: number } | null>(null);
  const [n, setN] = useState(0);
  useEffect(() => {
    let live = true;
    api.get<Page>("/v1/notices", { limit }).then((r) => { if (live) { setPage(r); setErr(null); } }, (e) => { if (live) setErr(failure(e)); });
    return () => { live = false; };
  }, [api, limit, n]);
  const markRead = async (id: string) => {
    try { await api.request("POST", `/v1/notices/${encodeURIComponent(id)}/read`); } catch (e) { setErr({ ...failure(e), wait: 0 }); return; }
    setPage((p) => p && { items: p.items.map((i) => (i.id === id ? { ...i, read: true } : i)), unread: Math.max(0, p.unread - (p.items.find((i) => i.id === id && !i.read) ? 1 : 0)) });
    window.dispatchEvent(new Event(NOTICES_CHANGED));
  };
  return { page, err, reload: () => setN((x) => x + 1), markRead };
}

function Row(p: { n: Notice; go(to: string): void; markRead(id: string): void }) {
  const { n } = p;
  return (
    <li class="nbv-notice" data-testid="notice" data-read={n.read} data-resolved={n.resolved} data-kind={n.kind}>
      <div class="nbv-notice-head">
        <strong class="nbv-notice-title">{n.title}</strong>
        {n.resolved ? <Badge tone="success">Resolved</Badge> : !n.read ? <Badge tone="warning">New</Badge> : null}
        <span class="nbv-muted" title={new Date(n.createdAt).toLocaleString()}>{ago(n.createdAt)}</span>
      </div>
      <p class="nbv-notice-text">{n.resolved ? `Ended. First raised ${ago(n.createdAt)}.` : n.text}</p>
      <div class="nbv-notice-actions">
        <a class="nb-link" href={target(n)} data-testid="notice-open" aria-label={`See details: ${n.title}`} onClick={(e) => { e.preventDefault(); p.go(target(n)); }}>See details</a>
        {!n.read && <Button size="sm" variant="outline" data-testid="notice-read" aria-label={`Mark as read: ${n.title}`} onClick={() => p.markRead(n.id)}>Mark as read</Button>}
      </div>
    </li>
  );
}

function Failed(p: { err: { text: string; wait: number }; reload(): void }) {
  const [w, setW] = useState(p.err.wait);
  useEffect(() => { setW(p.err.wait); }, [p.err]);
  useEffect(() => { if (w <= 0) return; const t = setTimeout(() => setW((x) => x - 1), 1000); return () => clearTimeout(t); }, [w]);
  return <p role="alert" data-testid="notices-error">{p.err.text} <Button size="sm" variant="outline" disabled={w > 0} onClick={p.reload}>Try again</Button>{w > 0 && <span aria-hidden="true"> ({w} s)</span>}</p>;
}

/** The notices page (admin). */
export function Notices(p: { api: Api; navigate(to: string): void }) {
  const q = useNotices(p.api, 50);
  return (
    <div class="nbv" data-testid="notices-page">
      <Css />
      <PageHeader title="Notices" description="Things that need an administrator, kept here whether or not a notification channel is set up." />
      {q.err && <Failed err={q.err} reload={q.reload} />}
      {!q.page && !q.err && <Loading rows={3} />}
      {q.page && q.page.items.length === 0 && <EmptyState icon="inbox" title="No notices" description="Nothing needs your attention. A broken audit log, a source that cannot be reached or a blocked extension version will show up here." />}
      {q.page && q.page.items.length > 0 && <>
        <p class="nbv-muted" data-testid="notices-count" aria-live="polite">{q.page.unread === 0 ? "Everything is read." : `${q.page.unread} unread.`}</p>
        <ul class="nbv-notices" aria-label="Notices">{q.page.items.map((n) => <Row key={n.id} n={n} go={p.navigate} markRead={(id) => void q.markRead(id)} />)}</ul>
      </>}
    </div>
  );
}

/** Home, for an administrator: the unread notices that are still open (at most three), or nothing at all. */
export function UnreadNotices(p: { api: Api; navigate(to: string): void }) {
  const q = useNotices(p.api, 20);
  const open = (q.page?.items ?? []).filter((i) => !i.read && !i.resolved);
  if (!q.page || open.length === 0) return null;
  return (
    <section class="nbh-notices" aria-labelledby="nbh-notices-t" data-testid="home-notices">
      <Css />
      <h2 class="nb-section-title" id="nbh-notices-t">Notices for you</h2>
      <ul class="nbv-notices">{open.slice(0, 3).map((n) => <Row key={n.id} n={n} go={p.navigate} markRead={(id) => void q.markRead(id)} />)}</ul>
      <p><a class="nb-link" href="/notices" data-testid="home-notices-all" onClick={(e) => { e.preventDefault(); p.navigate("/notices"); }}>{open.length > 3 || q.page.unread > open.length ? "See all notices" : "Open the notices page"}</a></p>
    </section>
  );
}
