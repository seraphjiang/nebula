// Notification types (X34.2a, ADR 0010, docs/NOTIFICATIONS.md 3 to 5). A channel is a data egress sink: the core builds the message from a
// closed template and typed variables, redacts and escapes it, and performs the transport. A channel extension declares an adapter (data);
// it holds no code that sees a message or a secret in this version. The server side lives in core/server/notify and the manifest check in
// core/server/manifest/notify.go; tests/unit/alerting-sdk.test.mjs keeps these lists equal to the Go ones.

export type NotifyClass = "alert" | "report" | "workflow" | "system" | "test";
export const NOTIFY_CLASSES: readonly NotifyClass[] = ["alert", "report", "workflow", "system", "test"];

export type ChannelState = "active" | "disabled" | "failing" | "blocked" | "pending_review";

export type NotifyRefusal =
  | "channel_unknown"
  | "not_allowed"
  | "recipient_not_allowed"
  | "rate"
  | "disabled"
  | "policy"
  | "template_unknown"
  | "vars_invalid"
  | "level";
export const NOTIFY_REFUSALS: readonly NotifyRefusal[] = [
  "channel_unknown", "not_allowed", "recipient_not_allowed", "rate", "disabled", "policy", "template_unknown", "vars_invalid", "level",
];

/** Wire protocols the core implements for declarative adapters. */
export type NotifyProtocol = "http-post" | "smtp";
export const NOTIFY_PROTOCOLS: readonly NotifyProtocol[] = ["http-post", "smtp"];

/** Escaping profiles applied to every variable. */
export type NotifyFormat = "text" | "markdown-lite" | "html-email" | "json";
export const NOTIFY_FORMATS: readonly NotifyFormat[] = ["text", "markdown-lite", "html-email", "json"];

/** The only slots a body map of a channel type may use: the fields of NotifyMessage. */
export const NOTIFY_BODY_SLOTS: readonly string[] = ["title", "summary", "state", "severity", "at", "link", "count", "class", "id"];

export type TemplateVarType = "string" | "int" | "enum" | "link";
export interface TemplateVar {
  type: TemplateVarType;
  /** string: most characters. */
  max?: number;
  /** enum: allowed values. */
  enum?: readonly string[];
  required: boolean;
}
export interface NotifyTemplate {
  id: string;
  class: NotifyClass;
  vars: Readonly<Record<string, TemplateVar>>;
}

const ALERT_STATES = ["firing", "resolved", "nodata", "error"] as const;
const SEVERITIES = ["info", "warning", "critical"] as const;

/** The core templates of v1 (text lives on the server). Extensions cannot add templates yet. */
export const NOTIFY_TEMPLATES: readonly NotifyTemplate[] = [
  { id: "alert.group", class: "alert", vars: { rule: { type: "string", max: 80, required: true }, state: { type: "enum", enum: ALERT_STATES, required: true }, count: { type: "int", required: true }, link: { type: "link", required: true }, severity: { type: "enum", enum: SEVERITIES, required: false }, value: { type: "string", max: 64, required: false } } },
  { id: "alert.resolved", class: "alert", vars: { rule: { type: "string", max: 80, required: true }, link: { type: "link", required: true } } },
  { id: "report.ready", class: "report", vars: { report: { type: "string", max: 80, required: true }, rows: { type: "int", required: true }, link: { type: "link", required: true } } },
  { id: "system.scheduler_lag", class: "system", vars: { lagSeconds: { type: "int", required: true }, link: { type: "link", required: true } } },
  { id: "system.storm", class: "system", vars: { channel: { type: "string", max: 80, required: true }, count: { type: "int", required: true }, link: { type: "link", required: true } } },
  { id: "system.rate_limited", class: "system", vars: { limit: { type: "int", required: true }, link: { type: "link", required: true } } },
  { id: "system.alert_rule_paused", class: "system", vars: { rule: { type: "string", max: 80, required: true }, link: { type: "link", required: true } } },
  { id: "system.alert_review", class: "system", vars: { group: { type: "string", max: 80, required: true }, link: { type: "link", required: true } } },
  { id: "system.alert_lagging", class: "system", vars: { count: { type: "int", required: true }, link: { type: "link", required: true } } },
  { id: "center.submission_waiting", class: "workflow", vars: { extension: { type: "string", max: 80, required: true }, version: { type: "string", max: 40, required: true }, link: { type: "link", required: true } } },
  { id: "center.submission_approved", class: "workflow", vars: { extension: { type: "string", max: 80, required: true }, version: { type: "string", max: 40, required: true }, link: { type: "link", required: true } } },
  { id: "center.submission_rejected", class: "workflow", vars: { extension: { type: "string", max: 80, required: true }, version: { type: "string", max: 40, required: true }, link: { type: "link", required: true } } },
  { id: "center.version_yanked", class: "workflow", vars: { extension: { type: "string", max: 80, required: true }, version: { type: "string", max: 40, required: true }, link: { type: "link", required: true } } },
  { id: "center.version_revoked", class: "workflow", vars: { extension: { type: "string", max: 80, required: true }, version: { type: "string", max: 40, required: true }, link: { type: "link", required: true } } },
  { id: "notify.channel_no_recipients", class: "workflow", vars: { channel: { type: "string", max: 80, required: true }, link: { type: "link", required: true } } },
  { id: "audit.chain_broken", class: "workflow", vars: { link: { type: "link", required: true } } },
  { id: "audit.row_key_unreadable", class: "workflow", vars: { link: { type: "link", required: true } } },
  { id: "audit.checkpoint_late", class: "workflow", vars: { link: { type: "link", required: true } } },
  { id: "center.key_revoked", class: "workflow", vars: { link: { type: "link", required: true } } },
  { id: "store.source_unreachable", class: "workflow", vars: { source: { type: "string", max: 80, required: true }, link: { type: "link", required: true } } },
  { id: "store.extension_not_loaded", class: "workflow", vars: { extension: { type: "string", max: 80, required: true }, link: { type: "link", required: true } } },
  { id: "store.extension_id_long", class: "workflow", vars: { extension: { type: "string", max: 80, required: true }, link: { type: "link", required: true } } },
  { id: "store.version_blocked", class: "workflow", vars: { extension: { type: "string", max: 80, required: true }, version: { type: "string", max: 40, required: true }, link: { type: "link", required: true } } },
  { id: "system.channel_failing", class: "system", vars: { channel: { type: "string", max: 80, required: true }, failures: { type: "int", required: true }, link: { type: "link", required: true } } },
  { id: "test", class: "test", vars: {} },
];

