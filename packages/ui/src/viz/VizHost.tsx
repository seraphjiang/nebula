// VizHost: the one component every page uses to draw a result (ADR 0002 section 8). It resolves the type from ctx.viz, lazily loads it, mounts it
// into a shadow root it creates, and owns resize, theme, loading/empty/error/fallback states, the data table toggle, downloads and event mapping.
// A type only draws the ready state. No type is built in: with no packs the host shows the data as a table (the fallback), never a blank panel.
import { useCallback, useEffect, useId, useMemo, useRef, useState } from "preact/hooks";
import { Skeleton, EmptyState } from "../components.js";
import { Button } from "../primitives.js";
import { DataToggle, FramesTable } from "./DataToggle.js";
import { hostApiFor, type VizFacadeLike } from "./bridge.js";
import { Fallback } from "./Fallback.js";
import { mapEvent, type VizAction } from "./events.js";
import { csvBlob, fileName, jsonBlob, saveBlob, svgToPng } from "./export.js";
import { adoptVizStyles } from "./styles.js";
import { closestAttr, fillDefaults, readTheme, surfaceColor } from "./theme.js";
import type { VizEventLike, VizExportKind, VizFrameLike, VizHostApi, VizInfoLike, VizInputLike, VizInstanceLike, VizMode, VizPropsLike, VizSelectionLike, VizShape, VizThemeLike, VizTypeLike } from "./types.js";

export interface VizHostProps {
  /** ctx.viz. Missing, or a facade the shell never bound (a kit copy of its own), is the same as no packs installed. A host api written by hand (tests) is used as is. */
  viz?: VizFacadeLike | VizHostApi;
  /** Saved type id and the version it was saved with. Without a type the host picks the best scoring enabled type for the frames. */
  type?: string;
  version?: string;
  /** Saved options. Validated and filled with defaults before mount; invalid options never reach the type. */
  options?: unknown;
  frames: readonly VizFrameLike[];
  timeRange?: { from: number; to: number };
  stats?: VizInputLike["stats"];
  variables?: VizInputLike["variables"];
  mode?: VizMode;
  /** "fill" (default): the box the page gives it (at least 160 px high); or a fixed size. */
  size?: "fill" | { w: number; h: number };
  title?: string;
  /** Offer the type switch (enabled types that accept the frames). */
  switcher?: boolean;
  /** Hide the host toolbar (data table toggle, download, switcher). */
  toolbar?: boolean;
  admin?: boolean;
  locale?: string;
  testId?: string;
  highlight?: VizSelectionLike | null;
  /** Page-provided validator (lane 1's viz-schema). Default: top-level defaults only. Returns the options to mount, or errors. */
  validate?: (schema: Record<string, unknown> | undefined, options: unknown) => { options: unknown; errors: string[] };
  /** Watchdogs. `mount` must return within mountTimeoutMs (default 5000); a type bundle must load within loadTimeoutMs (default 10000). */
  mountTimeoutMs?: number;
  loadTimeoutMs?: number;
  // event mapping: the page decides what an event means, the type never does
  onBrush?: (r: { from: number; to: number }) => void;
  onValueRange?: (r: { field: string; min: number; max: number }) => void;
  onFilter?: (f: { field: string; value: unknown; selection: VizSelectionLike }) => void;
  onSelect?: (s: VizSelectionLike[]) => void;
  onHover?: (s: VizSelectionLike | null) => void;
  onOptions?: (patch: unknown) => void;
  onAction?: (id: string, payload?: unknown) => void;
  onSwitchType?: (id: string) => void;
  onInstall?: (type: string) => void;
  onEnable?: (type: string) => void;
  onResetOptions?: () => void;
  /** Called with the file the person asked for. Without it the host saves the file itself. */
  onExport?: (kind: VizExportKind, blob: Blob, name: string) => void;
  /** First event of a type that is not in its manifest (audit hook), once per type and event kind. */
  onUndeclared?: (type: string, event: string) => void;
}

