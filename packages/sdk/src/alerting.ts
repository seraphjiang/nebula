// Alerting types (X34.2a, ADR 0010, docs/ALERTING.md 2 to 8). A rule carries no recipient, channel or URL; routing is an admin owned policy.
// Evaluation is the scheduler job kind `alert.evaluate`, one job per rule group, under a service identity bound to the group. The server
// side lives in core/server/alerting; tests/unit/alerting-sdk.test.mjs keeps the closed lists equal to the Go ones.

/** A time span as a string: a number and s, m, h or d ("30s", "5m", "4h", "7d"); at most one year. */
export type Duration = string;

export type Severity = "info" | "warning" | "critical";
export const SEVERITIES: readonly Severity[] = ["info", "warning", "critical"];

export type RuleState = "draft" | "active" | "paused" | "pending_review" | "denied";

export type Expr =
  | { kind: "query"; datasource: string; query: string; /** Optional; empty takes the first language of the data source type. Part of the approval hash only when set. */ language?: "ppl" | "promql" | "sql"; params?: Record<string, string | number | boolean> }
  | { kind: "savedQuery"; id: string; revision?: number; contentHash?: string }
  | { kind: "anomaly"; source: Expr; detector: string; sensitivity: "low" | "medium" | "high"; seasonality?: "none" | "daily" | "weekly" | "auto" };

export type Condition =
  | { op: "gt" | "gte" | "lt" | "lte" | "eq" | "ne"; value: number; reduce: "last" | "avg" | "min" | "max" | "sum" | "count"; window?: Duration }
  | { op: "outside_band" }
  | { op: "absent" };

export interface AlertRule {
  id: string;
  group: string;
  /** Plain text, 3 to 80 characters: no markup, link text, control or direction characters. */
  name: string;
  expr: Expr;
  condition: Condition;
  for?: Duration;
  keepFiring?: Duration;
  noData?: "nodata" | "ok" | "keep";
  onError?: "error" | "keep";
  severity?: Severity;
  /** Keys and values from the tenant's label registry (`alerting.labels`) only. */
  labels?: Record<string, string>;
  /** Data (series) label keys routing may look at, at most 8. Routing otherwise sees only the rule's own labels and severity (R93-01). Part of the binding hash when set. */
  routeLabelKeys?: string[];
  state?: RuleState;
  version?: number;
}

export interface RuleGroup {
  /** The last evaluation skipped queries because the workspace was over its evaluation budget. */
  lagging?: boolean;
  id: string;
  name: string;
  interval: Duration;
  /** The service identity (purpose alert) the group is bound to. */
  identity: string;
  /** At most MAX_GROUP_RULES. */
  rules: AlertRule[];
  state?: "active" | "paused" | "pending_review" | "denied";
  pausedUntil?: string;
  pauseReason?: string;
}
export const MAX_GROUP_RULES = 50;
export const MAX_LABELS = 16;
export const MAX_LABEL_VALUE = 64;

export interface LabelDef { key: string; enum?: string[]; pattern?: string; external?: boolean }

/** State of one alert instance (one series). Only a change to firing, resolved, nodata or error is a notification event. */
export type AlertState = "normal" | "pending" | "firing" | "resolving" | "resolved" | "nodata" | "error";
export const ALERT_STATES: readonly AlertState[] = ["normal", "pending", "firing", "resolving", "resolved", "nodata", "error"];
export function notifiesOn(from: AlertState, to: AlertState): boolean {
  return from !== to && (to === "firing" || to === "resolved" || to === "nodata" || to === "error");
}

export interface AlertInstance {
  rule: string;
  fingerprint: string;
  state: AlertState;
  since: string;
  /** Masked unless the reader holds `query` on the rule's datasource now. */
  value?: number | null;
  acknowledged?: { by: string; at: string; note?: string };
  /** Computed at dispatch, never stored as state. */
  silencedBy?: string[];
}

