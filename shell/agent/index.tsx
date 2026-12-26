// Agent experience for the shell: docked chat panel, command palette (Ctrl/Cmd+K), view context, frontend actions.
// Loaded lazily from app.ts (`/_shell/agent.js`) so it costs nothing until the shell has booted. It lives in its own
// shadow root appended to <body>, so it cannot be styled or scripted by extension DOM.
import { render } from "preact";
import { Root, adoptStyles, clampSize, field, loadLayout, saveLayout, type Command } from "@nebula/ui";
import type { Disposable } from "@nebula/sdk";
import type { HostRegistry, Bus } from "../../packages/sdk/src/host";
import { createActionHost } from "./actions";
import { componentNames } from "./blocks";
import { createAgentClient } from "./client";
import { buildContext } from "./context";
import { createController } from "./controller";
import { listSlash, runSlash } from "./slash";
import { Dock, type UiState } from "./panel";
import css from "./agent.css";

const AGENT_MIN = 320, AGENT_DEFAULT = 380;

export interface InstallDeps {
  /** The mounted route's (closed) shadow root; only the shell holds it. */
  routeRoot?(): ShadowRoot | null;
  base: string;
  headers(): Record<string, string>;
  boot: { extensions: { id: string; manifest?: { contributes?: { nav?: { id: string; title: string; route: string }[] } } }[] };
  registry: HostRegistry;
  bus: Bus;
  navigate(path: string): void;
  notify(m: { level: "info" | "success" | "warning" | "error"; title: string; body?: string }): void;
  currentPath(): string;
}

