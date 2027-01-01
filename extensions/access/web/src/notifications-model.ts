// Pure parts of the Notifications tab (X25.p12-03 = X34.3b): the channel types an administrator can add, what a channel state or a failed test means in
// words, the checks before anything is sent, and the calls (all through ctx.api.fetch: channel writes need access:admin, which only this extension holds).
// A secret goes from the field to the server once and is never kept, shown or returned.
import type { ExtensionContext } from "@nebula/sdk";
import { said as approvalSaid } from "./approvals-model";
import { failedRequest } from "../../../_shared/src/plain";
import { rateLimited } from "../../../_shared/src/plain";

export interface Channel {
  id: string; name: string; type: string; egressHost?: string; external?: boolean; state: string; version: number; hash: string; approvedHash?: string;
  config?: Record<string, string>; secretsSet?: string[]; recipients?: { users?: string[]; domains?: string[]; external?: External[] }; health?: { lastOk?: string; lastError?: string; lastErrorAt?: string; consecutiveFailures?: number };
}
export interface External { address: string; approvedBy?: string; until: string }
export interface RecipientSet { users: string[]; domains: string[]; external: External[] }
export interface Receiver { id: string; channel?: string; recipients?: string[]; sendResolved?: boolean; labelsIncluded?: string[] }
export interface Route { match: { key: string; op: string; value: string }[]; receiver: string; groupBy?: string[]; groupWait?: string; groupInterval?: string; repeatInterval?: string; continue?: boolean }
export interface Policy { receivers: Receiver[]; routes: Route[]; default: string; escalation?: unknown[]; version?: number; hash?: string; builtin?: boolean }
export interface Delivery { id: string; status: string; reason?: string; httpStatus?: number; attempts?: number }

export type TypeId = "nebula.notify.webhook" | "nebula.notify.slack" | "nebula.notify.email";
export interface ChannelType { id: TypeId; label: string; host: boolean; port: boolean; from: boolean; slot: string; secretLabel: string; secretHint: string; domains: boolean; note: string }
export const CHANNEL_TYPES: ChannelType[] = [
  { id: "nebula.notify.webhook", label: "Webhook", host: false, port: false, from: false, slot: "target", secretLabel: "Webhook URL", secretHint: "The full https address that receives the message. It is kept in the vault and never shown again.", domains: false, note: "Nebula posts a short JSON message to one host. The host must be public: internal addresses are refused." },
  { id: "nebula.notify.slack", label: "Slack", host: false, port: false, from: false, slot: "target", secretLabel: "Slack incoming webhook URL", secretHint: "From Slack: Apps, Incoming Webhooks. It starts with https://hooks.slack.com/. It is kept in the vault and never shown again.", domains: false, note: "Messages go to hooks.slack.com, to the one channel the webhook was made for." },
  { id: "nebula.notify.email", label: "Email (SMTP)", host: true, port: true, from: true, slot: "login", secretLabel: "SMTP login (user:password)", secretHint: "The user name and password of the relay, separated by a colon. They are kept in the vault and never shown again.", domains: true, note: "Mail goes through one SMTP relay over TLS: port 465, or 587 with STARTTLS. Port 25 and plain text are refused. Only addresses on the allowed domains are mailed." },
];
export const typeOf = (id: string): ChannelType | undefined => CHANNEL_TYPES.find((t) => t.id === id);
export const typeLabel = (id: string): string => typeOf(id)?.label ?? id;

export const CHANNEL_STATE: Record<string, { label: string; tone: "success" | "warning" | "danger" | "neutral" | "info"; text: string }> = {
  active: { label: "On", tone: "success", text: "Messages are sent." },
  disabled: { label: "Off", tone: "neutral", text: "Nothing is sent. Alerts routed here are only shown on the page." },
  failing: { label: "Failing", tone: "danger", text: "The last sends failed. Look at the error, then send a test." },
  blocked: { label: "Blocked", tone: "danger", text: "A rule of this server stops it from sending. Ask your operator." },
  pending_review: { label: "Needs approval", tone: "warning", text: "It does not send until an administrator approves exactly what it is now." },
};
export const channelState = (s?: string) => CHANNEL_STATE[s ?? ""] ?? { label: s ? s.replace(/_/g, " ") : "Unknown", tone: "neutral" as const, text: "" };

