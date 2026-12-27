// Screenshots and pasted images for feedback: allowlist, size caps, re-encode (which drops all metadata: EXIF, GPS, text chunks) and the
// blur boxes a person draws before sending. Pure helpers first (unit tested in node), the canvas work after.
export const ALLOWED = ["image/png", "image/jpeg", "image/webp"] as const;
export type Mime = (typeof ALLOWED)[number];
export const MAX_INPUT_BYTES = 10 << 20; // a pasted file larger than this is refused before it is decoded
export const MAX_SIDE = 1600; // the stored screenshot is scaled down to this
export const MAX_BYTES = 480 << 10; // below the server default of 512 KB
export const MAX_PIXELS = 16 << 20; // width times height of an input, before it is decoded (the server refuses more than 16 Mpx too)
export const THUMB_SIDE = 240; // the server takes at most 400 px on a side
export const THUMB_MAX = 20 << 10; // the server takes at most 24 KB

/** The type of the bytes by their content, never by a name or a declared type. SVG, GIF, HTML and everything else are refused. */
export function sniff(b: Uint8Array): Mime | null {
  if (b.length >= 8 && b[0] === 0x89 && b[1] === 0x50 && b[2] === 0x4e && b[3] === 0x47 && b[4] === 0x0d && b[5] === 0x0a && b[6] === 0x1a && b[7] === 0x0a) return "image/png";
  if (b.length >= 3 && b[0] === 0xff && b[1] === 0xd8 && b[2] === 0xff) return "image/jpeg";
  const s = (o: number, t: string) => [...t].every((c, i) => b[o + i] === c.charCodeAt(0));
  if (b.length >= 16 && s(0, "RIFF") && s(8, "WEBP")) return "image/webp";
  return null;
}

/** Fit (w, h) inside a square of `side`, never enlarging. */
export function fit(w: number, h: number, side: number): { w: number; h: number } {
  const k = Math.min(1, side / Math.max(w, h));
  return { w: Math.max(1, Math.round(w * k)), h: Math.max(1, Math.round(h * k)) };
}

/** A box in fractions of the image (0..1), so it stays right at any scale. */
export interface Box { x: number; y: number; w: number; h: number }
export const MIN_BOX = 0.02;
export function clampBox(b: Box): Box {
  const w = Math.min(1, Math.max(MIN_BOX, b.w)), h = Math.min(1, Math.max(MIN_BOX, b.h));
  return { x: Math.min(1 - w, Math.max(0, b.x)), y: Math.min(1 - h, Math.max(0, b.y)), w, h };
}
export const boxFrom = (x0: number, y0: number, x1: number, y1: number): Box => clampBox({ x: Math.min(x0, x1), y: Math.min(y0, y1), w: Math.abs(x1 - x0), h: Math.abs(y1 - y0) });
/** Keyboard: arrows move by 2% (10% with Alt), Shift+arrows resize. */
export function nudge(b: Box, key: string, shift: boolean, big = false): Box {
  const d = big ? 0.1 : 0.02;
  const dx = key === "ArrowLeft" ? -d : key === "ArrowRight" ? d : 0, dy = key === "ArrowUp" ? -d : key === "ArrowDown" ? d : 0;
  return clampBox(shift ? { ...b, w: b.w + dx, h: b.h + dy } : { ...b, x: b.x + dx, y: b.y + dy });
}

/** Pasted plain text: control characters out, line endings normalised, cut to what fits. */
export function cleanText(s: string, room: number): string {
  // eslint-disable-next-line no-control-regex
  return s.replace(/\r\n?/g, "\n").replace(/[\u0000-\u0008\u000B\u000C\u000E-\u001F\u007F]/g, "").slice(0, Math.max(0, room));
}

export const DATA_URL = /^data:image\/(png|jpeg|webp);base64,[A-Za-z0-9+/]+=*$/;
/** Only a data URL of an allowed type may be shown; anything else renders nothing. */
export const safeSrc = (u: unknown): string => (typeof u === "string" && u.length < 2_000_000 && DATA_URL.test(u) ? u : "");

