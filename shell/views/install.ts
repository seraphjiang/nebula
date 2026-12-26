// The one seam between shell/app.ts and the built-in views: registers routes and nav, and adds the user menu.
// Kept tiny and dependency-light: the Preact screens load lazily when a route is first visited.
import type { Disposable, MountProps } from "@nebula/sdk";
import type { HostRegistry } from "../../packages/sdk/src/host";
import { createApi, readCookie, type Api } from "./api";
import { isAdmin } from "./logic";
import type { Me } from "./types";

export interface ViewDeps {
  registry: HostRegistry;
  nav: HTMLElement;
  base: string;
  headers(): Record<string, string>;
  user: { id: string; name?: string; roles: string[] };
  notify(m: { level: "info" | "success" | "warning" | "error"; title: string; body?: string }): void;
}
export const SHELL_ID = "nebula.shell";
const CSRF_COOKIE = "nebula_csrf";

export function expireSession(): void {
  try { sessionStorage.setItem("nebula.expired", "1"); } catch { /* storage blocked */ }
  location.reload();
}

export async function installViews(d: ViewDeps): Promise<void> {
  let expiring = false;
  const api: Api = createApi({ base: d.base, headers: d.headers, onUnauthorized: () => { if (!expiring) { expiring = true; expireSession(); } } });
  const hasSession = () => readCookie(document.cookie, CSRF_COOKIE) !== "";
  let me: Me | null = null;
  // The boot payload already names the roles. Only ask getMe when that is inconclusive (a custom role may carry the admin scope).
  if (!isAdmin({ roles: d.user.roles, scopes: [] })) try { me = await createApi({ base: d.base, headers: d.headers }).get<Me>("/v1/auth/me"); } catch { /* fall back to the boot payload */ }
  const admin = isAdmin(me ?? { roles: d.user.roles, scopes: [] });

  const view = (load: (api: Api) => Promise<(root: ShadowRoot) => Disposable>) => async (p: MountProps): Promise<Disposable> => {
    const mountIt = await load(api);
    return mountIt(p.root);
  };
  const route = (path: string, mount: (p: MountProps) => Promise<Disposable>) => d.registry.routes.set(path, { path, mount, extensionId: SHELL_ID });
  const nav = (id: string, title: string, to: string, order: number) => d.registry.nav.set(id, { id, title, route: to, order, extensionId: SHELL_ID });

  route("/me/extensions", view(async (a) => {
    const [{ mountView }, { MyExtensions }, { h }] = await Promise.all([import("./mountview"), import("./mine"), import("preact")]);
    return (root) => mountView(root, h(MyExtensions, { api: a, isAdmin: admin, reload: () => location.reload() }));
  }));
  nav("shell.my-extensions", "My extensions", "/me/extensions", 900);

  if (admin) {
    route("/admin/extensions", view(async (a) => {
      const [{ mountView }, { AdminExtensions }, { h }] = await Promise.all([import("./mountview"), import("./admin"), import("preact")]);
      return (root) => mountView(root, h(AdminExtensions, { api: a }));
    }));
    nav("shell.admin-extensions", "Admin: Extensions", "/admin/extensions", 910);
  } else {
    // Deep links to admin pages get a plain notice, never admin UI or data.
    route("/admin/extensions", async (p) => {
      const m = document.createElement("p");
      m.className = "nb-error";
      m.setAttribute("role", "alert");
      m.textContent = "This page is for administrators.";
      p.root.append(m);
      return { dispose: () => m.remove() };
    });
  }

  userMenu(d, api, hasSession);
  if (hasSession()) {
    // A tab left open past the session lifetime finds out when it becomes visible again.
    document.addEventListener("visibilitychange", () => { if (document.visibilityState === "visible" && hasSession()) api.get("/v1/auth/me").catch(() => {}); });
  }
}

function userMenu(d: ViewDeps, api: Api, hasSession: () => boolean) {
  const box = document.createElement("div");
  box.className = "nb-user";
  const who = document.createElement("div");
  who.className = "nb-user-name";
  who.textContent = d.user.name || d.user.id;
  who.title = d.user.roles.join(", ");
  box.append(who);
  if (hasSession()) {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = "Sign out";
    b.addEventListener("click", async () => {
      b.disabled = true;
      try { await api.request("POST", "/auth/logout"); } catch { /* already gone */ }
      location.reload();
    });
    box.append(b);
  }
  d.nav.append(box);
}
