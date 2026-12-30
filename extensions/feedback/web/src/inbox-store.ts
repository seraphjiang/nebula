// State of the feedback inbox (admins: everything of the workspace; others: what they sent), apart from its view.
import type { ExtensionContext } from "@nebula/sdk";
import { failedRequest, failureText, rateLimited } from "../../../_shared/src/plain";

export type Status = "new" | "triaged" | "done" | "wont-fix";
export const STATUSES: { value: Status; label: string; tone: "primary" | "warning" | "success" | "neutral"; plain: string }[] = [
  { value: "new", label: "New", tone: "primary", plain: "Nobody has looked at it yet" },
  { value: "triaged", label: "Triaged", tone: "warning", plain: "Seen and planned or being looked at" },
  { value: "done", label: "Done", tone: "success", plain: "Handled" },
  { value: "wont-fix", label: "Won't fix", tone: "neutral", plain: "Closed without a change" },
];
export const statusOf = (v: string) => STATUSES.find((s) => s.value === v) ?? STATUSES[0]!;

export interface Item {
  id: string; submittedBy: string; submitter: string; category: "bug" | "idea" | "question"; text: string; route: string; status: Status;
  hasImage: boolean; hasContext: boolean; imageWidth?: number; imageHeight?: number; thumbnail?: string; image?: string; context?: Record<string, unknown>;
  comments?: { id: string; author: string; text: string; createdAt: string }[]; createdAt: string; updatedAt: string;
}
export interface Counts { new: number; triaged: number; done: number; "wont-fix": number; total: number }
export interface Inbox {
  loading: boolean; error: string; wait: number; hint: string; admin: boolean; items: Item[]; counts: Counts; next: string; more: boolean;
  status: "" | Status; category: "" | "bug" | "idea" | "question"; q: string;
  detail: Item | null; detailLoading: boolean; detailError: string; detailWait: number; busy: "" | "status" | "comment" | "delete" | "export"; notice: string; undo: { id: string; status: Status } | null;
}
const zero: Counts = { new: 0, triaged: 0, done: 0, "wont-fix": 0, total: 0 };

