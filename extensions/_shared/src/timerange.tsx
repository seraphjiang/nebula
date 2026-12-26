import { useEffect, useState } from "preact/hooks";
import { resolveRange } from "@nebula/sdk";
import { Button } from "@nebula/ui";

export interface Range { from: string; to: string }
export const PRESETS: { label: string; range: Range }[] = [
  { label: "Last 15 minutes", range: { from: "now-15m", to: "now" } },
  { label: "Last hour", range: { from: "now-1h", to: "now" } },
  { label: "Last 6 hours", range: { from: "now-6h", to: "now" } },
  { label: "Last 24 hours", range: { from: "now-24h", to: "now" } },
  { label: "Last 7 days", range: { from: "now-7d", to: "now" } },
];
export const DEFAULT_RANGE: Range = PRESETS[1]!.range;

/** Why a range is invalid, or "" when it is fine. */
export function rangeError(r: Range): string {
  try { resolveRange(r); return ""; } catch (e) { return (e as Error).message; }
}
export const rangeLabel = (r: Range) => PRESETS.find((x) => x.range.from === r.from && x.range.to === r.to)?.label ?? `${r.from} to ${r.to}`;

/** Preset dropdown plus custom From/To inputs (RFC 3339 or now-15m). Emits only valid ranges. */
export function TimeRangePicker(p: { value: Range; onChange: (r: Range) => void; label?: string }) {
  const [from, setFrom] = useState(p.value.from), [to, setTo] = useState(p.value.to);
  useEffect(() => { setFrom(p.value.from); setTo(p.value.to); }, [p.value.from, p.value.to]);
  const err = rangeError({ from, to });
  const preset = PRESETS.findIndex((x) => x.range.from === p.value.from && x.range.to === p.value.to);
  const apply = () => { if (!err && (from !== p.value.from || to !== p.value.to)) p.onChange({ from: from.trim(), to: to.trim() }); };
  return (
    <div class="tr" role="group" aria-label={p.label ?? "Time range"}>
      <label class="tr-f"><span class="tr-l">Range</span>
        <select class="nb-select" aria-label="Time range preset" value={preset < 0 ? "custom" : String(preset)}
          onChange={(e) => { const v = (e.currentTarget as HTMLSelectElement).value; if (v !== "custom") p.onChange(PRESETS[Number(v)]!.range); }}>
          {PRESETS.map((x, i) => <option key={i} value={String(i)}>{x.label}</option>)}
          <option value="custom">Custom</option>
        </select></label>
      <label class="tr-f"><span class="tr-l">From</span>
        <input class="nb-input" aria-label="From" value={from} aria-invalid={err ? "true" : undefined} onInput={(e) => setFrom((e.currentTarget as HTMLInputElement).value)} onBlur={apply} onKeyDown={(e) => e.key === "Enter" && apply()} /></label>
      <label class="tr-f"><span class="tr-l">To</span>
        <input class="nb-input" aria-label="To" value={to} aria-invalid={err ? "true" : undefined} onInput={(e) => setTo((e.currentTarget as HTMLInputElement).value)} onBlur={apply} onKeyDown={(e) => e.key === "Enter" && apply()} /></label>
      <Button variant="outline" size="sm" onClick={apply} disabled={!!err}>Apply</Button>
      {err && <span class="nb-error" role="alert">{err}</span>}
    </div>
  );
}
