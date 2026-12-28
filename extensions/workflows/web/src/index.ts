import { defineExtension, type Disposable } from "@nebula/sdk";
import { h } from "preact";
import { mountApp } from "../../../_shared/src/mount";
import { useHelp } from "../../../_shared/src/help-link";
import { WorkflowList, WorkflowPage, type Drafts, type Tab } from "./app";
import { createApi } from "./store";

const TABS: Tab[] = ["edit", "run", "runs", "who"];

export default defineExtension({
  activate(ctx) {
    useHelp(ctx.help);
    const disposables: Disposable[] = [];
    const api = createApi(ctx);
    const drafts: Drafts = new Map(); // unsaved edits survive moving between the tabs (each tab is a route)
    const nav = { go: (p: string) => ctx.ui.navigate(p) };
    type P = Parameters<Parameters<typeof ctx.ui.registerRoute>[0]["mount"]>[0];
    const list = (props: P) => mountApp(props, () => h(WorkflowList, { api, nav }));
    const one = (props: P) => {
      const dec = (v: string | undefined) => { try { return v ? decodeURIComponent(v) : ""; } catch { return v ?? ""; } };
      const id = dec(props.route.params.id) || "new";
      const t = props.route.params.tab as Tab | undefined;
      const tab: Tab = t && TABS.includes(t) ? t : "edit";
      return mountApp(props, () => h(WorkflowPage, { api, id, tab: id === "new" ? "edit" : tab, runId: dec(props.route.params.runId), scopes: ctx.user.scopes ?? [], nav, drafts, key: id }));
    };
    disposables.push(
      ctx.ui.registerRoute({ path: "/workflows", mount: list }),
      ctx.ui.registerRoute({ path: "/workflows/:id", mount: one }),
      ctx.ui.registerRoute({ path: "/workflows/:id/:tab", mount: one }),
      ctx.ui.registerRoute({ path: "/workflows/:id/:tab/:runId", mount: one }),
      ctx.ui.registerCommand({ id: "nebula.workflows.open", title: "Open Workflows", keywords: ["workflows", "automation", "steps", "runs"], run: () => ctx.ui.navigate("/workflows") }),
      ctx.ui.registerCommand({ id: "nebula.workflows.new", title: "New workflow", keywords: ["workflow", "create", "automation"], run: () => ctx.ui.navigate("/workflows/new") }),
    );
    return { dispose() { for (const d of disposables.splice(0)) d.dispose(); } };
  },
});
