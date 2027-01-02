// The one seam between shell/app.ts and the built-in views: registers routes and nav, and adds the user menu.
// Kept tiny and dependency-light: the Preact screens load lazily when a route is first visited.
import type { Disposable, MountProps } from "@nebula/sdk";
import type { HostRegistry } from "../../packages/sdk/src/host";
import { createApi, readCookie, type Api } from "./api";
import { iconEl } from "../../packages/ui/src/icons";
import { isAdmin } from "./logic";
import type { Me } from "./types";
import { getCommands } from "../automation/instance";
import { clearRecents } from "../recent";

export interface ViewDeps {
  registry: HostRegistry;
  nav: HTMLElement;
  base: string;
  headers(): Record<string, string>;
  user: { id: string; name?: string; roles: string[]; scopes?: string[] };
  tenant?: string;
  /** In-app navigation (the shell router). */
  navigate?(path: string): void;
  /** Pages the Home screen links to (the shell's navigation, without Home itself). */
  navItems?: () => { title: string; route: string; icon?: string }[];
  notify(m: { level: "info" | "success" | "warning" | "error"; title: string; body?: string }): void;
  /** Data source the agent and extensions work with (set by the datasource.select command). */
  selectDatasource?(id: string): void;
  selectedDatasource?(): string | null;
  /** Pages extensions put in the Settings slot (a nav entry with section "Settings"). */
  settingsEntries?: () => { title: string; route: string; ext: string }[];
  /** Emits on the shell bus: the generated settings form announces <extension>.settings.changed so ctx.settings.onChange hears it (G9.2). */
  emitTopic?(topic: string, v: unknown): void;
  /** The fetch the views use (the shell passes its recording wrapper, shell/diagnostics.ts). */
  fetchImpl?: typeof fetch;
  /** The notices button of the top bar; an administrator gets it switched on and kept up to date (X25.p63a). */
  bell?: HTMLButtonElement;
}
export const SHELL_ID = "nebula.shell";
const CSRF_COOKIE = "nebula_csrf";

export function expireSession(): void {
  try { sessionStorage.setItem("nebula.expired", "1"); } catch { /* storage blocked */ }
  location.reload();
}

export interface InstalledViews {
  /** Mounts the branded "page not found" screen. */
  notFound(p: MountProps): Promise<Disposable>;
}

