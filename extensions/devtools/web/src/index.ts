import { defineExtension, type ExtensionContext } from "@nebula/sdk";
import { h } from "preact";
import { mountApp } from "../../../_shared/src/mount";
import { Gate, PANELS, loadExtensions, contributed, shellReady, type Panel } from "./app";
import { bundles, configRows, isError, type CfgEntry, type Res } from "./logic";
import { devtoolsOn, nebula } from "./nebula-api";
import { watchLongTasks, longTasks } from "./perf";

const panelEnum = { type: "string", enum: [...PANELS] };
const off = () => new Error("Developer tools are off or need an administrator (config ui.devtools.enabled)");

export default defineExtension({
  activate(ctx) {
    // window.nebula is published after the extensions are loaded (shell/app.ts), so everything that depends on it waits for the shell to report ready.
    const basePath = (document.querySelector('meta[name="nebula-base"]')?.getAttribute("content") ?? "").replace(/\/$/, "");
    // Dev mode: only `nebula dev` answers /__dev/status with {"dev":true}.
    const devP: Promise<boolean> = shellReady().then(() => (document.cookie.split("; ").includes("nebula-dev=1") ? fetch("/__dev/status", { credentials: "omit" }).then((r) => r.json()).then((j) => j?.dev === true, () => false) : false));
    // The page is always routable (a deep link says why it is empty); the nav entry, the commands and the page context exist only for administrators with devtools on.
    ctx.ui.registerRoute({ path: "/devtools", title: "Developer tools", mount: (props) => {
      const q = props.route.query.get("panel") as Panel | null;
      return mountApp(props, () => h(Gate, { ctx, base: basePath, devP, initial: q && PANELS.includes(q) ? q : "extensions" }));
    } });
    const disposables: { dispose(): void }[] = [];
    let gone = false;
    void devP.then(() => {
      if (gone || !devtoolsOn() || !nebula()?.automation.enabled) return;
      disposables.push(...register(ctx));
    });
    return { dispose() { gone = true; disposables.splice(0).forEach((d) => d.dispose()); } };
  },
});

function register(ctx: ExtensionContext): { dispose(): void }[] {
  {
    const lt = watchLongTasks();
    const navD = ctx.ui.registerNav({ id: "nebula.devtools.nav", title: "Developer tools", route: "/devtools", icon: "terminal", order: 90, section: "Developer" });
    const cmdD = ctx.ui.registerCommand({ id: "nebula.devtools.open", title: "Developer tools: open", keywords: ["debug", "requests", "commands", "config", "performance"], run: () => ctx.ui.navigate("/devtools") });

    // Read-only commands (ext.nebula.devtools.*) so a script or the agent can inspect Nebula without clicking: same data as the panels.
    const act = <I,>(id: string, description: string, schema: Record<string, unknown>, run: (i: I) => unknown | Promise<unknown>) =>
      ctx.agent.registerAction({ id, title: description, description, schema: { type: "object", additionalProperties: false, properties: {}, ...schema }, safe: true, run: async (i: I) => { if (!devtoolsOn()) throw off(); return run(i); } });
    const nb = () => nebula()!;
    const disp = [
      act<{ panel: Panel }>("open-panel", "Show one panel of the developer tools (extensions, commands, context, requests, performance, config, theme).", { required: ["panel"], properties: { panel: panelEnum } }, (i) => {
        if (!location.pathname.endsWith("/devtools")) ctx.ui.navigate("/devtools?panel=" + i.panel); else window.dispatchEvent(new CustomEvent("nebula-devtools-panel", { detail: i.panel }));
        return { panel: i.panel };
      }),
      act("extensions", "Installed extensions with state, policy, granted permissions, what each contributes (commands, tools, renderers, datasource types) and activation timing or error.", {}, async () => {
        const cmds = nb().commands.listAll(), t = new Map(nb().diagnostics.extensions().map((x) => [x.id, x]));
        return (await loadExtensions(ctx)).map((e) => ({ id: e.id, version: e.version, state: e.state, policy: e.policy, granted: e.grantedPermissions ?? [], pending: e.pendingPermissions ?? [], contributes: contributed(e, cmds), load: t.get(e.id) ?? null }));
      }),
      act<{ source?: string }>("commands", "The live command registry: id, description, scope, source, availability. Optionally only one source (shell or an extension id).", { properties: { source: { type: "string", maxLength: 128 } } },
        (i) => nb().commands.listAll().filter((c) => !i.source || c.source === i.source).map((c) => ({ id: c.id, description: c.description, source: c.source, scope: c.scope, destructive: c.destructive, available: c.available, allowed: c.allowed, reason: c.reason ?? null }))),
      act("run-history", "The last command runs: id, source (ui or automation), outcome. Never inputs.", {}, () => nb().commands.history()),
      act("page-context", "The current page context (window.nebula.page.describe()) and how many controls it redacted.", {}, () => {
        const c = nb().page.describe(); const ctrls = (c.visible?.controls ?? []) as { redacted?: boolean }[];
        return { redactedControls: ctrls.filter((x) => x.redacted).length, controls: ctrls.length, context: c };
      }),
      act<{ errorsOnly?: boolean; limit?: number }>("requests", "Recent API calls: method, path (query values removed), status, ms, request id, trace id, source. Newest first.", { properties: { errorsOnly: { type: "boolean" }, limit: { type: "integer", minimum: 1, maximum: 200 } } },
        (i) => nb().diagnostics.requests().slice().reverse().filter((r) => !i.errorsOnly || isError(r)).slice(0, i.limit ?? 50)),
      act("performance", "Boot timings, bundle sizes loaded by this page (from resource timing), long tasks and a JS memory estimate.", {}, () => {
        const nav = performance.getEntriesByType("navigation")[0] as PerformanceNavigationTiming | undefined, mem = (performance as unknown as { memory?: { usedJSHeapSize: number } }).memory;
        const bs = bundles(performance.getEntriesByType("resource") as unknown as Res[], location.origin).filter((b) => b.kind !== "api");
        const sum = (k: string) => bs.filter((b) => b.kind === k).reduce((a, b) => a + b.encoded, 0);
        return { boot: nav ? { responseEnd: Math.round(nav.responseEnd), domInteractive: Math.round(nav.domInteractive), load: Math.round(nav.loadEventEnd) } : null, bytes: { shell: sum("shell"), extension: sum("extension"), style: sum("style") },
          files: bs.slice(0, 20), longTasks: longTasks().length, jsHeapUsed: mem?.usedJSHeapSize ?? null, extensionLoad: nb().diagnostics.extensions() };
      }),
      act<{ prefix?: string; source?: string }>("config", "Effective configuration with the layer of each value (secrets redacted). Optional key text filter and layer (default, file, env, flag, tenant).", { properties: { prefix: { type: "string", maxLength: 128 }, source: { type: "string", enum: ["default", "file", "env", "flag", "tenant"] } } },
        async (i) => {
          const r = await ctx.api.fetch("/v1/config"); if (!r.ok) throw new Error("config: HTTP " + r.status);
          return configRows(((await r.json()) as { items: CfgEntry[] }).items, i.prefix ?? "", i.source ?? "").map((c) => ({ key: c.key, value: c.value, source: c.source, origin: c.origin ?? null, secret: c.secret }));
        }),
      act("theme", "The active theme, color mode and the themes available.", {}, () => ({ name: nb().theme.name, mode: document.documentElement.dataset.theme ?? "light", available: nb().theme.list().map((t) => t.id) })),
    ];
    return [lt, ...disp, navD, cmdD];
  }
}
