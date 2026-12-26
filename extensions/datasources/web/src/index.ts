import { defineExtension } from "@nebula/sdk";
import { h } from "preact";
import { mountApp } from "../../../_shared/src/mount";
import { createApi } from "./api";
import { AdminGate, DatasourcesPage } from "./app";
import { stashPrefill } from "./prefill";
import { brief, createService } from "./service";

const PAGE = "/settings/datasources";
const OLD_PAGE = "/admin/datasources"; // the route of the screen before it became an extension: it redirects
const str = (maxLength: number) => ({ type: "string", minLength: 1, maxLength });
const idProp = { id: str(200) };

export default defineExtension({
  activate(ctx) {
    const api = createApi((p, init) => ctx.api.fetch(p, init));
    const svc = createService(api);

    ctx.ui.registerRoute({
      path: PAGE,
      mount: (props) => mountApp(props, () => h(AdminGate, { api, children: h(DatasourcesPage, { api }) })),
    });
    ctx.ui.registerRoute({ path: OLD_PAGE, mount: () => { ctx.ui.navigate(PAGE + location.search, { replace: true }); } });
    ctx.ui.registerNav({ id: "datasources", title: "Data sources", route: PAGE, icon: "layers", order: 905, section: "Settings" });
    ctx.ui.registerCommand({ id: "open", title: "Data sources: open", keywords: ["connections", "opensearch", "prometheus", "clickhouse"], run: () => ctx.ui.navigate(PAGE) });

    // The page's operations as actions, so they appear as ext.nebula.datasources.* commands (docs/AUTOMATION.md). Only the read-only test is
    // `safe`; everything else is confirmed by a person. No input has a field for a credential: a person types them into the redacted form.
    const act = <I,>(id: string, description: string, schema: Record<string, unknown>, run: (i: I) => unknown | Promise<unknown>, safe = false) =>
      ctx.agent.registerAction({ id, title: description, description, schema: { type: "object", additionalProperties: false, properties: {}, ...schema }, safe, run: async (i: I) => run(i) });
    const register = () => [
      act<{ name: string; type: string; config?: Record<string, unknown>; default?: boolean; askPerson?: boolean }>("create",
        "Create a data source of a type (see /v1/datasource-types). config follows the type's configSchema. This command has no field for credentials (they would enter the transcript): with askPerson:true the add form opens pre-filled and a person checks the address and types them into the redacted form; without it only types that need no credential can be created.",
        { required: ["name", "type"], properties: { name: str(200), type: str(100), config: { type: "object" }, default: { type: "boolean" }, askPerson: { type: "boolean" } } },
        async (i) => {
          if (i.askPerson === true) {
            stashPrefill({ type: i.type, name: i.name, config: i.config ?? {}, default: i.default === true });
            ctx.ui.navigate(PAGE + "?add=1"); // the form reads the hand-off once; nothing about it is in the URL
            return { status: "awaiting_user", message: "The add form is open with the name and settings filled in. The person must check the address, type the credentials and press the button." };
          }
          return brief(await svc.create({ name: i.name, type: i.type, config: i.config ?? {}, ...(i.default ? { default: true } : {}) }));
        }),
      act<{ id: string; name?: string; config?: Record<string, unknown>; default?: boolean; removeStored?: string[] }>("update",
        "Change a data source: name, config (replaces the whole config) or default. removeStored lists stored credential fields to delete. A script or agent cannot set a credential: a person types it into the redacted edit form.",
        { required: ["id"], properties: { ...idProp, name: str(200), config: { type: "object" }, default: { type: "boolean" }, removeStored: { type: "array", maxItems: 20, items: { type: "string", minLength: 1, maxLength: 100 } } } },
        async (i) => {
          const { id, removeStored, ...body } = i;
          return brief(await svc.update(id, { ...body, ...(removeStored?.length ? { secrets: Object.fromEntries(removeStored.map((f) => [f, null])) } : {}) }));
        }),
      act<{ id: string }>("set-default", "Make a data source the default of its type (used when a query names no data source).", { required: ["id"], properties: idProp }, async (i) => brief(await svc.setDefault(i.id))),
      act<{ id: string }>("test", "Test the connection of a saved data source.", { required: ["id"], properties: idProp }, (i) => svc.test(i.id), true),
      act<{ id: string }>("delete", "Delete a data source. Destructive: dashboards and saved queries that use it stop working.", { required: ["id"], properties: idProp }, (i) => svc.remove(i.id)),
    ];
    // Only administrators are offered the commands (the server decides; an admin-only read answers 403 to anyone else), so a viewer's page
    // context does not list commands that can only fail. The page itself shows its own notice (AdminGate).
    const disposables: { dispose(): void }[] = [];
    let gone = false;
    void api.get("/v1/store/policy").then(() => { if (!gone) disposables.push(...register()); }, () => { /* not an administrator: no commands */ });
    return { dispose() { gone = true; for (const d of disposables) d.dispose(); } };
  },
});