/** The closed message model: the only fields a template or adapter ever sees. */
export interface NotifyMessage {
  id: string;
  class: NotifyClass;
  tenant: string;
  title: string;
  summary: string;
  state?: "firing" | "resolved" | "nodata" | "error" | "info";
  severity?: "info" | "warning" | "critical";
  at: string;
  /** Absolute link to a Nebula page on the tenant's own origin; nothing else. */
  link: string;
  count?: number;
  items?: { name: string; state: string; value?: string }[];
  /** Only keys the receiver includes; values redacted. */
  labels?: Record<string, string>;
  dedupeKey: string;
}

export interface NotifyRequest {
  template: string;
  vars: Record<string, string | number>;
  target: { receiver: string } | { channel: string; recipients?: string[] };
  idempotencyKey: string;
  /** Declared by the sender and audited, for example "alert.group" or "report.delivery". */
  purpose: string;
}

export interface DeliveryStatus {
  id: string;
  status: "queued" | "sent" | "failed" | "dead" | "suppressed";
  /** A code, never a provider response: dns, connect, tls, timeout, status_4xx, status_5xx, refused. */
  reason?: string;
  attempts: number;
  effectKey: string;
}

export interface ChannelInfo {
  id: string;
  name: string;
  type: string;
  external: boolean;
  state: ChannelState;
}

/** ctx.notify, permission notify:send. A sender never passes free text and never picks a host. */
export interface NotifyApi {
  /** Only channels the caller may `use`. */
  channels(): Promise<readonly ChannelInfo[]>;
  send(req: NotifyRequest): Promise<{ id: string; status: "queued" | "refused"; reason?: NotifyRefusal }>;
  status(id: string): Promise<DeliveryStatus>;
}

/** An entry of `contributes.notifications` (schema/extension.manifest.schema.json). Needs the notify:provide permission. */
export interface NotificationContribution {
  id: string;
  title: string;
  engines: { notify: string };
  adapter: {
    kind: "declarative";
    protocol: NotifyProtocol;
    request?: { method: "POST"; contentType: "application/json" | "application/x-www-form-urlencoded" | "text/plain"; bodyMap: Record<string, string> };
    credential?: { slot: string; inject: "url" | "header" | "smtp-auth" };
  };
  egress: { hosts: string[] };
  configSchema?: object;
  credentialSlots?: { slot: string; label: string; kind: "url" | "bearer" | "basic" | "password" }[];
  format: NotifyFormat;
  limits?: { maxBodyBytes?: number; maxPerMinute?: number; timeoutMs?: number };
  recipients?: { kind: "none" | "address" | "handle" };
}
