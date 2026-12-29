import { defineExtension, type Disposable } from "@nebula/sdk";
import { h } from "preact";
import { mountApp } from "../../../_shared/src/mount";
import { useHelp } from "../../../_shared/src/help-link";
import { AlertingApp } from "./app";
import { createApi } from "./store";

export default defineExtension({
  activate(ctx) {
    useHelp(ctx.help);
    const disposables: Disposable[] = [];
    const api = createApi(ctx);
    const go = (p: string) => ctx.ui.navigate(p);
    type P = Parameters<Parameters<typeof ctx.ui.registerRoute>[0]["mount"]>[0];
    // What a person sees is a convenience: the host checks the granted permissions and the server checks the signed-in person on every call.
    disposables.push(
      ctx.ui.registerRoute({ path: "/alerting", mount: (props: P) => mountApp(props, () => h(AlertingApp, { api, tab: "alerts", go })) }),
      ctx.ui.registerRoute({ path: "/alerting/:tab", mount: (props: P) => { const tab = props.route.params.tab ?? ""; return mountApp(props, () => h(AlertingApp, { api, tab, query: props.route.query, go, key: tab })); } }),
      ctx.ui.registerCommand({ id: "nebula.alerting.open", title: "Open Alerting", keywords: ["alerts", "alerting", "rules", "silence", "firing", "acknowledge"], run: () => ctx.ui.navigate("/alerting") }),
      ctx.ui.registerCommand({ id: "nebula.alerting.new", title: "New alert rule", keywords: ["alert", "rule", "create"], run: () => ctx.ui.navigate("/alerting/new") }),
    );
    return { dispose() { for (const d of disposables.splice(0)) d.dispose(); } };
  },
});
