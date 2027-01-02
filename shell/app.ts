// The Nebula shell: nav, router and Shadow DOM sandbox for extension routes.
import { native } from "./native"; // R38-01: capture the DOM APIs the shell's click-time checks use, before any extension can replace them
import { markOwnKit } from "./kitmode";
import { sealPreact as sealPreactInstance } from "./kit/seal";
import { exclusive } from "../packages/sdk/src/surface";
import { bestRoute, createHostContext, newBus, newRegistry, type HostContext } from "../packages/sdk/src/host";
import { newTimeService } from "../packages/sdk/src/time";
import type { WhenContext } from "../packages/sdk/src/when";
import { hasIcon, iconEl } from "../packages/ui/src/icons";
import { installViews } from "./views/install";
import { alertLine, alertState, type AlertState } from "./firing";
import { createLayout } from "./layout";
import { snapshotTokens } from "./tokens";
import { bindThemeSource } from "../packages/ui/src/themesource";
import { createThemeManager } from "./theme/manager";
import { createDiagnostics } from "./diagnostics";
import { initCommands } from "./automation/instance";
import type { Trigger } from "./ext/activation";
import { failedBlock, loadingBlock } from "./deferred-view";
import { autoClashes, autoId, slug } from "./ext/autoid";
import { watchErrors, recentErrors, setErrorHook } from "./pagelog";
import type { installAutomation as InstallAutomation } from "./automation/install";
import { addFrameRoute, frameCommands, frameNav, framedAutomationId, framedCommandKey, framedConsentKey, firstRunText, ownerText, clip } from "./ext/frameroute";
import type { Disposable, ExtensionModule, MountProps, ThemeApi } from "@nebula/sdk";
import { chromeTitle, ownerRouteOf, sortNav, usableNav } from "./nav-safe";

interface BootExt {
  id: string; firstParty?: boolean; reserved?: boolean; vizOnly?: boolean; pageFrame?: boolean; version: string; name?: string; grantedPermissions: string[];
  manifest?: { activationEvents?: unknown; engines?: { ui?: string }; provides?: { points?: { id: string }[] }; web?: { styles?: string[]; entry?: string; bundledEntry?: string }; contributes?: { visualizations?: { id: string }[]; points?: Record<string, unknown[]>; nav?: { id: string; title: string; route: string; order?: number; navMode?: "rail"; pageDensity?: "dense" }[]; topbar?: { id: string; title: string; command: string; icon?: string; shortcut?: string; order?: number }[]; agent?: import("../packages/sdk/src/host").AgentContributes } };
}
interface Boot {
  user: { id: string; roles: string[]; scopes?: string[] }; tenant: { id: string };
  importMap: { imports: Record<string, string> }; extensions: BootExt[];
  /** Look and automation policy of this tenant (config keys ui.theme and ui.automation.enabled). Absent on older servers. */
  ui?: { theme?: string; automation?: { enabled?: boolean; autoConfirm?: boolean }; devtools?: { enabled?: boolean }; journey?: { mode?: "off" | "local" | "server" } };
}
const G = (window as unknown as { __NEBULA__: { base: string; boot: Boot; headers(): Record<string, string>; kit?: { version: string } } }).__NEBULA__;
const base = G.base, boot = G.boot, kitVersion = G.kit?.version ?? "";
// Extensions share the window: do not leave the boot payload and the auth header factory lying on it.
delete (window as unknown as { __NEBULA__?: unknown }).__NEBULA__;
// Captured before any extension runs; boot.js has made attachShadow non-writable, so extensions cannot replace it.
const attachShadow = Element.prototype.attachShadow;
const root = document.getElementById("nb-root")!;

// ---- look and feel: a swappable theme file (shell/theme), applied before anything is drawn ----
const themes = createThemeManager({ base, configured: boot.ui?.theme, tenant: boot.tenant.id });
await themes.ready;
// R36-03: the token values the shell's own dialogs use are read now, before any extension runs, and again after the shell itself changes theme or density.
snapshotTokens();
{ const set = themes.set.bind(themes); themes.set = async (n) => { const r = await set(n); snapshotTokens(); return r; }; }
bindThemeSource((C) => themes.sheetForShellRoot(C)); // shell-owned roots get their own theme clones (R32-01); extensions get theirs through a hook
// Diagnostics (docs/DEVTOOLS.md): only for administrators, only with config ui.devtools.enabled.
// Journey telemetry (X33.2, docs/TRACE.md): the module below is a lazy chunk that is only loaded when the operator turned it on (boot.ui.journey.mode).
// The few hooks here do nothing while `journey` is unset.
let journey: import("./journey/index").ShellJourney | undefined;
let lastAutomation = -1e9;
const diag = createDiagnostics({ base, parent: () => journey?.parent() ?? null, enabled: () => boot.ui?.devtools?.enabled === true && (boot.user.scopes ?? []).includes("admin") });
const automationOn = () => boot.ui?.automation?.enabled === true;
const commands = initCommands({ scopes: boot.user.scopes,
  onRun: (e) => { if (e.source === "automation") lastAutomation = Date.now(); journey?.command(e); }, automation: automationOn, ratePerMinute: 300, autoConfirm: () => boot.ui?.automation?.autoConfirm === true,
  // destructive scripted commands wait for a person (a lazy chunk, so first paint does not pay for it)
  confirm: (r) => confirmReq(r), onAutomation: () => { if (automationOn()) auto?.flash(); } });
let auto: ReturnType<typeof InstallAutomation> | undefined;
// R37-01: an extension's own popover or modal dialog (in a root the shell holds) sits in the top layer above a shell dialog; an Allow click is not taken while one is open.
const overlayAbove = () => native.queryAll("[data-extension]:not([data-nebula-dialog])").some((h) => { const r = closedRoots.get(h); return !!r && !!native.rootProbe(r, ":popover-open, dialog:modal"); });
const confirmReq = (r: import("./automation/commands").ConfirmRequest) => import("./automation/confirm").then((m) => (confirmDialog ??= m.createConfirm({ base, attachShadow, above: overlayAbove }))(r)).then((ok) => { journey?.dialog("confirm:" + r.id, ok ? "confirmed" : "cancelled"); return ok; });
let confirmDialog: ((r: import("./automation/commands").ConfirmRequest) => Promise<boolean>) | undefined;
// Closed shadow roots the shell created (route hosts, dialogs). Only the shell holds them: page capture and focus return use them, extensions never get one.
const closedRoots = new WeakMap<Element, ShadowRoot>();
watchErrors();
const act = (id: string, input?: unknown) => { commands.ui(id, input).catch((e) => notify({ level: "error", title: "Could not do that", body: String(e?.message ?? e) })); };

// ---- color mode: "system" (follow the OS), "light" or "dark"; the choice persists in localStorage ----
type Pref = "system" | "light" | "dark";
const mq = matchMedia("(prefers-color-scheme: dark)");
const themeSubs = new Set<(m: "light" | "dark") => void>();
const readPref = (): Pref => { try { const v = localStorage.getItem("nebula.theme"); return v === "light" || v === "dark" ? v : "system"; } catch { return "system"; } };
let pref = readPref();
const mode = (): "light" | "dark" => (pref === "system" ? (mq.matches ? "dark" : "light") : pref);
const applyTheme = () => {
  const h = document.documentElement; h.classList.add("nb-theme-switch"); // light DOM: no cross-fade of every surface
  h.dataset.theme = mode(); snapshotTokens(); themeSubs.forEach((f) => f(mode()));
  requestAnimationFrame(() => requestAnimationFrame(() => h.classList.remove("nb-theme-switch")));
  // Controls inside shadow roots still ease their colours over --nb-dur-1: the promise settles after that, so a script (or a contrast check) that awaits the command sees final colours.
  return new Promise<void>((r) => setTimeout(r, matchMedia("(prefers-reduced-motion: reduce)").matches ? 0 : 160));
};
const setPref = (p: Pref) => { pref = p; try { if (p === "system") localStorage.removeItem("nebula.theme"); else localStorage.setItem("nebula.theme", p); } catch { /* storage blocked */ } return applyTheme(); };
mq.addEventListener("change", () => { if (pref === "system") applyTheme(); });
applyTheme();
// ---- density: "default", "compact" (data-dense views) or "comfortable"; custom properties inherit into every shadow root ----
type Density = "default" | "compact" | "comfortable";
const readDensity = (): Density => { try { const v = localStorage.getItem("nebula.density"); return v === "compact" || v === "comfortable" ? v : "default"; } catch { return "default"; } };
let density: Density = readDensity();
const densitySubs = new Set<() => void>();
const setDensity = (d: Density) => {
  density = d;
  if (d === "default") delete document.documentElement.dataset.density; else document.documentElement.dataset.density = d;
  snapshotTokens();
  try { if (d === "default") localStorage.removeItem("nebula.density"); else localStorage.setItem("nebula.density", d); } catch { /* storage blocked */ }
  densitySubs.forEach((f) => f());
};
const theme: ThemeApi = {
  get mode() { return mode(); },
  subscribe(fn) { themeSubs.add(fn); return { dispose: () => void themeSubs.delete(fn) }; },
};

// ---- shell DOM ----
const el = <K extends keyof HTMLElementTagNameMap>(tag: K, cls?: string, text?: string) => {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined) e.textContent = text;
  return e;
};
const isMac = /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent);
const iconButton = (icon: string, label: string, cls = "nb-iconbtn", testid?: string) => {
  const b = el("button", cls);
  b.type = "button";
  b.setAttribute("aria-label", label);
  if (testid) b.dataset.testid = testid;
  b.append(iconEl(icon, 18));
  return b;
};
root.textContent = "";
const app = el("div", "nb-app");
const skip = el("a", "nb-skip", "Skip to content");
skip.href = "#nb-main";
skip.addEventListener("click", (ev) => { ev.preventDefault(); main.focus(); });
const nav = el("nav", "nb-sidebar nb-nav");
nav.id = "nb-nav";
nav.setAttribute("aria-label", "Main");
nav.dataset.testid = "main-nav";
const brand = el("div", "nb-brand"); // not a heading: the page has one H1 (P10-08)
const mark = el("span", "nb-brand-mark");
mark.append(iconEl("sparkles", 15));
brand.append(mark, document.createTextNode("Nebula"));
const tenantBox = el("div", "nb-tenant");
tenantBox.title = "Workspace";
tenantBox.append(el("span", undefined, "Workspace"), el("strong", undefined, boot.tenant.id));
const navList = el("div");
nav.append(brand, tenantBox, navList);
// X25.22: on the icon rail the label is a tooltip that shows at once on hover and keyboard focus (a native title waits about a second and never
// shows on focus); it is drawn fixed, outside the rail's own clipping. The accessible name stays the item's aria-label.
const railTip = el("div", "nb-rail-tip");
railTip.setAttribute("role", "presentation");
railTip.dataset.testid = "rail-tip";
railTip.dataset.nebulaCaptureIgnore = "";
railTip.hidden = true;
nav.append(railTip);
const showRailTip = (ev: Event) => {
  const item = (ev.target as HTMLElement | null)?.closest?.<HTMLElement>(".nb-nav-item");
  const label = item?.getAttribute("aria-label");
  if (!item || !label || !app.matches('[data-nav="rail"]')) { railTip.hidden = true; return; }
  const r = item.getBoundingClientRect();
  railTip.textContent = label;
  railTip.style.left = `${Math.round(r.right + 8)}px`;
  railTip.style.top = `${Math.round(r.top + r.height / 2)}px`;
  railTip.hidden = false;
};
const hideRailTip = () => { railTip.hidden = true; };
nav.addEventListener("pointerover", showRailTip);
nav.addEventListener("focusin", showRailTip);
nav.addEventListener("pointerleave", hideRailTip);
nav.addEventListener("focusout", hideRailTip);
nav.addEventListener("click", hideRailTip);
document.addEventListener("keydown", (ev) => { if (ev.key === "Escape") hideRailTip(); });
const scrim = el("div", "nb-scrim");
const main = el("main", "nb-main");
main.id = "nb-main";
main.tabIndex = -1;
main.dataset.testid = "main";
main.style.outline = "none";

