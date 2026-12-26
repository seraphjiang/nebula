import { defineExtension } from "@nebula/sdk";
import { mountApp } from "../../../_shared/src/mount";
import { Explore } from "./app";
import { h } from "preact";

export default defineExtension({
  activate(ctx) {
    ctx.ui.registerRoute({ path: "/examples/explore", mount: (props) => mountApp(props, () => h(Explore, { ctx, query: props.route.query })) });
    ctx.ui.registerNav({ id: "explore", title: "Explore (sample)", route: "/examples/explore", icon: "compass", order: 90 });
    ctx.ui.registerCommand({ id: "nebula.explore.open", title: "Explore (sample): open", keywords: ["query", "data"], run: () => ctx.ui.navigate("/examples/explore") });
  },
});