export function install(d: InstallDeps): Disposable & { controller: ReturnType<typeof createController> } {
  const host = document.createElement("div");
  host.id = "nb-agent";
  const shadow = host.attachShadow({ mode: "open" });
  const releaseUi = adoptStyles(shadow);
  const own = document.createElement("style");
  own.textContent = css;
  const mountEl = document.createElement("div");
  shadow.append(own, mountEl);
  document.body.append(host);

  // Docked width and maximized state persist per user (open does not: the sidebar starts closed).
  const saved = loadLayout("agent", { width: field.int(AGENT_MIN, 10000), maximized: field.bool });
  const maxWidth = () => Math.max(AGENT_MIN, Math.floor(innerWidth * 0.7));
  let ui: UiState = { open: false, palette: false, extPanel: null, suggestion: null, maximized: saved.maximized === true,
    width: clampSize(saved.width ?? AGENT_DEFAULT, AGENT_MIN, maxWidth()) };
  const uiSubs = new Set<() => void>();
  let datasource: string | undefined;
  // The docked sidebar pushes the page aside by its width; maximized, it covers the page (the navigation stays) and pushes nothing.
  const syncPad = () => { document.body.style.paddingRight = ui.open && !ui.maximized && matchMedia("(min-width:701px)").matches ? ui.width + "px" : ""; };
  const setUi = (u: Partial<UiState>, final = true) => {
    const was = `${ui.open}|${ui.maximized}|${ui.width}`;
    ui = { ...ui, ...u, width: clampSize(u.width ?? ui.width, AGENT_MIN, maxWidth()) }; syncPad(); uiSubs.forEach((f) => f());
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
  const controller = createController({
    client,
    getContext: () => buildContext({
      path: d.currentPath(), query: location.search.slice(1, 200), datasource,
      registry: d.registry, actions: actions.list(), components: componentNames(d.registry),
    }),
  });

  const slashHost = {
    registry: d.registry, reset: () => controller.reset(), toggleMaximize: () => setUi(ui.maximized ? { maximized: false } : { open: true, maximized: true }),
    ask: (p: string, origin: string) => { setUi({ open: true }); void controller.send(`[sent by extension ${origin}] ${p}`); },
    notify: (m: string) => d.notify({ level: "info", title: "Agent", body: m }),
  };
  const onSend = (t: string) => {
    if (t.trim().startsWith("/")) void runSlash(slashHost, t).then((handled) => { if (!handled) void controller.send(t); });
    else void controller.send(t);
  };
  // what the agent is told about the screen, shown as chips so the person sees it too
  const chips = () => [d.currentPath(), ...(datasource ? ["datasource " + datasource] : []), ...[...d.registry.providers.values()].map((p) => p.extensionId + ": " + p.id)];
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
  const commands = (): Command[] => {
    const cmds: Command[] = nav().map((n) => ({ id: "nav:" + n.route, label: "Go to " + n.title, hint: n.route, run: guard(() => d.navigate(n.route)) }));
    for (const c of d.registry.commands.values()) cmds.push({ id: "cmd:" + c.extensionId + ":" + c.id, label: c.title, hint: c.extensionId, run: guard(() => c.run()) });
    for (const [id, v] of d.registry.panels) if (v.slot === "sidebar") cmds.push({ id: "view:" + id, label: "Agent view: " + v.title, hint: v.extensionId, run: () => setUi({ open: true, extPanel: id }) });
    for (const c of listSlash(d.registry)) if (c.source !== "core") cmds.push({ id: "slash:" + c.name, label: "/" + c.name, hint: c.description, run: () => setUi({ open: true, suggestion: "/" + c.name + " " }) });
    cmds.push({ id: "agent:open", label: "Agent: open panel", run: () => setUi({ open: true }) });
    cmds.push({ id: "agent:max", label: ui.maximized ? "Agent: restore panel size" : "Agent: maximize panel", run: () => setUi(ui.maximized ? { maximized: false } : { open: true, maximized: true }) });
    cmds.push({ id: "agent:new", label: "Agent: new conversation", run: () => { controller.reset(); setUi({ open: true }); } });
    for (const a of actions.list()) {
      if (a.source === "core") continue; // built-ins need an input; the agent proposes those
      const required = Array.isArray(a.schema.required) && a.schema.required.length > 0;
      cmds.push({
        id: "action:" + a.id, label: "Action: " + a.title, hint: a.source,
        // Chosen by the user from the palette, so no extra confirmation. Actions that need input go through the agent.
        run: required ? () => { setUi({ open: true, suggestion: `Run the action ${a.id}` }); } : guard(() => a.run({}, new AbortController().signal)),
      });
    }
    return cmds;
  };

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
    d.bus.on("core.agent.ask", (v) => {
      const p = v as { prompt?: unknown; autoSend?: unknown };
      if (typeof p?.prompt !== "string") return;
      setUi({ open: true, suggestion: p.autoSend === true ? null : p.prompt.slice(0, 500) });
      if (p.autoSend === true) void controller.send(p.prompt.slice(0, 4000));
    }),
    d.bus.on("core.datasource.selected", (v) => { datasource = typeof v === "string" ? v.slice(0, 128) : (v as { id?: string } | null)?.id?.slice(0, 128); uiSubs.forEach((f) => f()); }),
  ];

  const mq = matchMedia("(min-width:701px)");
  mq.addEventListener("change", syncPad);
  const rerender = () => render(
    <Root><Dock onSend={onSend} chips={chips()} maxWidth={maxWidth} defaultWidth={AGENT_DEFAULT} minWidth={AGENT_MIN} controller={controller} registry={d.registry} actions={actions} ui={ui} setUi={setUi} commands={commands} /></Root>, mountEl);
  uiSubs.add(rerender);
  rerender();
  d.bus.emit("core.agent.state", { open: ui.open, maximized: ui.maximized, width: ui.width });

  return {
    controller,
    dispose() {
      document.removeEventListener("keydown", onKey, true);
      mq.removeEventListener("change", syncPad);
      subs.forEach((s) => s.dispose());
      render(null, mountEl); releaseUi(); host.remove(); document.body.style.paddingRight = "";
    },
  };
}