/** What a failed delivery means, from the reason code of the server. */
const REASON: Record<string, string> = {
  dns: "The host name could not be found.", connect: "Nebula could not connect to the host.", tls: "The secure connection failed (certificate or TLS).", timeout: "The host did not answer in time.",
  refused: "The host refused the message.", status_3xx: "The host answered with a redirect, which Nebula does not follow.", status_4xx: "The host rejected the message (a 4xx answer). Check the address or the login.",
  status_5xx: "The host had an error of its own. Try again later.", limit: "Too many messages were sent. Try again later.", no_secret: "The channel has no secret yet: set the address or login first.", policy: "A rule of this server stopped it.",
};
export const reasonText = (r?: string): string => (r && (REASON[r] ?? (r.startsWith("channel_") ? "The channel is not able to send: check that it is on and approved." : ""))) || "";
export function deliveryText(d: Delivery): { tone: "success" | "danger" | "info"; text: string } {
  if (d.status === "sent") return { tone: "success", text: "The test message was delivered." };
  if (d.status === "queued") return { tone: "info", text: "The test message is queued. It can take a moment: look again." };
  return { tone: "danger", text: "The test message was not delivered. " + (reasonText(d.reason) || "Look at the channel health.") };
}
export const refusalText = (r?: string): string => ({ rate: "Too many tests: 5 an hour per person.", disabled: "The channel is off. Turn it on first.", not_allowed: "You may not use this channel.", channel_unknown: "That channel no longer exists." } as Record<string, string>)[r ?? ""] ?? "The test was refused.";