// ---- canvas work (browser only) ----

export interface Shot { canvas: HTMLCanvasElement; width: number; height: number }

const bytesOf = async (blob: Blob) => new Uint8Array(await blob.arrayBuffer());

/** The width and height an image declares in its header (PNG, JPEG, WebP), read without decoding any pixel; null when not found. */
export function declaredSize(b: Uint8Array): { w: number; h: number } | null {
  const be16 = (i: number) => (b[i]! << 8) | b[i + 1]!;
  const le16 = (i: number) => b[i]! | (b[i + 1]! << 8);
  const le24 = (i: number) => b[i]! | (b[i + 1]! << 8) | (b[i + 2]! << 16);
  const m = sniff(b);
  if (m === "image/png") return b.length >= 24 ? { w: ((b[16]! << 24) | (b[17]! << 16) | (b[18]! << 8) | b[19]!) >>> 0, h: ((b[20]! << 24) | (b[21]! << 16) | (b[22]! << 8) | b[23]!) >>> 0 } : null;
  if (m === "image/webp" && b.length >= 30) {
    const t = String.fromCharCode(b[12]!, b[13]!, b[14]!, b[15]!);
    if (t === "VP8X") return { w: le24(24) + 1, h: le24(27) + 1 };
    if (t === "VP8L") { const v = (b[21]! | (b[22]! << 8) | (b[23]! << 16) | (b[24]! << 24)) >>> 0; return { w: (v & 0x3fff) + 1, h: ((v >>> 14) & 0x3fff) + 1 }; }
    if (t === "VP8 ") return { w: le16(26) & 0x3fff, h: le16(28) & 0x3fff };
    return null;
  }
  if (m === "image/jpeg") {
    let i = 2;
    while (i + 9 < b.length) {
      if (b[i] !== 0xff) { i++; continue; }
      const k = b[i + 1]!;
      if (k === 0xff) { i++; continue; }
      if (k >= 0xc0 && k <= 0xcf && k !== 0xc4 && k !== 0xc8 && k !== 0xcc) return { h: be16(i + 5), w: be16(i + 7) };
      i += 2 + be16(i + 2);
    }
  }
  return null;
}

/** Decode an image (a pasted blob or a capture) into a canvas of at most MAX_SIDE. Throws a plain-language Error for anything not accepted. */
export async function toShot(src: Blob): Promise<Shot> {
  if (src.size > MAX_INPUT_BYTES) throw new Error("That image is larger than 10 MB. Try a smaller one or capture the page instead.");
  const head = await bytesOf(src.slice(0, 32));
  if (!sniff(head)) throw new Error("Only PNG, JPEG and WebP images can be attached.");
  // A small file can declare a huge canvas; read the header first so the browser never decodes it.
  const head2 = await bytesOf(src.slice(0, 65536));
  const dim = declaredSize(head2);
  if (dim && dim.w * dim.h > MAX_PIXELS) throw new Error(`That image is ${dim.w} by ${dim.h} pixels, which is too large to attach. Capture the page instead or use a smaller image.`);
  let bmp: ImageBitmap;
  try { bmp = await createImageBitmap(src); } catch { throw new Error("That image could not be read."); }
  if (bmp.width * bmp.height > MAX_PIXELS) { bmp.close?.(); throw new Error("That image is too large to attach. Capture the page instead or use a smaller image."); }
  const { w, h } = fit(bmp.width, bmp.height, MAX_SIDE);
  const canvas = document.createElement("canvas");
  canvas.width = w; canvas.height = h;
  const g = canvas.getContext("2d")!;
  g.imageSmoothingQuality = "high";
  g.drawImage(bmp, 0, 0, w, h); // redrawing is what drops every piece of metadata
  bmp.close?.();
  return { canvas, width: w, height: h };
}

export const dataUrlToBlob = async (u: string): Promise<Blob> => {
  const m = /^data:(image\/png|image\/jpeg|image\/webp);base64,(.+)$/.exec(u);
  if (!m) throw new Error("not an image");
  const bin = atob(m[2]!); const a = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) a[i] = bin.charCodeAt(i);
  return new Blob([a], { type: m[1] });
};

