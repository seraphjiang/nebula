// Settings (admin): one hub with grouped sections, a section list on the left and the section on the right (X25.10).
//   You: Account. Access: API tokens. Interface: Appearance and density. Workspace: Agent provider, Workspace overview, From extensions.
// Data sources and extensions are not repeated here: they are their own destinations in the navigation (the Workspace overview links to them).
// Extensions add their own settings pages with a nav entry whose section is "Settings". Every section says in plain words when something
// is unavailable on this server build.
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { Badge, Button, EmptyState, Input, PageHeader } from "@nebula/ui";
import { ApiError, type Api } from "./api";
import type { HelpApi } from "@nebula/sdk";
import { ShellHelpLink } from "./helplink";
import { Alert, Loading, useAsync } from "./kit";
import { LoadError } from "./loaderror";
import { ops } from "./ops";
import { ago, anchorText, brokenText, checkAudit, type AuditResult } from "./audit";
import { getCommands } from "../automation/instance";

const DATASOURCES_PAGE = "/settings/datasources";
export interface SettingsEntry { title: string; route: string; ext: string }
interface Props { /** emits an event on the shell bus (the settings form announces <id>.settings.changed) */ emit?(topic: string, v: unknown): void; help?: () => HelpApi | undefined; api: Api; tenant?: string; user: { id: string; name?: string; roles: string[]; scopes?: string[] }; navigate(to: string): void; entries: SettingsEntry[] }

const go = (path: string) => { getCommands().ui("nav.go", { path }).catch(() => {}); };
const run = (id: string, input: Record<string, unknown>) => { getCommands().ui(id, input).catch(() => {}); };

function GoLink(p: { path: string; testid?: string; children: string }) {
  return <a class="nb-link" href={p.path} data-testid={p.testid} data-nebula-command="nav.go" onClick={(e) => { e.preventDefault(); go(p.path); }}>{p.children}</a>;
}

function Facts(p: { rows: [string, preact.ComponentChildren][]; testid?: string }) {
  return <dl class="nbv-facts" data-testid={p.testid}>{p.rows.map(([k, v]) => <div key={k}><dt>{k}</dt><dd>{v}</dd></div>)}</dl>;
}

const SCOPE_HELP: [string, string][] = [["read", "Open dashboards, saved queries and data source lists."], ["query", "Run queries against data sources."], ["write", "Create and change dashboards, saved queries and data."], ["agent", "Use the assistant and its tools."], ["admin", "Manage extensions, data sources, tokens and workspace settings."]];
// ---- You: Account
function Account(p: Props) {
  const roles = p.user.roles.join(", ") || "none";
  return (
    <div data-testid="settings-account">
      <Facts rows={[["Name", p.user.name || p.user.id], ["Sign-in id", p.user.id], ["Workspace", p.tenant ?? "unknown"], ["Roles", roles], ["Scopes", (p.user.scopes ?? []).join(", ") || "none"]]} />
      <h3 class="nbv-h3">What your scopes allow</h3>
      <ul class="nbv-scopes" data-testid="settings-scope-help">
        {SCOPE_HELP.filter(([k]) => (p.user.scopes ?? []).includes(k) || (p.user.scopes ?? []).includes("admin")).map(([k, v]) => <li key={k}><code>{k}</code> {v}</li>)}
      </ul>
      <p class="nbv-muted">Roles and scopes are set by your identity provider or the workspace configuration, so they cannot be edited here.</p>
      <h3 class="nbv-h3">Related pages</h3>
      <ul class="nbv-links" data-testid="settings-related">
        <li><GoLink path="/me/extensions" testid="settings-open-mine">My extensions</GoLink><span class="nbv-muted">Turn on the extensions you want.</span></li>
        <li><GoLink path="/admin/extensions" testid="settings-open-extensions-acct">Extensions</GoLink><span class="nbv-muted">Install, approve and set policy.</span></li>
        {p.entries.some((e) => e.route === DATASOURCES_PAGE) && <li><GoLink path={DATASOURCES_PAGE}>Data sources</GoLink><span class="nbv-muted">Connections, health and defaults.</span></li>}
        <li><GoLink path="/migrate">Migration</GoLink><span class="nbv-muted">Move data and dashboards in from another system.</span></li>
      </ul>
    </div>
  );
}

