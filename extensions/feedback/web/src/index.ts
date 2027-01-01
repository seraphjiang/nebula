import { defineExtension, type DialogHandle, type Disposable } from "@nebula/sdk";
import { h } from "preact";
import { mountApp } from "../../../_shared/src/mount";
import { Compose } from "./compose";
import { createDraft, CATEGORIES } from "./draft";
import { createInbox, STATUSES, type Status } from "./inbox-store";
import { InboxDetail, InboxList } from "./inbox";
import { useHelp } from "../../../_shared/src/help-link";

const POLL_MS = 5 * 60_000;

export default defineExtension({
  activate(ctx) {
    useHelp(ctx.help);
    const admin = (ctx.user.scopes ?? []).includes("admin") || ctx.user.roles.includes("admin");
    const draft = createDraft(ctx);
    const inbox = createInbox(ctx);
    const disposables: Disposable[] = [];
    const need = () => { if (!admin) throw new Error("Only admins can do this."); };

    // ---- the dialog: reachable from every page (shortcut, palette, command), drawn by the shell around our content ----
    let dlg: DialogHandle | undefined;
    const close = () => dlg?.close();
    const openCompose = () => {
      if (dlg) return dlg;
      draft.reset();
      draft.markOpen(true);
      dlg = ctx.ui.openDialog({
        title: "Send feedback", size: "wide",
        mount: (props) => mountApp(props, () => h(Compose, { x: draft, onClose: close, onDone: () => { close(); ctx.ui.navigate("/feedback"); } })),
        onClose() { dlg = undefined; draft.markOpen(false); draft.reset(); },
      });
      return dlg;
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.altKey && e.shiftKey && !e.ctrlKey && !e.metaKey && e.code === "KeyF") { e.preventDefault(); openCompose(); }
    };
    document.addEventListener("keydown", onKey);
    disposables.push({ dispose: () => document.removeEventListener("keydown", onKey) });

    // ---- pages ----
    const page = (props: Parameters<Parameters<typeof ctx.ui.registerRoute>[0]["mount"]>[0]) => {
      const id = props.route.params.id;
      void inbox.load();
      return mountApp(props, () => id
        ? h(InboxDetail, { x: inbox, id, onBack: () => ctx.ui.navigate("/feedback") })
        : h(InboxList, { x: inbox, onOpen: (i: string) => ctx.ui.navigate("/feedback/" + encodeURIComponent(i)), onNew: openCompose, onExport: () => void inbox.exportCsv().catch((e) => ctx.ui.notify({ level: "error", title: "Could not export", body: (e as Error).message })) }));
    };
    disposables.push(ctx.ui.registerRoute({ path: "/feedback", mount: page }), ctx.ui.registerRoute({ path: "/feedback/:id", mount: page }));
    let navD: Disposable | undefined;
    const nav = (n: number) => { navD?.dispose(); navD = ctx.ui.registerNav({ id: "nebula.feedback.nav", title: n > 0 ? `Feedback (${n} new)` : "Feedback", route: "/feedback", icon: "inbox", order: 85, section: "Admin" }); };
    if (admin) nav(0);
    disposables.push({ dispose: () => navD?.dispose() });

    disposables.push(ctx.ui.registerCommand({ id: "nebula.feedback.send", title: "Send feedback", keywords: ["bug", "idea", "report", "screenshot", "problem", "suggestion", "question"], run: () => void openCompose() }));
    disposables.push(ctx.ui.registerCommand({ id: "nebula.feedback.open", title: admin ? "Feedback inbox" : "Feedback I sent", keywords: ["feedback", "inbox", "reports"], run: () => ctx.ui.navigate("/feedback") }));

    // ---- a quiet notice for admins when something new arrived ----
    // X25.53 (P5-11, P6-08): the notice comes once per browser session for what has been announced, and again only when more arrives; a page load
    // alone never repeats it. The shell holds it back while a dialog is open.
    const SEEN = "nebula.feedback.announced";
    const seen = () => { try { return Math.max(0, Number(sessionStorage.getItem(SEEN)) || 0); } catch { return 0; } };
    const setSeen = (n: number) => { try { sessionStorage.setItem(SEEN, String(n)); } catch { /* no storage: the notice may repeat on a reload, never more */ } };
    // X25.63 (P7-02): where the sidebar is on screen it shows "Feedback (n new)", so the notice adds nothing and is dropped. Where the sidebar is folded away
    // (a phone) the notice is shown on Home only, never over the work on another page (a chart, a template button).
    const noticeMode = (): "drop" | "show" | "wait" => { try { if (!matchMedia("(max-width: 860px)").matches) return "drop"; } catch { return "drop"; } return location.pathname.replace(/\/+$/, "") === "" ? "show" : "wait"; };
    let lastNew = 0, timer: ReturnType<typeof setTimeout> | undefined, gone = false;
    const check = async (first: boolean) => {
      if (gone || !admin) return;
      try {
        if (document.visibilityState === "visible") {
          const n = await inbox.unread();
          nav(n);
          const announced = seen();
          const mode = n > announced ? noticeMode() : "";
          if (mode === "drop") setSeen(n); // X25.63: the sidebar already says "Feedback (n new)"; no notice
          else if (mode === "show") { ctx.ui.notify({ level: "info", title: n === 1 ? "1 new feedback item" : `${n} new feedback items`, body: "Open Feedback in the sidebar to read it." }); setSeen(n); }
          else if (n < announced) setSeen(n); // read some: the next arrival is news again
          lastNew = n; void first;
        }
      } catch { /* the inbox page shows load errors; a background check stays quiet */ }
      if (!gone) timer = setTimeout(() => void check(false), POLL_MS);
    };
    if (admin) timer = setTimeout(() => void check(true), 2500);
    disposables.push({ dispose() { gone = true; clearTimeout(timer); } });

    // ---- what the agent sees: counts and flags, never text or pictures ----
    let ctxD: Disposable | undefined;
    const publish = () => { ctxD?.dispose(); ctxD = ctx.agent.publishContext("feedback", { ...(admin ? inbox.summary() : {}), draft: draft.summary() }, { sensitive: false }); };
    const off1 = draft.subscribe(publish), off2 = inbox.subscribe(publish);
    disposables.push({ dispose() { off1(); off2(); ctxD?.dispose(); } });

    // ---- the UI as commands (ext.nebula.feedback.*, docs/AUTOMATION.md): no secrets in any input; sending, status changes, notes, delete and export are confirmed by a person; `safe` is opt in per action and pinned by tests/ext/safe-actions.test.mjs (R116-01) ----
    const act = <I,>(id: string, description: string, schema: Record<string, unknown>, run: (i: I) => unknown | Promise<unknown>, safe = false) =>
      ctx.agent.registerAction({ id, title: description, description, schema: { type: "object", additionalProperties: false, properties: {}, ...schema }, safe, run: async (i: I) => run(i) });
    const box = { type: "number", minimum: 0, maximum: 1 };
    disposables.push(
      act("open", "Open the Send feedback dialog on the current page.", {}, () => { openCompose(); return draft.summary(); }, true),
      act("close", "Close the Send feedback dialog and drop the draft. Needs a person to confirm, because it throws away what they typed.", {}, () => { close(); return { closed: true }; }, false),
      act("get-draft", "Describe the feedback being written: kind, message length, whether a picture and page details are attached, hidden areas. Never returns the message or the picture.", {}, () => draft.summary(), true),
      act<{ category?: string; text?: string }>("set-draft", "Set the kind (bug, idea, question) and the message of the feedback being written. The message is plain text, at most 4000 characters. Replaces what the person typed, so it needs their confirmation.",
        { properties: { category: { type: "string", enum: CATEGORIES.map((c) => c.value) }, text: { type: "string", maxLength: 4000 } } },
        (i) => { openCompose(); if (i.category) draft.setCategory(i.category as never); if (i.text !== undefined) draft.setText(i.text); return draft.summary(); }, false),
      act("capture", "Take a picture of the current page (sensitive fields are hidden; no prompt unless the browser cannot render the page itself) and attach it to the draft.", {}, async () => { openCompose(); await draft.capture(); return draft.summary(); }, true),
      act("remove-screenshot", "Remove the attached picture from the draft.", {}, () => { draft.removeImage(); return draft.summary(); }, true),
      act<{ x: number; y: number; w: number; h: number }>("hide-area", "Blur a rectangle of the attached picture before sending. Coordinates are fractions of the picture from 0 to 1.", { required: ["x", "y", "w", "h"], properties: { x: box, y: box, w: box, h: box } }, (i) => { draft.addBox(i); return draft.summary(); }, true),
      act<{ include: boolean; includePageData?: boolean }>("attach-page-details", "Attach details about the page (route, extension versions, window size, theme, browser, recent errors) to the draft. includePageData also attaches what extensions published about the page (sensitive, off by default).",
        { required: ["include"], properties: { include: { type: "boolean" }, includePageData: { type: "boolean" } } }, (i) => { draft.setIncludeContext(i.include); if (i.include) draft.setIncludeSensitive(i.includePageData === true); return draft.summary(); }, true),
      act("send", "Send the draft to the admins of this workspace. Needs a person to confirm.", {}, async () => { await draft.submit(); return draft.summary(); }, false),
      act("my-feedback", "Open the page that lists what this user sent, or the whole inbox for an admin.", {}, () => { ctx.ui.navigate("/feedback"); return { route: "/feedback" }; }, true),
    );
    if (admin) {
      const status = { type: "string", enum: STATUSES.map((s) => s.value) };
      const fid = { type: "string", pattern: "^fb_[0-9a-f]{16}$" };
      disposables.push(
        act("inbox-state", "Describe the inbox: counts per status, the filter, how many rows are shown and which item is open.", {}, () => { need(); return inbox.summary(); }, true),
        act<{ status?: string; category?: string; q?: string }>("inbox-filter", "Filter the inbox by status, kind and a search word (empty strings clear a filter).",
          { properties: { status: { type: "string", enum: ["", ...STATUSES.map((s) => s.value)] }, category: { type: "string", enum: ["", "bug", "idea", "question"] }, q: { type: "string", maxLength: 100 } } },
          async (i) => { need(); ctx.ui.navigate("/feedback"); await inbox.filter({ ...(i.status !== undefined ? { status: i.status as Status | "" } : {}), ...(i.category !== undefined ? { category: i.category as never } : {}), ...(i.q !== undefined ? { q: i.q } : {}) }); return inbox.summary(); }, true),
        act<{ id: string }>("inbox-open", "Open one feedback item.", { required: ["id"], properties: { id: fid } }, async (i) => { need(); ctx.ui.navigate("/feedback/" + i.id); await inbox.open(i.id); return inbox.summary(); }, true),
        act<{ id: string; status: string }>("set-status", "Set the status of a feedback item (new, triaged, done, wont-fix).", { required: ["id", "status"], properties: { id: fid, status } }, async (i) => { need(); await inbox.setStatus(i.id, i.status as Status); return inbox.summary(); }),
        act<{ id: string; text: string }>("add-note", "Add a note to a feedback item. Notes are for admins; the sender does not see them.", { required: ["id", "text"], properties: { id: fid, text: { type: "string", minLength: 1, maxLength: 2000 } } }, async (i) => { need(); await inbox.comment(i.id, i.text); return inbox.summary(); }),
        act<{ id: string }>("delete", "Delete a feedback item with its picture and notes. Needs a person to confirm.", { required: ["id"], properties: { id: fid } }, async (i) => { need(); await inbox.remove(i.id); return inbox.summary(); }, false),
        act("export", "Download every feedback item as a CSV file (no pictures). Needs a person to confirm.", {}, async () => { need(); return inbox.exportCsv(); }, false),
      );
      // The agent tools: read-only, admins only (the server checks again), never a picture.
      disposables.push(
        ctx.agent.registerTool!({ name: "list_feedback", description: "List feedback sent to this workspace, newest first, with counts per status.", inputSchema: { type: "object", additionalProperties: false, properties: { status: { type: "string" }, category: { type: "string" }, q: { type: "string" }, limit: { type: "integer" } } }, readOnly: true,
          handler: async (i: { status?: string; category?: string; q?: string; limit?: number }) => { need(); return inbox.toolList(i); } }),
        ctx.agent.registerTool!({ name: "get_feedback", description: "Read one feedback item in full (text, notes, attached page details). No picture.", inputSchema: { type: "object", required: ["id"], additionalProperties: false, properties: { id: { type: "string" } } }, readOnly: true,
          handler: async (i: { id: string }) => { need(); return inbox.toolGet(i.id); } }),
      );
    }
    return { dispose() { close(); disposables.splice(0).reverse().forEach((d) => { try { d.dispose(); } catch { /* ignore */ } }); } };
  },
});
