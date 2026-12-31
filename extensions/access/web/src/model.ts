import { heldBackText, rateLimited } from "../../../_shared/src/plain";
// The access model of the admin UI (X36.4): who holds what, derived only from what the list endpoints return (people, groups with members,
// roles, bindings, data sources). Pure functions, no DOM, no network, so the rules are unit tested (tests/ext/access.test.mjs).
// The rules mirror the server (core/server/auth/service.go effectiveQ, tenant.Principal): effective roles are the roles on the account, the
// bindings of the person and the bindings of the groups the person is in; scope `admin` implies read, write, query and agent but never
// `approve:auto` or `run`; a data source list with `*`, or admin, means every data source. The server decides; this only explains and
// keeps the screen from offering what the server would refuse.

export type Scope = "read" | "write" | "query" | "agent" | "admin" | "approve:auto" | "run";
export interface Person { id: string; username: string; roles: string[]; groups?: string[]; disabled?: boolean; external?: boolean; /** X25.p23-3: until when the sign-in is locked (UTC); only while the lock holds and only for a person this administrator may manage */ signInLockedUntil?: string }
export interface Group { id: string; name: string; source: "local" | "idp"; description?: string; memberCount: number; roles: string[]; members?: { id: string; name: string }[] }
export interface Role { name: string; scopes: string[]; datasources: string[]; builtin: boolean; bindings: number }
export interface Template { name: string; title: string; description: string; scopes: string[]; datasources: string[]; builtin: boolean }
export interface Binding { kind: "user" | "group"; principal: string; principalName?: string; role: string; createdBy?: string }
export interface AccType { name: string; title: string; actions: string[]; sharing: { everyone: string; groups: boolean; users: boolean } }
export interface Datasource { id: string; name?: string; type?: string }
export interface Directory { people: Person[]; groups: Group[]; roles: Role[]; templates: Template[]; bindings: Binding[]; types: AccType[]; datasources: Datasource[] }
export const emptyDirectory = (): Directory => ({ people: [], groups: [], roles: [], templates: [], bindings: [], types: [], datasources: [] });

export const SCOPES: Scope[] = ["read", "write", "query", "agent", "admin", "approve:auto", "run"];
const IMPLIED_BY_ADMIN: Scope[] = ["read", "write", "query", "agent", "admin"];
/** The scopes that need to be held explicitly: admin does not carry them, so a control that hands them on is shown only to someone who holds them. */
export const EXPLICIT: Scope[] = ["approve:auto", "run"];

export interface CapInfo { scope: Scope; short: string; label: string; plain: string; risky?: boolean }
export const CAPS: CapInfo[] = [
  { scope: "read", short: "See", label: "See shared content", plain: "Look at dashboards, saved searches and other shared content." },
  { scope: "write", short: "Change", label: "Change shared content", plain: "Create and edit shared content that is not their own.", risky: true },
  { scope: "query", short: "Query", label: "Query data", plain: "Run queries on the data sources they are allowed to use." },
  { scope: "agent", short: "Assistant", label: "Use the assistant", plain: "Ask the AI assistant questions; it works with their access." },
  { scope: "admin", short: "Admin", label: "Administer the workspace", plain: "Everything: people, access, extensions, data sources and settings.", risky: true },
  { scope: "approve:auto", short: "Auto-approve", label: "Let the assistant act without asking", plain: "The assistant may make changes without waiting for a yes.", risky: true },
  { scope: "run", short: "Run", label: "Run workflows", plain: "Start workflows and jobs on behalf of the workspace.", risky: true },
];
export const capOf = (s: string) => CAPS.find((c) => c.scope === s);
export const scopeLabel = (s: string) => capOf(s)?.label ?? s;

/** The four built-in roles shown as one "access level" choice (a preset). */
export const LEVELS = [
  { role: "viewer", label: "Viewer", plain: "Can look at shared content and query data." },
  { role: "member", label: "Member", plain: "Viewer, and can use the assistant." },
  { role: "editor", label: "Editor", plain: "Member, and can change shared content." },
  { role: "admin", label: "Administrator", plain: "Everything, including who has access." },
] as const;
const LEVEL_ROLES: string[] = LEVELS.map((l) => l.role);

