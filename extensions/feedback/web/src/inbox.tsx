import { HelpLink } from "../../../_shared/src/help-link";
import { useEffect, useRef, useState } from "preact/hooks";
import { Alert, Badge, Button, Dialog, EmptyState, Icon, Input, PageHeader, Select, Skeleton, Table } from "@nebula/ui";
import { ErrorState, Segmented, StatusDot } from "@nebula/ui/data";
import { ago } from "../../../_shared/src/ago";
import { STATUSES, statusOf, type InboxStore, type Inbox, type Item, type Status } from "./inbox-store";
import { safeSrc } from "./image";

function useInbox(x: InboxStore): Inbox {
  const [, bump] = useState(0);
  useEffect(() => { const off = x.subscribe(() => bump((n) => n + 1)); bump((n) => n + 1); return off; }, [x]);
  return x.get();
}
const tone = (s: Status) => (s === "new" ? "warning" : s === "triaged" ? "neutral" : s === "done" ? "success" : "neutral") as "success" | "warning" | "neutral";
const kind = (c: string) => (c === "bug" ? "Problem" : c === "idea" ? "Idea" : "Question");
const kindTone = (c: string) => (c === "bug" ? "danger" : c === "idea" ? "primary" : "info") as "danger" | "primary" | "info";
const when = (t: string) => new Date(t).toLocaleString();
const excerpt = (s: string, n = 110) => { const one = s.replace(/\s+/g, " ").trim(); return one.length > n ? one.slice(0, n - 1) + "\u2026" : one; };

// R40-02: a closed <select> fires `change` for every Up/Down key press, so keyboard changes are only held here and
// committed on blur or Enter (Escape drops them); a mouse or touch pick (no arrow key involved) commits at once.
function StatusSelect({ value, onCommit, ...rest }: { value: Status; onCommit: (s: Status) => void; label?: string; "aria-label"?: string; options: { value: string; label: string }[]; disabled?: boolean; "data-testid"?: string }) {
  const [pending, setPending] = useState<Status | null>(null);
  const keys = useRef(false);
  const commit = (v: Status | null) => { keys.current = false; setPending(null); if (v && v !== value) onCommit(v); };
  return <Select {...rest} value={pending ?? value}
    onKeyDown={(e: KeyboardEvent) => {
      if (e.key === "Enter") { e.preventDefault(); commit(pending); }
      else if (e.key === "Escape") { keys.current = false; setPending(null); }
      else if (/^(Arrow(Up|Down)|Home|End|PageUp|PageDown)$/.test(e.key) || (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey)) keys.current = true;
    }}
    onPointerDown={() => { keys.current = false; }}
    onBlur={() => commit(pending)}
    onChange={(e: Event) => { const v = (e.target as HTMLSelectElement).value as Status; if (keys.current) setPending(v); else commit(v); }} />;
}

function UndoNotice({ x, st }: { x: InboxStore; st: Inbox }) {
  return <div class="fb-live" aria-live="polite">{st.notice && <span class="nb-hint" data-testid="notice">{st.notice}{st.undo && <> <Button variant="ghost" size="sm" data-testid="undo-status" onClick={() => void x.undoStatus().catch(() => undefined)}>Undo</Button></>}</span>}</div>;
}

function Thumb({ i }: { i: Item }) {
  const src = safeSrc(i.thumbnail);
  return src ? <img class="fb-thumb" src={src} alt="" width={96} height={60} loading="lazy" /> : i.hasImage ? <span class="fb-thumb fb-thumb-none" aria-hidden="true"><Icon name="layout-grid" size={14} /></span> : null;
}