/** Blur (heavy pixelation under a grey veil: not reversible) the boxes on a copy of the canvas. */
export function applyBoxes(src: HTMLCanvasElement, boxes: Box[]): HTMLCanvasElement {
  const out = document.createElement("canvas");
  out.width = src.width; out.height = src.height;
  const g = out.getContext("2d")!;
  g.drawImage(src, 0, 0);
  for (const b of boxes) {
    const x = Math.floor(b.x * out.width), y = Math.floor(b.y * out.height), w = Math.max(1, Math.ceil(b.w * out.width)), h = Math.max(1, Math.ceil(b.h * out.height));
    const cell = Math.max(10, Math.round(Math.min(w, h) / 3)); // big cells: text cannot be recovered
    const t = document.createElement("canvas");
    t.width = Math.max(1, Math.ceil(w / cell)); t.height = Math.max(1, Math.ceil(h / cell));
    const tg = t.getContext("2d")!;
    tg.drawImage(out, x, y, w, h, 0, 0, t.width, t.height);
    g.save();
    g.imageSmoothingEnabled = false;
    g.drawImage(t, 0, 0, t.width, t.height, x, y, w, h);
    g.fillStyle = "rgba(90,96,108,.55)";
    g.fillRect(x, y, w, h);
    g.restore();
  }
  return out;
}

const encode = (c: HTMLCanvasElement, type: string, q?: number) => new Promise<Blob>((res, rej) => c.toBlob((b) => (b ? res(b) : rej(new Error("encode failed"))), type, q));
const toB64 = async (b: Blob) => { const a = await bytesOf(b); let s = ""; for (let i = 0; i < a.length; i += 0x8000) s += String.fromCharCode(...a.subarray(i, i + 0x8000)); return btoa(s); };

export interface Encoded { mime: Mime; data: string; width: number; height: number; bytes: number }

/** Encode under a byte cap: PNG first (sharp text), then JPEG at falling quality, then smaller. */
export async function encodeUnder(c: HTMLCanvasElement, cap: number): Promise<Encoded> {
  let cur = c;
  for (let round = 0; round < 6; round++) {
    const png = await encode(cur, "image/png");
    if (png.size <= cap) return { mime: "image/png", data: await toB64(png), width: cur.width, height: cur.height, bytes: png.size };
    for (const q of [0.88, 0.75, 0.6]) {
      const j = await encode(cur, "image/jpeg", q);
      if (j.size <= cap) return { mime: "image/jpeg", data: await toB64(j), width: cur.width, height: cur.height, bytes: j.size };
    }
    const n = document.createElement("canvas");
    n.width = Math.max(1, Math.round(cur.width * 0.75)); n.height = Math.max(1, Math.round(cur.height * 0.75));
    n.getContext("2d")!.drawImage(cur, 0, 0, n.width, n.height);
    cur = n;
  }
  throw new Error("The screenshot is too large to send even after shrinking it.");
}

/** The small preview for the inbox list. */
export async function thumbnail(c: HTMLCanvasElement): Promise<{ mime: Mime; data: string }> {
  const { w, h } = fit(c.width, c.height, THUMB_SIDE);
  const t = document.createElement("canvas");
  t.width = w; t.height = h;
  const g = t.getContext("2d")!;
  g.fillStyle = "#fff"; g.fillRect(0, 0, w, h);
  g.drawImage(c, 0, 0, w, h);
  for (const q of [0.7, 0.5, 0.35]) {
    const b = await encode(t, "image/jpeg", q);
    if (b.size <= THUMB_MAX) return { mime: "image/jpeg", data: await toB64(b) };
  }
  const tiny = document.createElement("canvas"); tiny.width = Math.max(1, w >> 1); tiny.height = Math.max(1, h >> 1);
  tiny.getContext("2d")!.drawImage(t, 0, 0, tiny.width, tiny.height);
  const b = await encode(tiny, "image/jpeg", 0.5);
  return { mime: "image/jpeg", data: await toB64(b) };
}
