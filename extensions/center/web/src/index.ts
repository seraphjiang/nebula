import { defineExtension, type Disposable } from "@nebula/sdk";
import { h } from "preact";
import { mountApp } from "../../../_shared/src/mount";
import { useHelp } from "../../../_shared/src/help-link";
import { CenterApp } from "./app";
import { isAdmin, said } from "./model";
import { createApi } from "./store";

export default defineExtension({
  activate(ctx) {
    useHelp(ctx.help);
    const disposables: Disposable[] = [];
    const api = createApi(ctx);
    const nav = { go: (p: string) => ctx.ui.navigate(p) };
    const admin = isAdmin(ctx.user);
    type P = Parameters<Parameters<typeof ctx.ui.registerRoute>[0]["mount"]>[0];
    // Which pages a person sees is a convenience: the server decides every call by the signed-in person (a publisher reaches only own objects).
    disposables.push(
      ctx.ui.registerRoute({ path: "/center", mount: (props: P) => mountApp(props, () => h(CenterApp, { api, nav, admin, tab: "publishers" })) }),
      ctx.ui.registerRoute({ path: "/center/:tab", mount: (props: P) => { const tab = props.route.params.tab ?? ""; return mountApp(props, () => h(CenterApp, { api, nav, admin, tab, key: tab })); } }),
      ctx.ui.registerCommand({ id: "nebula.center.open", title: "Open the extension center", keywords: ["center", "publish", "publisher", "review", "submit", "yank", "revoke"], run: () => ctx.ui.navigate("/center") }),
    );
    // X25.p14-10: the menu entry shows only while this instance serves a center (the manifest holds no nav entry; the page itself still says why it is off)
    let gone = false;
    void (async () => { try { await (admin ? api.info() : api.me()); } catch (e) { if (said(e).code === "center_disabled") return; } if (!gone) disposables.push(ctx.ui.registerNav({ id: "center", title: "Publish extensions", route: "/center", icon: "store", order: 19 })); })();
    return { dispose() { gone = true; for (const d of disposables.splice(0)) d.dispose(); } };
  },
});
