import { defineExtension, type Disposable } from "@nebula/sdk";
import { h } from "preact";
import { mountApp } from "../../../_shared/src/mount";
import { useHelp } from "../../../_shared/src/help-link";
import { AccessApp, type Tab } from "./app";
import { createStore } from "./store";
import { createApprovals } from "./approvals-model";
import { createNotifyApi } from "./notifications-model";

const TABS: Tab[] = ["matrix", "groups", "roles", "identities", "approvals", "notifications"];

export default defineExtension({
  activate(ctx) {
    useHelp(ctx.help);
    const disposables: Disposable[] = [];
    // The navigation entry comes from the manifest with adminOnly (the shell lists it for administrators); the page also refuses anyone else here,
    // and every call it makes is an administrator operation on the server, so a non-administrator who types the address sees only the notice.
    const admin = (ctx.user.scopes ?? []).includes("admin") || ctx.user.roles.includes("admin");
    const store = createStore(ctx);
    const approvals = createApprovals(ctx);
    const notify = createNotifyApi(ctx);
    const page = (props: Parameters<Parameters<typeof ctx.ui.registerRoute>[0]["mount"]>[0]) => {
      const t = props.route.params.tab as Tab | undefined;
      const tab: Tab = t && TABS.includes(t) ? t : "matrix";
      if (!admin) {
        return mountApp(props, () => h("div", { class: "ac-page", "data-testid": "access-denied" }, h("h1", { class: "nb-page-title" }, "Access"), h("p", { class: "ac-lead" }, "Only administrators can manage access.")));
      }
      return mountApp(props, () => h(AccessApp, { x: store, tab, approvals, notify, focus: props.route.query.get("group") ?? undefined, go: (p: string) => ctx.ui.navigate(p), onTab: (n: Tab) => ctx.ui.navigate(n === "matrix" ? "/access" : "/access/" + n) }));
    };
    disposables.push(ctx.ui.registerRoute({ path: "/access", mount: page }), ctx.ui.registerRoute({ path: "/access/:tab", mount: page }));
    if (admin) disposables.push(ctx.ui.registerCommand({ id: "nebula.access.open", title: "Open Access: who can do what", keywords: ["access", "roles", "groups", "permissions", "security", "admin", "who can"], run: () => ctx.ui.navigate("/access") }));
    return { dispose() { for (const d of disposables.splice(0)) d.dispose(); } };
  },
});