export function createInbox(ctx: ExtensionContext) {
  const admin = (ctx.user.scopes ?? []).includes("admin") || ctx.user.roles.includes("admin");
  let s: Inbox = { loading: true, error: "", wait: 0, hint: "", admin, items: [], counts: zero, next: "", more: false, status: "", category: "", q: "", detail: null, detailLoading: false, detailError: "", detailWait: 0, busy: "", notice: "", undo: null };
  const subs = new Set<() => void>();
  const set = (p: Partial<Inbox>) => { s = { ...s, ...p }; for (const f of [...subs]) { try { f(); } catch (e) { ctx.log.warn("feedback inbox subscriber failed", { error: String((e as Error)?.message ?? e) }); } } };
  let seq = 0;

  const call = async <T,>(method: string, path: string, body?: unknown): Promise<T> => {
    const r = await ctx.api.fetch(path, { method, headers: body === undefined ? {} : { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() }, body: body === undefined ? undefined : JSON.stringify(body) });
    if (r.status === 204) return undefined as T;
    let j: Record<string, unknown> = {};
    try { j = (await r.json()) as Record<string, unknown>; } catch { /* not JSON */ }
    if (!r.ok) throw failedRequest(r, j, { rawCode: true });
    return j as T;
  };
  const query = (extra: Record<string, string> = {}) => {
    const q = new URLSearchParams({ limit: "50" });
    if (s.status) q.set("status", s.status);
    if (s.category) q.set("category", s.category);
    if (s.q.trim()) q.set("q", s.q.trim());
    for (const [k, v] of Object.entries(extra)) q.set(k, v);
    return "/v1/feedback?" + q;
  };

  const api = {
    get: () => s,
    subscribe(f: () => void) { subs.add(f); return () => void subs.delete(f); },
    async load() {
      const my = ++seq;
      set({ loading: true, error: "", wait: 0, hint: "" });
      try {
        const r = await call<{ items: Item[]; counts: Counts; nextCursor?: string }>("GET", query());
        if (my !== seq) return;
        set({ loading: false, items: r.items, counts: { ...zero, ...r.counts }, next: r.nextCursor ?? "", more: !!r.nextCursor });
      } catch (e) { if (my === seq) set({ loading: false, error: failureText(e).text, wait: failureText(e).retryAfter, hint: rateLimited(e) ? "" : (e as { hint?: string }).hint ?? "" }); }
    },
    async loadMore() {
      if (!s.next) return;
      try { const r = await call<{ items: Item[]; counts: Counts; nextCursor?: string }>("GET", query({ cursor: s.next })); set({ items: [...s.items, ...r.items], next: r.nextCursor ?? "", more: !!r.nextCursor, counts: { ...zero, ...r.counts } }); }
      catch (e) { set({ error: failureText(e).text }); }
    },
    filter(p: Partial<Pick<Inbox, "status" | "category" | "q">>) { set(p); return api.load(); },
    /** Only the counts (for the unread badge): one small request. */
    async unread(): Promise<number> {
      const r = await call<{ counts: Counts }>("GET", "/v1/feedback?limit=1&status=new");
      set({ counts: { ...zero, ...r.counts } });
      return r.counts?.new ?? 0;
    },
    async open(id: string) {
      set({ detailLoading: true, detailError: "", detailWait: 0, detail: s.items.find((i) => i.id === id) ?? null, notice: "" });
      try { const d = await call<Item>("GET", `/v1/feedback/${encodeURIComponent(id)}?image=true`); set({ detail: d, detailLoading: false }); return d; }
      catch (e) { set({ detailLoading: false, detailError: failureText(e).text, detailWait: failureText(e).retryAfter, detail: null }); throw e; }
    },
    close() { set({ detail: null, detailError: "", notice: "", undo: null }); },
    // R40-02: remembers the earlier status so the notice can offer Undo (not offered after an undo itself).
    async setStatus(id: string, status: Status, opts: { undo?: boolean } = {}) {
      const prev = (s.items.find((i) => i.id === id) ?? (s.detail?.id === id ? s.detail : null))?.status;
      if (prev === status) return;
      set({ busy: "status", notice: "", undo: null });
      try {
        const d = await call<Item>("PATCH", `/v1/feedback/${encodeURIComponent(id)}`, { status });
        set({ busy: "", detail: s.detail?.id === id ? { ...s.detail, ...d, image: s.detail.image, context: s.detail.context } : s.detail, items: s.items.map((i) => (i.id === id ? { ...i, status: d.status } : i)), notice: `Marked as ${statusOf(status).label.toLowerCase()}.`, undo: prev && opts.undo !== false ? { id, status: prev } : null });
        void api.unread().catch(() => undefined);
      } catch (e) { set({ busy: "", error: failureText(e).text }); throw e; }
    },
    async undoStatus() {
      const u = s.undo;
      if (u) await api.setStatus(u.id, u.status, { undo: false });
    },
    async comment(id: string, text: string) {
      set({ busy: "comment", notice: "", undo: null });
      try {
        const d = await call<Item>("PATCH", `/v1/feedback/${encodeURIComponent(id)}`, { comment: text });
        set({ busy: "", detail: s.detail?.id === id ? { ...s.detail, comments: d.comments } : s.detail, notice: "Note added." });
      } catch (e) { set({ busy: "" }); throw e; }
    },
    async remove(id: string) {
      set({ busy: "delete" });
      try { await call<void>("DELETE", `/v1/feedback/${encodeURIComponent(id)}`); set({ busy: "", detail: null, items: s.items.filter((i) => i.id !== id), notice: "Deleted.", undo: null }); void api.load(); }
      catch (e) { set({ busy: "" }); throw e; }
    },
    async exportCsv() {
      set({ busy: "export" });
      try {
        const r = await call<{ filename: string; mediaType: string; content: string; rows: number }>("GET", "/v1/feedback/export");
        const url = URL.createObjectURL(new Blob([r.content], { type: "text/csv" }));
        const a = document.createElement("a"); a.href = url; a.download = r.filename; a.click(); setTimeout(() => URL.revokeObjectURL(url), 1000);
        set({ busy: "", notice: `Exported ${r.rows} item${r.rows === 1 ? "" : "s"}.` });
        return { filename: r.filename, rows: r.rows };
      } catch (e) { set({ busy: "" }); throw e; }
    },
    /** What an agent tool may read: no pictures, text cut. */
    brief(i: Item, full = false) {
      return { id: i.id, status: i.status, category: i.category, submitter: i.submitter, route: i.route, createdAt: i.createdAt, hasScreenshot: i.hasImage, hasPageDetails: i.hasContext, text: full ? i.text : i.text.slice(0, 200),
        ...(full ? { notes: (i.comments ?? []).map((c) => ({ author: c.author, text: c.text, at: c.createdAt })), pageDetails: i.context } : {}) };
    },
    async toolList(i: { status?: string; category?: string; q?: string; limit?: number }) {
      const q = new URLSearchParams({ limit: String(Math.min(50, i.limit ?? 20)) });
      for (const k of ["status", "category", "q"] as const) if (i[k]) q.set(k, i[k]!);
      const r = await call<{ items: Item[]; counts: Counts }>("GET", "/v1/feedback?" + q);
      return { counts: r.counts, items: r.items.map((x) => api.brief(x)) };
    },
    async toolGet(id: string) { return api.brief(await call<Item>("GET", `/v1/feedback/${encodeURIComponent(id)}`), true); },
    summary() {
      return { route: "/feedback", admin: s.admin, counts: s.counts, filter: { status: s.status || null, category: s.category || null, q: s.q || null }, shown: s.items.length, open: s.detail ? { id: s.detail.id, status: s.detail.status, category: s.detail.category } : null };
    },
  };
  return api;
}
export type InboxStore = ReturnType<typeof createInbox>;