export interface ChannelForm { type: TypeId; name: string; host: string; port: string; from: string; secret: string; domains: string }
export const emptyChannel = (): ChannelForm => ({ type: "nebula.notify.webhook", name: "", host: "", port: "465", from: "", secret: "", domains: "" });
const HOST = /^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$/i;
/** The first thing wrong, with its field, before anything is sent. */
export function checkChannel(f: ChannelForm): { field: keyof ChannelForm; text: string } | null {
  const t = typeOf(f.type); if (!t) return { field: "type", text: "Choose what kind of channel this is." };
  const n = f.name.trim();
  if ([...n].length < 3 || [...n].length > 80) return { field: "name", text: "Give the channel a name of 3 to 80 characters, for example Ops on-call." };
  if (t.host) {
    const h = f.host.trim();
    if (!h) return { field: "host", text: t.id === "nebula.notify.email" ? "Name the SMTP relay, for example smtp.example.com." : "Name the host that receives the message, for example hooks.example.com." };
    if (/[\/:@\s]/.test(h) || !HOST.test(h)) return { field: "host", text: "Give only the host name, without https:// or a path." };
  }
  if (t.port && !["465", "587"].includes(f.port)) return { field: "port", text: "Use port 465 or 587. Port 25 and plain text are refused." };
  if (t.from && !/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(f.from.trim())) return { field: "from", text: "Give the address the mail comes from, for example alerts@example.com." };
  if (t.domains && !splitList(f.domains).length) return { field: "domains", text: "Name at least one domain that may receive mail, for example example.com." };
  const s = f.secret.trim();
  if (!s) return { field: "secret", text: t.secretLabel + " is needed, or the channel cannot send." };
  if (t.id === "nebula.notify.slack" && !/^https:\/\/hooks\.slack\.com\//.test(s)) return { field: "secret", text: "A Slack webhook starts with https://hooks.slack.com/." };
  if (t.id === "nebula.notify.webhook" && (!/^https:\/\/[^\s]+$/.test(s) || !HOST.test(hostOf(f)))) return { field: "secret", text: "The webhook address has to start with https:// and name a host, for example https://hooks.example.com/notify." };
  if (t.id === "nebula.notify.email" && !/^[^:\s]+:\S+$/.test(s)) return { field: "secret", text: "Write the login as user:password." };
  return null;
}
export const splitList = (v: string): string[] => v.split(/[,\s]+/).map((x) => x.trim().toLowerCase()).filter(Boolean);
/** X25.p13-7: the host a webhook posts to is the one in its address: it is asked once (the address), never twice. */
export const hostOf = (f: ChannelForm): string => { if (f.type !== "nebula.notify.webhook") return f.host.trim(); try { return new URL(f.secret.trim()).hostname; } catch { return ""; } };
export const createBody = (f: ChannelForm) => { const t = typeOf(f.type)!; return { name: f.name.trim(), type: f.type, ...(t.id === "nebula.notify.slack" ? {} : { host: hostOf(f) }), ...(t.port ? { config: { port: f.port, from: f.from.trim() } } : {}) }; };

// ---- recipients of an email channel (X25.p51-1) ----
// The allowlist lives on the channel: people by id (Users), domains, and addresses with an expiry (External). A change replaces the whole set on the server,
// so every edit starts from the set read and keeps the kinds it does not touch.
export const recipientsOf = (c: { recipients?: { users?: string[]; domains?: string[]; external?: External[] } }): RecipientSet => ({ users: [...(c.recipients?.users ?? [])], domains: [...(c.recipients?.domains ?? [])], external: (c.recipients?.external ?? []).map((e) => ({ ...e })) });
export const recipientCount = (c: { recipients?: { users?: string[]; domains?: string[]; external?: External[] } }): number => { const r = recipientsOf(c); return r.users.length + r.domains.length + r.external.length; };
const DOMAIN = /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/;
const ADDRESS = /^[^@\s,;]+@([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/;
export const EXPIRY_DAYS = [30, 90, 365];
export function addRecipient(set: RecipientSet, kind: "domain" | "address", raw: string, days: number, now: Date = new Date()): { set: RecipientSet; error?: undefined } | { error: string } {
  const v = raw.trim().toLowerCase();
  if (set.users.length + set.domains.length + set.external.length >= 200) return { error: "A channel holds at most 200 recipients." };
  if (kind === "domain") {
    if (!DOMAIN.test(v)) return { error: "Give a domain name without an @, for example example.com." };
    if (set.domains.includes(v)) return { error: `${v} is already allowed.` };
    return { set: { ...set, domains: [...set.domains, v] } };
  }
  if (!ADDRESS.test(v)) return { error: "Give one mail address, for example ops@example.com." };
  if (set.external.some((e) => e.address.toLowerCase() === v) || set.users.some((u) => u.toLowerCase() === v)) return { error: `${v} is already a recipient.` };
  return { set: { ...set, external: [...set.external, { address: v, until: new Date(now.getTime() + days * 86400000).toISOString() }] } };
}
export function removeRecipient(set: RecipientSet, kind: "domain" | "address" | "user", value: string): RecipientSet {
  return { users: kind === "user" ? set.users.filter((x) => x !== value) : set.users, domains: kind === "domain" ? set.domains.filter((x) => x !== value) : set.domains, external: kind === "address" ? set.external.filter((x) => x.address !== value) : set.external };
}

// ---- routing ----
/** The simple editor sets where the default receiver sends; routes it does not touch stay as they are. */
export function withDefaultChannel(p: Policy | null, channel: string, recipients: string[], sendResolved: boolean): Policy {
  const base: Policy = p && !p.builtin ? { receivers: p.receivers.map((r) => ({ ...r })), routes: p.routes.map((r) => ({ ...r })), default: p.default, ...(p.escalation ? { escalation: p.escalation.map((e) => (e && typeof e === "object" ? { ...(e as object) } : e)) } : {}) } : { receivers: [], routes: [], default: "default" }; // R94-01: escalation steps travel unchanged, the editor does not edit them
  const id = base.default || "default";
  const next: Receiver = { id, ...(channel ? { channel } : {}), ...(recipients.length ? { recipients } : {}), sendResolved };
  const i = base.receivers.findIndex((r) => r.id === id);
  if (i >= 0) base.receivers[i] = { ...base.receivers[i], ...next, ...(channel ? {} : { channel: undefined }) }; else base.receivers.push(next);
  return base;
}
/** R94-01: escalation steps are kept as they are and said in words, never dropped. */
export function describeEscalation(p: Policy | null, name: (receiver: string) => string): string[] {
  return (p && !p.builtin ? p.escalation ?? [] : []).map((e) => { const x = (e ?? {}) as { after?: unknown; to?: unknown }; return typeof x.after === "string" && typeof x.to === "string" ? `After ${x.after} without an answer: ${name(x.to)}` : "A step this page cannot show"; });
}
export function describeRoute(r: Route, name: (receiver: string) => string): string {
  const when = r.match.length ? r.match.map((m) => `${m.key} ${m.op === "=" ? "is" : m.op === "!=" ? "is not" : m.op} ${m.value}`).join(" and ") : "every alert";
  return `When ${when}: ${name(r.receiver)}`;
}

const EXTRA: Record<string, string> = {
  hash_mismatch: "The channel changed after you opened it. Reload and look again before you approve.", in_use: "The routing policy still sends alerts to this channel. Change the routing first.",
  host_refused: "That host is not allowed: internal addresses and hosts the operator has not allowed are refused.", channel_unknown: "That channel no longer exists.",
};
export const said = (e: unknown): { code: string; text: string; final: boolean; retryAfter?: number } => {
  const x = (e ?? {}) as { code?: string; status?: number; message?: string; hint?: string };
  const c = x.code ?? "";
  const rl = rateLimited(e); if (rl) return { code: c, text: rl.text, final: false, retryAfter: rl.retryAfter }; // R126-02
  if (EXTRA[c]) return { code: c, text: EXTRA[c], final: false };
  // the server's own sentence for a refusal about hosts, levels and rights is more useful here than "only an administrator" (it may be a policy of the operator)
  if (x.status === 403 && x.message && !/\/v1\/|[{}]/.test(x.message) && !["session_required", "step_up_required", "four_eyes_unavailable"].includes(c)) {
    const t = x.message.trim().replace(/^./, (ch) => ch.toUpperCase()); const h = x.hint ? " " + x.hint.trim().replace(/^./, (ch) => ch.toUpperCase()) : "";
    return { code: c, text: (/[.!?]$/.test(t) ? t : t + ".") + h, final: true };
  }
  const a = approvalSaid(e); return { ...a, text: /[.!?]$/.test(a.text.trim()) ? a.text : a.text.trim() + "." };
};

type Json = Record<string, unknown>;
export function createNotifyApi(ctx: ExtensionContext) {
  const call = async <T,>(method: string, path: string, body?: unknown): Promise<T> => {
    const headers: Record<string, string> = {};
    if (body !== undefined) headers["Content-Type"] = "application/json";
    if (method !== "GET") headers["Idempotency-Key"] = crypto.randomUUID();
    const r = await ctx.api.fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
    if (r.status === 204) return undefined as T;
    let j: Json = {};
    try { j = (await r.json()) as Json; } catch { /* no body */ }
    if (!r.ok) { const x = (j.error && typeof j.error === "object" ? j.error : j) as Json; throw failedRequest(r, x, { rawCode: true }); }
    return j as T;
  };
  const C = "/v1/notify/channels", e = encodeURIComponent;
  return {
    /** The channel kinds whose extension is installed (X25.p13-7); null when the list cannot be read (then every kind is offered and the server decides). */
    kinds: async (): Promise<Set<string> | null> => { try { return new Set(((await call<{ items?: { id: string; state: string }[] }>("GET", "/v1/extensions?limit=100")).items ?? []).filter((x) => x.state !== "revoked").map((x) => x.id)); } catch { return null; } },
    channels: async () => ((await call<{ items?: Channel[] }>("GET", C)).items ?? []),
    channel: (id: string) => call<Channel>("GET", `${C}/${e(id)}`),
    checkCreate: (b: unknown) => call<Channel>("POST", C + "?dryRun=true", b),
    create: (b: unknown) => call<Channel>("POST", C, b),
    recipients: (id: string, version: number, domains: string[]) => call<Channel>("PATCH", `${C}/${e(id)}`, { recipients: { domains }, version }),
    /** The whole allowlist: a PATCH replaces it, so callers pass the set they read with one change. The channel goes back to review. */
    setRecipients: (id: string, version: number, set: RecipientSet) => call<Channel>("PATCH", `${C}/${e(id)}`, { recipients: set, version }),
    /** Write only: the value goes to the vault and nothing comes back but which slots are set. */
    setSecret: (id: string, slot: string, value: string) => call<Channel>("PUT", `${C}/${e(id)}/secrets/${e(slot)}`, { value }),
    approve: (id: string, hash: string) => call<Channel>("POST", `${C}/${e(id)}/review`, { expectHash: hash }),
    state: (id: string, action: "enable" | "disable") => call<Channel>("POST", `${C}/${e(id)}/state`, { action }),
    test: (id: string) => call<{ id?: string; status: string; reason?: string }>("POST", `${C}/${e(id)}/test`),
    delivery: (id: string) => call<Delivery>("GET", `/v1/notify/deliveries/${e(id)}`),
    remove: (id: string) => call<void>("DELETE", `${C}/${e(id)}`),
    policy: () => call<Policy>("GET", "/v1/alerting/policy"),
    checkPolicy: (p: Policy) => call<{ changed: number; instances: unknown[] }>("POST", "/v1/alerting/policy/dry-run", { receivers: p.receivers, routes: p.routes, default: p.default, ...(p.escalation ? { escalation: p.escalation } : {}) }),
    savePolicy: (p: Policy) => call<Policy>("PUT", "/v1/alerting/policy", { receivers: p.receivers, routes: p.routes, default: p.default, ...(p.escalation ? { escalation: p.escalation } : {}) }),
  };
}
export type NotifyApi = ReturnType<typeof createNotifyApi>;
