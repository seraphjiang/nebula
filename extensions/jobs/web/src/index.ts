import { defineExtension, type Disposable } from "@nebula/sdk";
import { h } from "preact";
import { mountApp } from "../../../_shared/src/mount";
import { useHelp } from "../../../_shared/src/help-link";
import { JobPage, JobsList, ReportRunPage } from "./app";
import { createApi } from "./store";

export default defineExtension({
  activate(ctx) {
    useHelp(ctx.help);
    const disposables: Disposable[] = [];
    const api = createApi(ctx);
    const nav = { go: (p: string) => ctx.ui.navigate(p) };
    type P = Parameters<Parameters<typeof ctx.ui.registerRoute>[0]["mount"]>[0];
    const dec = (v: string | undefined) => { try { return v ? decodeURIComponent(v) : ""; } catch { return v ?? ""; } };
    disposables.push(
      ctx.ui.registerRoute({ path: "/jobs", mount: (props: P) => mountApp(props, () => h(JobsList, { api, nav })) }),
      ctx.ui.registerRoute({ path: "/jobs/:id", mount: (props: P) => { const id = dec(props.route.params.id); return mountApp(props, () => h(JobPage, { api, id, nav, key: id })); } }),
      ctx.ui.registerRoute({ path: "/reports/:id/runs/:runId", mount: (props: P) => { const runId = dec(props.route.params.runId); return mountApp(props, () => h(ReportRunPage, { api, runId, key: runId })); } }),
      ctx.ui.registerCommand({ id: "nebula.jobs.open", title: "Open Jobs", keywords: ["jobs", "schedule", "cron", "runs"], run: () => ctx.ui.navigate("/jobs") }),
    );
    return { dispose() { for (const d of disposables.splice(0)) d.dispose(); } };
  },
});
