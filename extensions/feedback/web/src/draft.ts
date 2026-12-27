// The feedback being written: state and behaviour apart from the view, so the dialog, the commands and the tests drive the same code.
// The draft lives only in this closure (memory): it is not stored, not published to the agent, and no other extension can reach it.
import type { ExtensionContext, PageContextReport } from "@nebula/sdk";
import { applyBoxes, cleanText, clampBox, dataUrlToBlob, encodeUnder, MAX_BYTES, thumbnail, toShot, ALLOWED, type Box, type Shot } from "./image";

export type Category = "bug" | "idea" | "question";
export const CATEGORIES: { value: Category; label: string; hint: string }[] = [
  { value: "bug", label: "Something is wrong", hint: "What did you do, what happened, what did you expect?" },
  { value: "idea", label: "An idea", hint: "What would make this better, and why?" },
  { value: "question", label: "A question", hint: "What are you trying to do?" },
];
export const MAX_TEXT = 4000;

export interface Draft {
  category: Category; text: string;
  shot: (Shot & { source: "capture" | "paste"; blanked: number; via?: string }) | null; boxes: Box[]; /** bumps when the picture or boxes change, so the view redraws */ rev: number;
  includeContext: boolean; includeSensitive: boolean; report: PageContextReport | null;
  busy: "" | "capture" | "paste" | "submit"; error: string; hint: string; sent: { id: string } | null; open: boolean;
}
const fresh = (): Draft => ({ category: "bug", text: "", shot: null, boxes: [], rev: 0, includeContext: false, includeSensitive: false, report: null, busy: "", error: "", hint: "", sent: null, open: false });