// ---- Interface: appearance and density (this browser only)
const readMode = () => { try { const v = localStorage.getItem("nebula.theme"); return v === "light" || v === "dark" ? v : "system"; } catch { return "system"; } };
const readDensity = () => document.documentElement.dataset.density === "compact" || document.documentElement.dataset.density === "comfortable" ? document.documentElement.dataset.density : "default";
function Choice(p: { label: string; hint: string; value: string; options: [string, string][]; onPick(v: string): void; testid: string }) {
  return (
    <fieldset class="nbv-choice" data-testid={p.testid}>
      <legend>{p.label}</legend>
      <div class="nbv-seg" role="group" aria-label={p.label}>
        {p.options.map(([v, l]) => <button key={v} type="button" class="nbv-segbtn" aria-pressed={p.value === v} data-testid={`${p.testid}-${v}`} onClick={() => p.onPick(v)}>{l}</button>)}
      </div>
      <span class="nbv-muted">{p.hint}</span>
    </fieldset>
  );
}
function Appearance() {
  const [mode, setMode] = useState(readMode());
  const [density, setDensity] = useState(readDensity());
  return (
    <div data-testid="settings-appearance">
      <Choice testid="set-mode" label="Colour scheme" hint="Follow the system, or always light or dark." value={mode} options={[["system", "System"], ["light", "Light"], ["dark", "Dark"]]}
        onPick={(v) => { setMode(v); run("theme.mode", { mode: v }); }} />
      <Choice testid="set-density" label="Density" hint="Explorer, Metrics, Traces and Dashboards: Default is tight (many rows and panels on a screen), Compact is about 15 percent tighter still, Comfortable gives them more air. Phones always keep the roomy layout." value={density} options={[["default", "Default"], ["compact", "Compact"], ["comfortable", "Comfortable"]]}
        onPick={(v) => { setDensity(v); run("density.set", { density: v }); }} />
      <p class="nbv-muted">These choices are stored in this browser only. The same two switches are in the theme menu in the top bar.</p>
    </div>
  );
}

// ---- Workspace: agent provider
interface Provider { provider: string; model: string; baseUrl?: string; keyStored: boolean; ready: boolean; problem?: string }
function AgentProvider(p: Props) {
  const prov = useAsync(() => p.api.get<Provider>("/v1/agent/provider").catch((e) => { if (e instanceof ApiError && (e.status === 501 || e.status === 404)) return null; throw e; }), []);
  const [key, setKey] = useState("");
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState<string>();
  const [err, setErr] = useState<string>();
  const hold = useRef(0);
  const save = async (remove: boolean) => {
    setBusy(true); setErr(undefined); setMsg(undefined);
    try {
      if (remove) await p.api.request("DELETE", "/v1/agent/provider/key"); else await p.api.request("PUT", "/v1/agent/provider/key", { body: { apiKey: key } });
      setKey(""); setMsg(remove ? "The stored key was removed." : "The key was stored. It is never shown again."); hold.current++; prov.reload();
    } catch (e) { setErr(e instanceof ApiError ? e.message + (e.hint ? " " + e.hint : "") : String(e)); } finally { setBusy(false); }
  };
  if (prov.error) return <div data-testid="settings-agent"><LoadError a={prov} /></div>;
  if (prov.loading && prov.data === undefined) return <Loading rows={2} />;
  if (!prov.data) return <div data-testid="settings-agent"><EmptyState icon="sparkles" title="The assistant is not available on this server" description="This build does not include the model provider settings. Nothing here needs your attention." /></div>;
  const d = prov.data;
  return (
    <div data-testid="settings-agent">
      <Facts rows={[["Status", d.ready ? <Badge tone="success">Ready</Badge> : <Badge tone="warning">Not ready</Badge>], ["Provider", d.provider || "none chosen"], ["Model", d.model || "none"], ["Server address", d.baseUrl || "provider default"], ["API key", d.keyStored ? "stored in the vault" : "not stored"]]} />
      {!d.ready && <Alert tone="info">The assistant cannot answer yet{d.problem ? ` (${d.problem.replace(/_/g, " ")})` : ""}. {d.provider ? "Store an API key below." : "Choose a provider in the workspace configuration (agent.provider), then store its key here."}</Alert>}
      {msg && <Alert tone="info">{msg}</Alert>}{err && <Alert>{err}</Alert>}
      <form class="nbv-key" data-nebula-redact="" onSubmit={(e) => { e.preventDefault(); if (key.length >= 8) void save(false); }}>
        <Input label="API key" type="password" autocomplete="new-password" value={key} data-testid="agent-key" hint="Write only: stored encrypted in the vault, never shown again." onInput={(e) => setKey((e.target as HTMLInputElement).value)} />
        <Button type="submit" disabled={busy || key.length < 8} data-testid="agent-key-save">{d.keyStored ? "Replace key" : "Store key"}</Button>
        {d.keyStored && <Button variant="outline" type="button" disabled={busy} data-testid="agent-key-remove" onClick={() => void save(true)}>Remove key</Button>}
      </form>
    </div>
  );
}