// ---- subjects and what they reach ----
export interface Subject { kind: "user" | "group"; id: string; name: string; disabled?: boolean; external?: boolean; lockedUntil?: string; source?: "local" | "idp" }
export interface Via { role: string; how: "account" | "binding" | "group"; group?: string }
export interface Reach {
  roles: Via[];
  /** scope -> the roles that give it (admin's implied scopes name the role that carries admin) */
  scopes: Map<Scope, Via[]>;
  allDs: boolean;
  /** data source ids named by the roles (meaningful when allDs is false) */
  ds: Map<string, Via[]>;
  groups: string[];
}

export function subjects(dir: Directory): Subject[] {
  return [
    ...dir.people.map((p): Subject => ({ kind: "user", id: p.id, name: p.username, disabled: p.disabled, external: p.external, lockedUntil: p.signInLockedUntil })),
    ...dir.groups.map((g): Subject => ({ kind: "group", id: g.id, name: g.name, source: g.source })),
  ];
}

/** The groups a person belongs to now: the identity provider groups of the last login and the local groups that list them as a member. */
export function groupsOf(p: Person, dir: Directory): string[] {
  const out = new Set<string>();
  for (const g of p.groups ?? []) out.add("idp:" + g);
  for (const g of dir.groups) if (g.source === "local" && g.members?.some((m) => m.id === p.id)) out.add(g.id);
  return [...out].sort();
}

export function reachOf(s: Subject, dir: Directory): Reach {
  const roles: Via[] = [];
  let groups: string[] = [];
  if (s.kind === "user") {
    const p = dir.people.find((x) => x.id === s.id);
    if (p) {
      for (const r of p.roles ?? []) roles.push({ role: r, how: "account" });
      groups = groupsOf(p, dir);
    }
    for (const b of dir.bindings) if (b.kind === "user" && b.principal === s.id) roles.push({ role: b.role, how: "binding" });
    for (const b of dir.bindings) if (b.kind === "group" && groups.includes(b.principal)) roles.push({ role: b.role, how: "group", group: b.principal });
  } else {
    for (const b of dir.bindings) if (b.kind === "group" && b.principal === s.id) roles.push({ role: b.role, how: "binding" });
  }
  const uniq: Via[] = [];
  for (const v of roles) if (!uniq.some((u) => u.role === v.role && u.how === v.how && u.group === v.group)) uniq.push(v);
  const scopes = new Map<Scope, Via[]>();
  const ds = new Map<string, Via[]>();
  let allDs = false;
  for (const v of uniq) {
    const role = dir.roles.find((r) => r.name === v.role);
    if (!role) continue;
    const have = new Set<Scope>(role.scopes as Scope[]);
    if (have.has("admin")) for (const i of IMPLIED_BY_ADMIN) have.add(i); // the admin scope does not widen the data source list (R86-01)
    for (const sc of have) scopes.set(sc, [...(scopes.get(sc) ?? []), v]);
    for (const d of role.datasources ?? []) { if (d === "*") allDs = true; else ds.set(d, [...(ds.get(d) ?? []), v]); }
  }
  return { roles: uniq, scopes, allDs, ds, groups };
}

export const has = (r: Reach, s: Scope) => r.scopes.has(s);
export const mayUseDatasource = (r: Reach, id: string) => r.allDs || r.ds.has(id);

/** Which role scope a resource action needs. `execute` is never carried by a role (owner or a share only), so it returns null. */
export function scopeForAction(action: string): Scope | null {
  switch (action) {
    case "visible": case "read": return "read";
    case "write": case "delete": case "share": return "write";
    case "admin": return "admin";
    default: return null;
  }
}
export const ACTION_LABEL: Record<string, string> = { visible: "Can find it", read: "View", write: "Edit", delete: "Delete", share: "Share", admin: "Manage everything", execute: "Run" };

