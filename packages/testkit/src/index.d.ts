// Types of @nebula/testkit. Page and Browser come from playwright-core.
import type { Browser, Page, BrowserContext, Locator } from "playwright-core";

export type Role = "admin" | "editor" | "viewer";
export interface Who { role: Role; tenant: string; token: string; storageState: object; headers: Record<string, string>; call(method: string, path: string, body?: unknown): Promise<Response> }
export interface Server {
  url: string; origin: string; basePath: string; dir: string; extDir: string; bin: string; testMode: boolean; ids: string[]; pid?: number;
  logs(): string; stdout(): string; stop(): Promise<void>;
  loginAs(role?: Role, tenant?: string): Promise<Who>;
  installAndApprove(id: string, opts?: InstallOptions): Promise<unknown>;
}
export interface StartOptions {
  /** ids of directories under extensions/ of the nebula repository (built first; in-repo only) */
  extensions?: string[];
  /** a built extension directory (holds nebula.json), or a directory of them */
  extensionDir?: string | string[];
  /** a .nebulaext package (see `nebula ext pack`) */
  package?: string | string[];
  bin?: string; basePath?: string; env?: Record<string, string>; testMode?: boolean;
  args?: string[] | ((c: { port: number; url: string; origin: string }) => string[]);
}
export interface InstallOptions { policy?: "opt-in" | "default-on" | "required"; grant?: "requested" | string[]; role?: Role; tenant?: string }

export function startServer(opts?: StartOptions): Promise<Server>;
export function resolveBinary(bin?: string): Promise<string>;
export function repoRoot(from?: string): string;
export function loginAs(server: Server, role?: Role, tenant?: string): Promise<Who>;
export function installAndApprove(server: Server, id: string, opts?: InstallOptions): Promise<unknown>;
export const ROLES: Role[];

export interface Opened { page: Page; context: BrowserContext; who: Who; problems: string[]; close(): Promise<void> }
export interface OpenedExtension extends Opened { id: string; route: string; host: Locator; locator(selector: string): Locator }
export function launchBrowser(): Promise<Browser>;
export function openPage(browser: Browser, server: Server, opts?: { role?: Role; tenant?: string; path?: string; viewport?: { width: number; height: number }; who?: Who }): Promise<Opened>;
/** Only for servers in test mode: opens extension shadow roots so locators can see inside. */
export function openExtension(browser: Browser, server: Server, id: string, opts?: { role?: Role; tenant?: string; route?: string }): Promise<OpenedExtension>;
export function captureRoots(target: Page | BrowserContext, opts?: { forceOpen?: boolean }): Promise<void>;
export const axePath: string;

export interface CommandInfo { id: string; description: string; input: Record<string, unknown>; scope: string | null; destructive: boolean; source: string; available: boolean; reason?: string; allowed: boolean }
export type CommandResult = { ok: true; result: unknown } | { ok: false; code: string; message: string };
export function describe(page: Page): Promise<{ route: { path: string }; commands: CommandInfo[]; [k: string]: unknown }>;
export function runCommand(page: Page, id: string, input?: unknown, opts?: { confirm?: boolean }): Promise<CommandResult>;
export function listCommands(page: Page, all?: boolean): Promise<CommandInfo[]>;
export type Decision = { command: string; input?: unknown; confirm?: boolean } | { done: true; answer?: unknown };
export function runAgent(page: Page, policy: (ctx: Awaited<ReturnType<typeof describe>>, memory: { results: Record<string, unknown>; last: unknown }) => Decision | Promise<Decision>, opts?: { maxSteps?: number }): Promise<{ answer: unknown; steps: number; trace: { command: string; ok: boolean; code?: string }[] }>;
export function script(steps: { command: string; input?: unknown; confirm?: boolean }[]): Parameters<typeof runAgent>[1];

