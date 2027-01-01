import "../kit/private"; // first: seals the shell's private Preact (R31-01)
import { focusBack, setFocusFallback } from "../focus-return";
import { plain } from "./plain";
// Agent experience for the shell: docked chat panel, command palette (Ctrl/Cmd+K), view context, frontend actions.
// Loaded lazily from app.ts (`/_shell/agent.js`) so it costs nothing until the shell has booted. It lives in its own
// shadow root appended to <body>, so it cannot be styled or scripted by extension DOM.
import { shortTitle } from "../short-title";
import { render } from "preact";
import { Root, adoptStyles, clampSize, field, loadLayout, saveLayout } from "@nebula/ui";
import { fieldsFromSchema, type Command } from "@nebula/ui/palette";
import type { Disposable } from "@nebula/sdk";
import type { HostRegistry, Bus } from "../../packages/sdk/src/host";
import { createActionHost } from "./actions";
import { componentNames } from "./blocks";
import { createAgentClient } from "./client";
import { buildContext, buildContextParts, prepareMessage, type ContextEntry } from "./context";
import { createController } from "./controller";
import { runPaletteAction, type PaletteConfirm } from "./palette-actions";
import { readRecents, writeRecents } from "../recent";
import { listSlash, runSlash } from "./slash";
import { Dock, annotateStarters, suggestFor, type LastSent, type UiState } from "./panel";
import css from "./agent.css";

const AGENT_MIN = 320, AGENT_DEFAULT = 380;

export interface InstallDeps {
  /** R107-01: the shell gives the panel's draft function to ctx.agent.ask (a direct call: the prompt is not an event). */
  registerAsk?(f: ((from: string, prompt: string) => void) | undefined): void;
  /** The shell-owned confirm dialog (same one destructive scripted commands use). Without it, actions that are not safe are not run from the palette. */
  confirm?: PaletteConfirm;
  /** The mounted route's (closed) shadow root; only the shell holds it. */
  routeRoot?(): ShadowRoot | null;
  base: string;
  headers(): Record<string, string>;
  boot: { extensions: { id: string; manifest?: { name?: string; contributes?: { nav?: { id: string; title: string; route: string }[] } } }[] };
  registry: HostRegistry;
  bus: Bus;
  navigate(path: string): void;
  notify(m: { level: "info" | "success" | "warning" | "error"; title: string; body?: string }): void;
  currentPath(): string;
  /** Every navigation entry of the shell (apps, settings, admin, account) with its icon; the palette's "Go to" section. */
  navEntries?(): { title: string; route: string; icon?: string; section?: string }[];
  /** The shell's command registry: the palette lists what can run now and runs it through the same dispatcher as a click. */
  /** X25.p30-3: false when an extension's command is unavailable here (its `when` does not hold); the palette then does not list it. */
  extCommandShown?(extId: string, id: string): boolean;
  commands?: { runnable(): { id: string; description: string; input: Record<string, unknown>; destructive: boolean }[]; ui(id: string, input?: unknown): Promise<unknown> };
}