/** One line saying why a capability is held or not, for the cell label and the side panel. */
export function whyText(r: Reach, s: Scope, dir?: Directory): string {
  const v = r.scopes.get(s);
  if (!v?.length) return "Not given by any role";
  return v.map((x) => describeVia(x, dir)).join("; ");
}
export function describeVia(v: Via, dir?: Directory): string {
  if (v.how === "group") return `role ${v.role} through group ${groupName(v.group ?? "", dir)}`;
  if (v.how === "binding") return `role ${v.role} given here`;
  return `role ${v.role} set on the account`;
}
export const groupName = (id: string, dir?: Directory) => dir?.groups.find((g) => g.id === id)?.name ?? id.replace(/^(local|idp):/, "");

// ---- what the signed-in administrator holds ----
export interface Actor { scopes: Set<Scope>; allDs: boolean; ds: Set<string>; me?: string }
/** The actor's own holdings. `scopes` are the effective scopes the host gives the page (the server's own answer); data sources come from the roles. */
export function actorOf(userId: string, scopes: readonly string[], dir: Directory): Actor {
  const set = new Set<Scope>();
  for (const s of scopes) if (SCOPES.includes(s as Scope)) set.add(s as Scope);
  if (set.has("admin")) for (const i of IMPLIED_BY_ADMIN) set.add(i);
  const me = dir.people.find((p) => p.id === userId);
  const r = me ? reachOf({ kind: "user", id: me.id, name: me.username }, dir) : null;
  // an administrator who is not in the directory (an operator credential) is unrestricted; a listed person reaches what their roles list
  return { scopes: set, allDs: r ? r.allDs : set.has("admin"), ds: new Set(r ? [...r.ds.keys()] : []), me: userId };
}
/** True when the actor may hand this scope list and data source list on (the server refuses the rest with 403 escalation_refused). */
export function mayGive(a: Actor, scopes: readonly string[], datasources: readonly string[]): boolean {
  return missing(a, scopes, datasources).length === 0;
}
/** A data source in a sentence (P11-07): its name; for one the viewer cannot read, no name is known, so say so instead of printing the id. */
export const dsLabel = (id: string, dir?: Directory): string => id === "*" ? "every data source" : (dir?.datasources.find((d) => d.id === id)?.name || "a data source you cannot see");
/** What of a role the actor lacks, in words, for a disabled option. */
export function missing(a: Actor, scopes: readonly string[], datasources: readonly string[], dir?: Directory): string[] {
  const out: string[] = [];
  for (const s of scopes) if (!a.scopes.has(s as Scope)) out.push(scopeLabel(s));
  if (!a.allDs) for (const d of datasources) if (d === "*" || !a.ds.has(d)) { out.push(dsLabel(d, dir ?? emptyDirectory()).replace(/^(?!every|a data source)/, "data source ")); break; }
  return out;
}

// ---- presets: an access level is one of the four built-in roles bound to the person or group ----
export interface Step { op: "put" | "delete"; kind: "user" | "group"; principal: string; role: string }
export function currentLevels(s: Subject, dir: Directory): string[] {
  return dir.bindings.filter((b) => b.kind === s.kind && b.principal === s.id && LEVEL_ROLES.includes(b.role)).map((b) => b.role);
}
/** Steps that make `target` (a built-in role name, or null for none) the only built-in level bound to the subject. The new binding comes first so nobody is left without access in between; the old ones go afterwards, admin last. */
export function planLevel(s: Subject, target: string | null, dir: Directory): Step[] {
  const now = currentLevels(s, dir);
  const steps: Step[] = [];
  if (target && !now.includes(target)) steps.push({ op: "put", kind: s.kind, principal: s.id, role: target });
  // R60-03: deletes run last and the binding that carries administrator goes last of all. When the administrator demotes themselves, that delete
  // is the one that takes away their right to make the others, so every other step has already happened when it runs.
  const old = now.filter((r) => r !== target).sort((a, b) => Number(a === "admin") - Number(b === "admin"));
  for (const r of old) steps.push({ op: "delete", kind: s.kind, principal: s.id, role: r });
  return steps;
}

