// The Nebula shell: nav, router and Shadow DOM sandbox for extension routes.
import { createHostContext, matchRoute, newBus, newRegistry, type HostContext } from "../packages/sdk/src/host";
import { installViews } from "./views/install";
import type { Disposable, ExtensionModule, MountProps, ThemeApi } from "@nebula/sdk";

interface BootExt {
  id: string; version: string; name?: string; grantedPermissions: string[];
  manifest?: { web?: { styles?: string[]; entry?: string }; contributes?: { nav?: { id: string; title: string; route: string; order?: number }[] } };
}
interface Boot {
  user: { id: string; roles: string[]; scopes?: string[] }; tenant: { id: string };
  importMap: { imports: Record<string, string> }; extensions: BootExt[];
}
const G = (window as unknown as { __NEBULA__: { base: string; boot: Boot; headers(): Record<string, string> } }).__NEBULA__;
const base = G.base, boot = G.boot;
const root = document.getElementById("nb-root")!;

// ---- theme ----
const mq = matchMedia("(prefers-color-scheme: dark)");
const themeSubs = new Set<(m: "light" | "dark") => void>();
const mode = (): "light" | "dark" => (mq.matches ? "dark" : "light");
const applyTheme = () => { document.documentElement.dataset.theme = mode(); themeSubs.forEach((f) => f(mode())); };
mq.addEventListener("change", applyTheme);
applyTheme();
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
root.textContent = "";
const shellEl = el("div", "nb-shell");
const nav = el("nav", "nb-nav");
nav.setAttribute("aria-label", "Main");
nav.append(el("h1", undefined, "Nebula"));
const navList = el("div");
nav.append(navList);
const main = el("main", "nb-main");
const toasts = el("div", "nb-toasts");
shellEl.append(nav, main);
root.append(shellEl, toasts);

const notify = (m: { level: string; title: string; body?: string }) => {
  const t = el("div", "nb-toast", m.title + (m.body ? ": " + m.body : ""));
  t.dataset.level = m.level;
  toasts.append(t);
  setTimeout(() => t.remove(), 5000);
};

// ---- registry, routing ----
const bus = newBus();
const registry = newRegistry(() => { renderNav(); route(); });
const currentPath = () => {
  const p = location.pathname.startsWith(base) ? location.pathname.slice(base.length) : location.pathname;
  return p === "" ? "/" : p;
};
const navigate = (path: string, opts?: { replace?: boolean }) => {
  if (!path.startsWith("/") || path.startsWith("//")) throw new Error("navigate: path must be absolute within the app");
  (opts?.replace ? history.replaceState : history.pushState).call(history, null, "", base + path);
  route();
};
addEventListener("popstate", () => route());

const manifestNav: { id: string; title: string; route: string; order?: number; ext: string }[] = [];
for (const e of boot.extensions) for (const n of e.manifest?.contributes?.nav ?? []) manifestNav.push({ ...n, ext: e.id });

function renderNav() {
  navList.textContent = "";
  const seen = new Set<string>();
  const items = [...manifestNav.map((n) => ({ ...n })), ...[...registry.nav.values()].map((n) => ({ id: n.id, title: n.title, route: n.route, order: n.order, ext: n.extensionId }))]
    .filter((n) => (seen.has(n.ext + ":" + n.id) ? false : (seen.add(n.ext + ":" + n.id), true)))
    .sort((a, b) => (a.order ?? 100) - (b.order ?? 100) || a.title.localeCompare(b.title));
  for (const n of items) {
    const a = el("a", undefined, n.title);
    a.href = base + n.route;
    a.dataset.ext = n.ext;
    if (currentPath() === n.route) a.setAttribute("aria-current", "page");
    a.addEventListener("click", (ev) => {
      if (ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.button !== 0) return;
      ev.preventDefault();
      navigate(n.route);
    });
    navList.append(a);
  }
}

