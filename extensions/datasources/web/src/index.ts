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

/** Credentials must never travel through a scripted command: its input lands in an agent transcript, tool-call logs and approval diffs. */
function refuseLiteralSecrets(secrets: unknown): void {
  if (secrets && typeof secrets === "object" && Object.values(secrets as Record<string, unknown>).some((v) => v !== null)) {
    throw new Error("secrets_not_allowed: credentials cannot be passed by a script or agent (they would end up in the transcript). Use secretsFromUser:true so a person types them into the redacted form, or remove one with {field: null}.");
  }
}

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
    ctx.ui.registerCommand({ id: "nebula.datasources.open", title: "Data sources: open", keywords: ["connections", "opensearch", "prometheus", "clickhouse"], run: () => ctx.ui.navigate(PAGE) });

    // The page's operations as actions, so they appear as ext.nebula.datasources.* commands (docs/AUTOMATION.md). Only the read-only test is
    // `safe`; everything else is confirmed by a person. No input carries a credential: a person types them into the redacted form.
    const act = <I,>(id: string, description: string, schema: Record<string, unknown>, run: (i: I) => unknown | Promise<unknown>, safe = false) =>
      ctx.agent.registerAction({ id, title: description, description, schema: { type: "object", additionalProperties: false, properties: {}, ...schema }, safe, run: async (i: I) => run(i) });
    const disposables = [
      act<{ name: string; type: string; config?: Record<string, unknown>; default?: boolean; secrets?: Record<string, unknown>; secretsFromUser?: boolean }>("create",
        "Create a data source of a type (see /v1/datasource-types). config follows the type's configSchema. Credentials are never accepted from scripts or agents: pass secretsFromUser:true and a person types them into the redacted form that opens. A workspace can have many per type; the first one is the default.",
        { required: ["name", "type"], properties: { name: str(200), type: str(100), config: { type: "object" }, default: { type: "boolean" }, secretsFromUser: { type: "boolean" },
          secrets: { type: "object", description: "Never accepted: credentials are typed by a person." } } },
        async (i) => {
          refuseLiteralSecrets(i.secrets);
          if (i.secretsFromUser === true) {
            stashPrefill({ type: i.type, name: i.name, config: i.config ?? {}, default: i.default === true });
            ctx.ui.navigate(PAGE + "?add=1"); // the form reads the hand-off once; nothing about it is in the URL
            return { status: "awaiting_user", message: "The add form is open with the name and settings filled in. The person must check the address, type the credentials and press the button." };
          }
          return brief(await svc.create({ name: i.name, type: i.type, config: i.config ?? {}, ...(i.default ? { default: true } : {}) }));
        }),
      act<{ id: string; name?: string; config?: Record<string, unknown>; default?: boolean; secrets?: Record<string, unknown> }>("update",
        "Change a data source: name, config (replaces the whole config) or default. A script or agent may remove a stored secret (secrets: {field: null}) but cannot set one: credentials are typed into the redacted edit form by a person.",
        { required: ["id"], properties: { ...idProp, name: str(200), config: { type: "object" }, default: { type: "boolean" }, secrets: { type: "object", description: "Only {field: null} (remove a stored secret) is accepted." } } },
        async (i) => { refuseLiteralSecrets(i.secrets); const { id, ...body } = i; return brief(await svc.update(id, body)); }),
      act<{ id: string }>("set-default", "Make a data source the default of its type (used when a query names no data source).", { required: ["id"], properties: idProp }, async (i) => brief(await svc.setDefault(i.id))),
      act<{ id: string }>("test", "Test the connection of a saved data source.", { required: ["id"], properties: idProp }, (i) => svc.test(i.id), true),
      act<{ id: string }>("delete", "Delete a data source. Destructive: dashboards and saved queries that use it stop working.", { required: ["id"], properties: idProp }, (i) => svc.remove(i.id)),
    ];
    return { dispose() { for (const d of disposables) d.dispose(); } };
  },
});