export function InboxList({ x, onOpen, onNew, onExport }: { x: InboxStore; onOpen: (id: string) => void; onNew: () => void; onExport: () => void }) {
  const st = useInbox(x);
  const [q, setQ] = useState(st.q);
  const timer = useRef<ReturnType<typeof setTimeout>>();
  useEffect(() => () => clearTimeout(timer.current), []);
  const rows = useRef<HTMLTableSectionElement>(null);
  const onKey = (e: KeyboardEvent) => {
    if (e.key !== "ArrowDown" && e.key !== "ArrowUp" && e.key !== "j" && e.key !== "k") return;
    const t = e.target as HTMLElement; if (t.closest("input,select,textarea")) return;
    const btns = [...rows.current!.querySelectorAll<HTMLElement>("[data-open]")];
    const i = btns.indexOf(t.closest("[data-open]") as HTMLElement); if (i < 0 && e.key !== "ArrowDown" && e.key !== "j") return;
    e.preventDefault();
    btns[Math.max(0, Math.min(btns.length - 1, i + (e.key === "ArrowDown" || e.key === "j" ? 1 : -1)))]?.focus();
  };
  const c = st.counts;
  const title = st.admin ? "Feedback inbox" : "Your feedback";
  const desc = st.admin ? "What people in this workspace sent from the pages they were on. Newest first." : "What you sent, and where each item stands.";
  const noCounts = !!st.error && !st.items.length; // a failed load has no counts to show (p20-2): "All 0" would read as a load that worked
  const filtered = !!(st.status || st.category || st.q.trim());
  return (
    <div class="fb-page" data-testid="feedback-inbox">
      {/* one title: an admin's page title is the nav entry "Feedback (n new)" in the top bar, so the page repeats only its description */}
      {st.admin ? (
        <div class="fb-head"><p class="fb-desc">{desc}</p><div class="fb-head-actions">
          <HelpLink topic="feedback" section="send" />
          <Button variant="outline" loading={st.busy === "export"} disabled={c.total === 0} onClick={onExport} data-testid="export"><Icon name="download" size={14} />Export CSV</Button>
          <Button onClick={onNew} data-testid="new-feedback"><Icon name="plus" size={14} />Send feedback</Button>
        </div></div>
      ) : (
        <PageHeader title={title} description={desc} actions={<><HelpLink topic="feedback" section="send" /><Button onClick={onNew} data-testid="new-feedback"><Icon name="plus" size={14} />Send feedback</Button></>} />
      )}
      <div class="fb-bar" role="search">
        <div class="fb-chips" role="group" aria-label="Status">
          {[{ value: "", label: noCounts ? "All" : `All ${c.total}`, testId: "f-all", title: "" }, ...STATUSES.map((s) => ({ value: s.value as string, label: noCounts ? s.label : `${s.label} ${c[s.value]}`, testId: `f-${s.value}`, title: s.plain }))].map((o) => (
            <button key={o.value} type="button" class="fb-chip" aria-pressed={st.status === o.value} title={o.title} data-testid={o.testId} onClick={() => { void x.filter({ status: o.value as Status | "" }); }}>{o.label}</button>
          ))}
        </div>
        <div class="fb-chips" role="group" aria-label="Kind">
          {[["", "All kinds"], ["bug", "Problems"], ["idea", "Ideas"], ["question", "Questions"]].map(([v, l]) => (
            <button key={v} type="button" class="fb-chip" aria-pressed={st.category === v} data-testid={`f-kind-${v || "all"}`} onClick={() => { void x.filter({ category: v as never }); }}>{l}</button>
          ))}
        </div>
        <Input aria-label="Search" type="search" value={q} placeholder={st.admin ? "Words, a name or a page" : "Words or a page"} data-testid="f-search"
          onInput={(e) => { const v = (e.target as HTMLInputElement).value; setQ(v); clearTimeout(timer.current); timer.current = setTimeout(() => void x.filter({ q: v }), 250); }} />
      </div>
      <UndoNotice x={x} st={st} />
      {st.error && !st.items.length ? <ErrorState title="Could not load feedback" message={st.error} hint={st.hint} retryAfter={st.wait} onRetry={() => void x.load()} /> :
        st.loading && !st.items.length ? <div data-testid="loading"><Skeleton lines={5} /></div> :
        !st.items.length ? (
          <EmptyState icon="inbox" title={filtered ? "Nothing matches" : st.admin ? "No feedback yet" : "You have not sent any feedback"}
            description={filtered ? "Try another status or search word." : st.admin ? "When someone sends feedback it shows up here, and you will see a count of new items." : "Press Alt+Shift+F on any page, or use Send feedback, to tell the admins what you think."}
            actions={filtered ? <Button variant="outline" onClick={() => { setQ(""); void x.filter({ status: "", category: "", q: "" }); }}>Clear filters</Button> : <Button onClick={onNew}>Send feedback</Button>} />
        ) : (
          <div class="fb-tablewrap">
            <Table caption={title} data-testid="feedback-table">
              <thead><tr><th scope="col">Status</th><th scope="col">Message</th>{st.admin && <th scope="col" class="fb-col-who">From</th>}<th scope="col" class="fb-col-route">Page</th><th scope="col" class="fb-col-time">Sent</th></tr></thead>
              <tbody ref={rows} onKeyDown={onKey}>
                {st.items.map((i) => (
                  <tr key={i.id} class="fb-row-item" data-testid={`row-${i.id}`} data-status={i.status} onClick={() => onOpen(i.id)}>
                    <td onClick={st.admin ? (e) => e.stopPropagation() : undefined}>{st.admin
                      ? <StatusSelect aria-label={`Status of ${excerpt(i.text, 40)}`} value={i.status} options={STATUSES.map((o) => ({ value: o.value, label: o.label }))} disabled={st.busy === "status"} data-testid={`row-status-${i.id}`}
                          onCommit={(v) => void x.setStatus(i.id, v).catch(() => undefined)} />
                      : <StatusDot tone={tone(i.status)}>{statusOf(i.status).label}</StatusDot>}</td>
                    <td class="fb-msg">
                      <button type="button" class="fb-open" data-open="" onClick={(e) => { e.stopPropagation(); onOpen(i.id); }}>
                        <Thumb i={i} />
                        <span class="fb-open-text"><Badge tone={kindTone(i.category)}>{kind(i.category)}</Badge> <span class="fb-text-ex">{excerpt(i.text, 160)}</span></span>
                      </button>
                    </td>
                    {st.admin && <td class="fb-col-who">{i.submitter}</td>}
                    <td class="fb-col-route"><code class="fb-route">{i.route}</code></td>
                    <td class="fb-col-time" title={when(i.createdAt)}>{ago(i.createdAt)}</td>
                  </tr>
                ))}
              </tbody>
            </Table>
            {st.more && <div class="fb-more"><Button variant="outline" size="sm" onClick={() => void x.loadMore()} data-testid="more">Show more</Button></div>}
          </div>
        )}
    </div>
  );
}