type Mounted = { path: string; key: string; host: HTMLElement; ac: AbortController; d?: Disposable };
let mounted = null as Mounted | null;
const isCurrent = (r: unknown) => mounted === r;
async function route() {
  const path = currentPath();
  let hit: { def: ReturnType<typeof registry.routes.get>; params: Record<string, string> } | null = null;
  for (const def of registry.routes.values()) {
    const params = matchRoute(def.path, path);
    if (params) { hit = { def, params }; break; }
  }
  const key = hit ? hit.def!.extensionId + "|" + hit.def!.path + "|" + location.pathname + location.search : "";
  if (mounted && mounted.key === key) return;
  if (mounted) {
    const m = mounted; mounted = null;
    m.ac.abort();
    try { m.d?.dispose(); } catch (e) { console.error("[nebula] unmount failed", e); }
    m.host.remove();
  }
  main.textContent = "";
  renderNav();
  if (!hit) {
    main.append(el("p", "nb-boot", path === "/" ? "Welcome to Nebula." : "Nothing here: " + path));
    return;
  }
  const def = hit.def!;
  const ext = boot.extensions.find((e) => e.id === def.extensionId);
  const host = el("div");
  host.dataset.extension = def.extensionId;
  const root2 = host.attachShadow({ mode: "open" });
  const hostStyle = document.createElement("style");
  hostStyle.textContent = ":host{display:block;contain:content;color:var(--nb-fg);font:15px/1.5 system-ui,sans-serif}";
  root2.append(hostStyle);
  for (const s of ext?.manifest?.web?.styles ?? []) {
    const l = document.createElement("link");
    l.rel = "stylesheet";
    l.href = `${base}/ext/${def.extensionId}/${ext!.version}/${s.replace(/^\.?\//, "")}`;
    root2.append(l);
  }
  main.append(host);
  const ac = new AbortController();
  const rec = { path, key, host, ac } as Mounted;
  mounted = rec;
  const props: MountProps = { root: root2, route: { path, params: hit.params, query: new URLSearchParams(location.search) }, theme, signal: ac.signal };
  try {
    const d = await def.mount(props);
    // Dispose only when this mount was replaced. A newer route() call that resolved to the same key returns early and leaves
    // this mount as the current one (an extension that registers a nav item right after its route triggers exactly that).
    if (!isCurrent(rec)) { try { d?.dispose(); } catch { /* ignore */ } }
    else if (d) rec.d = d;
  } catch (e) {
    console.error("[nebula] extension route failed", def.extensionId, e);
    root2.append(Object.assign(el("p", "nb-error", `Extension ${def.extensionId} failed to render.`), {}));
  }
}

// ---- extensions ----
const active = new Map<string, HostContext>();
const extDisposables = new Map<string, Disposable>();
async function loadExtensions() {
  await Promise.all(boot.extensions.map(async (e) => {
    if (!boot.importMap.imports["@ext/" + e.id]) return; // no web part
    try {
      const mod = (await import(/* @vite-ignore */ "@ext/" + e.id)) as { default?: ExtensionModule };
      if (!mod.default || typeof mod.default.activate !== "function") throw new Error("entry has no default export with activate()");
      const hc = createHostContext({
        extension: { id: e.id, version: e.version }, grantedPermissions: e.grantedPermissions,
        tenant: boot.tenant, user: boot.user, basePath: base, headers: G.headers,
        registry, bus, navigate, notify,
      });
      active.set(e.id, hc);
      try {
        const d = await mod.default.activate(hc.ctx);
        if (d) extDisposables.set(e.id, d);
      } catch (err) { hc.dispose(); active.delete(e.id); throw err; }
    } catch (err) {
      console.error("[nebula] extension failed to load", e.id, err);
      notify({ level: "error", title: `Extension ${e.id} failed to load`, body: String((err as Error).message ?? err) });
    }
  }));
}
await installViews({ registry, nav, base, headers: G.headers, user: boot.user, notify });
await loadExtensions();
renderNav();
await route();
(window as unknown as { __NEBULA_READY__: boolean }).__NEBULA_READY__ = true;
document.documentElement.dataset.ready = "1";
// Agent panel + command palette (shell/agent): lazy chunk, failure never blocks the shell.
import(/* @vite-ignore */ base + "/_shell/agent.js").then((m) => m.install({ base, headers: G.headers, boot, registry, bus, navigate, notify, currentPath })).catch((e) => console.error("[nebula] agent UI failed to load", e));
