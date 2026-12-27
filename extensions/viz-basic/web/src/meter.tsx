// Gauge (an arc against min and max, coloured by thresholds) and goal (a bar against a target). Both read one number from the frames.
import { formatValue } from "./kit";
import { clamp, color, singles, toneColor, toneOf, type Reducer, type Threshold } from "./common";
import { defineType, hasRoom, type ViewProps } from "./runtime";

const first = (p: ViewProps<{ reducer: Reducer }>) => singles(p.input.frames, p.o.reducer)[0];

// ---------- gauge ----------
export interface GaugeOptions { reducer: Reducer; min: number; max: number; style: "arc" | "half"; unit: string; thresholds: Threshold[]; title: string }
export const gaugeDefaults: GaugeOptions = { reducer: "last", min: 0, max: 100, style: "arc", unit: "", thresholds: [], title: "" };
const pt = (cx: number, cy: number, r: number, a: number) => `${(cx + r * Math.sin(a)).toFixed(2)} ${(cy - r * Math.cos(a)).toFixed(2)}`;
/** Arc between two angles (radians from 12 o'clock, clockwise). */
export const gaugeArc = (cx: number, cy: number, r: number, a0: number, a1: number) => `M${pt(cx, cy, r, a0)}A${r} ${r} 0 ${a1 - a0 > Math.PI ? 1 : 0} 1 ${pt(cx, cy, r, a1)}`;

function Gauge(p: ViewProps<GaugeOptions>) {
  const { o, size: { width: w, height: h } } = p;
  if (!hasRoom(p.size)) return <div />;
  const s = first(p as never);
  if (!s || !Number.isFinite(s.value)) return <div class="nbc nbc-empty" role="status" data-testid="viz-gauge">No value for a gauge.</div>;
  const unit = o.unit || s.unit, lo = o.min, hi = o.max > o.min ? o.max : o.min + 1;
  const f = clamp((s.value - lo) / (hi - lo), 0, 1), half = o.style === "half";
  const span = half ? Math.PI : Math.PI * 1.5, a0 = -span / 2, a1 = a0 + span * f;
  const title = o.title || s.name;
  const sw = clamp(Math.min(w, h) * 0.07, 8, 22), r = Math.max(30, Math.min((w - 2 * sw - 8) / 2, (h - sw - 34) / (half ? 1 : 1.707))), cx = w / 2, cy = sw / 2 + 6 + r;
  const tone = toneOf(s.value, o.thresholds), fs = clamp(r * 0.38, 16, 44), ly = cy + (half ? sw / 2 + 14 : r * 0.707 + sw / 2 + 14);
  const label = `${title}: ${formatValue(s.value, unit)}, on a scale from ${formatValue(lo, unit)} to ${formatValue(hi, unit)}`;
  return (
    <div class="nbc nbv-center-box" data-testid="viz-gauge" data-tone={tone} role="group" tabIndex={0} aria-label={label} onClick={() => p.emit({ type: "click", selection: { frame: 0, fields: { name: s.name, value: s.value } } })}>
      <svg width={w} height={h} viewBox={`0 0 ${w} ${h}`} role="img" aria-label={label}>
        <path d={gaugeArc(cx, cy, r, a0, a0 + span)} fill="none" stroke="var(--nb-muted)" stroke-width={sw} stroke-linecap="round" />
        {f > 0 && <path data-testid="gauge-value" d={gaugeArc(cx, cy, r, a0, a1)} fill="none" stroke={tone ? toneColor(tone) : color(0)} stroke-width={sw} stroke-linecap="round" />}
        <text class="nbv-big" x={cx} y={half ? cy - 8 : cy + fs * 0.1} text-anchor="middle" font-size={fs} data-testid="stat-value">{formatValue(s.value, unit)}</text>
        <text class="nbc-tick" x={cx} y={half ? cy + 10 : cy + fs * 0.1 + 20} text-anchor="middle">{title.length > 28 ? title.slice(0, 27) + "\u2026" : title}</text>
        <text class="nbc-tick" x={cx - r} y={ly} text-anchor="middle">{formatValue(lo, unit)}</text>
        <text class="nbc-tick" x={cx + r} y={ly} text-anchor="middle">{formatValue(hi, unit)}</text>
      </svg>
    </div>
  );
}
export const gauge = defineType<GaugeOptions>({ defaults: gaugeDefaults, view: Gauge, exportSvg: true });

// ---------- goal ----------
export interface GoalOptions { reducer: Reducer; target: number; min: number; orientation: "horizontal" | "vertical"; showPercent: boolean; unit: string; thresholds: Threshold[]; title: string }
export const goalDefaults: GoalOptions = { reducer: "last", target: 100, min: 0, orientation: "horizontal", showPercent: true, unit: "", thresholds: [], title: "" };

function Goal(p: ViewProps<GoalOptions>) {
  const { o, size: { width: w, height: h } } = p;
  if (!hasRoom(p.size)) return <div />;
  const s = first(p as never);
  if (!s || !Number.isFinite(s.value)) return <div class="nbc nbc-empty" role="status" data-testid="viz-goal">No value for a goal.</div>;
  const unit = o.unit || s.unit, span = o.target - o.min || 1, f = clamp((s.value - o.min) / span, 0, 1), done = (s.value - o.min) / span;
  const tone = toneOf(done * 100, o.thresholds.length ? o.thresholds : [{ value: 100, tone: "success" }]), fill = tone ? toneColor(tone) : color(0);
  const title = o.title || s.name, vert = o.orientation === "vertical";
  const pctText = `${Math.round(done * 100)}%`;
  const label = `${title}: ${formatValue(s.value, unit)} of ${formatValue(o.target, unit)}${o.showPercent ? `, ${pctText}` : ""}`;
  return (
    <div class="nbc nbv-goal" data-testid="viz-goal" data-vert={vert} data-tone={tone} role="group" tabIndex={0} aria-label={label} style={{ height: `${h}px` }} onClick={() => p.emit({ type: "click", selection: { frame: 0, fields: { name: s.name, value: s.value } } })}>
      <div class="nbv-goal-head"><span class="nbc-stat-l" title={title}>{title}</span>{o.showPercent && <span class="nbv-goal-pct" data-testid="goal-percent">{pctText}</span>}</div>
      <div class="nbv-goal-track" role="img" aria-label={label}><div class="nbv-goal-fill" data-testid="goal-fill" style={vert ? { height: `${f * 100}%`, background: fill } : { width: `${f * 100}%`, background: fill }} /></div>
      <div class="nbv-goal-foot"><span class="nbv-big-sm" data-testid="stat-value">{formatValue(s.value, unit)}</span><span class="nbc-tick">of {formatValue(o.target, unit)}</span></div>
    </div>
  );
}
export const goal = defineType<GoalOptions>({ defaults: goalDefaults, view: Goal });
