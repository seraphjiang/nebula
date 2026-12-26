// Settings (admin): Extensions, Data sources, Workspace, and a slot for pages that extensions contribute.
// The extension manager itself (install, approve, policy, uninstall) stays in the shell: this page embeds the same screen, so
// every button goes through the command registry (extension.*). Data sources are managed by a required core extension (X19): the tab
// links to its page when it is installed, otherwise it says to install it. Extensions add their own settings pages with a nav entry
// whose section is "Settings".
import { useMemo } from "preact/hooks";
import { Button, EmptyState, PageHeader, Table, Tabs } from "@nebula/ui";
import type { Api } from "./api";
import { AdminExtensions } from "./admin";
import { Alert, Loading, useAsync } from "./kit";
import { ops } from "./ops";
import { getCommands } from "../automation/instance";

const DATASOURCES_PAGE = "/settings/datasources";
export interface SettingsEntry { title: string; route: string; ext: string }
interface Props { api: Api; tenant?: string; user: { id: string; name?: string; roles: string[]; scopes?: string[] }; navigate(to: string): void; entries: SettingsEntry[] }

function GoButton(p: { path: string; testid: string; children: string }) {
  return <Button data-testid={p.testid} data-nebula-command="nav.go" onClick={() => { getCommands().ui("nav.go", { path: p.path }).catch(() => {}); }}>{p.children}</Button>;
}

function Workspace(p: Props) {
  const o = useMemo(() => ops(p.api), [p.api]);
  const info = useAsync(async () => {
    const [exts, ds] = await Promise.all([o.extensions(), p.api.get<{ items: unknown[] }>("/v1/datasources", { limit: 200 })]);
    return { extensions: exts.length, pending: exts.filter((e) => e.policy === "blocked" || (e.pendingPermissions?.length ?? 0) > 0).length, datasources: ds.items.length };
  }, []);
  const rows: [string, string][] = [["Workspace", p.tenant ?? "unknown"], ["Signed in as", p.user.name || p.user.id], ["Roles", p.user.roles.join(", ") || "none"], ["Scopes", (p.user.scopes ?? []).join(", ") || "none"]];
  if (info.data) rows.push(["Installed extensions", String(info.data.extensions)], ["Waiting for an admin decision", String(info.data.pending)], ["Data sources", String(info.data.datasources)]);
  return (
    <div data-testid="settings-workspace">
      {info.error && <Alert>{info.error}</Alert>}
      {info.loading && !info.data && <Loading rows={2} />}
      <div class="nbv-wrap"><Table caption="Workspace">
        <thead><tr><th scope="col">Setting</th><th scope="col">Value</th></tr></thead>
        <tbody>{rows.map(([k, v]) => <tr key={k}><th scope="row">{k}</th><td>{v}</td></tr>)}</tbody>
      </Table></div>
      <p class="nbv-muted">Read only. Workspace configuration is changed with the configuration API or file (docs/CONFIG.md).</p>
    </div>
  );
}

/** The API tokens tab is its own lazy chunk (tokens.tsx), loaded only when the tab is opened. */
function TokensTab(p: Props) {
  const m = useAsync(() => import("./tokens"), []);
  if (m.error) return <Alert>{m.error}</Alert>;
  if (!m.data) return <Loading rows={2} />;
  const T = m.data.Tokens;
  return <T api={p.api} scopes={p.user.scopes ?? []} isAdmin />;
}

export function Settings(p: Props) {
  const initial = (() => { try { const t = new URL(location.href).searchParams.get("tab"); return t && ["extensions", "datasources", "workspace", "tokens", "more"].includes(t) ? t : "extensions"; } catch { return "extensions"; } })();
  return (
    <div class="nbv" data-view="settings">
      <PageHeader title="Settings" description="Administer this workspace: install and approve extensions, connect data sources. People turn on the approved extensions under My extensions." />
      <Tabs label="Settings" defaultValue={initial} tabs={[
        { id: "extensions", label: "Extensions", content: <AdminExtensions api={p.api} embedded /> },
        { id: "datasources", label: "Data sources", content: (
          <div data-testid="settings-datasources">
            {p.entries.some((e) => e.route === DATASOURCES_PAGE)
              ? <><p>Connections to OpenSearch, Prometheus, ClickHouse and other systems are managed on their own page.</p>
                <GoButton path={DATASOURCES_PAGE} testid="settings-open-datasources">Open data sources</GoButton></>
              : <p data-testid="settings-datasources-missing">Install the Datasources extension to manage data sources.</p>}
          </div>) },
        { id: "workspace", label: "Workspace", content: <Workspace {...p} /> },
        { id: "more", label: "From extensions", content: p.entries.length === 0
          ? <EmptyState icon="puzzle" title="No extension settings pages" description="An extension adds a page here with a navigation entry whose section is Settings." />
          : <ul data-testid="settings-extension-pages">{p.entries.map((e) => <li key={e.ext + e.route}><a href={e.route} data-testid={`settings-page-${e.ext}`} data-nebula-command="nav.go"
              onClick={(ev) => { ev.preventDefault(); getCommands().ui("nav.go", { path: e.route }).catch(() => {}); }}>{e.title}</a> <span class="nbv-muted">{e.ext}</span></li>)}</ul> },
        { id: "tokens", label: "API tokens", content: <TokensTab {...p} /> },
      ]} />
    </div>
  );
}