// ---- Security row (X25.p22-6): the state of the audit chain, from one check when the page opens
function SecurityRow(p: { api: Api }) {
  const [r, setR] = useState<AuditResult | null>(null);
  const [busy, setBusy] = useState(false);
  const [, tick] = useState(0);
  const hm = (t: string) => new Date(t).toLocaleTimeString([], { timeStyle: "short" }), nx = r?.ok && Date.parse(r.audit.nextCheckAt ?? "") > Date.now() ? r.audit.nextCheckAt : "";
  const run1 = (fresh: boolean) => { setBusy(true); void checkAudit(p.api, fresh).then((x) => { setR(x); setBusy(false); }); };
  useEffect(() => { run1(false); const t = setInterval(() => tick((n) => n + 1), 30000); return () => clearInterval(t); }, []);
  return (
    <div data-testid="settings-security">
      {!r && <p class="nbv-muted">Checking the audit log.</p>}
      {r?.ok && <>
        <p data-testid="settings-audit-state" data-state={r.audit.state}><strong>{r.audit.state === "ok" ? "Sound" : "Broken"}.</strong> {r.audit.state === "ok" ? "The audit log chain checks out." : brokenText(r.audit)} <span data-testid="settings-audit-when" title={new Date(r.audit.checkedAt).toLocaleString()}>{nx ? `Showing the check from ${hm(r.audit.checkedAt)};` : `Checked ${ago(r.audit.checkedAt)}.`}</span>{nx && <span data-testid="settings-audit-next"> a new check can run {hm(nx) === hm(r.audit.checkedAt) ? "in a few seconds" : `from ${hm(nx)}`}.</span>}</p>
        <p class="nbv-muted" data-testid="settings-audit-anchor">{anchorText(r.audit)}</p>
      </>}
      {r && !r.ok && <p role="alert" data-testid="settings-audit-error">{r.text}</p>}
      <Button variant="outline" disabled={busy} onClick={() => run1(true)} data-testid="settings-audit-again">Check now</Button>
    </div>
  );
}

