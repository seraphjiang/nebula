// Host-side export (ADR 0002 section 4.6). CSV and JSON are produced here from the frames and options, so every type gets them; PNG and SVG
// come from the type, and a type that only draws SVG gets a PNG from the host. Nothing leaves the browser: the result is a Blob.
import type { VizFrameLike } from "./types.js";

const rows = (f: VizFrameLike): number => f.values.reduce((m, c) => Math.max(m, c?.length ?? 0), 0);
const isoOf = (v: unknown, type: string): string => (type === "time" && typeof v === "number" ? new Date(Math.abs(v) < 1e11 ? v * 1000 : v).toISOString() : String(v));

/** One CSV cell, RFC 4180 quoting. A cell that starts with = + - @ tab or CR gets a leading quote so a spreadsheet does not run it as a formula (OWASP CSV injection).
 *  Numbers are written as numbers (a negative number is not a formula), strings are checked. */
export function csvCell(v: unknown, type = "string"): string {
  if (v === null || v === undefined) return "";
  const plain = (typeof v === "number" && type !== "time") || typeof v === "boolean";
  let s = plain ? String(v) : isoOf(typeof v === "object" ? JSON.stringify(v) : v, type);
  if (!plain && /^[=+\-@\t\r]/.test(s)) s = "'" + s;
  return /[",\r\n]/.test(s) ? '"' + s.replace(/"/g, '""') + '"' : s;
}

/** Frames to CSV text. Several frames are written one after the other, each with a header row and separated by a blank line. CRLF line ends. */
export function framesToCsv(frames: readonly VizFrameLike[], maxRows = 1_000_000): string {
  const out: string[] = [];
  for (const f of frames) {
    if (!f?.fields?.length) continue;
    if (out.length) out.push("");
    out.push(f.fields.map((x) => csvCell(x.name)).join(","));
    const n = Math.min(rows(f), maxRows);
    for (let i = 0; i < n; i++) out.push(f.fields.map((x, c) => csvCell(f.values[c]?.[i], x.type)).join(","));
  }
  return out.join("\r\n") + "\r\n";
}

export const csvBlob = (frames: readonly VizFrameLike[]): Blob => new Blob(["\uFEFF" + framesToCsv(frames)], { type: "text/csv;charset=utf-8" });
export const jsonBlob = (options: unknown): Blob => new Blob([JSON.stringify(options ?? {}, null, 2)], { type: "application/json" });

/** A file name from a panel title: letters, digits, dash; never a path. */
export function fileName(title: string, ext: string): string {
  const base = title.normalize("NFKD").replace(/[^\w\s-]/g, "").trim().replace(/\s+/g, "-").slice(0, 60) || "panel";
  return `${base}.${ext}`;
}

/** Rasterize an SVG blob to PNG on the page surface colour (a transparent PNG of dark-mode text is unreadable on white). Browser only. */
export async function svgToPng(svg: Blob, size: { width: number; height: number }, background: string, scale = 2): Promise<Blob> {
  const url = URL.createObjectURL(svg);
  try {
    const img = new Image();
    await new Promise<void>((ok, bad) => { img.onload = () => ok(); img.onerror = () => bad(new Error("could not draw the SVG")); img.src = url; });
    const c = document.createElement("canvas");
    c.width = Math.max(1, Math.round(size.width * scale)); c.height = Math.max(1, Math.round(size.height * scale));
    const g = c.getContext("2d");
    if (!g) throw new Error("no canvas");
    g.fillStyle = background; g.fillRect(0, 0, c.width, c.height);
    g.drawImage(img, 0, 0, c.width, c.height);
    return await new Promise<Blob>((ok, bad) => c.toBlob((b) => (b ? ok(b) : bad(new Error("PNG encoding failed"))), "image/png"));
  } finally { URL.revokeObjectURL(url); }
}

/** Hand a Blob to the person as a download. Called from their click only. */
export function saveBlob(blob: Blob, name: string): void {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url; a.download = name; a.rel = "noopener"; a.style.display = "none";
  document.body.appendChild(a); a.click(); a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 10_000);
}