function Ctx({ context }: { context: Record<string, unknown> }) {
  const keys = Object.keys(context);
  return (
    <div class="fb-ctx-view" data-testid="detail-context">
      {keys.map((k) => (
        <details key={k} class="fb-entry"><summary><span class="fb-entry-name">{k}</span></summary><pre class="fb-pre" tabIndex={0}>{JSON.stringify(context[k], null, 2)}</pre></details>
      ))}
    </div>
  );
}

export function InboxDetail({ x, id, onBack }: { x: InboxStore; id: string; onBack: () => void }) {
  const st = useInbox(x);
  const [note, setNote] = useState("");
  const [zoom, setZoom] = useState(false);
  const [del, setDel] = useState(false);
  useEffect(() => { void x.open(id).catch(() => undefined); }, [id]);
  const d = st.detail?.id === id ? st.detail : null;
  const img = safeSrc(d?.image);
  return (
    <div class="fb-page fb-detail" data-testid="feedback-detail">
      <p class="fb-back"><Button variant="ghost" size="sm" onClick={onBack} data-testid="back"><Icon name="chevron-left" size={14} />{st.admin ? "Feedback inbox" : "Your feedback"}</Button></p>
      {st.detailError ? <ErrorState title="Could not open this feedback" message={st.detailError} retryAfter={st.detailWait} onRetry={() => void x.open(id).catch(() => undefined)} /> :
        !d ? <Skeleton lines={6} /> : (<>
          <header class="fb-d-head">
            <div>
              <h1 class="nb-page-title"><Badge tone={kindTone(d.category)}>{kind(d.category)}</Badge> <span class="fb-d-when">from {d.submitter}</span></h1>
              <p class="nb-page-desc">Sent {when(d.createdAt)} from <code class="fb-route">{d.route}</code></p>
            </div>
            <div class="fb-d-status">
              {st.admin ? <StatusSelect label="Status" value={d.status} options={STATUSES.map((s) => ({ value: s.value, label: s.label }))} disabled={st.busy === "status"} data-testid="status-select"
                onCommit={(v) => void x.setStatus(d.id, v).catch(() => undefined)} /> : <StatusDot tone={tone(d.status)}>{statusOf(d.status).label}</StatusDot>}
              <span class="nb-hint">{statusOf(d.status).plain}</span>
            </div>
          </header>
          <UndoNotice x={x} st={st} />
          <section class="fb-card" aria-label="Message"><p class="fb-body" data-testid="detail-text">{d.text}</p></section>
          {d.hasImage && (
            <section class="fb-card" aria-label="Screenshot">
              {img ? <button type="button" class="fb-img-btn" onClick={() => setZoom(true)} aria-label="Enlarge the screenshot" data-testid="detail-image-btn"><img class="fb-detail-img" src={img} alt={`Screenshot attached by ${d.submitter}`} data-testid="detail-image" /></button> : <p class="fb-hint">The picture could not be shown.</p>}
              <Dialog open={zoom} onClose={() => setZoom(false)} title="Screenshot" actions={<Button variant="outline" onClick={() => setZoom(false)}>Close</Button>}>
                <img class="fb-zoom" src={img} alt={`Screenshot attached by ${d.submitter}`} />
              </Dialog>
            </section>
          )}
          {d.hasContext && d.context && <section class="fb-card" aria-label="Page details"><h2 class="fb-h2">Page details they chose to send</h2><Ctx context={d.context} /></section>}
          {st.admin && (
            <section class="fb-card" aria-label="Notes">
              <h2 class="fb-h2">Notes for admins <span class="fb-opt">the sender does not see these</span></h2>
              {(d.comments ?? []).length === 0 ? <p class="fb-hint" data-testid="no-notes">No notes yet.</p> : (
                <ul class="fb-notes" data-testid="notes">{(d.comments ?? []).map((c) => <li key={c.id}><strong>{c.author}</strong> <span class="nb-hint" title={when(c.createdAt)}>{ago(c.createdAt)}</span><p>{c.text}</p></li>)}</ul>
              )}
              <form class="fb-note-form" onSubmit={(e) => { e.preventDefault(); const t = note.trim(); if (t) void x.comment(d.id, t).then(() => setNote(""), () => undefined); }}>
                <label class="nb-label" for="fb-note">Add a note</label>
                <textarea id="fb-note" class="nb-input fb-text" rows={3} maxLength={2000} value={note} onInput={(e) => setNote((e.target as HTMLTextAreaElement).value)} data-testid="note-text" />
                <div class="fb-actions">
                  <Button type="submit" size="sm" loading={st.busy === "comment"} disabled={!note.trim()} data-testid="note-add">Add note</Button>
                  <Button variant="danger" size="sm" onClick={() => setDel(true)} data-testid="delete"><Icon name="trash" size={14} />Delete</Button>
                </div>
              </form>
              <Dialog open={del} onClose={() => setDel(false)} title="Delete this feedback?" description="The message, picture and notes are removed for good."
                actions={<><Button variant="outline" onClick={() => setDel(false)}>Cancel</Button><Button variant="danger" loading={st.busy === "delete"} data-testid="delete-confirm" onClick={() => void x.remove(d.id).then(() => { setDel(false); onBack(); }, () => setDel(false))}>Delete</Button></>} />
            </section>
          )}
          {st.error && <Alert tone="danger" title={st.error} />}
        </>)}
    </div>
  );
}
