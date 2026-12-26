import { defineExtension } from "@nebula/sdk";
import { mountApp } from "../../../_shared/src/mount";
import { Explore } from "./app";
import { h } from "preact";

export default defineExtension({
  activate(ctx) {
    ctx.ui.registerRoute({ path: "/explore", mount: (props) => mountApp(props, () => h(Explore, { ctx, query: props.route.query })) });
    ctx.ui.registerNav({ id: "explore", title: "Explore", route: "/explore", icon: "compass", order: 20 });
    ctx.ui.registerCommand({ id: "nebula.explore.open", title: "Explore: open", keywords: ["query", "data"], run: () => ctx.ui.navigate("/explore") });
  },
});
