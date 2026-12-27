import { defineExtension } from "@nebula/sdk";
import { h } from "preact";
import { mountApp } from "../../../_shared/src/mount";
import { Dashboards } from "./app";
import { registerFields } from "../../../_shared/src/telemetry";

export default defineExtension({
  activate(ctx) {
    const mountWith = (id?: string) => (props: Parameters<Parameters<typeof ctx.ui.registerRoute>[0]["mount"]>[0]) =>
      mountApp(props, () => h(Dashboards, { ctx, id: id === undefined ? props.route.params.id : id }));
    registerFields(ctx, { "/dashboards/:id": { id: { class: "id-hash" } } }); // a dashboard id is seen as a hash only (journey telemetry, X33.2e)
    ctx.ui.registerRoute({ path: "/dashboards", mount: mountWith("") });
    ctx.ui.registerRoute({ path: "/dashboards/:id", mount: mountWith() });
    ctx.ui.registerNav({ id: "dashboards", title: "Dashboards", route: "/dashboards", icon: "layout-grid", order: 10 });
    ctx.ui.registerCommand({ id: "nebula.dashboards.open", title: "Dashboards: open", keywords: ["panels", "grid"], run: () => ctx.ui.navigate("/dashboards") });
  },
});
