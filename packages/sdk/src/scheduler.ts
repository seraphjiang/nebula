// Scheduler types (X35.2, docs/SCHEDULER.md 3 to 5). A scheduler implementation (provider) owns only the clock: it is told which jobs
// and schedules exist and answers by sending a signed trigger. It receives no parameters, no identities and no secrets.

export type ScheduleType = "cron" | "interval" | "once";

/** One rule that says when a job runs. Cron has five fields (no seconds); an interval counts from an anchor; once is one time. */
export interface Schedule {
  type: ScheduleType;
  expr?: string;
  everySec?: number;
  at?: string;
  tz?: string;
  anchor?: string;
}

/** What a provider is told about a job: ids, version and schedules only. */
export interface Entry {
  jobId: string;
  version: number;
  schedules: Schedule[];
  notBefore?: string;
  notAfter?: string;
}

export interface EntryResult {
  jobId: string;
  accepted: boolean;
  /** Why not; an `unsupported` answer is an incident the core shows, never a quiet pause. */
  reason?: "unsupported" | "limit" | "invalid";
}

export interface Capabilities {
  types: ScheduleType[];
  minIntervalSec: number;
  tz: boolean;
  maxJobs: number;
}

export interface Health {
  state: "ok" | "degraded" | "failed";
  lagSeconds?: number;
}

/** The interface of an implementation. Sync is idempotent and always the full desired set for the tenant. */
export interface SchedulerProvider {
  id(): string;
  capabilities(): Capabilities;
  sync(tenantId: string, desired: Entry[]): Promise<EntryResult[]>;
  health(tenantId: string): Promise<Health>;
  close(): Promise<void>;
}

/**
 * The signed trigger sent to POST /v1/scheduler/triggers. `sig` is base64url HMAC-SHA256 over the canonical JSON of the other fields
 * in this field order, no spaces: {"v","kid","job","at","key","nonce","iat","exp"}. There is no tenant field: the tenant is the key's.
 * `key` is the run key of class `sched`: base32 lower case, no padding, of sha256 over length prefixed (8 byte big endian) tenant, job
 * id, "sched" and `at` as RFC 3339 UTC with nanoseconds trimmed of trailing zeros.
 */
export interface TriggerEnvelope {
  v: 1;
  kid: string;
  job: string;
  at: string;
  key: string;
  nonce: string;
  iat: number;
  exp: number;
  sig: string;
}

export interface TriggerResult {
  runId: string;
  state: string;
  /** True when the run key was already known: nothing was created. */
  replayed: boolean;
}

export type JobState = "active" | "paused" | "pending_review" | "expired" | "disabled";
export type RunState = "queued" | "running" | "succeeded" | "failed" | "denied" | "skipped" | "timed_out" | "cancelled" | "missed";
export type RunClass = "sched" | "man";
