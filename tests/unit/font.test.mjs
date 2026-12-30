// X2.font-repro: the committed shell font is what scripts/subset-font.sh documents (weight axis 400 to 700, small), and shell.css declares the same range.
// A WOFF2 file is read here without a font library: the table directory, then one Brotli stream that holds the tables in directory order.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { brotliDecompressSync } from "node:zlib";
import { resolve, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const KNOWN = ["cmap", "head", "hhea", "hmtx", "maxp", "name", "OS/2", "post", "cvt ", "fpgm", "glyf", "loca", "prep", "CFF ", "VORG", "EBDT", "EBLC", "gasp", "hdmx", "kern", "LTSH", "PCLT", "VDMX", "vhea", "vmtx", "BASE", "GDEF", "GPOS", "GSUB", "EBSC", "JSTF", "MATH", "CBDT", "CBLC", "COLR", "CPAL", "SVG ", "sbix", "acnt", "avar", "bdat", "bloc", "bsln", "cvar", "fdsc", "feat", "fmtx", "fvar", "gvar", "hsty", "just", "lcar", "mort", "morx", "opbd", "prop", "trak", "Zapf", "Silf", "Glat", "Gloc", "Feat", "Sill"];
function tables(buf) {
  assert.equal(buf.toString("latin1", 0, 4), "wOF2");
  const n = buf.readUInt16BE(12);
  let o = 48; const dir = [];
  const base128 = () => { let v = 0; for (let i = 0; i < 5; i++) { const b = buf[o++]; v = v * 128 + (b & 0x7f); if (!(b & 0x80)) return v; } throw new Error("bad UIntBase128"); };
  for (let i = 0; i < n; i++) {
    const flags = buf[o++]; let tag = KNOWN[flags & 0x3f];
    if ((flags & 0x3f) === 63) { tag = buf.toString("latin1", o, o + 4); o += 4; }
    const orig = base128(); const ver = flags >> 6;
    const transformed = tag === "glyf" || tag === "loca" ? ver === 0 : ver !== 0;
    dir.push({ tag, len: transformed ? base128() : orig });
  }
  return { dir, o };
}
function read(buf) {
  const n = buf.readUInt16BE(12), compressed = buf.readUInt32BE(20);
  const { dir, o } = tables(buf);
  const data = brotliDecompressSync(buf.subarray(o, o + compressed));
  let at = 0; const out = {};
  for (const t of dir) { out[t.tag] = data.subarray(at, at + t.len); at += t.len; }
  assert.equal(n, dir.length);
  return out;
}

const font = readFileSync(resolve(root, "shell/fonts/inter-latin.woff2"));

const u32 = (b, o) => b.readUInt32BE(o), u16 = (b, o) => b.readUInt16BE(o);
function features(tab) { // GSUB or GPOS feature tags
  const list = u16(tab, 6), n = u16(tab, list), out = new Set();
  for (let i = 0; i < n; i++) out.add(tab.toString("latin1", list + 2 + i * 6, list + 6 + i * 6));
  return out;
}
function codePoints(cmap) { // formats 4 and 12 of the subtables
  const out = new Set(); const n = u16(cmap, 2);
  for (let i = 0; i < n; i++) {
    const o = u32(cmap, 4 + i * 8 + 4), fmt = u16(cmap, o);
    if (fmt === 12) { const g = u32(cmap, o + 12); for (let k = 0; k < g; k++) { const a = o + 16 + k * 12; for (let c = u32(cmap, a); c <= u32(cmap, a + 4); c++) out.add(c); } }
    else if (fmt === 4) {
      const sc = u16(cmap, o + 6) / 2, ends = o + 14, starts = ends + sc * 2 + 2;
      for (let k = 0; k < sc; k++) for (let c = u16(cmap, starts + k * 2); c <= u16(cmap, ends + k * 2); c++) if (c !== 0xFFFF) out.add(c);
    }
  }
  return out;
}
function names(tab) { const n = u16(tab, 2), so = u16(tab, 4); const o = new Map(); for (let i = 0; i < n; i++) { const r = 6 + i * 12; if (u16(tab, r) === 3) o.set(u16(tab, r + 6), Buffer.from(tab.subarray(so + u16(tab, r + 10), so + u16(tab, r + 10) + u16(tab, r + 8))).swap16().toString("utf16le")); } return o; }
const cssRange = () => {
  const css = readFileSync(resolve(root, "shell/shell.css"), "utf8");
  const face = css.match(/@font-face\s*{[^}]*}/)[0];
  const list = face.match(/unicode-range:\s*([^;]+);/)[1].split(",").map((x) => x.trim().replace(/^U\+/, "").split("-").map((h) => parseInt(h, 16)));
  return { face, has: (c) => list.some(([a, b]) => c >= a && c <= (b ?? a)), list };
};