// ---- plain language warnings ----
export interface Warning { tone: "warning" | "danger"; text: string }
export function roleWarnings(scopes: readonly string[], datasources: readonly string[]): Warning[] {
  const w: Warning[] = [];
  if (scopes.includes("admin")) w.push({ tone: "danger", text: datasources.includes("*") || datasources.length === 0 ? "Administrator access: whoever holds this role can change who has access, install extensions and change every setting." : "Administrator access, limited to the data sources picked: whoever holds this role can change who has access and what they can use, but only within those data sources." });
  if (scopes.includes("write") && !scopes.includes("admin")) w.push({ tone: "warning", text: "Can change and delete shared content that other people rely on." });
  if (scopes.includes("approve:auto")) w.push({ tone: "danger", text: "The assistant can act for them without asking first. Give this only to people who read what the assistant does." });
  if (scopes.includes("run")) w.push({ tone: "warning", text: "Can start workflows, which act with the workspace's access." });
  if (scopes.includes("query") && datasources.includes("*") && !scopes.includes("admin")) w.push({ tone: "warning", text: "Can query every data source, including ones added later. Pick the data sources to limit this." });
  if (!scopes.length) w.push({ tone: "warning", text: "A role with no permissions gives nobody access to anything." });
  return w;
}
/** Warnings before a change to one subject's access level. */
export function levelWarnings(s: Subject, target: string | null, dir: Directory): Warning[] {
  const w: Warning[] = [];
  const role = dir.roles.find((r) => r.name === target);
  if (role) w.push(...roleWarnings(role.scopes, role.datasources));
  const adminNow = currentLevels(s, dir).includes("admin");
  if (adminNow && target !== "admin") {
    const admins = administrators(dir);
    if (admins.length <= 1 && admins.includes(s.id)) w.push({ tone: "danger", text: "This is the only administrator. The server will refuse to remove them; make someone else an administrator first." });
    else w.push({ tone: "warning", text: "They will no longer be able to manage access." });
  }
  if (s.kind === "group" && target && s.source === "idp") w.push({ tone: "warning", text: "Everyone the identity provider puts in this group gets this level the next time they sign in." });
  if (s.kind === "group" && target) { const g = dir.groups.find((x) => x.id === s.id); if (g && g.memberCount > 0 && role?.scopes.some((x) => x === "write" || x === "admin")) w.push({ tone: "warning", text: `${g.memberCount} ${g.memberCount === 1 ? "person is" : "people are"} in this group and will all get it.` }); }
  return w;
}
/** Active people who reach the admin scope by any route. */
export function administrators(dir: Directory): string[] {
  return dir.people.filter((p) => !p.disabled && has(reachOf({ kind: "user", id: p.id, name: p.username }, dir), "admin")).map((p) => p.id);
}

// ---- first run checklist ----
/** The built-in level a person holds through the account itself (their roles on the account, not a binding made here), if any; the highest one. */
export function accountLevel(s: Subject, dir: Directory): (typeof LEVELS)[number] | null {
  if (s.kind !== "user") return null;
  const mine = dir.people.find((p) => p.id === s.id)?.roles ?? [];
  return [...LEVELS].reverse().find((l) => mine.includes(l.role)) ?? null;
}
/** People who hold a role on the account itself: they count in "Given to" next to the bindings. */
export const accountHolders = (role: string, dir: Directory) => dir.people.filter((p) => p.roles?.includes(role)).length;
export interface Check { id: string; done: boolean; title: string; detail: string; tab: "matrix" | "groups" | "roles" }
export function checklist(dir: Directory): Check[] {
  const admins = administrators(dir);
  const local = dir.groups.filter((g) => g.source === "local");
  const bound = local.filter((g) => g.roles.length > 0);
  const strong = dir.people.filter((p) => { const r = reachOf({ kind: "user", id: p.id, name: p.username }, dir); return !p.disabled && (has(r, "approve:auto") || has(r, "run")); });
  return [
    { id: "admins", done: admins.length >= 2, title: "Have two administrators", detail: admins.length >= 2 ? `${admins.length} administrators.` : "With one administrator, losing that sign-in locks everyone out of access settings. Give a second person the Administrator level.", tab: "matrix" },
    { id: "groups", done: local.length > 0, title: "Create a group for each team", detail: local.length ? `${local.length} ${local.length === 1 ? "group" : "groups"}.` : "Groups let you give a level to a team once instead of to each person.", tab: "groups" },
    { id: "bound", done: local.length > 0 && bound.length === local.length, title: "Give every group a role", detail: local.length === 0 ? "Create a group first." : bound.length === local.length ? "Every group has a role." : `${local.length - bound.length} ${local.length - bound.length === 1 ? "group has" : "groups have"} no role, so being in it changes nothing.`, tab: "groups" },
    { id: "review", done: strong.length === 0, title: "Review who can auto-approve or run", detail: strong.length ? `${strong.length} ${strong.length === 1 ? "person can" : "people can"} let the assistant act without asking or run workflows. Check that this is intended.` : "Nobody has these two permissions.", tab: "matrix" },
  ];
}

