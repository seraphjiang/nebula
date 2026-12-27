// Data model shared by Explore, Dashboards and Search: saved queries, dashboards, grid layout, and the
// versioned JSON export/import format. Pure functions only (no DOM), so everything here is unit tested.
import type { Range } from "./timerange";

export const COLS = 12;
export const MIN_W = 2, MIN_H = 2;
/** Version of the dashboard export format. Bump when the shape changes and add a step to migrate(). */
export const DASHBOARD_SCHEMA_VERSION = 1;
export const EXPORT_KIND = "nebula.dashboard";

export type Viz = "timeseries" | "table" | "stat";

export interface SavedQuery {
  id: string;
  name: string;
  datasourceId: string;
  query: unknown;
  range?: Range;
  maxRows?: number;
  updatedAt: string;
}

export interface Panel {
  id: string;
  title: string;
  datasourceId: string;
  query: unknown;
  viz: Viz;
  x: number; y: number; w: number; h: number;
  /** When set the panel ignores the dashboard time range. */
  timeRange?: Range;
  maxRows?: number;
}

export interface Dashboard {
  id: string;
  name: string;
  description?: string;
  tags?: string[];
  timeRange: Range;
  panels: Panel[];
  updatedAt: string;
}

export const QUERY_PREFIX = "queries:";
export const DASH_PREFIX = "dashboards:";

/** Storage-safe id (keys allow A-Za-z0-9._:-) built from a name plus a random suffix. */
export function newId(name = "", rnd: () => number = Math.random): string {
  const slug = name.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 24);
  const r = Math.floor(rnd() * 36 ** 6).toString(36).padStart(6, "0");
  return slug ? `${slug}-${r}` : r;
}

// ---------- grid layout ----------
export type Box = Pick<Panel, "x" | "y" | "w" | "h">;
/** What the grid maths needs from a panel of any model version (v1 `Panel` here, v2 in panel-model.ts). */
export type Placed = Box & { id: string };
export const overlaps = (a: Box, b: Box) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;

export function clampBox<T extends Box>(p: T): T {
  const w = Math.max(MIN_W, Math.min(COLS, Math.round(p.w))), h = Math.max(MIN_H, Math.round(p.h));
  return { ...p, w, h, x: Math.max(0, Math.min(COLS - w, Math.round(p.x))), y: Math.max(0, Math.round(p.y)) };
}

/** Resolve overlaps and pull panels up. The anchor panel keeps its spot; everything else flows around it. */
export function settle<T extends Placed>(panels: readonly T[], anchorId?: string): T[] {
  const order = [...panels].map((p) => clampBox(p)).sort((a, b) => (a.id === anchorId ? -1 : b.id === anchorId ? 1 : a.y - b.y || a.x - b.x));
  const placed: T[] = [];
  for (const p of order) {
    let q = p;
    if (p.id !== anchorId) { q = { ...p, y: 0 }; while (placed.some((o) => overlaps(o, q))) q = { ...q, y: q.y + 1 }; }
    placed.push(q);
  }
  const byId = new Map(placed.map((p) => [p.id, p]));
  return panels.map((p) => byId.get(p.id)!); // original order, stable for rendering and tab order
}

export const movePanel = <T extends Placed>(panels: readonly T[], id: string, dx: number, dy: number): T[] =>
  settle(panels.map((p) => (p.id === id ? { ...p, x: p.x + dx, y: p.y + dy } : p)), id);
export const resizePanel = <T extends Placed>(panels: readonly T[], id: string, dw: number, dh: number): T[] =>
  settle(panels.map((p) => (p.id === id ? { ...p, w: p.w + dw, h: p.h + dh } : p)), id);

export const layoutHeight = (panels: readonly Box[]) => panels.reduce((m, p) => Math.max(m, p.y + p.h), 0);

/** A new panel at the bottom of the grid, 6 columns wide. */
export function addPanel<T extends Placed>(panels: readonly T[], p: Omit<T, keyof Box> & Partial<Box>): T[] {
  const np = clampBox({ x: 0, y: layoutHeight(panels), w: 6, h: 4, ...p } as unknown as T);
  return settle([...panels, np], np.id);
}

// ---------- export / import ----------
export function exportDashboard(d: Dashboard): string {
  return JSON.stringify({ kind: EXPORT_KIND, schemaVersion: DASHBOARD_SCHEMA_VERSION, dashboard: d }, null, 2);
}