// ---- Workspace overview (links, no repeated management)
function Overview(p: Props) {
  const o = useMemo(() => ops(p.api), [p.api]);
  const info = useAsync(async () => {
    const [exts, ds] = await Promise.all([o.extensions(), p.api.get<{ items: unknown[] }>("/v1/datasources", { limit: 200 })]);
    return { extensions: exts.length, pending: exts.filter((e) => e.policy === "blocked" || (e.pendingPermissions?.length ?? 0) > 0).length, datasources: ds.items.length };
  }, []);
  const hasDs = p.entries.some((e) => e.route === DATASOURCES_PAGE);
  return (
    <div data-testid="settings-workspace">
      {info.error && <Alert>{info.error}</Alert>}
      {info.loading && !info.data && <Loading rows={2} />}
      {info.data && <Facts rows={[
        ["Workspace", p.tenant ?? "unknown"],
        ["Installed extensions", <>{info.data.extensions} <GoLink path="/admin/extensions" testid="settings-open-extensions">Manage</GoLink></>],
        ["Waiting for an admin decision", String(info.data.pending)],
        ["Data sources", <>{info.data.datasources} {hasDs ? <GoLink path={DATASOURCES_PAGE} testid="settings-open-datasources">Manage</GoLink> : <span class="nbv-muted" data-testid="settings-datasources-missing">Install the Datasources extension to manage them.</span>}</>],
      ]} />}
      <h3 class="nbv-h3">Security</h3>
      <SecurityRow api={p.api} />
      <p class="nbv-muted">Workspace-wide policy (single sign-on, retention, limits) is set with the configuration API or file (docs/CONFIG.md); it is not editable from the browser.</p>
    </div>
  );
}

function FromExtensions(p: Props) {
  return p.entries.length === 0
    ? <EmptyState icon="puzzle" title="No extension settings pages" description="An extension adds a page here with a navigation entry whose section is Settings." />
    : <ul data-testid="settings-extension-pages">{p.entries.map((e) => <li key={e.ext + e.route}><a class="nb-link" href={e.route} data-testid={`settings-page-${e.ext}`} data-nebula-command="nav.go"
        onClick={(ev) => { ev.preventDefault(); go(e.route); }}>{e.title}</a> <span class="nbv-muted">{e.ext}</span></li>)}</ul>;
}

/** The API tokens section is its own lazy chunk (tokens.tsx), loaded only when it is opened. */
function TokensTab(p: Props) {
  const m = useAsync(() => import("./tokens"), []);
  if (m.error) return <LoadError a={m} />;
  if (!m.data) return <Loading rows={2} />;
  const T = m.data.Tokens;
  return <T api={p.api} scopes={p.user.scopes ?? []} isAdmin />;
}

/** Extension settings (G9.2) is its own lazy chunk (extsettings.tsx), loaded only when it is opened. */
function ExtSettingsTab(p: Props) {
  const m = useAsync(() => import("./extsettings"), []);
  if (m.error) return <LoadError a={m} />;
  if (!m.data) return <Loading rows={2} />;
  const E = m.data.ExtSettings;
  return <E api={p.api} isAdmin emit={p.emit} />;
}

/** Export and import of the objects of a kind (G10.3b) is its own lazy chunk (objects.tsx), loaded only when the tab is opened. */
function ObjectsTab(p: Props) {
  const m = useAsync(() => import("./objects"), []);
  if (m.error) return <LoadError a={m} />;
  if (!m.data) return <Loading rows={2} />;
  const O = m.data.ObjectsTransfer;
  return <O api={p.api} />;
}