// ---- refusals from the server, in plain words ----
export interface Plain { code: string; field: "scopes" | "datasources" | "name" | "person" | "role" | "form"; text: string; /** seconds the server asked to wait (429 only) */ retryAfter?: number; /** the whole wait of a lock in seconds (429 only; the countdown of Try again is capped at 60, this is not) */ wait?: number }
export function plainError(e: unknown): Plain {
  const x = (e ?? {}) as { code?: string; message?: string; hint?: string; status?: number };
  const code = x.code ?? "";
  if (code === "locked") { // R152-01, X25.p22-1: too many wrong passwords (the sign-in lockout counts the password check of a removal too); say when to try again
    const w = (e as { wait?: number }).wait ?? 0;
    return { code, field: "form", text: heldBackText("locked", w) + " This lock only stops this confirmation. Signing in is separate; a sign-in lock lasts 15 minutes per name.", wait: w };
  }
  const rl = rateLimited(e); if (rl) return { code, field: "form", text: rl.text, retryAfter: rl.retryAfter }; // R126-02
  if (x.status === 501 || code === "not_implemented") return { code: "not_implemented", field: "form", text: "This is not available on this server yet. Ask your administrator." };
  switch (code) {
    case "escalation_refused": return { code, field: "role", text: "You cannot give access you do not have yourself. Choose something you hold, or ask an administrator who holds it." };
    case "last_admin": return { code, field: "form", text: "This would leave the workspace without an administrator, so it was not done. Make someone else an administrator first." };
    case "unknown_principal": return { code, field: "person", text: "That person or group was not found. Only active people and existing groups of this workspace can be added." };
    case "step_up_required": { const n = (e as { triesLeft?: number }).triesLeft; return { code, field: "form", text: "That password is not right. Enter the password you sign in with, and try again." + (typeof n === "number" ? n > 0 ? ` ${n} ${n === 1 ? "try" : "tries"} left before this confirmation locks for 5 minutes. Signing in is not affected.` : " This confirmation is now locked for 5 minutes. Signing in is not affected." : "") }; }
    case "step_up_unavailable": return { code, field: "form", text: "Your account signs in through your identity provider and has no password here. Ask an administrator with a local password to remove this person." };
    case "cannot_delete_self": return { code, field: "form", text: "You cannot remove your own account. Ask another administrator to do it." };
    case "audit_unavailable": return { code, field: "form", text: "The removal could not be recorded, so nothing was erased. Try again in a moment." };
    case "session_required": return { code, field: "form", text: "Access can only be changed from a signed-in session, not with an API token. Sign in to the web app and try again." };
    case "group_read_only": return { code, field: "form", text: "This group comes from your identity provider, so it is changed there. You can still give it a role." };
    case "builtin_role": return { code, field: "name", text: "The built-in roles cannot be changed. Use a role template to make your own with another name." };
    case "group_exists": return { code, field: "name", text: "A group with this name already exists. Choose another name." };
    case "conflict": case "already_exists": return { code, field: "name", text: "That name is taken. Choose another." };
    case "rate_limited": return { code, field: "form", text: "Too many changes in a short time. Wait a moment and try again." };
    // X25.p19-1: the server's own sentence says why (a role cannot hold lent access; only the owner lends it), so it is shown as it is, capitalised, with its hint, never behind "only an administrator"
    case "owner_only_grant": return { code, field: "form", text: [x.message, x.hint].filter(Boolean).map((t) => String(t).trim().replace(/^./, (c) => c.toUpperCase()).replace(/\.?$/, ".")).join(" ") || "Only the owner can lend this access to others or take it back." };
  }
  if (x.status === 401 || code === "unauthorized") return { code: code || "unauthorized", field: "form", text: "Your session has ended. Sign in again." };
  if (x.status === 403 || code === "forbidden" || code === "insufficient_scope") return { code: code || "forbidden", field: "form", text: "Only an administrator can change access." };
  if (x.status === 404 || code === "not_found") return { code: code || "not_found", field: "form", text: "That no longer exists. The list was refreshed." };
  if (x.status === 422 || code === "validation_failed") return { code: code || "validation_failed", field: "form", text: said2(x.message || "That was not accepted.", x.hint) };
  return { code: code || "error", field: "form", text: said2(x.message || "Something went wrong.", x.hint) };
}
/** X25.p24-7: the server's sentence and its hint as two sentences, with a stop after the first when it has none. */
const said2 = (message: string, hint?: string): string => [message, hint].filter(Boolean).map((t) => String(t).trim()).map((t) => (/[.!?]$/.test(t) ? t : t + ".")).join(" ");