// top bar: nav toggle (narrow screens), breadcrumb, command palette hint, agent toggle, theme menu
const topbar = el("header", "nb-topbar");
const navToggle = iconButton("menu", "Open navigation", "nb-iconbtn nb-navtoggle", "nav-toggle");
navToggle.dataset.nebulaCommand = "nav.drawer";
navToggle.setAttribute("aria-controls", "nb-nav");
navToggle.setAttribute("aria-expanded", "false");
const crumbs = el("nav", "nb-crumbs");
crumbs.setAttribute("aria-label", "Breadcrumb");
const grow = el("div", "nb-topbar-grow");
const palette = el("button", "nb-search-hint");
palette.type = "button";
palette.dataset.testid = "palette-open";
palette.dataset.nebulaCommand = "palette.open";
palette.hidden = true; // shown once the agent chunk (which owns the palette) has loaded
const hintText = el("span", "nb-grow", "Search or run a command");
const kbd = el("kbd", "nb-kbd", isMac ? "⌘K" : "Ctrl K");
palette.append(iconEl("search", 15), hintText, kbd);
const agentBtn = iconButton("sparkles", "Open agent panel", "nb-iconbtn", "agent-toggle");
agentBtn.dataset.nebulaCommand = "agent.open";
agentBtn.hidden = true;
agentBtn.setAttribute("aria-pressed", "false");
const bellBtn = iconButton("inbox", "Notices", "nb-iconbtn nb-bell", "notices-bell"); // administrators only: switched on by the views (shell/views/bell.ts)
bellBtn.hidden = true;
const themeWrap = el("div", "nb-menu-wrap");
const themeBtn = iconButton("sun", "Theme", "nb-iconbtn", "theme-menu");
themeBtn.setAttribute("aria-haspopup", "menu");
themeBtn.setAttribute("aria-expanded", "false");
themeWrap.append(themeBtn);
// visible while scripted control is in use (window.nebula.commands), so a person always sees that something else is driving the page
const automationBadge = el("div", "nb-badge nb-badge-warning nb-automation");
automationBadge.hidden = true;
automationBadge.dataset.testid = "automation-indicator";
automationBadge.setAttribute("role", "status");
automationBadge.textContent = "Automation active";
// shown only while journey telemetry sends steps to the server (X33.2d): a person can see that it is on and pause it
const journeyBadge = el("button", "nb-badge nb-badge-warning nb-journey") as HTMLButtonElement;
journeyBadge.type = "button";
journeyBadge.dataset.testid = "journey-indicator";
journeyBadge.setAttribute("aria-label", "Activity recording");
journeyBadge.hidden = true;
// desktop: collapse the navigation to an icon rail and back (Ctrl/Cmd+B); the narrow-screen drawer button above stays separate
const navCollapse = iconButton("panel-left", "Collapse navigation", "nb-iconbtn nb-navcollapse", "nav-collapse");
navCollapse.dataset.nebulaCommand = "layout.nav.toggle";
navCollapse.setAttribute("aria-controls", "nb-nav");
navCollapse.setAttribute("aria-expanded", "true");
// Extension buttons (manifest contributes.topbar): the shell reads data and never names an extension. A button exists only while its
// extension is active and has registered the command; the click runs the command itself, so it counts as the user gesture.
const topbarSlot = el("div", "nb-topbar-ext");
topbarSlot.style.display = "contents";
topbar.append(navToggle, navCollapse, crumbs, grow, journeyBadge, automationBadge, palette, topbarSlot, bellBtn, agentBtn, themeWrap);

const appMain = el("div", "nb-app-main");
appMain.append(topbar, main);
const toasts = el("div", "nb-toasts");
toasts.setAttribute("role", "region");
toasts.setAttribute("aria-label", "Notifications");
app.append(nav, scrim, appMain);
root.append(skip, app, toasts);

document.documentElement.dataset.nebulaScope = boot.tenant.id + ":" + boot.user.id; // scopes the persisted layout to this user
const layout = createLayout({ app, onChange: (m) => {
  navCollapse.setAttribute("aria-expanded", String(m === "expanded"));
  navCollapse.setAttribute("aria-label", m === "expanded" ? "Collapse navigation" : "Expand navigation");
  auto?.refresh();
} });
navCollapse.addEventListener("click", () => act("layout.nav.toggle"));
addEventListener("keydown", (ev) => { if ((ev.ctrlKey || ev.metaKey) && !ev.shiftKey && !ev.altKey && ev.key.toLowerCase() === "b") { ev.preventDefault(); act("layout.nav.toggle"); } });
const setNavOpen = (open: boolean) => {
  if (open) app.setAttribute("data-nav-open", "true"); else app.removeAttribute("data-nav-open");
  navToggle.setAttribute("aria-expanded", String(open));
};
navToggle.addEventListener("click", () => act("nav.drawer"));
scrim.addEventListener("click", () => setNavOpen(false));
addEventListener("keydown", (ev) => { if (ev.key === "Escape" && app.hasAttribute("data-nav-open")) { setNavOpen(false); navToggle.focus(); } });

// theme menu
const THEMES: { id: Pref; label: string; icon: string }[] = [{ id: "system", label: "System", icon: "monitor" }, { id: "light", label: "Light", icon: "sun" }, { id: "dark", label: "Dark", icon: "moon" }];
let themeMenu: HTMLElement | null = null;
const syncThemeBtn = () => {
  themeBtn.setAttribute("aria-label", `Theme: ${THEMES.find((t) => t.id === pref)!.label}`);
  themeBtn.replaceChildren(iconEl(mode() === "dark" ? "moon" : "sun", 18));
};
const closeThemeMenu = (focus = false) => {
  themeMenu?.remove(); themeMenu = null;
  themeBtn.setAttribute("aria-expanded", "false");
  if (focus) themeBtn.focus();
};
themeBtn.addEventListener("click", () => {
  if (themeMenu) { closeThemeMenu(); return; }
  const m = el("div", "nb-menu");
  m.setAttribute("role", "menu");
  m.setAttribute("aria-label", "Theme");
  for (const t of THEMES) {
    const it = el("button", "nb-menu-item");
    it.type = "button";
    it.setAttribute("role", "menuitemradio");
    it.dataset.testid = "theme-mode-" + t.id;
    it.dataset.nebulaCommand = "theme.mode";
    it.setAttribute("aria-checked", String(pref === t.id));
    it.append(iconEl(t.icon, 15), el("span", undefined, t.label));
    it.addEventListener("click", () => { act("theme.mode", { mode: t.id }); closeThemeMenu(true); });
    m.append(it);
  }
  m.append(el("div", "nb-menu-sep"), el("div", "nb-menu-label", "Density"));
  for (const d of ["default", "compact", "comfortable"] as Density[]) {
    const it = el("button", "nb-menu-item");
    it.type = "button";
    it.setAttribute("role", "menuitemradio");
    it.dataset.testid = "density-" + d;
    it.dataset.nebulaCommand = "density.set";
    it.setAttribute("aria-checked", String(density === d));
    it.append(iconEl(d === "compact" ? "menu" : d === "comfortable" ? "panel" : "layers", 15), el("span", undefined, d[0].toUpperCase() + d.slice(1)));
    it.addEventListener("click", () => { act("density.set", { density: d }); closeThemeMenu(true); });
    m.append(it);
  }
  m.addEventListener("keydown", (ev) => {
    const items = [...m.querySelectorAll<HTMLElement>("button")];
    const i = items.indexOf(document.activeElement as HTMLElement);
    if (ev.key === "Escape") { ev.preventDefault(); closeThemeMenu(true); }
    else if (ev.key === "ArrowDown") { ev.preventDefault(); items[(i + 1) % items.length].focus(); }
    else if (ev.key === "ArrowUp") { ev.preventDefault(); items[(i - 1 + items.length) % items.length].focus(); }
  });
  themeWrap.append(m);
  themeMenu = m;
  themeBtn.setAttribute("aria-expanded", "true");
  (m.querySelector<HTMLElement>('[aria-checked="true"]') ?? (m.firstElementChild as HTMLElement)).focus();
});
document.addEventListener("pointerdown", (ev) => { if (themeMenu && !themeWrap.contains(ev.target as Node)) closeThemeMenu(); });
themeSubs.add(syncThemeBtn);
syncThemeBtn();

// X25.53 (P6-08): a notice never sits over a dialog (the modal's footer is where the person acts): while one is open the notice waits and comes up when it closes.
const dialogOpen = (): boolean => {
  try { if (native.probe("dialog:modal, [data-nebula-dialog], [data-nebula-confirm]")) return true; } catch { /* no :modal support: look in the roots */ }
  return native.queryAll("[data-extension]").some((h) => { const r = closedRoots.get(h); return !!r && !!native.rootProbe(r, "[role=dialog], dialog:modal"); });
};
const waiting: { level: string; title: string; body?: string }[] = [];
let waitTimer: ReturnType<typeof setInterval> | undefined;
const notify = (m: { level: string; title: string; body?: string }) => {
  if (!waiting.length && !dialogOpen()) return showToast(m);
  if (waiting.length < 5) waiting.push(m);
  waitTimer ??= setInterval(() => { if (dialogOpen()) return; clearInterval(waitTimer); waitTimer = undefined; for (const w of waiting.splice(0)) showToast(w); }, 400);
};
/** `hold`: the toast stays until the caller removes it (X25.p32-2: "Running..." stays up for as long as the command runs, so there is no gap before the answer). Returns the toast. */
const showToast = (m: { level: string; title: string; body?: string; hold?: boolean }) => {
  const t = el("div", "nb-toast");
  t.dataset.level = m.level;
  t.setAttribute("role", m.level === "error" ? "alert" : "status");
  const body = el("div", "nb-toast-body");
  body.append(el("div", "nb-toast-title", m.title));
  if (m.body) body.append(el("div", "nb-hint", m.body));
  const close = iconButton("x", "Dismiss");
  close.style.cssText = "width:24px;height:24px";
  close.firstElementChild!.setAttribute("width", "14");
  close.addEventListener("click", () => t.remove());
  // short by default (errors stay longer), paused while the pointer or focus is on it, never longer than the person needs
  const ms = m.level === "error" ? 6000 : 3000;
  let timer = m.hold ? undefined : setTimeout(() => t.remove(), ms);
  // a pointer resting where the toast appears (or focus left in it) must not keep it up for ever (R8): holding is capped
  if (!m.hold) setTimeout(() => t.remove(), ms * 3);
  const hold = () => clearTimeout(timer);
  const resume = () => { if (m.hold) return; clearTimeout(timer); timer = setTimeout(() => t.remove(), 1500); };
  t.addEventListener("pointerenter", hold); t.addEventListener("pointerleave", resume);
  t.addEventListener("focusin", hold); t.addEventListener("focusout", resume);
  t.append(iconEl(m.level === "error" ? "alert-circle" : m.level === "success" ? "check-circle" : m.level === "warning" ? "alert-triangle" : "info", 18), body, close);
  toasts.append(t);
  return t;
};

