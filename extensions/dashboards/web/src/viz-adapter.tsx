// Thin adapter between a Dashboards panel and a visualization type. It is the only file that knows how a type gets
// drawn, so the day lane 2 merges `VizHost` (`@nebula/ui/viz`, X28.2b) this file shrinks to a re-export of it:
//   <VizHost type={..} options={..} frames={..} mode={..} onEvent={..} fallbackActions={..} />
// Until then: a type the registry (`ctx.viz`) has an implementation for is mounted into its own shadow root; the
// three v1 built-ins (still drawn by the shared ResultView until the pages switch at G3) keep working when no
// registry is delivered; everything else gets the fallback panel (test id `viz-fallback`), with the data as a table.
import { useEffect, useRef, useState } from "preact/hooks";
import type { ExtensionContext, QueryResult, VizInstance, VizProps, VizTheme, VizTypeInfo } from "@nebula/sdk";
import { Button } from "@nebula/ui";
import { FrameTable, ResultView } from "../../../_shared/src/results";
import { builtinName, type PanelV2, type TypeStatus } from "../../../_shared/src/panel-model";

export interface Resolved { status: TypeStatus; info?: VizTypeInfo; message?: string }

/** Registry answer for a panel's type. Without a registry only the three built-ins are known. */
export function resolveType(ctx: ExtensionContext, type: string, version?: string): Resolved {
  const viz = ctx.viz;
  if (!viz) return builtinName(type) ? { status: "ok" } : { status: "missing" };
  const r = viz.resolve({ type, version });
  if (r.status === "missing") return builtinName(type) ? { status: "ok" } : { status: "missing" };
  if (r.status === "incompatible") return { status: r.status, info: r.info, message: r.message };
  return { status: r.status, info: "info" in r ? r.info : undefined };
}

const FALLBACK_TEXT: Record<string, string> = {
  missing: "is not installed.", disabled: "is turned off for this workspace.", blocked: "is blocked by policy.", incompatible: "cannot run in this version.",
};

export function themeOf(host: Element): VizTheme {
  const cs = getComputedStyle(host);
  const v = (n: string, d: string) => cs.getPropertyValue(n).trim() || d;
  const dark = document.documentElement.dataset.theme ? document.documentElement.dataset.theme === "dark" : matchMedia("(prefers-color-scheme: dark)").matches;
  return {
    mode: dark ? "dark" : "light", density: "comfortable",
    series: Array.from({ length: 8 }, (_, i) => v(`--nb-series-${i + 1}`, "currentColor")),
    text: v("--nb-fg", "currentColor"), grid: v("--nb-border", "currentColor"),
    status: { ok: v("--nb-success", "currentColor"), warn: v("--nb-warning", "currentColor"), error: v("--nb-danger", "currentColor"), info: v("--nb-accent", "currentColor") },
    reducedMotion: matchMedia("(prefers-reduced-motion: reduce)").matches,
  };
}

export interface PanelVizProps {
  ctx: ExtensionContext;
  panel: PanelV2;
  result: QueryResult;
  height: number;
  mode?: VizProps["mode"];
  /** "Switch type" in the fallback (opens the panel editor). */
  onSwitch?: () => void;
  onBrush?: (from: number, to: number) => void;
}

export function PanelViz(p: PanelVizProps) {
  const r = resolveType(p.ctx, p.panel.viz.type, p.panel.viz.version);
  const [rev, setRev] = useState(0); // registry changes (install, enable, disable) redraw without a reload
  useEffect(() => { const d = p.ctx.viz?.onChange(() => setRev((n) => n + 1)); return () => d?.dispose(); }, [p.ctx]);
  void rev;
  if (r.status === "ok" || r.status === "upgrade") {
    const impl = p.ctx.viz?.impl(p.panel.viz.type);
    if (impl) return <Mounted {...p} />;
    const legacy = builtinName(p.panel.viz.type);
    if (legacy) return <ResultView result={p.result} viz={legacy} label={p.panel.title} height={Math.max(100, p.height)} />;
    return <div class="gp-state" role="status" aria-label="Loading visualization">Loading the visualization...</div>;
  }
  return <Fallback {...p} r={r} />;
}

function Fallback(p: PanelVizProps & { r: Resolved }) {
  const t = p.r.info?.title ?? p.panel.viz.type;
  const admin = !!p.ctx.user?.scopes?.includes("admin") || !!p.ctx.user?.roles?.includes("admin");
  const frame = p.result.frames[0];
  return (
    <div class="vf" data-testid="viz-fallback" data-state={p.r.status} role="group" aria-label={`${p.panel.title}: visualization unavailable`}>
      <p class="vf-msg"><strong>{t}</strong> {FALLBACK_TEXT[p.r.status] ?? "is unavailable."}{p.r.message ? ` ${p.r.message}` : ""} <code class="vf-id">{p.panel.viz.type}</code></p>
      {p.mode !== "preview" && <div class="vf-actions">
        {p.r.status === "missing" && (admin
          ? <Button size="sm" variant="outline" data-testid="vf-install" onClick={() => p.ctx.ui.navigate("/admin/extensions?q=" + encodeURIComponent(p.panel.viz.type))}>Install</Button>
          : <span class="nb-hint">Ask an admin to install it.</span>)}
        {p.r.status === "disabled" && (admin ? <Button size="sm" variant="outline" onClick={() => p.ctx.ui.navigate("/admin/extensions?q=" + encodeURIComponent(p.r.info?.extension ?? p.panel.viz.type))}>Turn on</Button> : <span class="nb-hint">Ask an admin to turn it on.</span>)}
        {p.onSwitch && <Button size="sm" variant="ghost" data-testid="vf-switch" onClick={p.onSwitch}>Switch type</Button>}
      </div>}
      {frame && <div class="vf-data"><FrameTable frame={frame} caption={`${p.panel.title} data`} height={Math.max(80, p.height - 90)} /></div>}
    </div>
  );
}

function Mounted(p: PanelVizProps) {
  const host = useRef<HTMLDivElement>(null);
  const inst = useRef<VizInstance | null>(null);
  const [err, setErr] = useState("");
  const props = (el: HTMLElement): VizProps => ({
    input: { frames: p.result.frames }, options: p.panel.viz.options, size: { width: el.clientWidth, height: Math.max(80, p.height) },
    theme: themeOf(el), locale: navigator.language, mode: p.mode ?? "view",
    emit: (e) => { if (e.type === "brush" && e.axis === "time") p.onBrush?.(e.from, e.to); },
    report: () => {},
  });
  useEffect(() => {
    const el = host.current, impl = p.ctx.viz?.impl(p.panel.viz.type);
    if (!el || !impl) return;
    try { inst.current = impl.mount(el.shadowRoot ?? el.attachShadow({ mode: "open" }), props(el)); setErr(""); } catch (e) { setErr(e instanceof Error ? e.message : String(e)); }
    return () => { try { inst.current?.destroy(); } catch { /* a type that throws on destroy must not break the page */ } inst.current = null; };
  }, [p.ctx, p.panel.viz.type]); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { const el = host.current; if (el && inst.current) { try { inst.current.update(props(el)); } catch (e) { setErr(e instanceof Error ? e.message : String(e)); } } }, [p.result, p.panel.viz.options, p.height, p.mode]); // eslint-disable-line react-hooks/exhaustive-deps
  if (err) return <div class="gp-err" role="alert"><div class="gp-err-text"><span class="gp-err-sum">This visualization failed: {err}</span></div></div>;
  return <div ref={host} class="vz-host" style={{ height: Math.max(80, p.height) + "px" }} data-testid="viz-host" />;
}
