// What the agent is told about the screen. Sent as `context` with each message; the gateway wraps it as untrusted
// data and truncates it at 4 KiB, so it is kept compact: route, selected datasource, extension snapshots, and the
// frontend actions / UI components available.
import type { HostRegistry } from "../../packages/sdk/src/host";
import type { ActionSpec } from "./actions";
import { maskSecrets } from "../automation/mask";

export const MAX_CONTEXT_CHARS = 3600;
export const PROVIDER_MAX = 1000;

export interface ContextInput {
  path: string; query: string; datasource?: string;
  registry: Pick<HostRegistry, "contexts"> & Partial<Pick<HostRegistry, "providers">>;
  actions: ActionSpec[]; components: string[];
  /** The person turned on "Send page data" for this conversation: snapshots that may hold query text or rows (sensitive, the default) and the route's query string are included. */
  sendPageData?: boolean;
}

/** One thing the model is (or, if withheld, would be) told. The panel renders exactly these, so what is shown is what is sent. */
export interface ContextEntry {
  /** Stable key: a top-level key of the sent object ("route", "frontendActions", ...) or "extensions.<ext>:<key>". */
  id: string; label: string; sent: boolean;
  /** One line of the real value, truncated. */
  preview: string;
  /** The real JSON, truncated for display. */
  json: string; bytes: number;
  /** Page data that is only sent after the person opts in. */
  sensitive?: boolean;
}

/** R196-03: freeze a value the extension handed over as plain data: one JSON round trip (this runs toJSON and getters once, drops functions and symbols, takes own enumerable data),
 * THEN the mask on that data. What is masked is what is sent and shown; nothing on it can answer differently the next time. A value that cannot be serialised becomes a note. */
const freeze = (v: unknown): unknown => {
  try { const j = JSON.stringify(v); return j === undefined ? null : maskSecrets(JSON.parse(j)); } catch { return "(could not be read as data)"; }
};
const humanize = (k: string) => { const t = k.replace(/[_.-]+/g, " ").trim(); return t.charAt(0).toUpperCase() + t.slice(1); };
const oneLine = (v: unknown, n: number) => { const j = JSON.stringify(v) ?? "null"; return j.length > n ? j.slice(0, n - 1) + "…" : j; };

/** The context for the next message together with its description. buildContext() returns `sent`; the panel lists `entries`. */
export function buildContextParts(i: ContextInput, labels: { page?: string } = {}): { sent: Record<string, unknown>; entries: ContextEntry[] } {
  const extensions: Record<string, unknown> = {};
  const withheld: { id: string; label: string }[] = [];
  const keep = (sensitive: boolean) => !sensitive || i.sendPageData === true;
  for (const c of i.registry.contexts.values()) {
    const id = c.extensionId + ":" + c.key;
    if (keep(c.sensitive !== false)) extensions[id] = freeze(c.snapshot); else withheld.push({ id, label: humanize(c.key) });
  }
  // Context providers run now, one at a time, each isolated: a provider that throws or returns too much is skipped or cut.
  // The result is keyed by the owning extension; no extension receives another's output (only the shell calls provide()).
  for (const p of i.registry.providers?.values() ?? []) {
    const id = p.extensionId + ":" + p.id;
    if (!keep(p.sensitive !== false)) { withheld.push({ id, label: humanize(p.id) }); continue; }
    try {
      const v = freeze(p.provide());
      const j = JSON.stringify(v);
      extensions[id] = j.length > PROVIDER_MAX ? { truncated: j.slice(0, PROVIDER_MAX) } : v;
    } catch { extensions[id] = "(provider failed)"; }
  }
  const built = {
    route: { path: i.path, ...(i.query && i.sendPageData ? { query: freeze(i.query) } : {}) },
    ...(i.datasource ? { selectedDatasource: i.datasource } : {}),
    extensions,
    frontendActions: i.actions.map((a) => ({ id: a.id, description: a.description.slice(0, 160), safe: a.safe, schema: a.schema })),
    uiComponents: i.components,
    howToUse: "Call the render_ui tool: component \"frontend_action\" with props {actionId, input, reason} proposes a browser action (the user confirms), any other component name shows a UI block.",
  };
  // Everything that is sent (action schemas and component names too) is frozen once here, after the masking above; the size checks, the panel and the request all use this value.
  const full = JSON.parse(JSON.stringify(built)) as typeof built;
  const size = (v: unknown) => JSON.stringify(v).length;
  let sent: Record<string, unknown>;
  // Too big: drop schemas first, then extension snapshots, never the route.
  const slim = { ...full, frontendActions: full.frontendActions.map(({ schema: _s, ...r }) => r) };
  const slimmer = { ...slim, extensions: Object.fromEntries(Object.keys(extensions).map((k) => [k, OMITTED])) };
  if (size(full) <= MAX_CONTEXT_CHARS) sent = full;
  else if (size(slim) <= MAX_CONTEXT_CHARS) sent = slim;
  else if (size(slimmer) <= MAX_CONTEXT_CHARS) sent = slimmer;
  else sent = { route: full.route, ...(full.selectedDatasource ? { selectedDatasource: full.selectedDatasource } : {}), note: "context truncated" };
  return { sent, entries: describeSent(sent, withheld, labels) };
}