// ---- registry, routing ----
const SHELL_EXT = "nebula.shell";
const bus = newBus();
let extCommandsReady = false; // the ext.* commands are synced once the registry of commands exists (below)
const registry = newRegistry(() => { renderNav(); renderTopbarExt(); route(); if (extCommandsReady) syncExtCommands(); });
// Help topics (X30): data from the manifests of enabled extensions (contributes.help); a viewer extension draws them. The shell names no page.
// The registry is its own chunk, fetched only when an enabled extension contributes help topics or may show them (permission help:viewer).
async function loadHelp() {
  if (!boot.extensions.some((e) => e.grantedPermissions.includes("help:viewer"))) return; // the viewer extension is what makes help available; topics alone have nothing to show them
  const m = await import("../packages/sdk/src/help");
  registry.help = new m.HelpRegistry(m.helpTopicsFromManifests(boot.extensions, base));
  registry.help.currentPath = () => currentPath();
}
// ctx.time: the shared range (X24.0), remembered per tenant and user. There is no shell control for it; pages that have a time range use it.
const timeKey = () => "nebula.time:" + (document.documentElement.dataset.nebulaScope || "anon");
registry.time = newTimeService({
  load: () => { try { return JSON.parse(localStorage.getItem(timeKey()) ?? "null"); } catch { return null; } },
  save: (r) => { try { localStorage.setItem(timeKey(), JSON.stringify(r)); } catch { /* storage blocked */ } },
});
let pageTitle = "Home";
const currentPath = () => {
  const p = location.pathname.startsWith(base) ? location.pathname.slice(base.length) : location.pathname;
  return p === "" ? "/" : p;
};
/** An own path: starts with one slash, no `//host`, no dot segment (also %2e), no backslash: the browser would collapse them past the base. */
const isOwnPath = (path: string) => typeof path === "string" && path.startsWith("/") && !path.startsWith("//") && !/(^|\/)(\.|%2e){1,2}([/?#]|$)|\\/i.test(path);
const navigate = (path: string, opts?: { replace?: boolean }): Promise<void> => {
  if (!isOwnPath(path)) throw new Error("navigate: path must be an own path"); // no `//host`, no dot segment (also %2e), no backslash: the browser would collapse them past the base
  (opts?.replace ? history.replaceState : history.pushState).call(history, null, "", base + path);
  return route(); // resolves once the page is mounted, so automation (nav.go) sees the new page when it returns
};
addEventListener("popstate", () => route());
// X25.p52-1: a view that only rewrites its own address (replaceState, tab and filter) tells the shell, so the next route() call does not read the new query as another page and mount it again
addEventListener("nebula:address", () => { if (mounted) { const [a, b] = mounted.key.split("|"); mounted.key = a + "|" + b + "|" + location.pathname + location.search; } });

interface NavEntry { id: string; title: string; route: string; order?: number; navMode?: "rail"; pageDensity?: "dense"; adminOnly?: boolean; when?: unknown; ext: string; icon?: string; section?: string }
const manifestNav: NavEntry[] = [];
/** R171-05: a page that runs in a frame is named as third-party on every surface that names a page (sidebar chip, palette and agent lists, the crumb, recent pages, the tab title). */
const framedExt = new Set(boot.extensions.filter((e) => e.pageFrame === true).map((e) => e.id));
const shownTitle = (n: { title: string; ext?: string }) => { const t = chromeTitle(n.title); return n.ext && framedExt.has(n.ext) ? t + " (third-party)" : t; }; // R200-02: control and bidi characters never reach the bar
const samples = new Set(boot.extensions.filter((e) => (e.manifest as { categories?: string[] } | undefined)?.categories?.includes("sample")).map((e) => e.id));
for (const e of boot.extensions) for (const n of e.pageFrame === true ? frameNav(e.id, e.manifest?.contributes?.nav) : e.manifest?.contributes?.nav ?? []) manifestNav.push({ ...n, ext: e.id } as NavEntry); // R167-01/02: a framed page's nav is its own routes only

/**
 * G6.2: whether a `when` condition (manifest nav, topbar and commands; grammar docs/INTERFACES.md section 2f) holds now. The context is what the shell knows: the
 * route, the selected datasource's type when its page said it, the person's roles. A condition that does not parse, is not text, or throws is false: the entry is
 * hidden, never shown. This only hides; every call is still checked by the server, so no authorization depends on it.
 */
let selectedDsType: string | undefined;
const whenContext = (): WhenContext => ({ route: currentPath(), "user.roles": [...(boot.user.roles ?? [])], ...(selectedDsType ? { "datasource.type": selectedDsType } : {}) });
const WHEN_LOAD_MS = 20000; // R175-05: a slow network gets the time before the page answers Not found
let whenMod: typeof import("./when-holds") | null = null; // the evaluator is a lazy chunk, loaded only when a manifest declares a `when`; until it is there every condition is false (hidden)
const whenHolds = (src: unknown): boolean => (src === undefined ? true : whenMod?.holds(src, whenContext()) ?? false);
const manifestCmdWhen = new Map<string, unknown>(); // "<extension>/<command id>" -> the `when` the manifest declared
for (const e of boot.extensions) for (const c of ((e.manifest?.contributes as { commands?: unknown[] } | undefined)?.commands ?? []) as { id?: string; when?: unknown }[]) if (c && typeof c.id === "string" && "when" in c) manifestCmdWhen.set(e.id + "/" + c.id, c.when);
const manifestTopbar = boot.extensions.flatMap((e) => (e.manifest?.contributes?.topbar ?? []).map((t) => ({ ...t, ext: e.id })));
if (manifestNav.some((n) => "when" in n) || manifestTopbar.some((t) => "when" in t) || manifestCmdWhen.size) {
  // R174-02: the evaluator is a lazy chunk. If it does not arrive in 8 s, or fails, every condition stays false (fail closed): a page whose entries all carry a `when`
  // answers Not found instead of waiting for ever. A chunk that arrives later replaces the fallback and the page is decided again.
  const dead = { holds: () => false } as unknown as typeof import("./when-holds");
  const giveUp = (why: unknown) => { if (whenMod) return; console.warn("[nebula] the condition evaluator did not load; pages and commands with a `when` stay hidden", why); whenMod = dead; renderNav(); renderTopbarExt(); route(); };
  const timer = setTimeout(() => giveUp("timeout"), WHEN_LOAD_MS);
  import("./when-holds").then((m) => { clearTimeout(timer); whenMod = m; renderNav(); renderTopbarExt(); route(); }, (e) => { clearTimeout(timer); giveUp(e); });
}
function renderTopbarExt() {
  const items = manifestTopbar.filter((t) => { const c = registry.commands.get(t.command); return c && c.extensionId === t.ext && whenHolds((t as { when?: unknown }).when); })
    .sort((a, b) => (a.order ?? 100) - (b.order ?? 100));
  const key = items.map((t) => t.ext + ":" + t.id).join("|");
  if (topbarSlot.dataset.key === key) return;
  topbarSlot.dataset.key = key;
  topbarSlot.replaceChildren(...items.flatMap((t) => { try {
    const b = iconButton(hasIcon(t.icon) ? t.icon : "message", t.shortcut ? `${t.title} (${t.shortcut})` : t.title, "nb-iconbtn", "topbar-" + t.id);
    b.setAttribute("aria-label", t.title); b.title = t.shortcut ? `${t.title} (${t.shortcut})` : t.title;
    b.addEventListener("click", () => { const c = registry.commands.get(t.command); if (c) Promise.resolve(c.run()).catch((e) => notify({ level: "error", title: "Could not do that", body: String(e?.message ?? e) })); });
    return [b];
  } catch (e) { console.error("[nebula] top bar entry failed", t.id, e); return []; } })); // R195-01: one button that cannot be drawn is left out, the others stay
}

/** X36.4: a manifest nav entry with adminOnly is listed for administrators only (data from the manifest, the shell names no extension). The page's own routes still check on the server. */
const isAdminUser = () => (boot.user.scopes ?? []).includes("admin") || (boot.user.roles ?? []).includes("admin");
const allNav = (): NavEntry[] => {
  const list = [...manifestNav.filter((n) => (!n.adminOnly || isAdminUser()) && whenHolds(n.when)).map((n) => ({ ...n })), ...[...registry.nav.values()].map((n) => ({ id: n.id, title: n.title, route: n.route, order: n.order, ext: n.extensionId, icon: n.icon, section: n.section }))];
  return sortNav(usableNav(list)); // R196-02, R198-02: usableNav de-duplicates by (extension, id) before it counts; each entry is checked on its own before the sort, so one bad entry cannot make every later route() throw
};
// Navigation has two groups: Apps and Workspace (data sources, sample data, extensions, settings: everything an admin sets up). What was
// "Admin", "Administration" and "Settings" before is one group. Account (My extensions) lives in the user menu at the foot of the sidebar.
const WORKSPACE = new Set(["admin", "administration", "settings", "workspace"]);
// Developer samples (extensions whose manifest says categories: ["sample"]) are not product: they get their own quiet group at the foot of the list, never under Apps.
const isSample = (extId: string) => samples.has(extId);
const sectionOf = (n: NavEntry) => (isSample(n.ext) ? "Samples" : n.section && WORKSPACE.has(n.section.toLowerCase()) ? "Workspace" : n.section ?? (n.ext === SHELL_EXT ? (n.route.startsWith("/me") ? "Account" : "Workspace") : "Apps"));
const SECTION_ORDER = ["Apps", "Workspace", "Samples"];
const iconOf = (n: NavEntry) => (isSample(n.ext) ? "bolt" : hasIcon(n.icon) ? n.icon : n.route.startsWith("/admin") ? "puzzle" : n.route.startsWith("/me") ? "user" : "layers");
const isHere = (route: string, path: string) => path === route || (route !== "/" && path.startsWith(route + "/"));
/** The one nav route that owns the current path: the longest matching prefix, so /settings/datasources lights Data sources and not Settings too. */
const ownerRoute = (path: string): string | undefined => ownerRouteOf(allNav().map((n) => n.route), path, isHere);
const navLink = (title: string, route: string, icon: string, ext?: string, owner = ownerRoute(currentPath())) => {
  const a = el("a", "nb-nav-item");
  a.append(iconEl(icon, 17), el("span", undefined, title));
  a.title = title; // a hover/long-press name where the rail hides the label (the custom rail tip covers keyboard focus)
  a.setAttribute("aria-label", title); // the name survives the icon-only rail; the rail tooltip (railTip) shows it
  if (isOwnPath(route)) a.href = base + route; // R167-02: an entry whose route is not an own path never becomes a link
  a.dataset.testid = "nav-" + (route === "/" ? "home" : route.slice(1).replace(/[^a-z0-9]+/gi, "-"));
  a.dataset.nebulaCommand = "nav.go";
  if (ext) a.dataset.ext = ext;
  if (ext && framedExt.has(ext)) { const t = el("span", "nb-nav-tp", "third-party"); t.title = "A third-party page: it runs in a sandboxed frame and is not part of Nebula."; a.append(" ", t); a.setAttribute("aria-label", title + ", third-party page"); } // X25.p28-3
  if (route === "/alerting" && alertNow) { // X25.p13-2, X25.p14-1: the number of alerts firing, or "!" when nothing is being checked, on the entry that leads to them
    const l = alertLine(alertNow), t = alertNow.firing > 0 ? String(alertNow.firing) : l.tone === "ok" || !alertNow.groups ? "" : "!"; // X25.p17-8: no "!" before any group exists (a badge is for something that went wrong)
    if (t) { const b = el("span", "nb-nav-badge", t); b.dataset.testid = "nav-alerting-firing"; b.title = l.text; if (t === "!") b.dataset.tone = "warning"; a.append(" ", b); a.setAttribute("aria-label", `${title} ${t}, ${l.text}`); } // the name holds the visible text "Alerting 1" (WCAG 2.5.3)
  }
  if (route === owner) a.setAttribute("aria-current", "page");
  a.addEventListener("click", (ev) => {
    if (ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.button !== 0) return;
    ev.preventDefault();
    setNavOpen(false);
    act("nav.go", { path: route });
  });
  return a;
};

let alertNow: AlertState | null = null;
function watchFiring() { // asks as the signed-in person; no answer (no right to read alerts, no alerting) shows nothing
  if (!allNav().some((n) => n.route === "/alerting")) return;
  const ask = () => { if (document.hidden) return; void alertState((u) => fetch(base + u, { headers: G.headers(), credentials: "same-origin" }).then((r) => (r.ok ? r.json() : Promise.reject(new Error(String(r.status)))))).then((n) => { if (JSON.stringify(n) !== JSON.stringify(alertNow)) { alertNow = n; renderNav(); } }); };
  ask(); setInterval(ask, 60_000);
}

function renderNav() {
  navList.textContent = "";
  const items = allNav();
  const owner = ownerRoute(currentPath());
  const home = el("div", "nb-nav-list");
  home.append(navLink("Home", "/", "home", undefined, owner));
  navList.append(home);
  const sections = new Map<string, NavEntry[]>();
  for (const n of items) { const k = sectionOf(n); (sections.get(k) ?? sections.set(k, []).get(k)!).push(n); }
  const ordered = [...sections].filter(([k]) => k !== "Account").sort((a, b) => (SECTION_ORDER.indexOf(a[0]) + 1 || 99) - (SECTION_ORDER.indexOf(b[0]) + 1 || 99));
  for (const [label, list] of ordered) {
    const g = el("div");
    if (label === "Samples") g.dataset.group = "samples";
    const h = el("div", "nb-nav-label", label);
    h.setAttribute("aria-hidden", "true");
    const l = el("div", "nb-nav-list");
    for (const n of list) { try { l.append(navLink(n.title, n.route, iconOf(n), n.ext, owner)); } catch (e) { console.error("[nebula] nav entry failed", n.id, e); } } // R195-01: one entry that cannot be drawn never takes the whole list down
    g.append(h, l);
    navList.append(g);
  }
  nav.querySelectorAll<HTMLElement>("[data-account]").forEach((a) => { if (a.dataset.account === owner || (!owner && isHere(a.dataset.account!, currentPath()))) a.setAttribute("aria-current", "page"); else a.removeAttribute("aria-current"); });
  renderCrumbs(items);
}

/** X25.p50-2: a page that is routable but has no nav entry (Developer tools off) names itself in the bar; not in the nav or the palette. A route hidden by `when` stays Not found. */
function routeTitle(path: string): string | undefined {
  const hit = bestRoute(registry.routes.values(), path);
  if (!hit || whenGate(path) === "hide") return undefined;
  const d = hit.def as { title?: unknown; extensionId?: unknown }; // R200-01/02: coerced here, so a bad stored value cannot throw in the bar; a framed extension's title carries the marker like its nav entries (a realm extension's does not, as its nav entries do not)
  const t = chromeTitle(d.title);
  return t && typeof d.extensionId === "string" ? shownTitle({ title: t, ext: d.extensionId }) : t || undefined;
}
function renderCrumbs(items = allNav()) {
  const path = currentPath();
  const here = items.filter((n) => isHere(n.route, path)).sort((a, b) => b.route.length - a.route.length)[0];
  // The bar names the page and nothing else: pages draw their own heading, and nested pages (a trace, a dashboard) carry their own way back,
  // so a second trail up here only repeated the title or the back link.
  const tp = !!here && path !== "/" && framedExt.has(here.ext); // X25.p30-2: the third-party marker is its own element, so a long title is cut and the marker is not
  const trail: { label: string; route?: string }[] = [{ label: path === "/" ? "Home" : here ? shownTitle(here) : routeTitle(path) ?? "Not found" }];
  crumbs.textContent = "";
  crumbs.dataset.own = tp ? "" : "heading"; // X25.p37-1: on a phone the bar keeps its room for the buttons when the page draws its own heading (never for a third-party page: its marker must stay)
  const ol = el("ol");
  trail.forEach((c, i) => {
    const li = el("li");
    const last = i === trail.length - 1;
    if (last) {
      const s = el("span", undefined, tp ? chromeTitle(here!.title) : c.label); s.setAttribute("aria-current", "page"); s.title = c.label; li.append(s);
      if (tp) { li.dataset.tp = "1"; const t = el("span", "nb-crumb-tp", " (third-party)"); t.title = "A third-party page: it runs in a sandboxed frame and is not part of Nebula."; li.append(t); }
    }
    else if (c.route) {
      const a = el("a", undefined, c.label);
      a.href = base + c.route;
      a.dataset.nebulaCommand = "nav.go";
      a.addEventListener("click", (ev) => { if (ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.button !== 0) return; ev.preventDefault(); act("nav.go", { path: c.route! }); });
      li.append(a);
    } else li.append(el("span", undefined, c.label));
    if (!last) li.append(iconEl("chevron-right", 14));
    ol.append(li);
  });
  crumbs.append(ol);
  pageTitle = trail[0].label;
  // Recent pages for Home ("Jump back in"): per user and workspace, newest first, only real navigation entries.
  if (path !== "/" && allNav().some((n) => n.route === path)) {
    try {
      const k = "nebula.pages:" + document.documentElement.dataset.nebulaScope;
      const prev = (JSON.parse(localStorage.getItem(k) ?? "[]") as { route: string }[]).filter((x) => x && x.route !== path);
      localStorage.setItem(k, JSON.stringify([{ route: path, title: pageTitle, at: Date.now() }, ...prev].slice(0, 8)));
    } catch { /* storage blocked or corrupt: no history */ }
  }
  document.title = (path === "/" ? "" : pageTitle + " · ") + "Nebula";
}

let bust = ""; // set by a dev hot swap so rebuilt styles are re-fetched; always empty in production
type Mounted = { path: string; key: string; host: HTMLElement; root: ShadowRoot; ac: AbortController; d?: Disposable };
let mounted = null as Mounted | null;
let routeSeq = 0;
let routedOnce = false;
let extsLoaded = false; // before this, an unknown route only means the extension that owns it is not active yet: not a step
let routeTemplate = "/"; // the template of the page shown, for steps an extension starts without naming a route
let views: Awaited<ReturnType<typeof installViews>> | undefined;
const isCurrent = (r: unknown) => mounted === r;
/** Data pages ask for a collapsed navigation in their manifest (nav[].navMode "rail"); the shell only reads that data, never an id. */
const pageKind = (path: string) => { const o = ownerRoute(path); return manifestNav.some((n) => n.route === o && n.navMode === "rail") ? "focus" : "default"; };
/** X39: observability pages ask for tight margins in their manifest (nav[].pageDensity "dense"); the shell reads that data, never an id. The kit's `.nb-main[data-page="dense"]` takes the values from the density tokens. */
const pageDense = (path: string) => { const o = ownerRoute(path); return manifestNav.some((n) => n.route === o && n.pageDensity === "dense"); };
/** "show", "hide" or "wait" (the `when` evaluator is a lazy chunk) for a path whose nav entries all carry a `when`. A path with an entry without one is shown. */
function whenGate(path: string): "show" | "hide" | "wait" {
  const ns = manifestNav.filter((n) => isHere(n.route, path));
  if (!ns.some((n) => "when" in n) || ns.some((n) => !("when" in n) && (!n.adminOnly || isAdminUser()))) return "show"; // only a path whose entries ALL carry a `when` is ever hidden (adminOnly and the server keep their own answers)
  if (!whenMod) return "wait";
  return ns.some((n) => "when" in n && whenHolds(n.when)) ? "show" : "hide";
}
async function route() {
  const path = currentPath();
  let hit = bestRoute(registry.routes.values(), path);
  if (!hit && extsLoaded && deferred.size) { // G5.1: no route answers this path; every extension that said `onRoute:` for it is loaded now (all of them: which one owns the page is for their own registrations to say), then the path is tried again
    const ids = [...deferred].filter(([, ts]) => ts.some((t) => t.kind === "route" && activation!.routeMatches(t.prefix, path))).map(([id]) => id);
    if (ids.length) {
      const shown = pathName(path) ?? boot.extensions.find((e) => e.id === ids[0])?.name ?? "this page";
      main.textContent = ""; main.append(loadingBlock(shown)); renderNav(); // X25.p38-3: the old page does not stay, the normal loading state says what is coming
      await Promise.all(ids.map(loadDeferred)); // a failure is reported by loadExtension
      if (currentPath() !== path) return route(); // the person went elsewhere while it loaded
      hit = bestRoute(registry.routes.values(), path);
    }
  }
  if (!hit && extsLoaded) { const f = failedFor(path); if (f.length) { showLoadFailed(path, f); return; } } // X25.p39-2: a failed load is remembered, so every route() call after it (a nav click, a second call, a deep link) shows the failed block, never Not found
  // X25.p30-1: a route whose every nav entry is hidden by `when` answers like a route that does not exist, in the bar and the body alike (the server still decides who may call what)
  if (hit) { const g = whenGate(path); if (g === "wait") return; if (g === "hide") hit = null; }
  if (!hit && (!views || !extsLoaded)) { if (!main.firstChild) main.append(loadingBlock(pathName(path) ?? "the page")); return; } // X25.p38-3: a deep link shows the loading state, not a blank page. not found is drawn only once the extension list is in (a cold deep link would flash it); the final route() call below renders it
  const key = hit ? hit.def!.extensionId + "|" + hit.def!.path + "|" + location.pathname + location.search : "404|" + location.pathname;
  // Same page already shown (or still mounting): nothing to do. This must come before bumping the sequence, otherwise a second
  // call made while the first is still loading would mark the first mount stale and leave the page blank.
  if (mounted && mounted.key === key) return;
  layout.setKind(pageKind(path));
  if (pageDense(path)) main.dataset.page = "dense"; else delete main.dataset.page;
  const seq = ++routeSeq;
  if (mounted) {
    const m = mounted; mounted = null;
    m.ac.abort();
    try { m.d?.dispose(); } catch (e) { console.error("[nebula] unmount failed", e); }
    m.host.remove();
  }
  main.textContent = "";
  renderNav();
  renderTopbarExt(); // G6.2: a top bar button with a `when` follows the route
  const def = hit ? hit.def! : { path, extensionId: SHELL_EXT, mount: (p: MountProps) => views!.notFound(p) };
  const ext = boot.extensions.find((e) => e.id === def.extensionId);
  const host = el("div");
  host.dataset.extension = def.extensionId;
  // closed: no other code (another extension, the page) can reach into this root through host.shadowRoot
  const root2 = attachShadow.call(host, { mode: "closed" });
  closedRoots.set(host, root2);
  const hostStyle = document.createElement("style");
  hostStyle.textContent = ":host{display:block;contain:style;color:var(--nb-fg);font:var(--nb-font-size)/var(--nb-leading) var(--nb-font)}";
  root2.append(hostStyle);
  for (const s of ext?.manifest?.web?.styles ?? []) {
    const l = document.createElement("link");
    l.rel = "stylesheet";
    l.href = `${base}/ext/${def.extensionId}/${ext!.version}/${s.replace(/^\.?\//, "")}${bust}`;
    root2.append(l);
  }
  const loading = el("div", "nb-route-loading");
  loading.setAttribute("role", "status");
  loading.setAttribute("aria-label", "Loading");
  for (const w of ["40%", "100%", "100%", "70%"]) { const s = el("span", "nb-skeleton"); s.style.width = w; loading.append(s); }
  main.append(host, loading);
  // R168-04: a page that runs in a frame is never shown without the shell's own label: a badge and the page's title, outside the frame and its closed root, so the page cannot style or hide them
  if (hit && ext?.pageFrame === true) { const t = manifestNav.find((n) => n.route === path && n.ext === ext.id)?.title ?? ext.name ?? ext.id, bar = el("div", "nb-frame-bar"); bar.dataset.testid = "frame-bar"; bar.title = `${t}: a third-party page from ${ext.name ?? ext.id} (${ext.id}), shown in a sandboxed frame`; bar.append(el("span", "nb-frame-badge", "Third-party page"), el("h1", "nb-frame-title", t), el("span", "nb-frame-from", ` from ${ext.name ?? ext.id} (${ext.id})`)); main.prepend(bar); } // X25.p28-1, p28-2: wraps, names the extension id, the title is the page heading
  window.scrollTo(0, 0);
  const ac = new AbortController();
  const rec = { path, key, host, root: root2, ac } as Mounted;
  mounted = rec;
  const props: MountProps = { root: root2, route: { path, params: hit?.params ?? {}, query: new URLSearchParams(location.search) }, theme, signal: ac.signal };
  // Journey step (X33.2d): the route template, never the concrete path. Parameter values are handed over only to be filtered against the fields the
  // owner registered; the fragment is never read.
  const jstep = !hit && !extsLoaded ? undefined : journey?.route({ template: hit ? def.path : "/not-found", ext: ext && hit ? { id: ext.id, version: ext.version } : undefined,
    params: Object.fromEntries([...[...props.route.query].slice(0, 16), ...Object.entries(hit?.params ?? {})]), queryKeys: [...props.route.query.keys()].slice(0, 16), first: !routedOnce });
  if (jstep) routedOnce = true;
  routeTemplate = hit ? def.path : "/not-found";
  try {
    const d = await def.mount(props);
    if (jstep) { if (isCurrent(rec)) { jstep.observe({ kind: "route", target: hit ? def.path : "/not-found", value: hit ? def.path : "/not-found" }); jstep.end(); } else jstep.end("cancelled"); }
    // Dispose only when this mount was replaced. A newer route() call that resolved to the same key returns early and leaves
    // this mount as the current one (an extension that registers a nav item right after its route triggers exactly that).
    if (!isCurrent(rec)) { try { d?.dispose(); } catch { /* ignore */ } }
    else if (d) rec.d = d;
  } catch (e) {
    console.error("[nebula] extension route failed", def.extensionId, e);
    jstep?.end("error", "ext.route_failed");
    const err = el("div", "nb-alert nb-alert-danger");
    err.setAttribute("role", "alert");
    err.style.cssText = "display:flex;gap:10px;align-items:flex-start;border:1px solid var(--nb-danger-border);background:var(--nb-danger-bg);color:var(--nb-fg);border-radius:10px;padding:10px 14px";
    err.append(iconEl("alert-circle", 18), el("div", undefined, `Extension ${def.extensionId} failed to render.`));
    err.firstElementChild!.setAttribute("style", "color:var(--nb-danger);margin-top:2px");
    root2.append(err);
  } finally { if (seq === routeSeq) loading.remove(); }
}

// ---- page services for extensions (ctx.ui.openDialog, ctx.page): lazy chunks, nothing is loaded until an extension uses them ----
const extStyles = (id: string) => { const e = boot.extensions.find((x) => x.id === id); return (e?.manifest?.web?.styles ?? []).map((s) => `${base}/ext/${id}/${e!.version}/${s.replace(/^\.?\//, "")}${bust}`); };
// R36-01: the shell notes when a person last pressed a key or a pointer (trusted events only; this listener is registered before any extension loads).
let lastInput = -1e9;
for (const t of ["pointerdown", "keydown", "click"]) addEventListener(t, (e) => { if (e.isTrusted) lastInput = native.now(); }, true);
const extName = (id: string) => String(boot.extensions.find((x) => x.id === id)?.name ?? id);
const pageServices = (() => {
  let dialogs: Promise<ReturnType<typeof import("./dialogs").createDialogs>> | undefined;
  const dlg = () => dialogs ??= import("./dialogs").then((m) => m.createDialogs({
    base, attachShadow, stylesOf: extStyles, nameOf: extName, theme, pageRoot: () => root, remember: (h, r) => closedRoots.set(h, r), rootOf: (h) => closedRoots.get(h),
    route: () => ({ path: currentPath(), params: {}, query: new URLSearchParams(location.search) }),
  }));
  // R36-02 / R37-03: one dialog per extension, needs a person's click or key press (like capture), not again within 1 s of opening one, and after an extension
  // (or a timer) closes its own dialogs again and again (the person's own close button, scrim click or Escape are not counted, R38-02) the wait doubles (0.5 s, 1 s, 2 s ... up to 5 min; it relaxes after 2 minutes without a close), so an
  // onClose or timer that re-opens the dialog is a trap that stops working, not a flow.
  const dialogGuard = new Map<string, { opened: number; closed: number; closes: number; person: number }>();
  let guard: Promise<ReturnType<typeof import("./pageguard").createPageGuard>> | undefined;
  const pg = () => guard ??= import("./pageguard").then((m) => m.createPageGuard({
    base, attachShadow, above: overlayAbove, nameOf: extName, recentInput: () => native.now() - lastInput < 3000,
    sensitiveItems: () => [...registry.contexts.values()].map((c) => extName(c.extensionId) + ": " + c.key).concat([...(registry.providers?.values() ?? [])].map((c) => extName(c.extensionId) + ": " + c.id)),
    log: (a) => { console.info("[nebula] page access", a.extension, a.what, a.result, a.reason ?? ""); diag.recordPageAccess(a); },
  }));
  return {
    openDialog(extId: string, def: import("@nebula/sdk").DialogDef): import("@nebula/sdk").DialogHandle {
      const t = native.now();
      if (!(native.userActive() && t - lastInput < 3000)) throw new Error("ctx.ui.openDialog needs a click or key press from the person: it was called with no user activation, so it was refused.");
      const g = dialogGuard.get(extId) ?? { opened: -1e9, closed: -1e9, closes: 0, person: -1e9 }; dialogGuard.set(extId, g);
      if (t - g.closed > 120_000) g.closes = 0;
      const wait = g.closes ? Math.min(300_000, 500 * 2 ** (g.closes - 1)) : 0;
      if (g.closes && t - g.closed < wait) throw new Error(g.closes === 1 ? "ctx.ui.openDialog: a dialog was closed a moment ago; it cannot be opened again from its close handler" : `ctx.ui.openDialog: this extension's dialog was closed ${g.closes} times in a row; it can open another in ${Math.ceil((wait - (t - g.closed)) / 1000)} s`);
      if (lastInput <= g.person) throw new Error("ctx.ui.openDialog: the person closed the dialog; opening another needs a new click or key press (a close handler or timer cannot re-open it)"); // the person's own close is not counted toward the back-off, but its own keypress or click cannot be reused to re-open
      if (t - g.opened < 1000) throw new Error("ctx.ui.openDialog: too many dialogs (at most one a second)");
      g.opened = t;
      journey?.dialog("dialog:" + extId);
      // R38-02: only a close the person did not make (the extension, a timer) counts toward the back-off; the person's own close button, scrim click or Escape never locks a dialog.
      const onClosed = (byPerson: boolean) => { if (byPerson) { g.person = native.now(); return; } g.closed = native.now(); g.closes++; };
      let real: { close(): void } | undefined, closed = false;
      dlg().then((m) => { const h = m.open(extId, def, onClosed); real = h; if (closed) h.close(); }).catch((e) => { console.error("[nebula] dialog failed", e); notify({ level: "error", title: "Could not open the dialog" }); });
      return { close() { closed = true; real?.close(); }, dispose() { this.close(); } };
    },
    page: {
      // R36-01: user activation, a notice the shell draws, a rate limit, a log, and consent for includeSensitive (shell/pageguard.ts).
      async capture(ext: string, o?: { signal?: AbortSignal }) {
        const guard = await pg(); guard.admit(ext, "capture"); await guard.announce(ext, "capture", false);
        const shot = await (await import("./capture")).capturePage({ rootOf: (h) => closedRoots.get(h) }, o?.signal);
        guard.verify(ext, "capture"); // R37-02: the notice must still be on screen when the pixels leave
        return shot;
      },
      async context(ext: string, o?: { includeSensitive?: boolean }) {
        const guard = await pg(); guard.admit(ext, "context");
        const sens = o?.includeSensitive === true;
        if (!(await guard.announce(ext, "context", sens))) throw new Error("ctx.page.context: the person did not agree to share page data");
        // Synchronous builder, bundled with the (small) pagectx chunk the first call needs: it is imported at startup of the first extension that holds the permission.
        if (!pageCtx) throw new Error("ctx.page.context is not ready yet");
        guard.verify(ext, "context");
        return pageCtx({
          path: currentPath(), query: location.search.slice(1), registry, theme: mode(), density, language: navigator.language, userAgent: navigator.userAgent,
          viewport: { width: window.innerWidth, height: window.innerHeight, dpr: window.devicePixelRatio || 1 },
          extensions: boot.extensions.filter((x) => x.manifest).map((x) => ({ id: x.id, version: x.version })), errors: recentErrors(), commands: commands.history().map((c) => ({ id: c.id, ok: c.ok, source: c.source })),
        }, { includeSensitive: sens });
      },
    },
  };
})();
let pageCtx: ((f: { path: string; query: string; registry: typeof registry; theme: string; density: string; language: string; userAgent: string; viewport: { width: number; height: number; dpr: number }; extensions: { id: string; version: string }[]; errors: ReturnType<typeof recentErrors>; commands: { id: string; ok: boolean; source: string }[] }, o?: { includeSensitive?: boolean }) => import("@nebula/sdk").PageContextReport) | undefined;
if (boot.extensions.some((x) => x.grantedPermissions.includes("page:context"))) import("./pagectx").then((m) => { pageCtx = (f, o) => m.buildPageContext({ ...f, registry: f.registry }, o); });

// ---- extensions ----
// the semver matcher is only fetched for an extension that declares engines.ui (first paint does not pay for it)
const kitSatisfies = async (v: string, range: string) => { try { return (await import("../packages/sdk/src/semver")).satisfies(v, range); } catch { return false; } };
// R31-01: extensions share one Preact (import map) that is separate from the shell's private copy. Both are sealed before the first extension is
// imported: `options` (the render hooks), Component and its prototype are frozen, so an extension cannot observe or rewrite anyone's vnodes,
// events or handlers. Evaluating preact/hooks and the JSX runtime first matters: they install their own hooks while they initialise.
const importDynamic = (s: string): Promise<Record<string, unknown>> => import(/* @vite-ignore */ s);
let sealing: Promise<void> | undefined;
const sealPreact = () => sealing ??= (async () => {
  await import("./kit/private"); // the shell's private copy (also loaded by every shell view)
  const [p] = await Promise.all([importDynamic("preact"), importDynamic("preact/hooks"), importDynamic("preact/jsx-runtime")]) as [{ options: object; Component: { prototype: object } }, unknown, unknown];
  sealPreactInstance(p);
})();
const active = new Map<string, HostContext>();
/** G5.1: extensions whose manifest lists `activationEvents`: their web code is not loaded at boot, but on the first event that names them (shell/ext/activation.ts). */
const deferred = new Map<string, Trigger[]>();
let activation: typeof import("./ext/activation") | undefined; // loaded only when some enabled extension lists activationEvents
const extDisposables = new Map<string, Disposable>();
async function loadExtension(e: BootExt, suffix = "") {
  const url = boot.importMap.imports["@ext/" + e.id];
  if (!url) return; // no web part
  const t0 = performance.now();
  try {
    await sealPreact();
    // Without a suffix the bare specifier is used so the import map decides; a suffix (dev hot swap) imports the
    // mapped URL with a query so the browser evaluates the rebuilt file as a new module.
    // Extensions import preact and @nebula/ui through the import map (one shared copy). One built against another kit
    // version says so in engines.ui: out of range it runs from its bundled twin (web.bundledEntry) or is refused with a clear error.
    let spec = suffix ? url + suffix : "@ext/" + e.id;
    const want = e.manifest?.engines?.ui;
    if (want && kitVersion && !(await kitSatisfies(kitVersion, want))) {
      const alt = e.manifest?.web?.bundledEntry;
      if (!alt || !/^[\w.-]+\.js$/.test(alt)) throw new Error(`built for @nebula/ui ${want}, but this Nebula serves ${kitVersion}. Rebuild the extension against the current kit, or build it with --bundle-kit.`);
      console.warn(`[nebula] ${e.id} wants @nebula/ui ${want} (shared kit is ${kitVersion}): loading its bundled copy`);
      markOwnKit(e.id);
      spec = url.replace(/[^/]*$/, alt) + suffix;
    }
    const mod = (await import(/* @vite-ignore */ spec)) as { default?: ExtensionModule };
    if (!mod.default || typeof mod.default.activate !== "function") throw new Error("entry has no default export with activate()");
    const importMs = Math.round(performance.now() - t0);
    const hc = createHostContext({
      fetchImpl: diag.fetch(e.id),
      extension: { id: e.id, version: e.version }, grantedPermissions: e.grantedPermissions, // journey:emit arrives here already (the server treats it as implicit, X33.2)
      tenant: boot.tenant, user: boot.user, basePath: base, headers: G.headers,
      registry, bus, navigate, notify, askAgent: (from, prompt) => askHandler?.(from, prompt), declared: e.manifest?.contributes?.agent, openDialog: pageServices.openDialog, page: pageServices.page,
      declaredViz: declaredViz(e.manifest), firstParty: e.firstParty === true, reserved: e.reserved === true, declaredIds: exclusive(declaredIdsOf(e), boot.extensions.filter((x) => x !== e).map(declaredIdsOf)), ownRoutes: navRoutesOf(e), extensionIds: boot.extensions.map((x) => x.id), takenRoutes: boot.extensions.flatMap((x) => x === e ? [] : navRoutesOf(x)).filter((r) => !navRoutesOf(e).includes(r)),
      declaredPoints: { provides: (e.manifest?.provides?.points ?? []).map((p) => p.id), contributes: Object.keys(e.manifest?.contributes?.points ?? {}) },
    });
    active.set(e.id, hc);
    // ctx.viz is this extension's facade of the registry (createHostContext, gated by viz:render). The shell binds it to the host side once,
    // before activate(), so the kit's VizHost can mount types for the page without the facade ever exposing an implementation (R41-01).
    if (vizLoader && vizBind && hc.ctx.viz) vizBind(hc.ctx.viz as never, vizLoader.host as never);
    try {
      const d = await mod.default.activate(hc.ctx);
      if (d) extDisposables.set(e.id, d);
      diag.extension({ id: e.id, version: e.version, importMs, activateMs: Math.round(performance.now() - t0) - importMs, at: Date.now() });
    } catch (err) { hc.dispose(); active.delete(e.id); throw err; }
  } catch (err) {
    diag.extension({ id: e.id, version: e.version, importMs: Math.round(performance.now() - t0), activateMs: 0, at: Date.now(), error: String((err as Error)?.message ?? err).slice(0, 300) });
    console.error("[nebula] extension failed to load", e.id, err);
    journey?.service.log("ext.load_failed", "error");
    notify({ level: "error", title: `Extension ${e.id} failed to load`, body: String((err as Error).message ?? err) });
    throw err;
  }
}
// Extension points (ADR 0001): only fetched when an enabled extension provides one, so a deployment without owners pays nothing.
async function loadExtensionPoints() {
  if (!boot.extensions.some((e) => (e.manifest?.provides?.points ?? []).length > 0 || Object.keys(e.manifest?.contributes?.points ?? {}).length > 0)) return;
  try {
    const { attachPoints } = await import("../packages/sdk/src/points");
    const points = attachPoints(registry);
    if (!boot.extensions.some((e) => (e.manifest?.provides?.points ?? []).length > 0)) return; // contributors only: nothing to resolve
    await (await import("./points-read")).watchPoints(base + "/v1/extension-points", G.headers, points);
  } catch (err) { console.error("[nebula] extension points failed to load", err); }
}
// Visualization types (ADR 0002, shell/viz/loader.ts). Only a deployment with an enabled extension that declares a visualization pays for the loader or
// makes the list request. An extension whose only contribution is visualization types is NOT activated at boot: the loader activates it when a panel
// first needs one of its types (lazy per pack).
const declaresViz = (e: BootExt) => (e.manifest?.contributes?.visualizations ?? []).length > 0;
// R49-01: the server decides (BootExtension.vizOnly: visualizations and nothing else). The browser never infers it from the manifest, so a mixed extension is always loaded in the realm.
const vizOnly = (e: BootExt) => declaresViz(e) && e.vizOnly === true;
let vizLoader: import("./viz/loader").VizLoader | undefined;
let vizBind: ((facade: never, host: never) => void) | undefined;
const navRoutesOf = (e: BootExt): string[] => [...(e.manifest?.contributes?.nav ?? []).map((n) => n.route), ...((e.manifest?.contributes as { routes?: unknown[] } | undefined)?.routes ?? [])].filter((r): r is string => typeof r === "string"); // the pages the manifest declares: nav entries and contributes.routes (R188-02)
const declaredIdsOf = (e: BootExt): string[] => [...((e.manifest?.contributes as { commands?: { id?: unknown }[] } | undefined)?.commands ?? []), ...(e.manifest?.contributes?.nav ?? [])].map((c) => c?.id).filter((x): x is string => typeof x === "string");
const declaredViz = (m: BootExt["manifest"]): string[] => (m?.contributes?.visualizations ?? []).map((v) => v.id).filter((x) => typeof x === "string");
const activating = new Map<string, Promise<void>>();
const activateOnDemand = (id: string): Promise<void> => {
  const e = boot.extensions.find((x) => x.id === id);
  if (!e) return Promise.reject(new Error("extension " + id + " is not enabled"));
  if (active.has(id)) return Promise.resolve();
  let p = activating.get(id);
  if (!p) { p = loadExtension(e).finally(() => activating.delete(id)); activating.set(id, p); }
  return p;
};
async function loadVizLoader() {
  if (!boot.extensions.some(declaresViz)) return;
  const m = await import("./viz/loader");
  vizLoader = await m.createVizLoader({ base, headers: G.headers, fetchImpl: diag.fetch("shell"), activate: activateOnDemand, warn: (body) => console.warn("[nebula]", body),
    confirmLink: (url, pack) => confirmReq({ id: "viz.open_link", description: `"${pack}" (a third party visualization) asks to open this link in a new tab. Only continue if you trust it:`, input: { url } }) });
  registry.viz = vizLoader.registry;
  // The kit's viz entry comes through the import map, the same module instance the extensions' VizHost uses (the shell's own bundled copy would not be seen by them).
  const kitViz = "@nebula/ui/viz";
  try { vizBind = ((await import(/* @vite-ignore */ kitViz)) as { bindVizHost: (facade: never, host: never) => void }).bindVizHost; }
  catch (err) { console.warn("[nebula] visualization host unavailable", err); }
  // The list changes when an admin installs, enables, disables or removes a pack; whoever does it announces it on the bus, and a page that was in the background re-reads it when shown.
  bus.on("core.extensions.changed", () => { void vizLoader?.refresh(); });
  let last = Date.now();
  document.addEventListener("visibilitychange", () => { if (document.visibilityState === "visible" && Date.now() - last > 30_000) { last = Date.now(); void vizLoader?.refresh(); } });
}
// G3.1: the server decides (BootExtension.pageFrame): such an extension's entry is never imported here; its manifest routes open a sandboxed frame (shell/ext/pageframe.ts, lazy).
/** R174-01: the first time a person runs a given framed command, the shell says whose code it is and what that code may do, and asks. Remembered per person (tenant, user, command) in this browser; a page cannot reach it. */
async function firstRunConfirm(e: { id: string; name?: string; version: string; grantedPermissions: string[] }, c: { id: string; title: string }) {
  const key = framedConsentKey(boot.tenant.id, boot.user.id, e.id, c.id, e.version, e.grantedPermissions); // R175-03: version and permissions are part of the question
  try { if (localStorage.getItem(key) === "1") return; } catch { /* storage blocked: ask every time */ }
  // X25.p32-1 and p32-3: the permissions in plain words, and the title once (the dialog shows it as the label). R177-02: the question and the permissions come FIRST and
  // every part is cut on its own (name 40, id 60, permissions 150), so a long id cannot push them out of the 480 characters the dialog draws.
  const ok = await confirmReq({ id: "framed.command.first_run", label: c.title, heading: "Run a command of a third-party page?", description: firstRunText(e.name ?? e.id, e.id, e.grantedPermissions), input: {} });
  if (!ok) throw new Error("You chose not to run it.");
  try { localStorage.setItem(key, "1"); } catch { /* storage blocked */ }
}
/** R175-03: what the script and agent dialog says about a framed command: whose code runs and with which permissions, not only the title. */
function framedOwnerText(extId: string, title: string): string {
  const e = boot.extensions.find((x) => x.id === extId);
  // R177-02: what it may do comes first and each part is cut on its own; the dialog shows the title and the automation id itself
  return ownerText(title, e?.name ?? extId, extId, e?.grantedPermissions ?? []);
}
const framedLiveCheck = new Map<string, () => boolean>(); // "<extension>/<command id>" -> whether its page is open (a framed command runs only then)
async function loadFramePages() {
  const fx = boot.extensions.filter((e) => e.pageFrame === true);
  if (!fx.length) return;
  const m = await import("./ext/pageframe"), f = diag.fetch("shell");
  const frameUrl = (await m.sandboxFrameUrl(base, G.headers, f)) ?? "";
  const deps = { base, headers: G.headers, fetchImpl: f, frameUrl, audit: (x: string, id: string, ev: string, why?: string) => console.warn("[nebula] frame page", x, id, ev, why ?? ""),
    // G3.1 slice 4 (pageframe.ts): what a panel's run needs: the confirm dialog, the toast, the registry (for the shown title) and the owner text
    confirm: confirmReq, notify, registry, owner: framedOwnerText,
    navigate, dialogOpen }; // G3.1 slice 5: ctx.ui.navigate of a frame: the router (own paths only) and the open-dialog test
  for (const e of fx) {
    const entry = boot.importMap.imports["@ext/" + e.id], routes = frameNav(e.id, e.manifest?.contributes?.nav).map((n) => n.route);
    const cmds = frameCommands((e.manifest?.contributes as { commands?: unknown[] } | undefined)?.commands);
    if (entry) for (const c of cmds) { // G3.1 slice 2: the shell owns the command; it runs the page's own code only while the page is open (pageframe.ts runFramedCommand)
      if (registry.commands.has(framedCommandKey(e.id, c.id))) { console.warn("[nebula] frame page", e.id, "command", c.id, "is taken"); continue; }
      const direct = async () => { const r = await m.runFramedCommand(e.id, c.id); if (!r.ok) throw new Error(r.error); };
      registry.commands.set(framedCommandKey(e.id, c.id), { id: framedCommandKey(e.id, c.id), title: shownTitle({ title: c.title, ext: e.id }), extensionId: e.id,
        run: async () => {
          if (!m.framedLive(e.id)) throw new Error("Open its page first: this command runs while the page is open.");
          await firstRunConfirm(e, c); // R174-01: the person agrees once per command, knowing whose code runs and with which permissions
          // X25.p31-3: a click that shows nothing feels broken: say it is running if it takes a moment, and say it is done
          let running: HTMLElement | undefined; // X25.p32-2: one toast stays up while it runs (a framed command may take up to its timeout), gone when the answer comes
          const slow = setTimeout(() => { running = showToast({ level: "info", title: "Running " + c.title + "...", hold: true }); }, 1000);
          try { await direct(); } finally { clearTimeout(slow); running?.remove(); }
          notify({ level: "success", title: `${clip(e.name ?? e.id, 40)} reports it is done`, body: c.title }); // R177-07: the page said so; the shell only relays it
        },
        runConfirmed: direct, // the agent or a script path asks the person already (the command is destructive for automation): one dialog, not two
      } as never);
      framedLiveCheck.set(framedCommandKey(e.id, c.id), () => m.framedLive(e.id));
    }
    const panels = m.framePanels((e.manifest?.contributes as { panels?: unknown[] } | undefined)?.panels);
    const fext = { id: e.id, version: e.version, name: e.name ?? e.id, entry: entry ?? "", commands: cmds.map((c) => c.id), panels: panels.map((p) => p.id) };
    if (entry) for (const r of routes) addFrameRoute(registry.routes, e.id, r, (path) => ({ path, extensionId: e.id, mount: (p) => m.mountPageFrame(deps, fext, routes, path, p) }), (w) => console.warn("[nebula] frame page", w));
    if (entry) m.registerFramedPanels(registry, deps, fext, routes, panels, (t) => shownTitle({ title: t, ext: e.id })); // G3.1 slice 3: listed from the manifest, drawn in the frame when the agent dock opens it
  }
  registry.onChange();
}
/** G5.1: a deferred extension with `onCommand:` events is listed from its manifest (contributes.commands gives the title); choosing it loads the code, which registers the real command over this one. */
function deferExtension(e: BootExt, triggers: Trigger[]) {
  deferred.set(e.id, triggers); deferredPlans.set(e.id, triggers);
  const declared = ((e.manifest?.contributes as { commands?: { id?: unknown; title?: unknown }[] } | undefined)?.commands ?? []).filter((c) => c && typeof c === "object" && typeof c.id === "string");
  const ids = declared.map((c) => c.id as string);
  for (const t of triggers) {
    // R184-01: only an id the extension declares itself, in its own namespace (or a first-party one), is listed before its code runs; never one already taken
    if (t.kind !== "command" || registry.commands.has(t.id) || !activation!.mayStub(e.id, e.firstParty === true, t.id, ids)) continue;
    const title = declared.find((c) => c.id === t.id && typeof c.title === "string" && c.title.trim())?.title as string | undefined;
    const stub = { id: t.id, title: (title ?? t.id).trim().slice(0, 80), extensionId: e.id, stub: true,
      run: async () => {
        await activateOnDemand(e.id);
        deferred.delete(e.id);
        const real = registry.commands.get(t.id);
        if (!real || real === (stub as unknown)) throw new Error(`${e.name ?? e.id} did not provide "${stub.title}".`);
        await real.run();
      } };
    registry.commands.set(t.id, stub as never);
  }
}
/** G5.1: loads a deferred extension once however many events ask at the same time (activateOnDemand shares the load); it stays listed as deferred until the load is over, so a second route() during it waits for it instead of reading "not found" (R184-03). */
const deferredPlans = new Map<string, Trigger[]>(), loadFailed = new Map<string, unknown>(); // X25.p38-3: what a failed load needs to be tried again
const loadDeferred = (id: string): Promise<void> => activateOnDemand(id).then(() => { loadFailed.delete(id); }, (err) => { loadFailed.set(id, err); }).finally(() => { deferred.delete(id); });
/** X25.p39-2: the deferred extensions whose load failed and which said `onRoute:` for this path. */
const failedFor = (path: string): string[] => [...loadFailed.keys()].filter((id) => (deferredPlans.get(id) ?? []).some((t) => t.kind === "route" && activation!.routeMatches(t.prefix, path)));
/** X25.p39-2/3: the page area of a failed deferred load: the old page goes, a plain sentence says what happened, Try again loads it once more. */
function showLoadFailed(path: string, ids: string[]) {
  if (mounted) { const m = mounted; mounted = null; m.ac.abort(); try { m.d?.dispose(); } catch (e) { console.error("[nebula] unmount failed", e); } m.host.remove(); }
  const shown = pathName(path) ?? boot.extensions.find((e) => e.id === ids[0])?.name ?? "this page";
  renderNav();
  main.textContent = "";
  main.append(failedBlock(shown, () => { for (const id of ids) { loadFailed.delete(id); if (deferredPlans.has(id)) deferred.set(id, deferredPlans.get(id)!); } void route(); }, loadFailed.get(ids[0]!)));
}
/** X25.p38-3: the title of the page at a path, from the navigation the shell knows (manifest entries of a deferred extension included). */
const pathName = (path: string): string | undefined => allNav().filter((n) => isHere(n.route, path)).sort((x, y) => y.route.length - x.route.length)[0]?.title;
/** G5.1: the first event of a kind that names a deferred extension loads it (once; a failure is reported by loadExtension). */
function fireActivation(match: (t: Trigger) => boolean) {
  for (const [id, ts] of [...deferred]) if (ts.some(match)) void loadDeferred(id);
}
const loadExtensions = async () => {
  if (boot.extensions.some((e) => e.manifest?.activationEvents !== undefined)) activation = await import("./ext/activation"); // a deployment where nobody lists activation events pays nothing
  await Promise.all([loadFramePages().catch((err) => console.error("[nebula] frame pages failed to load", err)), ...boot.extensions.filter((e) => !e.pageFrame && !(vizLoader && vizOnly(e))).map((e) => {
    const plan = activation?.planOf(e.manifest?.activationEvents, (e.manifest?.provides?.points ?? []).length > 0);
    if (plan && !plan.eager) { // R185-02c: an `onRoute:` the extension's own pages do not cover is dropped (and the extension then loads at boot if nothing else is left)
      const tied = activation!.tieRoutes(plan, navRoutesOf(e), e.firstParty === true);
      if (tied.dropped.length) console.warn(`[nebula] ${e.id}: ignoring activation ${tied.dropped.map((r) => "onRoute:" + r).join(", ")}: the extension declares no page there.`);
      plan.triggers = tied.triggers; plan.eager = tied.eager;
    }
    if (plan && !plan.eager && boot.importMap.imports["@ext/" + e.id]) { deferExtension(e, plan.triggers); return Promise.resolve(); }
    return loadExtension(e).catch(() => undefined);
  })]);
};
let selectedDatasource: string | null = null;
bus.on("core.datasource.selected", (v) => { const o = v as { id?: string; type?: unknown } | null, x = typeof v === "string" ? v : o?.id; selectedDatasource = x ? x.slice(0, 128) : null; selectedDsType = typeof o?.type === "string" && o.type ? o.type.slice(0, 64) : undefined; if (selectedDsType && deferred.size) { const ty = selectedDsType; fireActivation((t) => t.kind === "datasource" && t.type === ty); } renderNav(); renderTopbarExt(); route(); /* R174-02: an open page whose `when` stopped holding is decided again */ });
views = await installViews({ emitTopic: (t, v) => { if (/^[a-z0-9][a-z0-9.-]*\.settings\.changed$/.test(t) && !/^core\./.test(t)) bus.emit(t, v); }, bell: bellBtn, fetchImpl: diag.fetch("shell"), registry, nav, base, headers: G.headers, user: boot.user, tenant: boot.tenant.id, navigate, notify,
  selectDatasource: (id) => bus.emit("core.datasource.selected", id), selectedDatasource: () => selectedDatasource, navItems: () => allNav().map((n) => ({ title: shownTitle(n), route: n.route, icon: iconOf(n), section: sectionOf(n) })),
  settingsEntries: () => allNav().filter((n) => n.ext !== SHELL_EXT && n.section?.toLowerCase() === "settings").map((n) => ({ title: n.title, route: n.route, ext: n.ext })) });
// P11-11: a page that changed who the person is (Access, after taking away their own admin role) asks the shell to read the session again, so the
// user chip and the navigation tell the truth without a page load. The answer comes from the server; the event carries nothing.
let refreshingSession = false;
document.addEventListener("nebula:session-changed", () => {
  if (refreshingSession) return;
  refreshingSession = true;
  void fetch(base + "/v1/auth/me", { headers: G.headers(), credentials: "same-origin" }).then(async (r) => {
    if (!r.ok) return;
    const me = (await r.json()) as { roles?: string[]; scopes?: string[] };
    boot.user.roles = Array.isArray(me.roles) ? me.roles.map(String) : boot.user.roles;
    boot.user.scopes = Array.isArray(me.scopes) ? me.scopes.map(String) : boot.user.scopes;
    renderNav();
    route(); // R174-02: the roles changed, so a gated page is decided again
    document.dispatchEvent(new CustomEvent("nebula:session-refreshed"));
  }).catch(() => undefined).finally(() => { refreshingSession = false; });
});
if ((boot.ui?.journey?.mode ?? "off") !== "off") {
  const jm = await import("./journey/index");
  journey = await jm.installJourney({ base, mode: boot.ui!.journey!.mode!, headers: G.headers, badge: journeyBadge, currentRoute: () => routeTemplate, appVersion: kitVersion ? "shell-" + kitVersion : "shell",
    actor: () => (Date.now() - lastAutomation < 5000 ? "automation" : "user"), theme: () => document.documentElement.dataset.theme ?? "", locale: navigator.language || "" });
  registry.journey = journey.service;
  setErrorHook((c) => journey?.error(c));
  diag.setJourneys(() => journey!.service.local());
}
await loadExtensionPoints();
await loadHelp();
await loadVizLoader();
await loadExtensions();
extsLoaded = true;
renderNav();
watchFiring();
await route();
// ---- commands and page context (docs/AUTOMATION.md): everything above that a person can click is registered here ----
// the command definitions and the page-context builder load as their own chunk, so first paint does not pay for them
const [{ registerShellCommands }, { createContext }, { installAutomation }] = await Promise.all([import("./automation/builtins"), import("./automation/context"), import("./automation/install")]);
registerShellCommands({
  layout, commands, navigate: (p) => navigate(p), theme: themes, setMode: setPref, getDensity: () => density, setDensity,
  setDrawer: (open) => setNavOpen(open === undefined ? !app.hasAttribute("data-nav-open") : open),
  agent: () => agentState, agentLayout: (p) => bus.emit("core.agent.layout", p), toggleAgent: () => bus.emit("core.agent.toggle"), openPalette: () => bus.emit("core.palette.open"), routes: () => allNav().map((n) => n.route),
});
// Extension commands and agent actions become ext.<extension>.<name> commands; they run exactly what the palette or the agent would run.
const extOff = new Map<string, { dispose(): void }>();
function autoClashSet(): Set<string> {
  const pairs: [string, string][] = [];
  for (const c of registry.commands.values()) if (!(framedExt.has(c.extensionId) && c.id.startsWith(c.extensionId + "/"))) pairs.push([c.extensionId, c.id]);
  for (const a of registry.actions.values()) pairs.push([a.extensionId, a.id]);
  return autoClashes(pairs);
}
function syncExtCommands() {
  const want = new Map<string, Parameters<typeof commands.register>[0]>();
  const clash = autoClashSet();
  for (const c of registry.commands.values()) {
    // R173-01: a framed command is keyed "<extension>/<command>" and its automation id puts "/" between them; "/" is in neither id's charset, so
    // ext.acme.reports/export.csv and ext.acme.reports.export/csv can never be the same command, and it can never equal a first-party id.
    const fr = framedExt.has(c.extensionId) && c.id.startsWith(c.extensionId + "/");
    const id = fr ? framedAutomationId(c.extensionId, c.id.slice(c.extensionId.length + 1)) : autoId(c.extensionId, c.id, clash);
    const k = fr ? c.id : c.extensionId + "/" + c.id, w = manifestCmdWhen.get(k), has = manifestCmdWhen.has(k);
    const live = framedLiveCheck.get(k);
    want.set(id, { id, title: c.title, source: c.extensionId, description: fr ? framedOwnerText(c.extensionId, c.title) : c.title, input: { type: "object", additionalProperties: false, properties: {} }, ...(fr ? { destructive: true } : {}), run: async (_i, cx) => { const rc = (c as { runConfirmed?: () => Promise<void> }).runConfirmed; await (cx?.source === "automation" && rc ? rc() : c.run()); return null; }, // R175-03: only a run the person already confirmed in the automation dialog skips the first-run question
      ...(has ? { when: typeof w === "string" ? w : "(invalid)", whenHolds: () => whenHolds(w) } : {}),
      ...(has || live ? { available: () => (live && !live() ? "open its page first" : whenHolds(w) ? true : "its condition does not hold here") } : {}) }); // G6.2: hidden and refused while the condition is false
  }
  for (const a of registry.actions.values()) {
    const id = autoId(a.extensionId, a.id, clash);
    want.set(id, { id, source: a.extensionId, description: a.description ?? a.title ?? a.id, input: (a.schema ?? { type: "object" }) as Record<string, unknown>, destructive: a.safe !== true,
      run: (i) => a.run(i, new AbortController().signal) });
  }
  for (const [id, d] of extOff) if (!want.has(id)) { d.dispose(); extOff.delete(id); }
  for (const [id, spec] of want) if (!extOff.has(id)) { try { extOff.set(id, commands.register(spec)); } catch { /* an id that cannot be a command id is skipped */ } }
}
extCommandsReady = true;
syncExtCommands();
const agentRoot = () => document.getElementById("nb-agent")?.shadowRoot ?? null;
const context = createContext({
  enabled: automationOn, path: currentPath, title: () => pageTitle,
  view: () => ({ id: mounted?.key.split("|")[0] ?? "none", title: pageTitle }),
  user: boot.user, tenant: boot.tenant.id,
  theme: () => ({ name: themes.name, mode: mode() }),
  layout: () => ({ nav: layout.mode(), navWidth: layout.width() }),
  agentOpen: () => !!agentState?.open, agentPanel: () => ({ maximized: !!agentState?.maximized, width: agentState?.width ?? 0 }), datasource: () => selectedDatasource,
  nav: () => [{ title: "Home", route: "/" }, ...allNav().map((n) => ({ title: shownTitle(n), route: n.route }))],
  commands: () => commands.runnable(),
  roots: () => [root, ...(mounted ? [mounted.root] : []), ...(agentRoot() ? [agentRoot()!] : [])],
});
auto = installAutomation({ diagnostics: diag, commands, describe: context.build, enabled: automationOn, theme: themes, indicator: automationBadge,
  observe: () => [root, ...(mounted ? [mounted.root] : []), ...(agentRoot() ? [agentRoot()!] : [])] });
(window as unknown as { __NEBULA_READY__: boolean }).__NEBULA_READY__ = true;
document.documentElement.dataset.ready = "1";

// ---- dev feature-detect ----
// Only `nebula dev` answers /__dev/status with {"dev":true}. Everything else (the overlay, the event stream, the hot
// swap logic) lives in the dev client the dev proxy serves; production builds contain just these hooks and this probe.
const devHooks = {
  reload: () => location.reload(),
  /** Re-run an extension's activate() with its freshly built entry, without reloading the page. */
  async reactivate(id: string) {
    const e = boot.extensions.find((x) => x.id === id);
    if (!e || !boot.importMap.imports["@ext/" + id]) throw new Error("extension " + id + " is not loaded in this page");
    bust = "?b=" + Date.now();
    try { extDisposables.get(id)?.dispose(); } catch (err) { console.error("[nebula] dispose failed", err); }
    extDisposables.delete(id);
    active.get(id)?.dispose();
    active.delete(id);
    if (mounted) { const m = mounted; mounted = null; m.ac.abort(); try { m.d?.dispose(); } catch { /* ignore */ } m.host.remove(); }
    await loadExtension(e, bust);
    await route();
  },
};
const devClientURL = "/__dev/client.js"; // not a literal: the bundler must not try to resolve it
// The dev proxy sets this cookie, so a production page makes no dev request at all (and no 404 in the network log).
(document.cookie.split("; ").includes("nebula-dev=1") ? fetch("/__dev/status", { credentials: "omit" }) : Promise.resolve(null as Response | null))
  .then((r) => (r && r.ok && (r.headers.get("content-type") ?? "").includes("json") ? r.json() : null))
  .then((j) => (j && j.dev === true ? import(/* @vite-ignore */ devClientURL) : null))
  .then((m) => m?.default?.(devHooks))
  .catch(() => undefined);
// The agent chunk owns the palette and the panel: its buttons in the top bar appear once it reports in.
/** R107-01: set by the agent panel: ctx.agent.ask calls it directly (nothing is put on the bus). */
let askHandler: ((from: string, prompt: string) => void) | undefined;
let agentState: { open: boolean; maximized: boolean; width: number } | undefined;
bus.on("core.agent.state", (v) => {
  const x = v as { open?: boolean; maximized?: boolean; width?: number } | null;
  const open = !!x?.open;
  agentState = { open, maximized: !!x?.maximized, width: x?.width ?? 0 };
  auto?.refresh();
  agentBtn.hidden = false; palette.hidden = false;
  agentBtn.setAttribute("aria-pressed", String(open));
  agentBtn.setAttribute("aria-label", open ? "Close agent panel" : "Open agent panel");
});
agentBtn.addEventListener("click", () => act(agentState?.open ? "agent.close" : "agent.open"));
palette.addEventListener("click", () => act("palette.open"));
// Agent panel + command palette (shell/agent): lazy chunk, failure never blocks the shell.
import(/* @vite-ignore */ base + "/_shell/agent.js").then((m) => m.install({ registerAsk: (f: typeof askHandler) => { askHandler = f; }, confirm: confirmReq, routeRoot: () => mounted?.root ?? null, base, headers: G.headers, boot, registry, bus, navigate, notify, currentPath, commands, extCommandShown: (x: string, id: string) => { const fr = framedExt.has(x) && id.startsWith(x + "/"); const aid = fr ? framedAutomationId(x, id.slice(x.length + 1)) : autoId(x, id, autoClashSet()); return commands.all().find((c) => c.id === aid)?.whenHolds !== false; }, navEntries: () => [{ title: "Home", route: "/", icon: "home" }, ...allNav().map((n) => ({ title: shownTitle(n), route: n.route, icon: iconOf(n), section: sectionOf(n) }))] })).catch((e) => console.error("[nebula] agent UI failed to load", e));
