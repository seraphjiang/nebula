import type { VizSelection } from "@nebula/sdk";
export const color = (i: number) => `var(--nb-series-${(i % 8) + 1})`;
export const selection = (frame: number, fields: Record<string, unknown>, row?: number): VizSelection => ({ frame, row, fields });
export const clamp = (v: number, lo: number, hi: number) => Math.max(lo, Math.min(hi, v));