export const GROUP_NAME = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
export const ROLE_NAME = /^[A-Za-z0-9][A-Za-z0-9._@:-]{0,127}$/;
export function nameProblem(kind: "group" | "role", v: string): string {
  if (!v.trim()) return "Give it a name.";
  if (!(kind === "group" ? GROUP_NAME : ROLE_NAME).test(v)) return "Use letters, digits and . _ - only, starting with a letter or digit, up to " + (kind === "group" ? 64 : 128) + " characters.";
  return "";
}
export const roleSummary = (r: { scopes: readonly string[]; datasources: readonly string[] }) => {
  const names = r.scopes.map((s) => capOf(s)?.short ?? s);
  return names.length ? names.join(", ") : "No permissions";
};
export const dsSummary = (r: { scopes: readonly string[]; datasources: readonly string[] }, count?: number) =>
  r.datasources.includes("*") ? "All data sources" : r.datasources.length ? `${r.datasources.length} data ${r.datasources.length === 1 ? "source" : "sources"}` : (count === 0 ? "No data sources" : "No data sources");

// ---- service identities (X35.3e) ----
export interface SvcIdentity { id: string; name: string; purpose: string; purposeKind: string; owner: string; scopes: string[]; datasources: string[]; state: string; expiresAt: string; credentialMode: string; credentialVersion: number; version: number }
export interface SvcBinding { subjectKind: string; subjectId: string; identity: string; binder: string; scopes: string[]; datasources: string[]; state: string; reason?: string; expiresAt: string }
export const SVC_PURPOSES: { id: string; label: string }[] = [{ id: "report", label: "Reports" }, { id: "alert", label: "Alerts" }, { id: "workflow", label: "A workflow" }, { id: "ci", label: "Automation outside Nebula (CI)" }, { id: "other", label: "Something else" }];
const SVC_SCOPE_TEXT: Record<string, string> = { read: "Read dashboards and data", query: "Run queries on its data sources", run: "Start runs", write: "Change things (only for a workflow or CI)" };
export const svcScopeText = (s: string) => SVC_SCOPE_TEXT[s] ?? s;
/** Scopes the form offers: the service set only, and write only for the purposes that need it. The server decides again. */
/** X25.p16-3: what is ticked first for a purpose. An alert identity reads data to check its rules, so "Run queries" is ticked from the start. */
export const svcDefaultScopes = (purpose: string): string[] => (purpose === "alert" ? ["read", "query"] : ["read"]);
export const svcScopeChoices = (purpose: string): string[] => (purpose === "workflow" || purpose === "ci" ? ["read", "query", "run", "write"] : ["read", "query", "run"]);
/** Same rule as the server: lower case, 3 to 40 characters, starts with a letter. Empty when fine. */
/** A date as "28 Dec 2027" in every locale (the table cell wraps instead of clipping). */
export function svcDate(iso: string): string {
  const d = new Date(iso); if (!iso || Number.isNaN(d.getTime())) return "";
  return d.toLocaleDateString("en-GB", { day: "numeric", month: "short", year: "numeric" });
}
export function svcNameProblem(name: string): string {
  if (!/^[a-z][a-z0-9-]{2,39}$/.test(name)) return "Use 3 to 40 lower case letters, digits and dashes, starting with a letter, for example nightly-report.";
  if (name.startsWith("svc-")) return "Names starting with svc- are reserved.";
  return "";
}
export function svcStateText(i: { state: string; expiresAt: string }, now = Date.now()): { text: string; tone: "success" | "warning" | "danger" | "neutral" } {
  const exp = Date.parse(i.expiresAt);
  switch (i.state) {
    case "active": return !Number.isNaN(exp) && exp - now < 7 * 864e5 ? { text: "Active, ends soon", tone: "warning" } : { text: "Active", tone: "success" };
    case "disabled": return { text: "Disabled", tone: "warning" };
    case "revoked": return { text: "Revoked", tone: "danger" };
    case "expired": return { text: "Expired", tone: "neutral" };
  }
  return { text: i.state || "Unknown", tone: "neutral" };
}
/** Plain words for the refusals only this part of the page meets; everything else goes through plainError. */
export function svcPlainError(e: unknown): Plain {
  const x = (e ?? {}) as { code?: string; message?: string; status?: number };
  // X25.p18-1: lending an identity needs the right to use it, and the page needs `access:share` to change who has it
  if (/needs the "access:share" permission/.test(String(x.message ?? ""))) return { code: "permission", field: "form", text: "Access was not given the right to change who can use an identity. An administrator can allow it under Extensions." };
  if (x.code === "forbidden_resource" || x.code === "share_above_own_level") return { code: x.code, field: "form", text: "Only someone who may use this identity can lend it. Ask its owner." };
  switch (x.code) {
    case "step_up_required": return { code: x.code, field: "form", text: "At this security level an administrator has to confirm their identity again before authority is lent, and this server cannot ask for that yet. Making a service identity is not available here." };
    case "four_eyes_unavailable": return { code: x.code, field: "form", text: "This security level needs a second person to approve, and this server cannot ask for that yet. Making a service identity is not available here. Ask an operator." };
    case "scope_not_held": return { code: x.code, field: "scopes", text: "You cannot give the identity something you do not hold yourself. Take that ability off." };
    case "datasource_not_held": return { code: x.code, field: "datasources", text: "You cannot give the identity a data source you cannot use yourself. Take it off the list." };
    case "name_taken": return { code: x.code, field: "name", text: "A service identity with this name already exists. Pick another name." };
    case "revoked": return { code: x.code, field: "form", text: "A revoked identity is final. Create a new one." };
    case "credentials_disabled": return { code: x.code, field: "form", text: "Issuing credentials is switched off on this server. Jobs and workflows do not need one." };
  }
  return plainError(e);
}

/** The abilities (CAPS labels) a subject would lose if one binding were taken away (X25.88). Computed from the directory, so it names the real effect. */
export function lostByUnbind(s: Subject, role: string, dir: Directory): string[] {
  const after = { ...dir, bindings: dir.bindings.filter((b) => !(b.kind === s.kind && b.principal === s.id && b.role === role)) };
  const before = reachOf(s, dir), now = reachOf(s, after);
  return CAPS.filter((c) => has(before, c.scope) && !has(now, c.scope)).map((c) => c.label.toLowerCase());
}

/** "Sign-in is locked until 14:05 (in 12 minutes)." for a lock that still holds; "" when there is none (X25.p23-3). */
export function lockedLine(until: string | undefined, now = Date.now()): string {
  const t = until ? Date.parse(until) : NaN;
  if (!Number.isFinite(t) || t <= now) return "";
  const m = Math.ceil((t - now) / 60000);
  const rel = m <= 1 ? "in a minute" : m < 120 ? `in ${m} minutes` : `in ${Math.ceil(m / 60)} hours`;
  return `Sign-in is locked until ${new Date(t).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })} (${rel}).`;
}
