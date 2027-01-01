// Frontend actions: browser-side things the agent may ask for. The allowlist is exactly: three built-ins plus the
// actions extensions registered through ctx.agent.registerAction. Nothing else can be named by the agent, input is
// validated against the declared schema, and everything not declared `safe` needs the user's click every time.
import { plain } from "./plain";
import type { HostRegistry } from "../../packages/sdk/src/host";
import { validate } from "./schema";

export interface ActionSpec {
  id: string; title: string; description: string; schema: Record<string, unknown>;
  /** true = no confirmation needed. Built-ins are never safe. */
  safe: boolean; source: string;
  run(input: unknown, signal: AbortSignal): unknown | Promise<unknown>;
}

export interface ActionDeps {
  registry: HostRegistry;
  navigate(path: string): void;
  /** Opens "agent", "palette" or a registered extension panel id. Returns false if there is no such panel. */
  openPanel(id: string): boolean;
  /** Shadow root of the extension view on screen, if any (the only DOM fill_form may touch). */
  routeRoot(): ShadowRoot | null;
}

import { isSafePath } from "../automation/paths";
export { isSafePath };

const SKIP_TYPES = new Set(["password", "hidden", "file", "button", "submit", "reset", "image"]);

export function fillForm(root: ParentNode | null, fields: { name: string; value: string | number | boolean }[]): { filled: string[]; notFound: string[] } {
  const filled: string[] = [], notFound: string[] = [];
  const all = root ? Array.from(root.querySelectorAll<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>("input, textarea, select")) : [];
  for (const f of fields) {
    const el = all.find((x) => !x.disabled && !(x as HTMLInputElement).readOnly && !SKIP_TYPES.has((x as HTMLInputElement).type) &&
      (x.name === f.name || x.id === f.name || x.getAttribute("aria-label") === f.name));
    if (!el) { notFound.push(f.name); continue; }
    if (el instanceof HTMLInputElement && (el.type === "checkbox" || el.type === "radio")) el.checked = f.value === true || f.value === "true";
    else {
      const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : el instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype;
      Object.getOwnPropertyDescriptor(proto, "value")?.set?.call(el, String(f.value)); // bypasses framework value trackers
    }
    el.dispatchEvent(new Event("input", { bubbles: true }));
    el.dispatchEvent(new Event("change", { bubbles: true }));
    filled.push(f.name);
  }
  return { filled, notFound };
}

/** A short digest (cyrb53) of the action id and its input: tells two proposals under one key apart. Not a security boundary. */
export function digestOf(actionId: unknown, input: unknown): string {
  const canon = (v: unknown): string => Array.isArray(v) ? "[" + v.map(canon).join(",") + "]" : v && typeof v === "object" ? "{" + Object.keys(v).sort().map((k) => JSON.stringify(k) + ":" + canon((v as Record<string, unknown>)[k])).join(",") + "}" : JSON.stringify(v) ?? "null";
  const s = String(actionId) + "|" + canon(input ?? {});
  let h1 = 0xdeadbeef, h2 = 0x41c6ce57;
  for (let i = 0; i < s.length; i++) { const c = s.charCodeAt(i); h1 = Math.imul(h1 ^ c, 2654435761); h2 = Math.imul(h2 ^ c, 1597334677); }
  h1 = Math.imul(h1 ^ (h1 >>> 16), 2246822507) ^ Math.imul(h2 ^ (h2 >>> 13), 3266489909);
  h2 = Math.imul(h2 ^ (h2 >>> 16), 2246822507) ^ Math.imul(h1 ^ (h1 >>> 13), 3266489909);
  return (4294967296 * (2097151 & h2) + (h1 >>> 0)).toString(36);
}

/** Most safe actions one turn may start without a click. */
export const MAX_AUTO_PER_TURN = 5;

