// The command registry: every UI action is a typed command with a stable id, a JSON-schema input and a description.
// Buttons, links, the palette, the agent panel and the automation API (window.nebula.commands) all go through
// `dispatch`, so a click and a scripted call take the same code path and the same permission checks.
// No DOM in this file: it is unit tested on its own.
import { validate } from "../agent/schema";
import { runInAction } from "../../packages/sdk/src/trace";

export type Schema = Record<string, unknown>;
export type Source = "ui" | "automation";
export interface CommandSpec {
  /** A short human title, shown in a confirm dialog in place of the id (the description may be longer). */
  title?: string;
  /** Stable id, dotted lowercase: area.verb (for example extension.install). */
  id: string;
  description: string;
  /** JSON schema of the input object (the subset shell/agent/schema.ts validates). */
  input: Schema;
  /** Scope the caller needs (admin implies every scope). Checked before the handler; the server checks again. */
  scope?: string;
  /** Destructive commands run from automation only after a person agrees in a shell-owned dialog (Policy.confirm); a click is its own confirmation. */
  destructive?: boolean;
  /** Where the command comes from: "shell" or an extension id. */
  source?: string;
  /** Return false (or a reason) to hide the command from list() on this page (for example no agent panel yet). */
  available?(): boolean | string;
  /** G6.2: the `when` condition text the manifest declared for this command, and whether it holds now (listAll shows both; the command is unavailable while it does not). */
  when?: string;
  whenHolds?(): boolean;
  run(input: Record<string, unknown>, ctx: { source: Source }): unknown | Promise<unknown>;
}
export interface CommandInfo { id: string; description: string; input: Schema; scope: string | null; destructive: boolean; source: string; available: boolean; reason?: string; allowed: boolean; when?: string; whenHolds?: boolean }
export interface ConfirmRequest { id: string; description: string; input: Record<string, unknown>; /** X25.p31-4: a person reads a title, not an id; shown in place of the id when given */ label?: string; /** the question the dialog asks, when it is not the scripted-run one */ heading?: string }
export type ErrorCode = "unknown_command" | "invalid_input" | "automation_disabled" | "forbidden" | "confirm_required" | "unavailable" | "confirm_declined" | "rate_limited" | "failed";
export class CommandError extends Error {
  constructor(public code: ErrorCode, message: string) { super(`${code}: ${message}`); this.name = "CommandError"; }
}

export interface Policy {
  /** Scopes of the signed-in user. undefined = unknown: commands that need a scope are then refused (fail closed). */
  scopes?: readonly string[];
  /** Whether scripted calls are allowed at all (config ui.automation.enabled for this tenant). */
  automation(): boolean;
  /** Called after every run, scripted or by a click (journey telemetry, X33.2): the id, who started it, whether it is destructive and how it ended. Never the input. */
  onRun?(e: { id: string; source: Source; destructive: boolean; ok: boolean; error?: string; ms: number }): void;
  /** Called after every scripted run, for the visible indicator and audit hooks. */
  onAutomation?(e: { id: string; ok: boolean; error?: string }): void;
  /** Asks a person to approve a destructive scripted command. Must be a shell-owned dialog that only a trusted user click can answer. */
  confirm?(req: ConfirmRequest): Promise<boolean>;
  /** Test/headless runs only (server config ui.automation.auto_confirm, honoured in test mode): run(..., { confirm: true }) pre-approves. */
  autoConfirm?(): boolean;
  /** At most this many scripted runs per minute per page (0 = no limit). A UX guard against runaway loops, not a security control: a reload resets it. */
  ratePerMinute?: number;
  now?(): number;
}

