import { defineExtension, type HelpTarget } from "@nebula/sdk";
import { h } from "preact";
import { mountApp } from "../../../_shared/src/mount";
import { HelpApp, topicPath } from "./app";
import { navPages } from "./page-label";

const ID = /^[a-z][a-z0-9-]{0,40}$/;
/** Same-site path only (one slash, no dot segments): what the "from" query may carry back to the page. */
const sitePath = (p: string | null): string | undefined => (p && /^\/(?!\/)[^\\\s]{0,300}$/.test(p) && !/(^|\/)\.\.?(\/|\?|#|$)/.test(p.split(/[?#]/)[0]!) ? p : undefined);
/** The address of the site without the base path (this page is always <base>/help...). */
const baseOf = () => location.pathname.replace(/\/help(\/.*)?$/, "");

export default defineExtension({
  activate(ctx) {
    const help = ctx.help;
    if (!help) throw new Error("This Nebula does not offer the help service (ctx.help).");
    // The title of the page being left ("Settings · Nebula"): shown by the index as the name of a page that has no guide. Display text only.
    const pageTitle = () => document.title.replace(/\s*·?\s*Nebula$/, "").trim().slice(0, 60) || undefined;
    const open = (t: HelpTarget) => ctx.ui.navigate(topicPath(t.topic, t.section, t.from, t.from ? pageTitle() : undefined));

    // The viewer: from now on ctx.help.open(topic, section) anywhere (a page's Help link, the top bar, a command) shows the topic here.
    const viewer = help.registerViewer(open);

    const page = (props: Parameters<Parameters<typeof ctx.ui.registerRoute>[0]["mount"]>[0]) => {
      const topic = props.route.params.topic;
      const section = props.route.query.get("s") ?? undefined;
      return mountApp(props, () => h(HelpApp, {
        help, nav: { go: (p: string) => ctx.ui.navigate(p), base: baseOf() }, pages: navPages(document, baseOf()),
        route: { ...(topic ? { topic } : {}), ...(section && ID.test(section) ? { section } : {}), ...(sitePath(props.route.query.get("from")) ? { from: sitePath(props.route.query.get("from"))! } : {}), ...(props.route.query.get("page") ? { page: props.route.query.get("page")!.slice(0, 60) } : {}), ...(props.route.query.get("q") ? { q: props.route.query.get("q")!.slice(0, 80) } : {}) },
      }));
    };
    const routes = [ctx.ui.registerRoute({ path: "/help", mount: page }), ctx.ui.registerRoute({ path: "/help/:topic", mount: page })];

    const nav = ctx.ui.registerNav({ id: "nebula.help.nav", title: "Help", route: "/help", icon: "help", order: 95, section: "Workspace" });

    // Help for the page the person is on: the topic whose routes match it, else the index.
    const openHere = () => { const t = help.forRoute(); help.open(t?.id); };
    const cmd = ctx.ui.registerCommand({ id: "nebula.help.open", title: "Help: open for this page", keywords: ["help", "guide", "tour", "video", "docs", "how to", "?"], run: openHere });

    // `?` opens help. Only when nothing that takes text has the focus: the page body or a plain control of the shell. Anything inside
    // a page or dialog is in a closed root and shows up as its host, so those are left alone (typing "?" in a search box must type it).
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "?" || e.ctrlKey || e.metaKey || e.altKey || e.defaultPrevented) return;
      const a = document.activeElement;
      if (a && a !== document.body && !(a instanceof HTMLButtonElement || a instanceof HTMLAnchorElement)) return;
      if (a instanceof HTMLButtonElement && a.closest("[data-extension]")) return;
      if (document.querySelector("[data-nebula-dialog], [data-nebula-confirm]")) return;
      e.preventDefault();
      openHere();
    };
    document.addEventListener("keydown", onKey);

    // The page as commands (docs/AUTOMATION.md): all read-only.
    const act = <I,>(id: string, description: string, schema: Record<string, unknown>, run: (i: I) => unknown) =>
      ctx.agent.registerAction({ id, title: description, description, schema: { type: "object", additionalProperties: false, properties: {}, ...schema }, safe: true, run: async (i: I) => run(i) });
    const actions = [
      act<{ topic?: string; section?: string }>("open", "Open a help topic (and a section of it). Without a topic: help for the current page.",
        { properties: { topic: { type: "string", pattern: "^[a-z][a-z0-9-]{0,40}$" }, section: { type: "string", pattern: "^[a-z][a-z0-9-]{0,40}$" } } },
        (i) => { if (i.topic) return { opened: help.open(i.topic, i.section) }; openHere(); return { opened: true }; }),
      act("topics", "List the help topics: id, title, the pages each explains and its sections and videos.", {},
        () => help.topics().map((t) => ({ id: t.id, title: t.title, routes: t.routes, sections: t.sections.map((s) => s.id), videos: t.videos.map((v) => v.title) }))),
      act<{ q: string }>("search", "Search the help pages for words; opens the help page with the search filled in.", { required: ["q"], properties: { q: { type: "string", minLength: 1, maxLength: 80 } } },
        (i) => { ctx.ui.navigate("/help?q=" + encodeURIComponent(i.q)); return { q: i.q }; }),
    ];

    return { dispose() { document.removeEventListener("keydown", onKey); [viewer, cmd, nav, ...routes, ...actions].forEach((d) => { try { d.dispose(); } catch { /* ignore */ } }); } };
  },
});