type Obj = Record<string, unknown>;
const isObj = (v: unknown): v is Obj => !!v && typeof v === "object" && !Array.isArray(v);

/** Older export versions to the current one. Version 0 used `ds` for the datasource id and `type` for viz. */
export function migrate(doc: Obj): Obj {
  let v = typeof doc.schemaVersion === "number" ? doc.schemaVersion : 0;
  let d = isObj(doc.dashboard) ? { ...doc.dashboard } : doc;
  if (v < 1) {
    const panels = Array.isArray(d.panels) ? d.panels : [];
    d = { ...d, panels: panels.map((p: unknown) => {
      if (!isObj(p)) return p;
      const { ds, type, ...rest } = p;
      return { ...rest, datasourceId: rest.datasourceId ?? ds, viz: rest.viz ?? type ?? "timeseries" };
    }) };
    v = 1;
  }
  return { kind: EXPORT_KIND, schemaVersion: v, dashboard: d };
}

export type ImportResult = { ok: true; dashboard: Dashboard } | { ok: false; errors: string[] };

/** Parse and validate an exported dashboard. Always returns a fresh id when `freshId` is set (import as copy). */
export function importDashboard(text: string, opts: { freshId?: boolean; now?: string } = {}): ImportResult {
  let raw: unknown;
  try { raw = JSON.parse(text); } catch (e) { return { ok: false, errors: ["Not valid JSON: " + (e as Error).message] }; }
  if (!isObj(raw)) return { ok: false, errors: ["Expected a JSON object."] };
  if (typeof raw.schemaVersion === "number" && raw.schemaVersion > DASHBOARD_SCHEMA_VERSION)
    return { ok: false, errors: [`This file uses schema version ${raw.schemaVersion}; this build understands up to ${DASHBOARD_SCHEMA_VERSION}. Update Nebula and try again.`] };
  if (raw.kind !== undefined && raw.kind !== EXPORT_KIND) return { ok: false, errors: [`Unexpected kind ${JSON.stringify(raw.kind)}; expected ${EXPORT_KIND}.`] };
  const d = migrate(raw).dashboard as Obj;
  const errors: string[] = [];
  if (typeof d.name !== "string" || !d.name.trim()) errors.push("dashboard.name must be a non-empty string.");
  const tr = d.timeRange;
  if (tr !== undefined && !(isObj(tr) && typeof tr.from === "string" && typeof tr.to === "string")) errors.push("dashboard.timeRange must be {from, to} strings.");
  if (d.panels !== undefined && !Array.isArray(d.panels)) errors.push("dashboard.panels must be an array.");
  const panels: Panel[] = [];
  const seen = new Set<string>();
  (Array.isArray(d.panels) ? d.panels : []).forEach((p: unknown, i: number) => {
    if (!isObj(p)) { errors.push(`panels[${i}] must be an object.`); return; }
    if (typeof p.datasourceId !== "string" || !p.datasourceId) errors.push(`panels[${i}].datasourceId must be a string.`);
    if (!["timeseries", "table", "stat"].includes(String(p.viz))) errors.push(`panels[${i}].viz must be timeseries, table or stat.`);
    for (const k of ["x", "y", "w", "h"]) if (p[k] !== undefined && !Number.isFinite(p[k])) errors.push(`panels[${i}].${k} must be a number.`);
    let id = typeof p.id === "string" && /^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(p.id) && !seen.has(p.id) ? p.id : newId("p");
    seen.add(id);
    panels.push(clampBox({ x: 0, y: 0, w: 6, h: 4, title: "Panel", query: {}, ...(p as object), id }) as Panel);
  });
  if (errors.length) return { ok: false, errors };
  const idOk = typeof d.id === "string" && /^[A-Za-z0-9][A-Za-z0-9._-]{0,80}$/.test(d.id);
  return { ok: true, dashboard: {
    id: !opts.freshId && idOk ? (d.id as string) : newId(String(d.name)),
    name: String(d.name).trim(),
    description: typeof d.description === "string" ? d.description : undefined,
    tags: Array.isArray(d.tags) ? d.tags.filter((t): t is string => typeof t === "string") : undefined,
    timeRange: isObj(tr) ? { from: String(tr.from), to: String(tr.to) } : { from: "now-1h", to: "now" },
    panels: settle(panels),
    updatedAt: opts.now ?? new Date().toISOString(),
  } };
}