const shapeOf = (f: VizFrameLike | undefined): VizShape => {
  const s = f?.meta?.shape;
  if (s === "timeseries" || s === "trace" || s === "table") return s;
  return f && f.fields.some((x) => x.type === "time") && f.fields.some((x) => x.type === "number") && !f.fields.some((x) => x.type === "string") ? "timeseries" : "table";
};
const rowsOf = (f: VizFrameLike): number => f.values.reduce((m, c) => Math.max(m, c?.length ?? 0), 0);
const msg = (e: unknown): string => String((e as Error)?.message ?? e).slice(0, 300);
const withTimeout = <T,>(p: Promise<T>, ms: number, what: string): Promise<T> => new Promise((ok, bad) => { const t = setTimeout(() => bad(new Error(`${what} did not finish in ${Math.round(ms / 1000)} s`)), ms); p.then((v) => { clearTimeout(t); ok(v); }, (e) => { clearTimeout(t); bad(e); }); });

type Err = { message: string; kind: "error" | "incompatible" | "options" };

const roots = new WeakMap<Element, ShadowRoot>();

export function VizHost(p: VizHostProps) {
  const viz = useMemo(() => hostApiFor(p.viz), [p.viz]);
  const uid = useId();
  const [rev, setRev] = useState(0);            // bumps on registry change and when a bundle finished loading
  const [attempt, setAttempt] = useState(0);    // Retry
  const [chosen, setChosen] = useState<string | null>(null);
  const [dataOpen, setDataOpen] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
  const [menuPos, setMenuPos] = useState<Record<string, string> | undefined>(undefined);
  const toolsEl = useRef<HTMLDivElement>(null);
  const [err, setErr] = useState<Err | null>(null);
  const [slow, setSlow] = useState(false);      // loading skeleton shows after 150 ms
  const [box, setBox] = useState<{ width: number; height: number }>({ width: 0, height: 0 });
  const [themeTick, setThemeTick] = useState(0);
  const [note, setNote] = useState("");
  const wrap = useRef<HTMLDivElement>(null);
  const stageEl = useRef<HTMLDivElement>(null);
  const mountEl = useRef<HTMLDivElement>(null);
  const inst = useRef<VizInstanceLike | null>(null);
  const sentUndeclared = useRef(new Set<string>());
  const viewState = useRef<unknown>(undefined);
  const mountedWith = useRef<{ input: VizInputLike; options: unknown; theme: VizThemeLike; mode: VizMode; locale: string } | null>(null);
  const cb = useRef(p); cb.current = p;         // latest callbacks without remounting the type

  useEffect(() => { adoptVizStyles(wrap.current); }, []);
  // The menu is fixed to the viewport (the panel body clips, a menu must not be cut by it), placed under the button; it closes on an outside click, on scroll and on resize.
  useEffect(() => {
    if (!menuOpen) { setMenuPos(undefined); return; }
    const btn = toolsEl.current?.querySelector("button") as HTMLElement | null, win = btn?.ownerDocument.defaultView;
    if (!btn || !win) return;
    const r = btn.getBoundingClientRect(), below = win.innerHeight - r.bottom - 12, above = r.top - 12, up = below < 220 && above > below;
    setMenuPos({ position: "fixed", right: Math.max(8, win.innerWidth - r.right) + "px", left: "auto", [up ? "bottom" : "top"]: (up ? win.innerHeight - r.top + 4 : r.bottom + 4) + "px", maxHeight: Math.max(140, up ? above : below) + "px", overflowY: "auto" });
    const away = (e: Event) => { const t = e.composedPath?.()[0] as Node | undefined; if (t && toolsEl.current?.contains(t)) return; setMenuOpen(false); };
    const close = () => setMenuOpen(false);
    win.addEventListener("pointerdown", away, true); win.addEventListener("resize", close); win.addEventListener("scroll", close, true);
    return () => { win.removeEventListener("pointerdown", away, true); win.removeEventListener("resize", close); win.removeEventListener("scroll", close, true); };
  }, [menuOpen]);
  useEffect(() => { if (!viz) return; const d = viz.onChange(() => setRev((r) => r + 1)); return () => d.dispose(); }, [viz]);

  // ---- which type ----
  const input = useMemo<VizInputLike>(() => ({ frames: p.frames, timeRange: p.timeRange, stats: p.stats, variables: p.variables }), [p.frames, p.timeRange, p.stats, p.variables]);
  const live = p.frames.filter((f) => f?.fields);
  const empty = live.length === 0 || live.every((f) => rowsOf(f) === 0);
  const shape = shapeOf(live[0]);
  const candidates = useMemo(() => (viz ? viz.list({ shape }) : []), [viz, shape, rev]); // eslint-disable-line react-hooks/exhaustive-deps
  const picked = useMemo(() => {
    if (p.type || !viz) return undefined;
    let best: { id: string; s: number } | undefined;
    for (const c of candidates) { let s = 0.5; try { const sc = viz.impl(c.id)?.score?.(input); if (typeof sc === "number" && Number.isFinite(sc)) s = sc; } catch { /* a throwing score is a plain 0.5 */ } if (!best || s > best.s) best = { id: c.id, s }; }
    return best?.id;
  }, [p.type, viz, candidates, input, rev]); // eslint-disable-line react-hooks/exhaustive-deps
  const typeId = chosen ?? p.type ?? picked;
  const res = useMemo(() => (viz && typeId ? viz.resolve({ type: typeId, version: chosen ? undefined : p.version }) : undefined), [viz, typeId, p.version, chosen, rev]); // eslint-disable-line react-hooks/exhaustive-deps
  const drawable = res && (res.status === "ok" || res.status === "upgrade") ? res : undefined;
  const info: VizInfoLike | undefined = drawable?.info;
  const impl: VizTypeLike | undefined = useMemo(() => (info && viz ? viz.impl(info.id) : undefined), [info, viz, rev]); // eslint-disable-line react-hooks/exhaustive-deps
  const alternatives = useMemo(() => candidates.filter((c) => c.id !== typeId).slice(0, 6).map((c) => ({ id: c.id, title: c.title })), [candidates, typeId]);
  const key = info ? `${info.id}#${attempt}` : "";

  // ---- options: migrate, defaults, validate. Invalid saved options never reach mount. ----
  const prepared = useMemo<{ options: unknown } | { errors: string[] } | undefined>(() => {
    if (!info) return undefined;
    try {
      let o = p.options;
      if (drawable?.status === "upgrade" && impl?.migrate) o = impl.migrate(drawable.from, o);
      const v = p.validate ? p.validate(info.optionsSchema, o) : { options: fillDefaults(info.optionsSchema, o), errors: [] as string[] };
      return v.errors.length ? { errors: v.errors } : { options: v.options };
    } catch (e) { return { errors: [msg(e)] }; }
  }, [info, impl, drawable, p.options, p.validate]); // eslint-disable-line react-hooks/exhaustive-deps
  const optionsError = prepared && "errors" in prepared ? prepared.errors : undefined;
  const options = prepared && "options" in prepared ? prepared.options : undefined;

  // ---- lazy load of the type bundle ----
  useEffect(() => {
    if (!viz || !info || impl || empty) return;
    let live = true;
    const ms = p.loadTimeoutMs ?? 10_000;
    const t = setTimeout(() => setSlow(true), 150);
    const done = () => { clearTimeout(t); setSlow(false); };
    if (viz.load) withTimeout(viz.load(info.id), ms, "Loading the visualization").then(() => live && (done(), setRev((r) => r + 1)), (e) => live && (done(), setErr({ kind: "error", message: msg(e) })));
    else { const w = setTimeout(() => live && setErr({ kind: "error", message: "The visualization did not load." }), ms); return () => { live = false; clearTimeout(t); clearTimeout(w); setSlow(false); }; }
    return () => { live = false; clearTimeout(t); setSlow(false); };
  }, [viz, info?.id, !!impl, empty, attempt]); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { setErr(null); }, [typeId, attempt]);

  const showStage = !!info && !empty && !optionsError && !err;
  const mode = p.mode ?? "view";
  // ---- size (the host owns the observer; a type never assumes a box) ----
  const fixed = p.size && p.size !== "fill" ? p.size : undefined;
  useEffect(() => {
    const el = stageEl.current; if (!el) return;
    if (fixed) { setBox({ width: fixed.w, height: fixed.h }); return; }
    const read = () => { const r = el.getBoundingClientRect(); setBox((b) => (Math.round(r.width) === b.width && Math.round(r.height) === b.height ? b : { width: Math.round(r.width), height: Math.round(r.height) })); };
    read();
    const RO = (el.ownerDocument.defaultView as (Window & typeof globalThis) | null)?.ResizeObserver ?? (typeof ResizeObserver !== "undefined" ? ResizeObserver : undefined);
    if (!RO) { const w = el.ownerDocument.defaultView; w?.addEventListener("resize", read); return () => w?.removeEventListener("resize", read); }
    const ro = new RO((es) => { const r = es[0]?.contentRect; if (r) setBox((b) => (Math.round(r.width) === b.width && Math.round(r.height) === b.height ? b : { width: Math.round(r.width), height: Math.round(r.height) })); });
    ro.observe(el);
    return () => ro.disconnect();
  }, [fixed?.w, fixed?.h, showStage]); // eslint-disable-line react-hooks/exhaustive-deps

  // ---- theme: re-read on data-theme change of the page or of the nearest themed ancestor, on the OS scheme, on density ----
  useEffect(() => {
    const el = wrap.current; if (!el) return;
    const win = el.ownerDocument.defaultView as (Window & typeof globalThis) | null;
    const bump = () => setThemeTick((t) => t + 1);
    const MO = win?.MutationObserver ?? (typeof MutationObserver !== "undefined" ? MutationObserver : undefined);
    const mo = MO ? new MO(bump) : undefined;
    const seen = new Set<Element>();
    for (const a of ["data-theme", "data-density"]) { const t = closestAttr(el, a)?.el; if (t && !seen.has(t)) { seen.add(t); mo?.observe(t, { attributes: true, attributeFilter: ["data-theme", "data-density"] }); } }
    const de = el.ownerDocument.documentElement; if (!seen.has(de)) mo?.observe(de, { attributes: true, attributeFilter: ["data-theme", "data-density"] });
    const mq = win?.matchMedia?.("(prefers-color-scheme: dark)"); mq?.addEventListener?.("change", bump);
    return () => { mo?.disconnect(); mq?.removeEventListener?.("change", bump); };
  }, [!empty, !!info]); // eslint-disable-line react-hooks/exhaustive-deps
  const theme = useMemo<VizThemeLike | undefined>(() => (wrap.current ? readTheme(wrap.current) : undefined), [themeTick, !!info, !empty, box.width > 0]); // eslint-disable-line react-hooks/exhaustive-deps

  // ---- events: mapped by the host from what the manifest declares ----
  const emit = useCallback((e: VizEventLike) => {
    const c = cb.current, i = infoRef.current;
    const a: VizAction = mapEvent(e, i?.interactions ?? [], i?.capabilities ?? []);
    if (a.kind === "ignored") {
      if (a.reason === "undeclared" && i) { const k = i.id + ":" + a.event; if (!sentUndeclared.current.has(k)) { sentUndeclared.current.add(k); try { c.onUndeclared?.(i.id, a.event); } catch { /* audit hook must not break drawing */ } } }
      return;
    }
    try {
      switch (a.kind) {
        case "range": c.onBrush?.({ from: a.from, to: a.to }); break;
        case "value-range": c.onValueRange?.({ field: a.field, min: a.min, max: a.max }); break;
        case "filter": c.onFilter?.({ field: a.field, value: a.value, selection: a.selection }); break;
        case "select": c.onSelect?.(a.selections); break;
        case "hover": c.onHover?.(a.selection); break;
        case "options": c.onOptions?.(a.patch); break;
        case "action": c.onAction?.(a.id, a.payload); break;
      }
    } catch (x) { console.error("[nebula] a visualization handler threw", x); }
  }, []);
  const infoRef = useRef(info); infoRef.current = info;

  // ---- mount (once the box has a size), update, resize ----
  // latch: once the type has been given a real size it stays mounted when the box later reads 0 (a hidden tab); it just receives no resize
  const hadSize = useRef(false); if (box.width > 0 && box.height > 0) hadSize.current = true;
  const sized = hadSize.current;
  const nonZero = box.width > 0 && box.height > 0;
  useEffect(() => {
    if (!showStage || !impl || !sized || !theme || !mountEl.current) return;
    const host = mountEl.current;
    // A CLOSED root per type instance, kept only here: host.shadowRoot is null for anything else that holds the host element (a pack in the
    // panel beside this one cannot reach into this one's drawing). The type receives only this root and no parent reference (ADR 0002 15.13).
    let root = roots.get(host);
    if (!root) { root = host.attachShadow({ mode: "closed" }); roots.set(host, root); }
    const props: VizPropsLike = { input, options, size: box, theme, locale: p.locale ?? host.ownerDocument.documentElement.lang ?? "en", mode, state: viewState.current,
      onState: (s) => { viewState.current = s; }, emit, report: (s) => { if (s.state === "error") setErr({ kind: "error", message: (s.message ?? "The visualization reported an error.").slice(0, 300) }); } };
    const t0 = performance.now();
    let made: VizInstanceLike | undefined;
    try {
      made = impl.mount(root, props);
      const took = performance.now() - t0, limit = p.mountTimeoutMs ?? 5000;
      if (took > limit) { try { made.destroy(); } catch { /* already failing */ } setErr({ kind: "error", message: `It took ${(took / 1000).toFixed(1)} s to draw (limit ${Math.round(limit / 1000)} s).` }); return; }
    } catch (e) { setErr({ kind: "error", message: msg(e) }); return; }
    inst.current = made; mountedWith.current = { input, options, theme, mode, locale: props.locale };
    return () => { const m = inst.current; inst.current = null; mountedWith.current = null; try { m?.destroy(); } catch { /* destroy is idempotent and must not throw; ignore if it does */ } };
  }, [showStage, impl, key, sized]); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    const m = inst.current, w = mountedWith.current;
    if (!m || !w || !theme) return;
    if (w.input === input && w.options === options && w.theme === theme && w.mode === mode) return;
    mountedWith.current = { input, options, theme, mode, locale: w.locale };
    try { m.update({ input, options, theme, mode }); } catch (e) { setErr({ kind: "error", message: msg(e) }); }
  }, [input, options, theme, mode]);
  useEffect(() => {
    const m = inst.current; if (!m || !nonZero) return; // a hidden tab (0 size) does nothing
    try { m.resize(box); m.update({ size: box }); } catch (e) { setErr({ kind: "error", message: msg(e) }); }
  }, [box.width, box.height]); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { try { inst.current?.highlight?.(p.highlight ?? null); } catch { /* optional */ } }, [p.highlight]);

  // ---- downloads ----
  const caps = info?.capabilities ?? [];
  const exportKinds: { kind: VizExportKind; label: string }[] = [];
  if (caps.includes("export-png")) exportKinds.push({ kind: "png", label: "PNG image" });
  if (caps.includes("export-svg")) exportKinds.push({ kind: "svg", label: "SVG image" });
  exportKinds.push({ kind: "csv", label: "CSV data" }, { kind: "json", label: "Options (JSON)" });
  const download = async (kind: VizExportKind) => {
    setMenuOpen(false); setNote(`Preparing ${kind.toUpperCase()}`);
    try {
      let blob: Blob;
      if (kind === "csv") blob = csvBlob(p.frames);
      else if (kind === "json") blob = jsonBlob(options ?? p.options);
      else {
        if (!inst.current) throw new Error("Nothing is drawn to export");
        blob = await inst.current.export(kind);
        if (kind === "png" && blob.type === "image/svg+xml") blob = await svgToPng(blob, box, surfaceColor(wrap.current!));
      }
      const name = fileName(p.title ?? info?.title ?? "panel", kind);
      if (p.onExport) p.onExport(kind, blob, name); else saveBlob(blob, name);
      setNote(`Downloaded ${name}`);
    } catch (e) { setNote(`Could not export: ${msg(e)}`); }
  };

  const retry = () => { setErr(null); setAttempt((a) => a + 1); };
  const title = p.title ?? info?.title;
  const bodyId = `${uid}-data`;
  const showBar = p.toolbar !== false && (mode === "view" || mode === "edit");

  // ---- what to draw ----
  let body;
  const fb = (state: "missing" | "disabled" | "blocked" | "incompatible" | "error" | "none", extra: Partial<Parameters<typeof Fallback>[0]> = {}) =>
    <Fallback state={state} title={p.title} type={typeId} typeTitle={info?.title} pack={info?.extension} admin={p.admin} frames={p.frames} alternatives={alternatives} onSwitch={switchTo} onInstall={p.onInstall} onEnable={p.onEnable} onRetry={retry} {...extra} />;
  function switchTo(id: string) { setChosen(id); p.onSwitchType?.(id); }
  const blocked = viz && typeId && res && res.status !== "ok" && res.status !== "upgrade" ? res : undefined;
  if (blocked) body = blocked.status === "missing" ? fb("missing", { typeTitle: undefined }) : blocked.status === "incompatible" ? fb("incompatible", { message: blocked.message }) : fb(blocked.status, { typeTitle: blocked.info.title, pack: blocked.info.extension });
  else if (empty) body = <EmptyState title="No data" description={p.timeRange ? "Nothing was returned for this time range. Try a wider range." : "The query returned no rows."} icon="inbox" class="nbv-empty" />;
  else if (!viz && p.type) body = fb("missing", { typeTitle: undefined });
  else if (!viz || !typeId) body = fb("none");
  else if (optionsError) body = fb("error", { message: `The saved options are not valid: ${optionsError.slice(0, 3).join("; ")}`, onRetry: undefined, onReset: p.onResetOptions });
  else if (err) body = fb("error", { message: err.message });
  else body = (
    <div class="nbv-stage" ref={stageEl} data-testid="viz-stage" hidden={dataOpen || undefined} data-type={info?.id} data-mode={mode} style={fixed ? { width: fixed.w + "px", height: fixed.h + "px" } : undefined}>
      {/* the type draws inside this shadow host; Preact never renders children into it */}
      <div class="nbv-mount" key={key} ref={mountEl} />
      {(!impl || !sized) && <div class="nbv-loading" data-testid="viz-loading" role="status" aria-label="Loading visualization">{!impl && slow ? <Skeleton lines={4} /> : null}</div>}
    </div>
  );
  const shown = showStage && !!impl;
  const showSwitch = p.switcher && candidates.length > 1 && !empty;
  // X25.48 (P5-03): the two buttons no longer take a row of their own. One small overlay button in the corner of the panel opens a menu with the data
  // table switch and the downloads; the stage keeps the whole body. The type switcher (only when asked for) stays a row.
  const tools = showBar && !empty && !blocked && !!info && !err && !optionsError;
  const switcher = tools && showSwitch && (
    <div class="nbv-bar">
      <div class="nbv-switch" role="group" aria-label="Visualization type">
        {candidates.slice(0, 8).map((c) => <button key={c.id} type="button" class="nbv-btn" aria-pressed={c.id === typeId} data-viz-type={c.id} onClick={() => switchTo(c.id)}>{c.title}</button>)}
      </div>
    </div>
  );
  const closeMenu = (focus?: boolean) => { setMenuOpen(false); if (focus) (wrap.current?.querySelector("[data-testid=viz-tools]") as HTMLElement | null)?.focus(); };
  const toolsMenu = tools && (
    <div class="nbv-tools" ref={toolsEl} role="toolbar" aria-label={title ? `${title} tools` : "Visualization tools"}>
      <button type="button" class="nbv-btn nbv-tools-btn" aria-haspopup="true" aria-expanded={menuOpen} aria-controls={menuOpen ? `${uid}-menu` : undefined} data-testid="viz-tools"
        aria-label={title ? `${title}: data table and download` : "Data table and download"} title="Data table and download"
        onClick={() => setMenuOpen((o) => !o)} onKeyDown={(e) => { if (e.key === "Escape") closeMenu(); }}>
        <svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true" focusable="false"><circle cx="3" cy="8" r="1.4" fill="currentColor" /><circle cx="8" cy="8" r="1.4" fill="currentColor" /><circle cx="13" cy="8" r="1.4" fill="currentColor" /></svg>
      </button>
      {menuOpen && (
        <ul class="nbv-menu-list" id={`${uid}-menu`} style={menuPos} onKeyDown={(e) => { if (e.key === "Escape") closeMenu(true); }}>
          <li><DataToggle frames={p.frames} caption={title ? `${title} data` : "Data"} open={dataOpen} onToggle={(o) => { setDataOpen(o); closeMenu(true); }} id={bodyId} /></li>
          <li class="nbv-menu-h" aria-hidden="true">Download</li>
          {exportKinds.map((k) => <li key={k.kind}><button type="button" class="nbv-btn nbv-item" data-export={k.kind} disabled={(k.kind === "png" || k.kind === "svg") && !shown} onClick={() => download(k.kind)}>{k.label}</button></li>)}
        </ul>
      )}
    </div>
  );
  return (
    <div class="nbv" ref={wrap} data-testid={p.testId ?? "viz-host"} data-state={blocked ? blocked.status : empty ? "empty" : !viz || !typeId ? "none" : err || optionsError ? "error" : impl && sized ? "ready" : "loading"} data-theme-mode={theme?.mode}>
      {switcher}
      {toolsMenu}
      {body}
      {dataOpen && !empty && !blocked && !!viz && !!typeId && <div id={bodyId} class="nbv-data" data-testid="viz-data"><FramesTable frames={p.frames} caption={title ? `${title} data` : "Data"} /></div>}
      <div class="nbv-sr" role="status" aria-live="polite" data-testid="viz-note">{note}</div>
    </div>
  );
}
