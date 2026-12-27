// The fallback panel (ADR 0002 section 7). Drawn by the host from the kit, never by an extension. It always keeps the panel useful: the reason in
// plain words, one action per state, and the data as a table (the query still runs). Viewing never modifies the saved panel.
import { Button } from "../primitives.js";
import { EmptyState } from "../components.js";
import { FramesTable } from "./DataToggle.js";
import type { VizFrameLike } from "./types.js";

export type FallbackState = "missing" | "disabled" | "blocked" | "incompatible" | "error" | "none";
export interface FallbackProps {
  state: FallbackState;
  /** Panel title. */
  title?: string;
  /** Saved type id and its display title (when installed). */
  type?: string;
  typeTitle?: string;
  /** Plain-language detail: the error, or why it is incompatible. */
  message?: string;
  admin?: boolean;
  frames?: readonly VizFrameLike[];
  /** Types that can draw these frames, for the "Switch type" menu. */
  alternatives?: { id: string; title: string }[];
  onInstall?: (type: string) => void;
  onEnable?: (type: string) => void;
  onRetry?: () => void;
  /** Saved options are invalid: offer "Reset options" (the stored object is only changed when the person confirms in the page). */
  onReset?: () => void;
  onSwitch?: (id: string) => void;
}

/** The sentence and the action for each state; exported so a page banner can reuse the wording. */
export function fallbackText(p: Pick<FallbackProps, "state" | "type" | "typeTitle" | "message" | "admin">): { headline: string; detail: string; action?: "install" | "enable" | "retry" } {
  const name = p.typeTitle ? `${p.typeTitle} (${p.type})` : p.type ?? "a visualization type";
  switch (p.state) {
    case "missing": return { headline: "Visualization not installed", detail: `This panel uses ${name}, which is not installed.${p.admin ? "" : " Ask an admin to install it."}`, action: p.admin ? "install" : undefined };
    case "disabled": return { headline: "Visualization turned off", detail: `${name} is turned off for this workspace.${p.admin ? "" : " Ask an admin to turn it on."}`, action: p.admin ? "enable" : undefined };
    case "blocked": return { headline: "Visualization blocked", detail: `Blocked by policy. ${name} cannot be used in this workspace.` };
    case "incompatible": return { headline: "Visualization version not supported", detail: p.message || `${name} cannot show this panel's saved options.`, action: "retry" };
    case "error": return { headline: "This visualization could not be drawn", detail: p.message || "Something went wrong while drawing it.", action: "retry" };
    default: return { headline: "No visualization packs installed", detail: p.admin ? "Install a visualization pack (for example nebula.viz-basic) in Extensions to draw charts. The data is shown as a table meanwhile." : "The data is shown as a table. Ask an admin to install a visualization pack to draw charts." };
  }
}

export function Fallback(p: FallbackProps) {
  const t = fallbackText(p);
  const frames = (p.frames ?? []).filter((f) => f?.fields?.length);
  return (
    <div class="nbv-fallback" data-testid="viz-fallback" data-state={p.state} role={p.state === "error" ? "alert" : "group"} aria-label={p.title ? `${p.title}: ${t.headline}` : t.headline}>
      <EmptyState title={t.headline} description={t.detail} icon={p.state === "error" || p.state === "incompatible" ? "alert-triangle" : p.state === "none" ? "puzzle" : "ban"} tone={p.state === "error" ? "danger" : "neutral"}
        actions={<>
          {t.action === "install" && p.type && <Button size="sm" onClick={() => p.onInstall?.(p.type!)} data-testid="viz-fallback-install">Install</Button>}
          {t.action === "enable" && p.type && <Button size="sm" onClick={() => p.onEnable?.(p.type!)} data-testid="viz-fallback-enable">Turn on</Button>}
          {p.onReset && <Button size="sm" variant="secondary" onClick={() => p.onReset?.()} data-testid="viz-fallback-reset">Reset options</Button>}
          {t.action === "retry" && <Button size="sm" variant="secondary" onClick={() => p.onRetry?.()} data-testid="viz-fallback-retry">Retry</Button>}
        </>} />
      {!!p.alternatives?.length && p.onSwitch && (
        <div class="nbv-switch" role="group" aria-label="Switch type">
          <span class="nbv-note">Show as</span>
          {p.alternatives.map((a) => <button key={a.id} type="button" class="nbv-btn" data-viz-type={a.id} onClick={() => p.onSwitch!(a.id)}>{a.title}</button>)}
        </div>
      )}
      {frames.length > 0 && <FramesTable frames={frames} caption={p.title ? `${p.title} data` : "Data"} testId="viz-fallback-table" />}
    </div>
  );
}
