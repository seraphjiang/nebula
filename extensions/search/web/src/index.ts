import { defineExtension } from "@nebula/sdk";
import { h } from "preact";
import { mountApp } from "../../../_shared/src/mount";
import { search, type Index, type Kind } from "../../../_shared/src/search-core";
import { Search } from "./app";
import { loadCorpus } from "./corpus";
import { useHelp } from "../../../_shared/src/help-link";

export default defineExtension({
  activate(ctx) {
    useHelp(ctx.help);
    ctx.ui.registerRoute({ path: "/search", mount: (props) => mountApp(props, () => h(Search, { ctx, initial: props.route.query.get("q") ?? "" })) });
    ctx.ui.registerNav({ id: "search", title: "Search", route: "/search", icon: "search", order: 30 });
    ctx.ui.registerCommand({ id: "nebula.search.open", title: "Search: open", keywords: ["find", "dashboards", "queries"], run: () => ctx.ui.navigate("/search") });

    // Structured, agent friendly API. ctx.agent.registerAction may be missing on older hosts: guard.
    let cache: { at: number; index: Index } | null = null;
    ctx.agent?.registerAction?.({
      id: "search",
      title: "Search dashboards, saved queries and datasources",
      description: "Full-text search over the user's saved dashboards, saved queries and datasources. Returns ranked results with ids, kinds, UI routes and a snippet.",
      safe: true, // read only: it reads what the signed-in person can already read and changes nothing, so it needs no click (M7.4)
      schema: { type: "object", required: ["text"], additionalProperties: false, properties: {
        text: { type: "string", minLength: 1, maxLength: 200, description: "Search words." },
        kinds: { type: "array", maxItems: 3, items: { enum: ["dashboard", "query", "datasource"] }, description: "Restrict to these kinds." },
        limit: { type: "integer", minimum: 1, maximum: 50, description: "How many results, default 10." },
      } },
      async run(input: { text: string; kinds?: Kind[]; limit?: number }) {
        let problems: string[] = [];
        if (!cache || Date.now() - cache.at > 5000) { const c = await loadCorpus(ctx); cache = { at: Date.now(), index: c.index }; problems = c.problems.map((p) => `${p.what.toLowerCase()}: ${p.detail || p.why}`); }
        const hits = search(cache.index, input.text, { limit: input.limit ?? 10, kinds: input.kinds });
        return { total: hits.length, problems, results: hits.map((x) => ({ kind: x.doc.kind, id: x.doc.id, title: x.doc.title, url: x.doc.url, score: x.score, matched: x.matched, snippet: x.snippet, meta: x.doc.meta })) };
      },
    });
  },
});