export function createActionHost(d: ActionDeps) {
  const builtins: ActionSpec[] = [
    {
      id: "core.navigate", title: "Navigate", source: "core", safe: false,
      description: "Go to a page inside Nebula, for example /hello.",
      schema: { type: "object", required: ["path"], additionalProperties: false, properties: { path: { type: "string", maxLength: 512 } } },
      run(i) { const p = (i as { path: string }).path; if (!isSafePath(p)) throw new Error("path must be an absolute path inside the app"); d.navigate(p); return { navigated: p }; },
    },
    {
      id: "core.open_panel", title: "Open panel", source: "core", safe: false,
      description: "Open a panel: \"agent\", \"palette\" or the id of an extension panel.",
      schema: { type: "object", required: ["panel"], additionalProperties: false, properties: { panel: { type: "string", maxLength: 128 } } },
      run(i) { const id = (i as { panel: string }).panel; if (!d.openPanel(id)) throw new Error("no such panel: " + id); return { opened: id }; },
    },
    {
      id: "core.fill_form", title: "Fill form fields", source: "core", safe: false,
      description: "Fill text fields of the form on screen, matched by name, id or label. Does not submit and never touches password or file fields.",
      schema: { type: "object", required: ["fields"], additionalProperties: false, properties: { fields: { type: "array", maxItems: 20, items: {
        type: "object", required: ["name", "value"], properties: { name: { type: "string", maxLength: 128 }, value: {} } } } } },
      run(i) {
        const fields = (i as { fields: { name: string; value: unknown }[] }).fields;
        for (const f of fields) if (!["string", "number", "boolean"].includes(typeof f.value) || String(f.value).length > 10_000) throw new Error(`value of ${f.name} must be a short string, number or boolean`);
        return fillForm(d.routeRoot(), fields as { name: string; value: string }[]);
      },
    },
  ];

  const list = (): ActionSpec[] => [
    ...builtins,
    ...[...d.registry.actions.values()].map((a): ActionSpec => ({
      id: a.key, title: plain(a.title ?? a.id, 1000) || plain(a.id), description: plain(a.description ?? "", 1000), schema: (a.schema ?? {}) as Record<string, unknown>,
      safe: a.safe === true, source: a.extensionId, run: (i, s) => a.run(i, s),
    })),
  ];
  const get = (id: unknown): ActionSpec | undefined => (typeof id === "string" ? list().find((a) => a.id === id) : undefined);

  // R115-03: a safe action starts by itself, so how often is bounded. A block that is mounted again (the panel closed and opened, the list
  // redrawn) finds its earlier outcome here by the identity of its props and never runs again; and one turn starts at most MAX_AUTO_PER_TURN.
  // R116-06/R118-02/03: a block that has an identity (session, turn and tool call id: provider call ids repeat across sessions and turns)
  // keeps a record of what happened to it, so a reload or a remount never runs it again. The record holds the status and a digest of the
  // action id plus input (a different proposal under the same key never reuses it), not the output: sessionStorage is readable by every
  // script of the origin. The output lives in memory for as long as the page does. Without an identity it falls back to the props object.
  type Outcome = { phase: string; out: string; digest?: string };
  const byObject = new WeakMap<object, Outcome>();
  const SKEY = "nebula.agent.outcomes.v2", KEEP = 200;
  let byId: Map<string, Outcome> | undefined;
  const loadIds = (): Map<string, Outcome> => {
    if (byId) return byId;
    byId = new Map();
    try {
      const raw = JSON.parse(sessionStorage.getItem(SKEY) ?? "[]");
      if (Array.isArray(raw)) for (const r of raw.slice(-KEEP)) if (Array.isArray(r) && typeof r[0] === "string" && r[1] && typeof r[1].phase === "string" && typeof r[1].digest === "string") byId.set(r[0], { phase: r[1].phase, out: "", digest: r[1].digest });
    } catch { /* no storage: the record lives as long as this page */ }
    return byId;
  };
  const outcomes = {
    get(key: object | string | undefined, digest?: string): Outcome | undefined {
      const o = typeof key === "string" ? loadIds().get(key) : key ? byObject.get(key) : undefined;
      return o && (o.digest === undefined || digest === undefined || o.digest === digest) ? o : undefined;
    },
    set(key: object | string | undefined, v: Outcome): void {
      if (typeof key !== "string") { if (key) byObject.set(key, v); return; }
      const m = loadIds(); m.delete(key); m.set(key, v);
      while (m.size > KEEP) m.delete(m.keys().next().value as string);
      try { sessionStorage.setItem(SKEY, JSON.stringify([...m].map(([k, o]) => [k, { phase: o.phase, digest: o.digest ?? "" }]))); } catch { /* full or blocked */ }
    },
  };
  let autoThisTurn = 0;

  return {
    list, get,
    /** Where a block keeps what happened to it, so a new mount shows it instead of running the action again. */
    outcomes,
    /** A new turn begins (the person sent a message): the automatic runs start counting from zero. */
    newTurn() { autoThisTurn = 0; },
    /** Asks for one automatic run in this turn; false when the turn already used them all (the person can still click Run). */
    takeAuto(): boolean { if (autoThisTurn >= MAX_AUTO_PER_TURN) return false; autoThisTurn++; return true; },
    /** Resolve and validate a proposal from the agent. Never runs it. */
    check(id: unknown, input: unknown): { ok: true; spec: ActionSpec } | { ok: false; error: string } {
      const spec = get(id);
      if (!spec) return { ok: false, error: "This action is not on the allowlist: " + String(id).slice(0, 80) };
      const errs = validate(spec.schema, input ?? {}, "input");
      return errs.length ? { ok: false, error: errs.slice(0, 5).join("; ") } : { ok: true, spec };
    },
    async run(spec: ActionSpec, input: unknown, signal: AbortSignal): Promise<unknown> {
      return spec.run(input ?? {}, signal);
    },
  };
}
export type ActionHost = ReturnType<typeof createActionHost>;