export async function installViews(d: ViewDeps): Promise<InstalledViews> {
  let expiring = false;
  let stopBell: (() => void) | null = null; // the notices poll ends with the session (R159-05)
  const api: Api = createApi({ fetchImpl: d.fetchImpl, base: d.base, headers: d.headers, onUnauthorized: () => { if (!expiring) { expiring = true; expireSession(); } } });
  const go = (to: string) => { if (d.navigate) d.navigate(to); else { history.pushState(null, "", d.base + to); dispatchEvent(new PopStateEvent("popstate")); } };
  const hasSession = () => readCookie(document.cookie, CSRF_COOKIE) !== "";
  const { registerViewCommands } = await import("./commands"); // shared with the lazy screens, not part of first paint
  registerViewCommands(getCommands(), api, {
    hasSession, navigate: d.navigate, selectDatasource: d.selectDatasource, selectedDatasource: d.selectedDatasource,
    async signOut() { stopBell?.(); clearRecents(); try { sessionStorage.setItem("nebula.signedout", "1"); } catch { /* storage blocked: the sign-in page just shows no note */ } try { await api.request("POST", "/auth/logout"); } catch { /* already gone */ } try { await api.request("DELETE", "/ext/_session"); } catch { /* no /ext/ cookie to clear */ } location.reload(); },
  });
  // The boot payload carries the roles and effective scopes (a custom role may carry the admin scope): no extra request.
  const admin = isAdmin({ roles: d.user.roles, scopes: d.user.scopes ?? [] });

  /** The help service for the shell's own pages, read when a page mounts (the registry is created after the views are installed). */
  const help = () => d.registry.help?.api(SHELL_ID, []);
  const view = (load: (api: Api) => Promise<(root: ShadowRoot) => Disposable>) => async (p: MountProps): Promise<Disposable> => {
    const mountIt = await load(api);
    return mountIt(p.root);
  };
  const route = (path: string, mount: (p: MountProps) => Promise<Disposable>) => d.registry.routes.set(path, { path, mount, extensionId: SHELL_ID });
  const nav = (id: string, title: string, to: string, order: number, extra: { icon?: string; section?: string } = {}) => d.registry.nav.set(id, { id, title, route: to, order, extensionId: SHELL_ID, ...extra });

  const pages = (build: (a: { h: typeof import("preact").h; P: typeof import("./pages") }, p: MountProps) => import("preact").ComponentChildren) => async (p: MountProps): Promise<Disposable> => {
    const [{ mountView }, P, { h }] = await Promise.all([import("./mountview"), import("./pages"), import("preact")]);
    return mountView(p.root, build({ h, P }, p));
  };
  route("/", pages(({ h, P }) => h(P.Home, { items: d.navItems?.() ?? [], name: d.user.name || d.user.id, tenant: d.tenant, navigate: go, api, isAdmin: admin, hasQuery: (d.user.scopes ?? []).some((s) => s === "admin" || s === "query") || admin })));
  route("/me/extensions", view(async (a) => {
    const [{ mountView }, { MyExtensions }, { h }] = await Promise.all([import("./mountview"), import("./mine"), import("preact")]);
    return (root) => mountView(root, h(MyExtensions, { help, api: a, isAdmin: admin, reload: () => location.reload(), emit: d.emitTopic }));
  }));
  nav("shell.my-extensions", "My extensions", "/me/extensions", 900, { icon: "user", section: "Account" });

  // Settings (lazy chunk, own file): /settings is admin only, /settings/me is the same "my extensions" screen every user has.
  route("/settings/me", view(async (a) => {
    const [{ mountView }, { MyExtensions }, { h }] = await Promise.all([import("./mountview"), import("./mine"), import("preact")]);
    return (root) => mountView(root, h(MyExtensions, { api: a, isAdmin: admin, reload: () => location.reload(), emit: d.emitTopic }));
  }));
  const notAdmin = async (p: MountProps): Promise<Disposable> => {
    const m = document.createElement("p");
    m.setAttribute("role", "alert");
    m.dataset.testid = "admin-only";
    m.style.cssText = "margin:0;padding:14px 16px;border:1px solid var(--nb-warning-border);background:var(--nb-warning-bg);color:var(--nb-fg);border-radius:10px;max-width:40rem";
    m.textContent = "This page is for administrators.";
    p.root.append(m);
    return { dispose: () => m.remove() };
  };
  if (admin) {
    route("/settings", view(async (a) => {
      const [{ mountView }, { Settings }, { h }] = await Promise.all([import("./mountview"), import("./settings"), import("preact")]);
      return (root) => mountView(root, h(Settings, { help, api: a, tenant: d.tenant, user: d.user, navigate: go, entries: d.settingsEntries?.() ?? [], emit: d.emitTopic }));
    }));
    nav("shell.settings", "Settings", "/settings", 920, { icon: "settings", section: "Workspace" });
    route("/notices", view(async (a) => {
      const [{ mountView }, { Notices }, { h }] = await Promise.all([import("./mountview"), import("./notices"), import("preact")]);
      return (root) => mountView(root, h(Notices, { api: a, navigate: go }));
    }));
    nav("shell.notices", "Notices", "/notices", 915, { icon: "inbox", section: "Workspace" });
    if (d.bell) { const b = d.bell; void import("./bell").then((m) => { stopBell = m.watchNotices(api, b, go); }); }
  } else { route("/settings", notAdmin); route("/notices", notAdmin); }
  if (admin) {
    route("/admin/extensions", view(async (a) => {
      const [{ mountView }, { AdminExtensions }, { h }] = await Promise.all([import("./mountview"), import("./admin"), import("preact")]);
      const t = new URLSearchParams(location.search).get("tab"); // X25.p29-2: a notice links to one tab (?tab=revocations); an unknown name is the first tab
      return (root) => mountView(root, h(AdminExtensions, { help, api: a, reload: () => location.reload(), initialTab: t && /^(installed|store|revocations|audit|settings)$/.test(t) ? t : undefined, initialFilter: (t === "installed" ? new URLSearchParams(location.search).get("filter") : null)?.slice(0, 200) || undefined }));
    }));
    nav("shell.admin-extensions", "Extensions", "/admin/extensions", 910, { icon: "puzzle", section: "Workspace" });
  } else {
    // Deep links to admin pages get a plain notice, never admin UI or data.
    route("/admin/extensions", async (p) => {
      const m = document.createElement("p");
      m.setAttribute("role", "alert");
      m.style.cssText = "margin:0;padding:14px 16px;border:1px solid var(--nb-warning-border);background:var(--nb-warning-bg);color:var(--nb-fg);border-radius:10px;max-width:40rem";
      m.textContent = "This page is for administrators.";
      p.root.append(m);
      return { dispose: () => m.remove() };
    });
  }

  userMenu(d, api, hasSession, go);
  if (hasSession()) {
    // A tab left open past the session lifetime finds out when it becomes visible again.
    document.addEventListener("visibilitychange", () => { if (document.visibilityState === "visible" && hasSession()) api.get("/v1/auth/me").catch(() => {}); });
  }
  return { notFound: pages(({ h, P }, p) => h(P.NotFound, { path: p.route.path, navigate: go })) };
}