interface Section { id: string; group: string; label: string; title: string; hint: string; render(p: Props): preact.ComponentChildren }
export const SECTIONS: Section[] = [
  { id: "account", group: "You", label: "Account", title: "Your account", hint: "Who you are signed in as and what you can do.", render: (p) => <Account {...p} /> },
  { id: "tokens", group: "Access", label: "API tokens", title: "API tokens", hint: "For scripts, the CLI and MCP clients.", render: (p) => <TokensTab {...p} /> },
  { id: "appearance", group: "Interface", label: "Appearance and density", title: "Appearance and density", hint: "How this browser shows Nebula.", render: () => <Appearance /> },
  { id: "agent", group: "Workspace", label: "Agent provider", title: "Agent provider", hint: "The model provider the assistant uses in this workspace.", render: (p) => <AgentProvider {...p} /> },
  { id: "workspace", group: "Workspace", label: "Workspace", title: "Workspace", hint: "A summary, with links to where each part is managed.", render: (p) => <Overview {...p} /> },
  { id: "extsettings", group: "Workspace", label: "Extension settings", title: "Extension settings", hint: "The settings installed extensions declare: defaults, and who can change each.", render: (p) => <ExtSettingsTab {...p} /> },
  { id: "objects", group: "Workspace", label: "Export and import", title: "Export and import", hint: "Save the objects of an extension to a file, or bring a file back in, in pages.", render: (p) => <ObjectsTab {...p} /> },
  { id: "more", group: "Workspace", label: "From extensions", title: "From extensions", hint: "Settings pages that installed extensions add.", render: (p) => <FromExtensions {...p} /> },
];
const LEGACY: Record<string, string> = { datasources: "workspace" }; // the old Data sources tab is gone (its own page is in the navigation)

export function Settings(p: Props) {
  const initial = (() => { try { const t = new URL(location.href).searchParams.get("tab") ?? ""; const id = (Object.hasOwn(LEGACY, t) ? LEGACY[t] : undefined) ?? t; return SECTIONS.some((s) => s.id === id) ? id : SECTIONS[0]!.id; } catch { return SECTIONS[0]!.id; } })();
  const [cur, setCur] = useState(initial);
  const refs = useRef<Record<string, HTMLButtonElement | null>>({});
  const sec = SECTIONS.find((s) => s.id === cur)!;
  const pick = (id: string) => { setCur(id); try { const u = new URL(location.href); u.searchParams.set("tab", id); history.replaceState(history.state, "", u); dispatchEvent(new Event("nebula:address")); } catch { /* no history */ } };
  const onKey = (e: KeyboardEvent) => {
    const i = SECTIONS.findIndex((s) => s.id === cur), d = e.key === "ArrowDown" ? 1 : e.key === "ArrowUp" ? -1 : 0;
    if (!d) return; e.preventDefault();
    const n = SECTIONS[(i + d + SECTIONS.length) % SECTIONS.length]!; pick(n.id); refs.current[n.id]?.focus();
  };
  let last = "";
  // Release version x.y.z, a small muted line; a server without the endpoint (or a failure) just shows nothing.
  const ver = useAsync(() => p.api.get<{ version?: string }>("/v1/version").catch(() => null), []);
  const version = ver.data?.version;
  return (
    <div class="nbv" data-view="settings">
      <PageHeader title="Settings" description="Your account, API tokens, appearance, the assistant and the workspace. Install and approve extensions under Extensions." actions={<ShellHelpLink help={p.help} topic="settings" section="account" />} />
      <div class="nbv-hub">
        <div role="tablist" aria-label="Settings" aria-orientation="vertical" class="nbv-hubnav" onKeyDown={onKey}>
          {SECTIONS.flatMap((s) => {
            const out: preact.ComponentChildren[] = [];
            if (s.group !== last) { last = s.group; out.push(<div class="nbv-hubgroup" aria-hidden="true" key={"g" + s.group}>{s.group}</div>); }
            out.push(<button key={s.id} ref={(el) => { refs.current[s.id] = el; }} role="tab" id={`stab-${s.id}`} aria-selected={cur === s.id} aria-controls="settings-panel" tabIndex={cur === s.id ? 0 : -1}
              class="nbv-hubtab" data-testid={`settings-tab-${s.id}`} onClick={() => pick(s.id)}>{s.label}</button>);
            return out;
          })}
        </div>
        <section role="tabpanel" id="settings-panel" aria-labelledby={`stab-${cur}`} class="nbv-hubpanel" data-section={cur}>
          <h2 class="nbv-hubtitle">{sec.title}</h2>
          <p class="nbv-muted nbv-hubhint">{sec.hint}</p>
          {sec.render(p)}
        </section>
      </div>
      {version && <p class="nbv-muted" data-testid="settings-version">Nebula version {version}</p>}
    </div>
  );
}