export function install(d: InstallDeps): Disposable & { controller: ReturnType<typeof createController>; submit(text: string): void; lastSent(): LastSent | undefined } {
  const host = document.createElement("div");
  host.id = "nb-agent";
  const shadow = host.attachShadow({ mode: "closed" }); // closed (R190-01): hides the dock's DOM from querySelector and keeps a script from driving the Approve button (approvals also need event.isTrusted). It does NOT hide the conversation from a realm extension: composed keydown/input events from a closed root still reach a document listener (typed composer text is readable) and streamed answers are readable because the Response/ReadableStream prototypes are not frozen (S-006 / X32.7; docs/ISOLATION.md limitation 9). Tests read it through window.__root(host)
  // X25.p45-2: remember the element with focus inside the dock, so a shell dialog that closes can give it back (the closed root reads as the host to the page)
  let lastFocus: HTMLElement | null = null;
  shadow.addEventListener("focusin", (e) => { lastFocus = e.target as HTMLElement; });
  // Focus inside an extension's panel is seen here as the panel's plain host div, which cannot take focus: go to the nearest ancestor that can, else the message box (R194-03).
  focusBack.set(host, () => {
    let el: HTMLElement | null = lastFocus;
    while (el && el.isConnected && el.tabIndex < 0) el = el.parentElement;
    (el && el.isConnected && el.tabIndex >= 0 ? el : shadow.querySelector<HTMLElement>("textarea.nb-chat-input"))?.focus();
  });
  setFocusFallback(() => shadow.querySelector<HTMLElement>("textarea.nb-chat-input")?.focus());
  const releaseUi = adoptStyles(shadow);
  const own = document.createElement("style");
  own.textContent = css;
  const mountEl = document.createElement("div");
  shadow.append(own, mountEl);
  document.body.append(host);

  // Docked width and maximized state persist per user (open does not: the sidebar starts closed).
  const saved = loadLayout("agent", { width: field.int(AGENT_MIN, 10000), maximized: field.bool });
  const maxWidth = () => Math.max(AGENT_MIN, Math.floor(innerWidth * 0.7));
  let ui: UiState = { open: false, palette: false, extPanel: null, suggestion: null, suggestionFrom: null, maximized: saved.maximized === true,
    width: clampSize(saved.width ?? AGENT_DEFAULT, AGENT_MIN, maxWidth()) };
  const uiSubs = new Set<() => void>();
  let datasource: string | undefined;
  // The docked sidebar pushes the page aside by its width; maximized, it covers the page (the navigation stays) and pushes nothing.
  const syncPad = () => { document.body.style.paddingRight = ui.open && !ui.maximized && matchMedia("(min-width:701px)").matches ? ui.width + "px" : ""; };
  const setUi = (u: Partial<UiState>, final = true) => {
    const was = `${ui.open}|${ui.maximized}|${ui.width}`;
    ui = { ...ui, ...u, ...(u.open === false ? { suggestion: null } : {}), ...(typeof u.suggestion === "string" ? { draftSeq: (ui.draftSeq ?? 0) + 1 } : {}), width: clampSize(u.width ?? ui.width, AGENT_MIN, maxWidth()) }; syncPad(); uiSubs.forEach((f) => f());
    if (final && ("width" in u || "maximized" in u)) saveLayout("agent", { width: ui.width, maximized: ui.maximized });
    if (was !== `${ui.open}|${ui.maximized}|${ui.width}`) d.bus.emit("core.agent.state", { open: ui.open, maximized: ui.maximized, width: ui.width }); // the top bar button and the page context mirror this
  };

  const actions = createActionHost({
    registry: d.registry, navigate: d.navigate,
    routeRoot: () => d.routeRoot?.() ?? null,
    openPanel(id) {
      if (id === "agent") { setUi({ open: true }); return true; }
      if (id === "palette") { setUi({ palette: true }); return true; }
      if (d.registry.panels.has(id)) { setUi({ open: true, extPanel: id }); return true; }
      return false;
    },
  });
  const client = createAgentClient({ base: d.base, headers: d.headers });
  // "Send page data" is per conversation and off by default: query text, data rows and the route's query string stay in the browser until the person opts in.
  let sendPageData = false;
  const contextInput = () => ({ path: d.currentPath(), query: location.search.slice(1, 200), datasource, registry: d.registry, actions: actions.list(), components: componentNames(d.registry), sendPageData });
  const controller = createController({ client, getContext: () => buildContext(contextInput()) });
  controller.subscribe(() => { if (controller.state.entries.length === 0 && sendPageData) { sendPageData = false; uiSubs.forEach((f) => f()); } });

  const slashHost = {
    registry: d.registry, reset: () => controller.reset(), toggleMaximize: () => setUi(ui.maximized ? { maximized: false } : { open: true, maximized: true }),
    ask: (p: string, origin: string) => { setUi({ open: true }); sendPrepared(`[sent by extension ${origin}] ${p}`); },
    notify: (m: string) => d.notify({ level: "info", title: "Agent", body: m }),
  };
  // What went with the most recent message (and what did not), shown under the chips. Cleared with the conversation.
  let lastSent: LastSent | undefined;
  let userMsgs = 0; // R115-03: every message the person sends begins a turn, so the automatic action count starts again
  controller.subscribe(() => { const n = controller.state.entries.filter((e) => e.type === "user").length; if (n > userMsgs) actions.newTurn(); userMsgs = n; });
  controller.subscribe(() => { if (controller.state.entries.length === 0 && lastSent) { lastSent = undefined; uiSubs.forEach((f) => f()); } });
  // R198-01: the one way a message reaches the model (typed, a slash command's ask(), an unknown /word): build the context once, set the "Last message" line from that build, send that object.
  function sendPrepared(t: string) {
    const msg = prepareMessage(contextInput(), { page: pageName(d.currentPath()) });
    lastSent = msg.summary;
    uiSubs.forEach((f) => f());
    void controller.send(t, msg.sent);
  }
  const onSend = (t: string) => {
    if (t.trim().startsWith("/")) { void runSlash(slashHost, t).then((handled) => { if (!handled) sendPrepared(t); }); return; }
    sendPrepared(t);
  };
  // What the agent is told, shown as one chip per top-level key of the very object buildContext sends (shell/agent/context.ts buildContextParts), with its real value.
  const pageName = (path: string) => { const e = d.navEntries?.().find((n) => n.route === path) ?? nav().find((n) => n.route === path); return path === "/" ? "Home" : e?.title ?? path; };
  const contextEntries = (): ContextEntry[] => buildContextParts(contextInput(), { page: pageName(d.currentPath()) }).entries;
  const suggestions = () => suggestFor(d.currentPath());
  const nav = () => {
    const seen = new Set<string>();
    const out: { title: string; route: string }[] = [{ title: "Home", route: "/" }];
    for (const e of d.boot.extensions) for (const n of e.manifest?.contributes?.nav ?? []) out.push({ title: n.title, route: n.route });
    for (const n of d.registry.nav.values()) out.push({ title: n.title, route: n.route });
    return out.filter((n) => (seen.has(n.route) ? false : (seen.add(n.route), true)));
  };
  const guard = (fn: () => unknown) => () => {
    try { const r = fn(); if (r instanceof Promise) r.catch((e) => d.notify({ level: "error", title: "Command failed", body: String(e?.message ?? e) })); }
    catch (e) { d.notify({ level: "error", title: "Command failed", body: String((e as Error).message ?? e) }); }
  };
  // ---- palette sources: navigation, shell commands (with input forms from their schemas), extension commands, agent, actions ----
  const recents = (): string[] => readRecents();
  const remember = (c: Command) => { writeRecents([c.id, ...recents().filter((x) => x !== c.id)]); uiSubs.forEach((f) => f()); };
  const LABELS: Record<string, [string, string, string?]> = {
    "theme.mode": ["Color mode: light, dark or system", "sun"], "density.set": ["Interface density", "menu"], "theme.set": ["Switch theme", "sparkles"],
    "layout.nav.toggle": ["Toggle navigation", "panel-left", "Ctrl B"], "layout.nav.set": ["Set navigation: expanded, rail or hidden", "panel-left"], "layout.pane.reset": ["Reset a pane to its default size", "panel-left"],
    "agent.panel.open": ["Open agent panel", "sparkles"], "agent.panel.close": ["Close agent panel", "sparkles"], "agent.panel.maximize": ["Maximize agent panel", "maximize"], "agent.panel.restore": ["Restore agent panel size", "minimize"],
  };
  Object.assign(LABELS, {
    "extension.list": ["List extensions", "puzzle"], "extension.store": ["Browse the extension store", "store"], "extension.enable": ["Turn an extension on or off", "puzzle"],
    "extension.approve": ["Approve an extension", "check"], "extension.policy": ["Change who can use an extension", "shield"], "extension.install": ["Install an extension", "plus"], "extension.upload": ["Upload an extension package", "plus"],
    "registry.list": ["List extension registries", "layers"], "registry.add": ["Add an extension registry", "plus"],
    "datasource.list": ["List data sources", "database"], "datasource.select": ["Choose the active data source", "database"], "datasource.types": ["List data source types", "database"], "datasource.get": ["Show a data source", "database"], "datasource.query": ["Run a query on a data source", "search"],
  } satisfies Record<string, [string, string]>);
  const HIDDEN = new Set(["nav.go", "nav.drawer", "palette.open", "agent.open", "agent.close", "layout.pane.toggle", "layout.pane.resize"]);
  const short = (s: string) => { const t = s.replace(/\s*\([^)]*\)/g, "").split(/[.:;] /)[0].replace(/\.$/, ""); return t.length > 44 ? t.slice(0, 41).trimEnd() + "..." : t; };
  const commands = (): Command[] => {
    const entries = d.navEntries?.() ?? nav().map((n) => ({ ...n, icon: undefined as string | undefined, section: undefined as string | undefined }));
    const cmds: Command[] = entries.map((n) => ({ id: "nav:" + n.route, label: plain(n.title), hint: typeof n.section === "string" && n.section !== "Apps" ? plain(n.section, 60) : undefined, tip: n.route === "/" ? undefined : n.route, group: "Go to", icon: n.icon ?? (n.route === "/" ? "home" : "layers"), keywords: "go open navigate " + n.route, run: guard(() => d.navigate(n.route)) }));
    const have = new Set<string>();
    for (const c of d.registry.commands.values()) { have.add(c.id); if (d.extCommandShown && !d.extCommandShown(c.extensionId, c.id)) continue; cmds.push({ id: "cmd:" + c.extensionId + ":" + c.id, label: plain(c.title), tip: c.extensionId, group: "Extensions", icon: "puzzle", run: guard(() => c.run()) }); }
    for (const c of d.commands?.runnable() ?? []) {
      if (c.id === "session.signOut") { cmds.push({ id: "shell:session.signOut", label: "Sign out", tip: c.id, group: "Commands", icon: "log-out", keywords: "log out logout sign off", run: () => d.commands!.ui(c.id, {}).catch(() => { /* the button path reports the same refusal */ }) }); continue; }
      if (HIDDEN.has(c.id) || c.destructive || c.id.startsWith("ext.")) continue;
      const [label, icon, shortcut] = (Object.hasOwn(LABELS, c.id) ? LABELS[c.id] : undefined) ?? [short(c.description), "command"];
      cmds.push({ id: "shell:" + c.id, label, tip: c.id, group: "Commands", icon, shortcut, keywords: c.id + " " + c.description, fields: fieldsFromSchema(c.input),
        run: (input) => d.commands!.ui(c.id, input ?? {}).catch((e) => { if (input) throw e; d.notify({ level: "error", title: "Could not do that", body: String((e as Error)?.message ?? e) }); }) });
    }
    for (const [id, v] of d.registry.panels) if (v.slot === "sidebar") cmds.push({ id: "view:" + id, label: plain(v.title), tip: id, group: "Agent", icon: "panel", run: () => setUi({ open: true, extPanel: id }) });
    for (const c of listSlash(d.registry)) if (c.source !== "core") cmds.push({ id: "slash:" + c.name, label: "/" + c.name, hint: plain(c.description, 300).length > 70 ? plain(c.description, 67) + "..." : plain(c.description, 300), group: "Agent", icon: "command", run: () => setUi({ open: true, suggestion: "/" + c.name + " " }) });
    cmds.push({ id: "agent:new", label: "New agent conversation", group: "Agent", icon: "plus", run: () => { controller.reset(); setUi({ open: true }); } });
    for (const a of actions.list()) {
      if (a.source === "core") continue; // built-ins need an input; the agent proposes those
      const required = Array.isArray(a.schema.required) && a.schema.required.length > 0;
      cmds.push({
        id: "action:" + a.id, label: shortTitle(plain(a.title, 1000)), tip: a.source, // X25.p38-5: a short title; the description is not searched group: "Actions", icon: "sparkles",
        // Actions that need input go through the agent. The rest run on a click, but only after the shell confirm dialog unless the action is declared safe (R27-02).
        run: required ? () => { setUi({ open: true, suggestion: `Run the action ${a.id}` }); } : guard(() => runPaletteAction(a, d.confirm, new AbortController().signal)),
      });
    }
    return cmds;
  };
  // R107-01: a question only ever becomes a draft, by a direct call (no event carries it). An extension's draft says who suggested it (R106-04). Nothing here sends.
  const prefill = (prompt: string, from?: string) => {
    const ext = from ? d.boot.extensions.find((e) => e.id === from) : undefined;
    setUi({ open: true, suggestion: prompt.slice(0, 2000), suggestionFrom: from ? String(ext?.manifest?.name ?? from).slice(0, 80) : null });
  };
  d.registerAsk?.((from, prompt) => prefill(prompt, from));
  const fallback = (q: string): Command | undefined => (q.length > 2 ? { id: "agent:ask", label: `Ask the agent: ${q}`, group: "Agent", icon: "sparkles", run: () => prefill(q) } : undefined);

  const onKey = (e: KeyboardEvent) => {
    if ((e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "k") { e.preventDefault(); setUi({ palette: !ui.palette }); }
  };
  document.addEventListener("keydown", onKey, true);
  const subs: Disposable[] = [
    d.bus.on("core.agent.toggle", () => setUi({ open: !ui.open })),
    d.bus.on("core.agent.layout", (v) => {
      const p = (v ?? {}) as { width?: unknown; maximized?: unknown; reset?: unknown };
      if (p.reset === true) setUi({ width: AGENT_DEFAULT, maximized: false });
      if (typeof p.width === "number" && Number.isFinite(p.width)) setUi({ width: p.width, maximized: false });
      if (typeof p.maximized === "boolean") setUi(p.maximized ? { open: true, maximized: true } : { maximized: false });
    }),
    d.bus.on("core.palette.open", () => setUi({ palette: true })),
    d.bus.on("core.datasource.selected", (v) => { datasource = typeof v === "string" ? v.slice(0, 128) : (v as { id?: string } | null)?.id?.slice(0, 128); uiSubs.forEach((f) => f()); }),
  ];

  const mq = matchMedia("(min-width:701px)");
  mq.addEventListener("change", syncPad);
  const rerender = () => render(
    <Root><Dock lastSent={lastSent} onSend={onSend} entries={contextEntries()} sendPageData={sendPageData} onSendPageData={(v) => { sendPageData = v; uiSubs.forEach((f) => f()); }} suggestions={annotateStarters(suggestions(), sendPageData)} maxWidth={maxWidth} defaultWidth={AGENT_DEFAULT} minWidth={AGENT_MIN} controller={controller} registry={d.registry} actions={actions} ui={ui} setUi={setUi} commands={commands} recent={recents} onRan={(c: Command) => { remember(c); if (c.id.startsWith("nav:") && ui.open && matchMedia("(max-width:700px)").matches) setUi({ open: false }); }} fallback={fallback} /></Root>, mountEl);
  uiSubs.add(rerender);
  rerender();
  d.bus.emit("core.agent.state", { open: ui.open, maximized: ui.maximized, width: ui.width });

  return {
    controller,
    /** What the input box does with a line of text (tests drive it; the dock calls the same function). */
    submit: onSend,
    lastSent: () => lastSent,
    dispose() {
      setFocusFallback(null);
      document.removeEventListener("keydown", onKey, true);
      mq.removeEventListener("change", syncPad);
      subs.forEach((s) => s.dispose());
      d.registerAsk?.(undefined);
      render(null, mountEl); releaseUi(); host.remove(); document.body.style.paddingRight = "";
    },
  };
}
