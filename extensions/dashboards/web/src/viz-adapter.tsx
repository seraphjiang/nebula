// Dashboards' one call into the visualization host (ADR 0002 section 8): a panel is drawn by VizHost from @nebula/ui/viz, which resolves the type
// through ctx.viz, lazily loads the pack that owns it, mounts it in its own shadow root and owns the fallback (the data as a table), export and events.
// Nothing here knows how a type draws and no type is built in: without a pack the panel shows its data as a table.
import type { ExtensionContext, QueryResult, VizProps, VizTypeInfo } from "@nebula/sdk";
import { VizHost } from "@nebula/ui/viz";
import type { PanelV2, TypeStatus } from "../../../_shared/src/panel-model";

export interface Resolved { status: TypeStatus; info?: VizTypeInfo; message?: string }

/** Registry answer for a panel's type (ctx.viz). Without a registry or a pack every type is missing. */
export function resolveType(ctx: ExtensionContext, type: string, version?: string): Resolved {
  const viz = ctx.viz;
  if (!viz) return { status: "missing" };
  const r = viz.resolve({ type, version });
  if (r.status === "incompatible") return { status: r.status, info: r.info, message: r.message };
  return { status: r.status, info: "info" in r ? r.info : undefined };
}

export interface PanelVizProps {
  ctx: ExtensionContext;
  panel: PanelV2;
  result: QueryResult;
  height: number;
  /** The box is as high as the element around it (a panel body), not `height` px: the frame of the panel decides, so nothing is cut. */
  fill?: boolean;
  mode?: VizProps["mode"];
  /** Reserved: "Switch type" in the fallback (the panel menu opens the editor). */
  onSwitch?: () => void;
  onBrush?: (from: number, to: number) => void;
  /** Dashboard time range in ms, for types that draw an axis even without data. */
  timeRange?: { from: number; to: number };
  variables?: Record<string, string | string[]>;
}

export function PanelViz(p: PanelVizProps) {
  const admin = !!p.ctx.user?.scopes?.includes("admin") || !!p.ctx.user?.roles?.includes("admin");
  const go = (q: string) => p.ctx.ui.navigate("/admin/extensions?q=" + encodeURIComponent(q));
  return (
    <div class="vz-box" style={p.fill ? { height: "100%" } : { height: Math.max(100, p.height) + "px" }} data-testid="viz-box">
      <VizHost viz={p.ctx.viz} type={p.panel.viz.type} version={p.panel.viz.version} options={p.panel.viz.options} frames={p.result.frames as never}
        title={p.panel.title} mode={p.mode === "preview" ? "preview" : "view"} toolbar={p.mode !== "preview"} admin={admin} timeRange={p.timeRange} variables={p.variables}
        onBrush={(r) => p.onBrush?.(r.from, r.to)}
        onInstall={(t) => go(t)} onEnable={(t) => go(p.ctx.viz?.resolve({ type: t }).status === "disabled" ? (p.ctx.viz.get(t)?.extension ?? t) : t)} />
    </div>
  );
}