test("the shell font has a weight axis of 400 to 700, the features the product uses, the licence names, and stays small (scripts/subset-font.sh)", () => {
  const t = read(font);
  const f = t.fvar;
  assert.ok(f, "a variable font");
  const axesAt = f.readUInt16BE(4), count = f.readUInt16BE(8), size = f.readUInt16BE(10);
  const axes = [];
  for (let i = 0; i < count; i++) { const a = axesAt + i * size; axes.push({ tag: f.toString("latin1", a, a + 4), min: f.readInt32BE(a + 4) / 65536, def: f.readInt32BE(a + 8) / 65536, max: f.readInt32BE(a + 12) / 65536 }); }
  assert.deepEqual(axes.map((a) => [a.tag, a.min, a.max]), [["wght", 400, 700]], "the weight axis is limited to 400..700");
  assert.ok(font.length < 30_000, `the font is ${font.length} B, over the 30 KB the script's output stays under`);
  assert.ok(!t.prep, "no hinting program");
  assert.ok(!t.STAT, "no STAT table (the script drops it)");
  const all = new Set([...features(t.GSUB), ...features(t.GPOS)]);
  for (const k of ["calt", "ccmp", "locl", "tnum", "kern", "mark", "mkmk"]) assert.ok(all.has(k), "feature kept: " + k);
  for (const k of ["frac", "pnum", "dnom", "numr"]) assert.ok(!all.has(k), "feature dropped: " + k);
  const nm = names(t.name);
  assert.match(nm.get(0) ?? "", /Inter Project Authors/, "the copyright line (name 0) stays in the file");
  assert.match(nm.get(5) ?? "", /^Version 4\.001/, "the version (name 5) stays");
  assert.match(nm.get(14) ?? "", /openfontlicense\.org|scripts\.sil\.org\/OFL/, "the licence URL (name 14) stays");
});

test("the font maps the unicode-range of shell.css, and nothing outside it", () => {
  const { has } = cssRange();
  const mapped = codePoints(read(font).cmap);
  const need = [];
  for (let c = 0x20; c <= 0x7e; c++) need.push(c);
  for (let c = 0xa0; c <= 0xff; c++) if (c !== 0xad) need.push(c); // the soft hyphen has no glyph in Inter
  need.push(0x131, 0x152, 0x153, 0x2bb, 0x2bc, 0x2c6, 0x2da, 0x2dc, 0x2013, 0x2014, 0x2018, 0x2019, 0x201c, 0x201d, 0x2022, 0x2026, 0x20ac, 0x2122, 0x2191, 0x2193, 0x2212);
  for (const c of need) { assert.ok(has(c), "test list inside the css range: U+" + c.toString(16)); assert.ok(mapped.has(c), "mapped: U+" + c.toString(16)); }
  for (const c of mapped) assert.ok(has(c), "mapped but outside the css unicode-range: U+" + c.toString(16));
});