export interface CheckResult { check: string; ok: boolean; errors: string[]; warnings: string[]; skipped?: string; [k: string]: unknown }
export function checkManifest(dir: string): CheckResult;
export function checkPermissions(dir: string): CheckResult;
export function checkBundleBudget(dir: string, budget?: { js?: number; css?: number }): CheckResult;
export function checkCommands(page: Page, id: string): Promise<CheckResult>;
export function checkNoSecretsAccepted(page: Page, id: string): Promise<CheckResult>;
export function checkIsolation(opened: OpenedExtension & { browser: Browser; server: Server; role: Role; tenant: string }): Promise<CheckResult>;
export function checkA11y(opened: { page: Page }, opts?: { failOn?: string[]; disable?: string[] }): Promise<CheckResult>;
export function checkUninstallCleanup(o: { server: Server; browser: Browser; id: string; role?: Role; tenant?: string; route?: string }): Promise<CheckResult>;
export function runConformance(o: { dir: string; server?: Server; browser?: Browser; bin?: string; budget?: { js?: number; css?: number }; a11y?: { failOn?: string[]; disable?: string[] }; skip?: string[]; role?: Role; tenant?: string; route?: string }): Promise<CheckResult[]>;
export function assertConformance(results: CheckResult[]): void;
export function formatResults(results: CheckResult[]): string;
export function readManifest(dir: string): Record<string, any>;

export interface SchedulerProvider {
  id: string; capabilities(): { types: string[]; minIntervalSec?: number; tz?: boolean; maxJobs?: number };
  attach(host: { fire(tenant: string, jobId: string, at: Date): Promise<unknown> }): void;
  sync(tenant: string, entries: { jobId: string; version: number; schedules: { type: string; expr?: string; tz?: string }[] }[]): Promise<{ jobId: string; accepted: boolean; reason?: string }[]>;
  health(tenant: string): Promise<{ state: string }> | { state: string };
  close(): Promise<void> | void;
}
export function conformScheduler(provider: SchedulerProvider, o: { advance: (to: Date) => Promise<void> | void; start?: Date; skip?: string[] }): Promise<CheckResult[]>;
export interface JobContext { runKey: string; signal: AbortSignal; env: Record<string, string>; call(need: string, ...args: unknown[]): Promise<unknown>; effect<T>(name: string, fn?: () => Promise<T> | T, key?: string): Promise<T | undefined>; log(...args: unknown[]): void }
export interface JobKind { id: string; paramsSchema: Record<string, any>; idempotent: boolean; needs: string[]; timeoutMs: number; samples?: unknown[]; run(ctx: JobContext, params: any): Promise<unknown> | unknown }
export function conformJob(kind: JobKind, o?: { skip?: string[] }): Promise<CheckResult[]>;

export interface NotifyDriver {
  send(r: { channel: Record<string, any>; config: Record<string, unknown>; secrets: Record<string, string>; message: Record<string, unknown>; idempotencyKey: string; forceError?: boolean }): Promise<{ status: string; reason?: string }>;
  observe(): Promise<{ requests?: { host?: string; body?: string }[]; logs?: unknown[]; records?: unknown[]; errors?: unknown[]; audit?: unknown[] }>;
  server?: { host: string; redirectTo(url: string | null): void; hits(): { host: string; path?: string }[] };
}
export function conformNotify(channelType: Record<string, any>, o?: { driver?: NotifyDriver; skip?: string[] }): Promise<CheckResult[]>;
export function mockChannel(): NotifyDriver & { id: string };
export function checkChannelDeclaration(channelType: Record<string, any>): string[];
export function hostProblem(host: string): string;
export function mustNotContain(format: string, out: string): string[];
export const INJECTION_FIXTURES: string[];
export interface DetectorLike { fit(history: Float64Array, times: Float64Array, params: Record<string, unknown>): { model: Uint8Array; points: number }; score(model: Uint8Array, recent: Float64Array, times: Float64Array, params: Record<string, unknown>): Record<string, any> }
export function conformDetector(detector: DetectorLike, o?: { contribution?: Record<string, any>; skip?: string[]; params?: Record<string, unknown>; history?: { v: Float64Array; t: Float64Array } }): Promise<CheckResult[]>;
export const referenceDetector: DetectorLike;
export function checkScore(result: unknown, n: number): string[];
export const MAX_MODEL_BYTES: number;