export function createDraft(ctx: ExtensionContext) {
  let s: Draft = fresh();
  const subs = new Set<() => void>();
  const set = (p: Partial<Draft>) => { s = { ...s, ...p }; for (const f of [...subs]) { try { f(); } catch (e) { ctx.log.warn("feedback subscriber failed", { error: String((e as Error)?.message ?? e) }); } } };
  const fail = (e: unknown) => { const x = e as Error & { hint?: string }; set({ busy: "", error: x?.message ?? "Something went wrong.", hint: x.hint ?? "" }); };

  // R36-01: ctx.page.context needs a click or key press, shows the person a notice, and asks them before includeSensitive; it is read when the person
  // ticks the box or sends, never in the background. A sequence number drops an answer that a later tick has already replaced.
  let seq = 0;
  const refreshReport = async () => {
    const n = ++seq;
    if (!s.includeContext) { set({ report: null }); return; }
    try { const report = await ctx.page.context({ includeSensitive: s.includeSensitive }); if (n === seq) set({ report }); }
    catch (e) { if (n !== seq) return; fail(e); set({ includeContext: false, includeSensitive: false, report: null }); }
  };

  const api = {
    get: () => s,
    subscribe(f: () => void) { subs.add(f); return () => void subs.delete(f); },
    reset() { s = fresh(); },
    markOpen(open: boolean) { set({ open }); },

    setCategory(c: Category) { if (CATEGORIES.some((x) => x.value === c)) set({ category: c }); },
    setText(t: string) { set({ text: t.slice(0, MAX_TEXT), error: "" }); },
    appendText(t: string) { const add = cleanText(t, MAX_TEXT - s.text.length); if (add) set({ text: s.text + (s.text && !s.text.endsWith("\n") ? "\n" : "") + add, error: "" }); },

    setIncludeContext(on: boolean) { set({ includeContext: on, includeSensitive: on ? s.includeSensitive : false }); void refreshReport(); },
    setIncludeSensitive(on: boolean) { set({ includeSensitive: on && s.includeContext }); void refreshReport(); },

    /** Take a picture of the page behind the dialog. No prompt unless the browser cannot render it (then the browser asks). */
    async capture() {
      set({ busy: "capture", error: "", hint: "" });
      try {
        const c = await ctx.page.capture({ signal: ctx.signal });
        const shot = await toShot(await dataUrlToBlob(c.dataUrl));
        set({ busy: "", shot: { ...shot, source: "capture", blanked: c.blanked, via: c.method }, boxes: [], rev: s.rev + 1 });
        return { width: shot.width, height: shot.height, blanked: c.blanked, method: c.method };
      } catch (e) { fail(e); throw e; }
    },
    /** A file from a paste event or the clipboard. */
    async attach(blob: Blob) {
      set({ busy: "paste", error: "", hint: "" });
      try {
        if (blob.type && !ALLOWED.includes(blob.type as never)) throw new Error("Only PNG, JPEG and WebP images can be attached.");
        const shot = await toShot(blob);
        set({ busy: "", shot: { ...shot, source: "paste", blanked: 0 }, boxes: [], rev: s.rev + 1 });
      } catch (e) { fail(e); throw e; }
    },
    /** The Paste button: reads the clipboard (the browser may ask once). Image first, else plain text. */
    async pasteFromClipboard() {
      set({ busy: "paste", error: "", hint: "" });
      try {
        const clip = navigator.clipboard;
        if (!clip?.read) throw Object.assign(new Error("This browser cannot read the clipboard from a button."), { hint: "Click in the message box and press Ctrl+V (Cmd+V on a Mac) instead." });
        let items: ClipboardItem[];
        try { items = await clip.read(); } catch { throw Object.assign(new Error("The browser did not allow reading the clipboard."), { hint: "Press Ctrl+V (Cmd+V on a Mac) in the message box instead." }); }
        for (const it of items) {
          const t = it.types.find((x) => (ALLOWED as readonly string[]).includes(x));
          if (t) { set({ busy: "" }); await api.attach(await it.getType(t)); return "image"; }
        }
        for (const it of items) {
          if (it.types.includes("text/plain")) { const txt = await (await it.getType("text/plain")).text(); api.appendText(txt); set({ busy: "" }); return "text"; }
        }
        throw new Error("The clipboard has no image or text to paste.");
      } catch (e) { fail(e); throw e; }
    },
    removeImage() { set({ shot: null, boxes: [], rev: s.rev + 1 }); },
    addBox(b: Box) { if (s.shot) set({ boxes: [...s.boxes, clampBox(b)].slice(0, 12), rev: s.rev + 1 }); },
    updateBox(i: number, b: Box) { set({ boxes: s.boxes.map((x, j) => (j === i ? clampBox(b) : x)), rev: s.rev + 1 }); },
    removeBox(i: number) { set({ boxes: s.boxes.filter((_, j) => j !== i), rev: s.rev + 1 }); },

    validate(): string { if (!s.text.trim()) return "Write a few words about it first."; if (s.text.length > MAX_TEXT) return `Keep it under ${MAX_TEXT} characters.`; return ""; },

    async submit() {
      const bad = api.validate();
      if (bad) { set({ error: bad, hint: "" }); throw new Error(bad); }
      set({ busy: "submit", error: "", hint: "" });
      try {
        // One read: the route and (when the person ticked it) the page details, as true now. The person clicked Send, so this counts as their action.
        const rep = await ctx.page.context({ includeSensitive: s.includeContext && s.includeSensitive });
        const rp = (rep.data.route as { path?: string } | undefined)?.path;
        const body: Record<string, unknown> = { category: s.category, text: s.text.trim(), route: rp && rp.startsWith("/") ? rp.slice(0, 512) : "/" };
        if (s.shot) {
          const final = applyBoxes(s.shot.canvas, s.boxes);
          const img = await encodeUnder(final, MAX_BYTES);
          body.image = { mime: img.mime, data: img.data, width: img.width, height: img.height };
          body.thumbnail = await thumbnail(final);
        }
        if (s.includeContext) body.context = rep.data;
        const r = await ctx.api.fetch("/v1/feedback", { method: "POST", headers: { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() }, body: JSON.stringify(body) });
        let j: Record<string, unknown> = {};
        try { j = (await r.json()) as Record<string, unknown>; } catch { /* not JSON */ }
        if (!r.ok) throw Object.assign(new Error(String(j.message ?? `Could not send (${r.status}).`)), { hint: j.hint as string | undefined });
        set({ busy: "", sent: { id: String(j.id) }, text: "", shot: null, boxes: [], includeContext: false, includeSensitive: false, report: null, rev: s.rev + 1 });
        return j;
      } catch (e) { fail(e); throw e; }
    },

    /** What commands and the agent see: sizes and flags, never the text, never the picture. */
    summary() {
      return { open: s.open, category: s.category, chars: s.text.length, screenshot: s.shot ? { width: s.shot.width, height: s.shot.height, source: s.shot.source, hiddenAreas: s.boxes.length } : null,
        pageDetails: s.includeContext ? { sensitive: s.includeSensitive, items: s.report?.entries.filter((e) => e.included).map((e) => e.id) ?? [] } : null, sent: !!s.sent, error: s.error || undefined };
    },
  };
  return api;
}
export type DraftStore = ReturnType<typeof createDraft>;