// Every spelling of a font weight in source text: the CSS property, an object key or JSX prop, an SVG or HTML attribute, setAttribute and setProperty,
// style.fontWeight, and the font shorthand (CSS `font:` and a canvas `ctx.font = "900 12px Inter"`). Returns the weights found as strings.
export function weightsIn(text) {
  const out = [];
  const add = (v) => { v = String(v).trim().replace(/^["'`{]+|["'`}]+$/g, "").trim().toLowerCase(); if (v) out.push(v); };
  for (const m of text.matchAll(/font-weight\s*(?::|=)\s*({\s*)?(["'`]?)([^;}"'`>\s]+(?: \d+)?)/gi)) add(m[3]);
  for (const m of text.matchAll(/\bfontWeight\s*(?::|=)\s*({\s*)?(["'`]?)([^,;}"'`>\s)]+)/g)) add(m[3]);
  for (const m of text.matchAll(/(?:setAttribute|setProperty|setAttributeNS)\([^)]*?["'`]font-?[wW]eight["'`]\s*,\s*["'`]?([^"'`)\s]+)/g)) add(m[1]);
  for (const m of text.matchAll(/(?:^|[^\w-])font\s*(?::|=)\s*["'`]?([^;"'`}]*)/g)) {
    const toks = m[1].trim().split(/\s+/);
    for (const t of toks) { if (/^\d{3}$/.test(t) || /^(bolder|lighter)$/i.test(t)) add(t); if (/\d(px|rem|em|pt|%)/.test(t)) break; }
  }
  return out;
}
const badWeight = (v) => { if (/^(inherit|normal|bold|initial|unset|revert|var\(.*|\$\{.*)$/.test(v) || /^400 700$/.test(v)) return false; const n = Number(v); return !(n >= 400 && n <= 700); };
// R125-03: a weight that is not a literal (`fontWeight: w`, `String(w)`) cannot be range-checked; say that instead of a bare NaN
export const badWeightText = (v) => (Number.isNaN(Number(v)) ? `${v} (non-literal weight: use a literal 400 to 700, or a keyword the guard allows, so it can be checked)` : v);
test("a non-literal weight fails with a message that says so (R125-03)", () => {
  const found = weightsIn("const s = { fontWeight: w };");
  assert.ok(found.some(badWeight), "a non-literal weight still fails closed");
  assert.match(badWeightText(found.find(badWeight)), /non-literal weight/);
  assert.equal(badWeightText("800"), "800");
});

test("the weight guard knows every spelling (R124-02): each of these is caught, the allowed ones are not", () => {
  const caught = ['.a { font-weight: 800 }', '<text font-weight="800">', 'const s = { fontWeight: 900 }', '<b fontWeight={800}/>', '<b fontWeight="300"/>', 'el.setAttribute("font-weight", "900")', "el.style.setProperty('font-weight', '100')",
    'el.style.fontWeight = "800"', 'ctx.font = "900 12px Inter"', "ctx.font = `800 ${n}px Inter`", '.a { font: 800 13px/1.4 Inter }', 'a { font-weight: bolder }', 'a { font-weight: lighter }', 'fontWeight: 300'];
  for (const c of caught) assert.ok(weightsIn(c).some(badWeight), "not caught: " + c);
  const fine = ['.a { font-weight: 600 }', '<b fontWeight={500}/>', 'ctx.font = "600 12px Inter"', 'ctx.font = "bold 12px Inter"', '.a { font: 13px/1.4 Inter }', 'a { font-weight: inherit }', 'font: 400 var(--s) Inter', 'font-weight: 400 700;', 'fontWeight: "650"'];
  for (const c of fine) assert.ok(!weightsIn(c).some(badWeight), "wrongly caught: " + c);
});

test("shell.css declares the weight range the font has, and no source file asks for a weight outside 400 to 700 (a 800 would clamp silently)", () => {
  const { face } = cssRange();
  assert.match(face, /font-weight:\s*400 700;/);
  const sh = readFileSync(resolve(root, "scripts/subset-font.sh"), "utf8");
  assert.match(sh, /"wght": \(400, 700\)/);
  assert.match(sh, /layout_features = \["calt", "ccmp", "locl", "tnum", "kern", "mark", "mkmk"\]/);
  assert.match(sh, /^o\.drop_tables \+= \["STAT"\]$/m, "the STAT drop is a statement of its own, not part of a comment");
  assert.match(sh, /9883fdd4a49d4fb66bd8177ba6625ef9a64aa45899767dde3d36aa425756b11e/, "the upstream release hash is recorded");
  assert.match(sh, /--require-hashes/);
  assert.match(readFileSync(resolve(root, "scripts/subset-font.requirements.txt"), "utf8"), /fonttools==4\.69\.1 \\\n\s+--hash=sha256:[0-9a-f]{64}/);
  const bad = [];
  const walk = (d) => { for (const e of readdirSync(d, { withFileTypes: true })) {
    if (e.name === "node_modules" || e.name === "dist" || e.name === "fonts" || e.name === ".git") continue;
    const p = join(d, e.name);
    if (e.isDirectory()) { walk(p); continue; }
    if (!/\.(css|tsx?|mjs|js|html|svg)$/.test(e.name) || /(^|\/)web\/index\.(js|css)$/.test(p) || p.endsWith(".min.js")) continue;
    for (const v of weightsIn(readFileSync(p, "utf8"))) if (badWeight(v)) bad.push(`${p.slice(root.length + 1)}: ${badWeightText(v)}`);
  } };
  for (const d of ["shell", "packages/ui/src", "extensions"]) walk(resolve(root, d));
  assert.deepEqual(bad, [], "font-weight outside the font's axis (400..700)");
});