const OMITTED = "(omitted: too large)";
function describeSent(sent: Record<string, unknown>, withheld: { id: string; label: string }[], labels: { page?: string }): ContextEntry[] {
  const out: ContextEntry[] = [];
  const add = (id: string, label: string, v: unknown, sensitive = false) => {
    const j = JSON.stringify(v, null, 2) ?? "null";
    out.push({ id, label, sent: true, sensitive, preview: oneLine(v, 48), json: j.length > 1200 ? j.slice(0, 1200) + "\n…" : j, bytes: JSON.stringify(v)?.length ?? 0 });
  };
  for (const [k, v] of Object.entries(sent)) {
    if (k === "extensions") { for (const [ek, ev] of Object.entries(v as Record<string, unknown>)) add("extensions." + ek, humanize(ek.split(":").slice(1).join(":") || ek), ev, true); continue; }
    add(k, k === "route" ? labels.page ?? "Page" : k === "selectedDatasource" ? "Data source" : k === "frontendActions" ? "Actions it can propose" : k === "uiComponents" ? "Blocks it can show" : k === "howToUse" ? "Instructions" : k === "note" ? "Notice that the context was shortened" : humanize(k), v, k === "route" && !!(v as { query?: unknown }).query);
  }
  for (const w of withheld) out.push({ id: "extensions." + w.id, label: w.label, sent: false, sensitive: true, preview: "Not sent. Turn on Send page data to include it.", json: "", bytes: 0 });
  return out;
}

export function buildContext(i: ContextInput): Record<string, unknown> { return buildContextParts(i).sent; }

/** What went with a message, for the line under the chips: derived from the entries of ONE build (the one that is sent). */
export interface SentSummary { sent: string[]; withheld: string[]; bytes: number; pageData: boolean; /** what each name in `sent` is, so "Metrics" the page differs from "Metrics" the extension data (withheld names are always extension data) */ kinds: ("page" | "ext" | "other")[]; /** the context was cut down to the page because the rest was too large */ shortened: boolean; /** R200-03: extension data was replaced by the omitted marker (the page and the rest still went), so the line says so instead of "sent" */ partial?: boolean }

/** X25.p50-1: the "Last message" line as plain sentences: what was sent, one sentence when the context was shortened, what was left out. An item is never both sent and left out: the page and the extension data carry distinct names. */
const nm = (l: string, k?: string) => (k === "ext" ? `the ${l} extension data` : k === "page" ? `the ${l} page` : l);
/** X25.p52-2: the line above the last message (what the next message carries) names things the way the "Last message" line does: "the Metrics extension data", not the lowercase label. */
export function contextSummary(entries: readonly ContextEntry[]): string {
  const META = new Set(["frontendActions", "uiComponents", "howToUse", "note"]);
  const names = (xs: readonly ContextEntry[]) => xs.map((e) => (e.id === "route" ? `page (${e.label})` : nm(e.label, e.id.startsWith("extensions.") ? "ext" : undefined))).join(", ");
  const sent = entries.filter((e) => e.sent && !META.has(e.id)), held = entries.filter((e) => !e.sent);
  return `Sent to the model: ${sent.length ? names(sent) : "nothing about the page"}${held.length ? `. Withheld: ${names(held)}` : ""}`;
}
export function lastMessageText(s: SentSummary): string {
  const list = (xs: string[]) => (xs.length < 2 ? xs.join("") : xs.slice(0, -1).join(", ") + " and " + xs[xs.length - 1]);
  const sz = s.bytes ? ` (${s.bytes < 1024 ? s.bytes + " B" : (s.bytes / 1024).toFixed(1) + " KB"})` : "";
  let t = `Last message sent ${s.sent.length ? list(s.sent.map((l, i) => nm(l, s.kinds[i]))) : "nothing extra"}${sz}.`;
  if (s.shortened) t += s.partial ? " The context was too large." : " The context was too large, so the agent got only the page.";
  if (s.withheld.length) t += ` Left out: ${list(s.withheld.map((l) => nm(l, "ext")))}.`;
  return t;
}

/** R197-02: build the context of one message once. `sent` goes on the wire, `entries` and `summary` describe that same object, so a provider or toJSON that answers
 * differently per call cannot make the panel differ from the wire. The live chips are a separate preview build (providers run again when the message is sent). */
export function prepareMessage(i: ContextInput, labels: { page?: string } = {}): { sent: Record<string, unknown>; entries: ContextEntry[]; summary: SentSummary } {
  const { sent, entries } = buildContextParts(i, labels);
  const es = entries.filter((e) => !["uiComponents", "frontendActions", "howToUse", "note"].includes(e.id));
  const exts = (sent.extensions ?? {}) as Record<string, unknown>;
  const left = (e: ContextEntry) => !e.sent || (e.id.startsWith("extensions.") && exts[e.id.slice(11)] === OMITTED); // R200-03: an entry carrying the omitted marker was left out, not sent
  const partial = es.some((e) => e.sent && left(e));
  return { sent, entries, summary: { sent: es.filter((e) => !left(e)).map((e) => e.label), withheld: es.filter(left).map((e) => e.label), bytes: es.filter((e) => !left(e)).reduce((n, e) => n + e.bytes, 0), pageData: i.sendPageData === true, kinds: es.filter((e) => !left(e)).map((e) => (e.id === "route" ? "page" : e.id.startsWith("extensions.") ? "ext" : "other")), shortened: partial || entries.some((e) => e.id === "note"), ...(partial ? { partial } : {}) } };
}