export function createCommands(policy: Policy) {
  const reg = new Map<string, CommandSpec>();
  const stamps: number[] = [];
  const now = () => (policy.now ?? Date.now)();
  const has = (scope?: string) => !scope || (policy.scopes !== undefined && (policy.scopes.includes("admin") || policy.scopes.includes(scope)));

  const info = (c: CommandSpec): CommandInfo => {
    const a = c.available?.() ?? true;
    return { id: c.id, description: c.description, input: c.input, scope: c.scope ?? null, destructive: !!c.destructive, source: c.source ?? "shell",
      available: a === true, ...(typeof a === "string" ? { reason: a } : a === false ? { reason: "not available on this page" } : policy.scopes === undefined && c.scope ? { reason: "scopes unknown" } : {}), allowed: has(c.scope), ...(c.when !== undefined ? { when: c.when, whenHolds: c.whenHolds?.() === true } : {}) };
  };

  // What ran, newest last (ids and outcomes only, never inputs): lets a script or a test confirm that a click and a call share the dispatcher.
  const log: { id: string; source: Source; ok: boolean; error?: string; at: number }[] = [];
  async function dispatch(id: string, input: unknown, o: { source: Source; confirm?: boolean }): Promise<unknown> {
    const t0 = now();
    const report = (ok: boolean, error?: string) => { try { policy.onRun?.({ id, source: o.source, destructive: !!reg.get(id)?.destructive, ok, error, ms: now() - t0 }); } catch { /* telemetry never changes the outcome */ } };
    try {
      const r = await exec(id, input, o);
      log.push({ id, source: o.source, ok: true, at: now() });
      report(true);
      return r;
    } catch (e) {
      const code = e instanceof CommandError ? e.code : "failed";
      log.push({ id, source: o.source, ok: false, error: code, at: now() });
      report(false, code);
      throw e;
    } finally { if (log.length > 100) log.splice(0, log.length - 100); }
  }
  async function exec(id: string, input: unknown, o: { source: Source; confirm?: boolean }): Promise<unknown> {
    const auto = o.source === "automation";
    const fail: (code: ErrorCode, msg: string) => never = (code, msg) => { const e = new CommandError(code, msg); if (auto) policy.onAutomation?.({ id, ok: false, error: code }); throw e; };
    if (auto) {
      if (!policy.automation()) fail("automation_disabled", "scripted control of the UI is switched off (config ui.automation.enabled)");
      const limit = policy.ratePerMinute ?? 0;
      if (limit > 0) {
        const t = now();
        while (stamps.length && t - stamps[0] > 60_000) stamps.shift();
        if (stamps.length >= limit) fail("rate_limited", `more than ${limit} scripted commands in a minute`);
        stamps.push(t);
      }
    }
    const c = reg.get(id);
    if (!c) return fail("unknown_command", `no command ${JSON.stringify(String(id).slice(0, 80))}`);
    const given = input === undefined || input === null ? {} : input;
    if (typeof given !== "object" || Array.isArray(given)) fail("invalid_input", "input must be an object");
    const errs = validate(c.input, given, "input");
    if (errs.length) fail("invalid_input", errs.slice(0, 5).join("; "));
    if (!has(c.scope)) fail("forbidden", `needs the ${c.scope} scope`);
    const a = c.available?.() ?? true;
    if (a !== true) fail("unavailable", typeof a === "string" ? a : "not available on this page");
    if (auto && c.destructive && !(o.confirm === true && policy.autoConfirm?.() === true)) {
      // A caller-supplied confirm proves nothing. Ask the person, in a dialog the shell owns.
      if (!policy.confirm) fail("confirm_required", `${id} is destructive and needs a person to approve it`);
      if (!(await policy.confirm({ id, description: c.description, input: given as Record<string, unknown>, ...(id.startsWith("ext.") ? { label: c.title ?? c.description } : {}) }))) fail("confirm_declined", `a person declined ${id}`);
    }
    try {
      // X43.2: one correlation id for everything the command starts (API calls made before its first await carry it)
      const r = await runInAction(() => c.run(given as Record<string, unknown>, { source: o.source }));
      if (auto) policy.onAutomation?.({ id, ok: true });
      return r === undefined ? null : r;
    } catch (e) {
      if (e instanceof CommandError || !auto) throw e; // a click keeps the original error (the screens show the API's own message)
      const msg = String((e as Error)?.message ?? e);
      if (auto) policy.onAutomation?.({ id, ok: false, error: "failed" });
      const status = (e as { status?: number })?.status;
      throw new CommandError(status === 403 ? "forbidden" : "failed", msg);
    }
  }

  return {
    register(spec: CommandSpec): { dispose(): void } {
      if (!/^[a-z][a-z0-9_]*(\.[a-zA-Z0-9_-]+)+(\/[a-z0-9][a-z0-9_.-]{0,63})?$/.test(spec.id)) throw new Error("command id must look like area.verb: " + spec.id);
      reg.set(spec.id, spec);
      return { dispose: () => { if (reg.get(spec.id) === spec) reg.delete(spec.id); } };
    },
    get: (id: string) => reg.get(id),
    history: () => log.map((x) => ({ ...x })),
    /** Everything registered, with availability and whether the caller's scopes allow it. */
    all: (): CommandInfo[] => [...reg.values()].map(info).sort((a, b) => a.id.localeCompare(b.id)),
    /** What can run right now. */
    runnable: (): CommandInfo[] => [...reg.values()].map(info).filter((c) => c.available && c.allowed).sort((a, b) => a.id.localeCompare(b.id)),
    /** Internal path of the UI (buttons, links, palette). */
    ui: (id: string, input?: unknown) => dispatch(id, input, { source: "ui" }),
    /** The automation path: same checks plus the automation switch, rate limit and confirm rule. */
    automation: (id: string, input?: unknown, o?: { confirm?: boolean }) => dispatch(id, input, { source: "automation", confirm: o?.confirm }),
  };
}
export type Commands = ReturnType<typeof createCommands>;