export type MatcherOp = "=" | "!=" | "=~" | "!~";
export const MATCHER_OPS: readonly MatcherOp[] = ["=", "!=", "=~", "!~"];
export interface Matcher { key: string; op: MatcherOp; value: string }

export interface Silence {
  id?: string;
  matchers: Matcher[];
  ruleIds?: string[];
  startsAt: string;
  /** Required; no indefinite silence. At most `alerting.silence.max_hours` (SECURITY-LEVELS C23) from now. */
  endsAt: string;
  /** Plain text, 3 to 200 characters. */
  reason: string;
  createdBy?: string;
}
/** A silence selecting more rules than this, or with no positive anchor, needs an alert admin with step-up. */
export const BROAD_SILENCE_RULES = 10;

export interface Receiver { id: string; channel?: string; recipients?: string[]; sendResolved?: boolean; labelsIncluded?: string[] }
export interface Route { match: Matcher[]; receiver: string; groupBy?: string[]; groupWait?: Duration; groupInterval?: Duration; repeatInterval?: Duration; continue?: boolean }
export interface RoutingPolicy { receivers: Receiver[]; routes: Route[]; default: string; escalation?: { after: Duration; to: string }[] }

/** The fields of a rule a caller writes (the server assigns id, state and version; a new rule waits for the approval of its group). */
export type AlertRuleInput = Omit<AlertRule, "id" | "state" | "version"> & { draft?: boolean };
export type SilenceInput = Omit<Silence, "id" | "createdBy">;

/**
 * ctx.alerts. Reads need the permission `alerts:read` (`alerts:write` and `alerts:silence` carry it); rule writes and acknowledging need
 * `alerts:write`; silences need `alerts:silence`. The calls run as the signed-in person: the server still checks `read`, `write` or `create`
 * on each rule, group and silence, and a rule is never evaluated before a person approved its group. `alerts:admin` (approving a group, the
 * routing policy, the system silence) is not available to extensions. Pass `{ dryRun: true }` to validate a write without storing it.
 */
export interface AlertsApi {
  rules(opts?: { group?: string }): Promise<readonly AlertRule[]>;
  groups(): Promise<readonly RuleGroup[]>;
  /** Of one rule, or (no `rule`) of the first 100 rules the caller may read. */
  instances(opts?: { rule?: string; state?: AlertState }): Promise<readonly AlertInstance[]>;
  silences(): Promise<readonly Silence[]>;
  createRule(rule: AlertRuleInput, opts?: { dryRun?: boolean }): Promise<AlertRule>;
  ack(rule: string, fingerprint: string, note?: string): Promise<void>;
  createSilence(silence: SilenceInput, opts?: { dryRun?: boolean }): Promise<Silence>;
  expireSilence(id: string): Promise<void>;
}

// ---- detectors ----

/** What a detector returns for the recent window. */
export interface ScoreResult { score: number[]; expected: number[]; lower: number[]; upper: number[]; anomalous: boolean[]; confidence: number }
export type DetectorParams = Record<string, string | number | boolean>;
export interface FitResult { model: Uint8Array; points: number }

/**
 * The detector contract (`contributes.detectors`). Pure: it receives numbers and timestamps only (never labels, query text or tenant ids), has
 * no network, storage, clock or secrets, and runs under fuel and memory limits. The model is at most 256 KiB.
 */
export interface Detector {
  fit(history: Float64Array, times: Float64Array, params: DetectorParams): FitResult;
  score(model: Uint8Array, recent: Float64Array, times: Float64Array, params: DetectorParams): ScoreResult;
}

/** An entry of `contributes.detectors` (schema/extension.manifest.schema.json). */
export interface DetectorContribution {
  id: string;
  title: string;
  engines: { detector: string };
  runtime: { kind: "builtin" | "wasm"; module?: string };
  params?: { key: string; type: "enum" | "number" | "integer" | "boolean"; values?: string[]; default?: unknown; min?: number; max?: number }[];
  minHistory?: string;
  step?: string;
  limits?: { maxPoints?: number; maxMillis?: number };
}
