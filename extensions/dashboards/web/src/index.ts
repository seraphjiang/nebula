import { defineExtension } from "@nebula/sdk";
import { h } from "preact";
import { mountApp } from "../../../_shared/src/mount";
import { Dashboards } from "./app";

export default defineExtension({
  activate(ctx) {
    const mountWith = (id?: string) => (props: Parameters<Parameters<typeof ctx.ui.registerRoute>[0]["mount"]>[0]) =>
      mountApp(props, () => h(Dashboards, { ctx, id: id === undefined ? props.route.params.id : id }));
    ctx.ui.registerRoute({ path: "/dashboards", mount: mountWith("") });
    ctx.ui.registerRoute({ path: "/dashboards/:id", mount: mountWith() });
    ctx.ui.registerNav({ id: "dashboards", title: "Dashboards", route: "/dashboards", icon: "layout-grid", order: 10 });
    ctx.ui.registerCommand({ id: "nebula.dashboards.open", title: "Dashboards: open", keywords: ["panels", "grid"], run: () => ctx.ui.navigate("/dashboards") });
  },
});