function userMenu(d: ViewDeps, api: Api, hasSession: () => boolean, go: (to: string) => void) {
  const foot = document.createElement("div");
  foot.className = "nb-sidebar-foot";
  const box = document.createElement("div");
  box.className = "nb-user";
  const name = d.user.name || d.user.id;
  const av = document.createElement("span");
  av.className = "nb-avatar";
  av.setAttribute("aria-hidden", "true");
  const parts = name.trim().split(/[\s._@-]+/).filter(Boolean);
  av.textContent = ((parts[0]?.[0] ?? "?") + (parts.length > 1 ? parts[parts.length - 1][0] : "")).toUpperCase();
  const meta = document.createElement("div");
  meta.className = "nb-user-meta";
  const who = document.createElement("div");
  who.className = "nb-user-name";
  who.textContent = name;
  who.title = d.user.roles.join(", ");
  const role = document.createElement("div");
  role.className = "nb-user-role";
  role.textContent = d.user.roles.join(", ") || "member";
  // P11-11: the shell re-read the session (the person's roles changed on this page): the chip says what is true now
  document.addEventListener("nebula:session-refreshed", () => { who.title = d.user.roles.join(", "); role.textContent = d.user.roles.join(", ") || "member"; });
  meta.append(who, role);
  box.append(av, meta);
  let signOut: HTMLButtonElement | null = null;
  if (hasSession()) {
    // P9-15: a visible "Sign out" with its icon, in the nav footer so the rail (icon, tooltip) and the phone drawer carry it too
    const b = document.createElement("button");
    b.type = "button";
    b.className = "nb-nav-item nb-signout";
    b.title = "Sign out";
    b.dataset.testid = "signout";
    b.dataset.nebulaCommand = "session.signOut";
    const t = document.createElement("span");
    t.textContent = "Sign out";
    b.append(iconEl("log-out", 17), t);
    b.addEventListener("click", () => {
      b.disabled = true;
      getCommands().ui("session.signOut").catch(() => { b.disabled = false; });
    });
    signOut = b;
  } else {
    // nothing to end: say so where a person looks for Sign out (X25.72)
    const why = "Signed in with an access token or test login, not the sign-in form, so there is no session to sign out of.";
    box.title = why; box.dataset.testid = "user-chip"; box.dataset.signout = "unavailable";
    const t = document.createElement("span"); t.className = "nb-sr"; t.textContent = why; box.append(t);
  }
  // Account: the per-user page lives here, not among the workspace destinations (the shell keeps aria-current in sync, see renderNav).
  const mine = document.createElement("a");
  mine.className = "nb-nav-item";
  mine.href = d.base + "/me/extensions";
  mine.title = "My extensions"; mine.setAttribute("aria-label", "My extensions");
  mine.dataset.testid = "nav-me-extensions"; mine.dataset.nebulaCommand = "nav.go"; mine.dataset.account = "/me/extensions";
  const ml = document.createElement("span"); ml.textContent = "My extensions";
  mine.append(iconEl("user", 17), ml);
  mine.addEventListener("click", (ev) => { if (ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.button !== 0) return; ev.preventDefault(); getCommands().ui("nav.go", { path: "/me/extensions" }).catch(() => go("/me/extensions")); });
  foot.append(mine);
  if (signOut) foot.append(signOut);
  foot.append(box);
  d.nav.append(foot);
}
