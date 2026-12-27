// Safe markdown for help pages (X30.4). Help text can come from any extension, so this is NOT a general markdown renderer:
// it parses a small subset into a data tree and the view draws that tree with Preact nodes. Nothing here produces HTML text and the
// view never uses innerHTML, so raw HTML in the source ("<script>", "<img onerror=...>") is just text.
//   blocks:  ## / ### / #### headings (optional {#id}), paragraphs, - lists, 1. lists, > quotes, ``` code ```, ---
//   inline:  **strong**, *emphasis*, `code`, [text](target)
//   targets: /same-site/path, https://... (no credentials), help:<topic>#<section>. Anything else (javascript:, data:, http:, vbscript:,
//            //host, relative paths) is not a link: the text is shown, the address is dropped. Images are not supported: the alt text is shown.
export type Link =
  | { kind: "site"; href: string }
  | { kind: "external"; href: string }
  | { kind: "help"; topic: string; section?: string };
export type Inline =
  | { t: "text"; v: string } | { t: "code"; v: string }
  | { t: "strong"; c: Inline[] } | { t: "em"; c: Inline[] }
  | { t: "link"; link: Link; c: Inline[] };
export type Block =
  | { t: "h"; level: 2 | 3 | 4; id: string; c: Inline[]; text: string }
  | { t: "p"; c: Inline[] } | { t: "ul"; items: Inline[][] } | { t: "ol"; items: Inline[][] }
  | { t: "quote"; c: Inline[] } | { t: "code"; v: string } | { t: "hr" };

const ID = /^[a-z][a-z0-9-]{0,40}$/;
export const MAX_SOURCE = 64 * 1024;

/** Where a link may go, or null when it must not be a link at all. */
export function classifyHref(raw: string): Link | null {
  const href = raw.trim();
  if (!href || href.length > 500 || /[\u0000-\u001f\u007f\s\\<>"'`]/.test(href)) return null;
  if (href.startsWith("help:")) {
    const m = /^help:([a-z][a-z0-9-]{0,40})(?:#([a-z][a-z0-9-]{0,40}))?$/.exec(href);
    return m ? { kind: "help", topic: m[1]!, ...(m[2] ? { section: m[2] } : {}) } : null;
  }
  if (href.startsWith("/")) {
    if (href.startsWith("//") || /(^|\/)\.\.?(\/|\?|#|$)/.test(href.split(/[?#]/)[0]!) || /%(2e|2f|5c|00|0d|0a)/i.test(href)) return null;
    return { kind: "site", href };
  }
  if (/^https:\/\//i.test(href)) {
    try {
      const u = new URL(href);
      if (u.protocol !== "https:" || u.username || u.password || !u.hostname) return null;
      return { kind: "external", href: u.href };
    } catch { return null; }
  }
  return null;
}

const plain = (v: string): Inline => ({ t: "text", v });

/** Inline parser: a scanner with no regex backtracking over user text; unmatched markers stay literal. */
export function parseInline(src: string, depth = 0): Inline[] {
  const out: Inline[] = [];
  let buf = "", i = 0;
  const flush = () => { if (buf) { out.push(plain(buf)); buf = ""; } };
  while (i < src.length) {
    const ch = src[i]!;
    if (ch === "\\" && i + 1 < src.length && /[\\`*_\[\]()#<>!-]/.test(src[i + 1]!)) { buf += src[i + 1]; i += 2; continue; }
    if (ch === "`") {
      const e = src.indexOf("`", i + 1);
      if (e > i + 1) { flush(); out.push({ t: "code", v: src.slice(i + 1, e) }); i = e + 1; continue; }
    }
    if (depth < 4 && (ch === "*" || ch === "_") && src[i + 1] === ch && ch === "*") {
      const e = src.indexOf("**", i + 2);
      if (e > i + 2) { flush(); out.push({ t: "strong", c: parseInline(src.slice(i + 2, e), depth + 1) }); i = e + 2; continue; }
    }
    if (depth < 4 && ch === "*" && src[i + 1] !== "*" && src[i + 1] !== " ") {
      const e = src.indexOf("*", i + 1);
      if (e > i + 1 && src[e - 1] !== " ") { flush(); out.push({ t: "em", c: parseInline(src.slice(i + 1, e), depth + 1) }); i = e + 1; continue; }
    }
    const image = ch === "!" && src[i + 1] === "[";
    if (depth < 4 && (ch === "[" || image)) {
      const s = image ? i + 1 : i;
      const close = src.indexOf("]", s + 1);
      if (close > s && src[close + 1] === "(") {
        const end = src.indexOf(")", close + 2);
        if (end > close + 1) {
          const label = src.slice(s + 1, close), target = src.slice(close + 2, end);
          flush();
          if (image) out.push(plain(label)); // no images, no embeds
          else {
            const link = classifyHref(target);
            const kids = parseInline(label, depth + 1);
            if (link) out.push({ t: "link", link, c: kids }); else out.push(...kids);
          }
          i = end + 1; continue;
        }
      }
    }
    buf += ch; i++;
  }
  flush();
  return out;
}

export const inlineText = (c: Inline[]): string => c.map((n) => (n.t === "text" || n.t === "code" ? n.v : inlineText(n.c))).join("");
export const slug = (s: string) => s.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").replace(/^[^a-z]+/, "").slice(0, 40) || "section";

/** Parse a markdown source (at most MAX_SOURCE characters are read) into blocks. */
export function parseMarkdown(source: string): Block[] {
  const lines = source.slice(0, MAX_SOURCE).replace(/\r\n?/g, "\n").split("\n");
  const blocks: Block[] = [], used = new Set<string>();
  let para: string[] = [];
  const endPara = () => { if (para.length) { blocks.push({ t: "p", c: parseInline(para.join(" ")) }); para = []; } };
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]!;
    if (/^```/.test(line)) {
      endPara();
      const code: string[] = [];
      for (i++; i < lines.length && !/^```/.test(lines[i]!); i++) code.push(lines[i]!);
      blocks.push({ t: "code", v: code.join("\n") });
      continue;
    }
    if (!line.trim()) { endPara(); continue; }
    const h = /^(#{2,4})\s+(.+?)\s*$/.exec(line);
    if (h) {
      endPara();
      let text = h[2]!, id = "";
      const m = /\s*\{#([a-z][a-z0-9-]{0,40})\}$/.exec(text);
      if (m) { id = m[1]!; text = text.slice(0, m.index); }
      const c = parseInline(text);
      id ||= slug(inlineText(c));
      for (let n = 2, base = id; used.has(id); n++) id = `${base.slice(0, 36)}-${n}`;
      used.add(id);
      blocks.push({ t: "h", level: h[1]!.length as 2 | 3 | 4, id, c, text: inlineText(c) });
      continue;
    }
    if (/^(-{3,}|\*{3,})\s*$/.test(line)) { endPara(); blocks.push({ t: "hr" }); continue; }
    const li = /^\s*(?:([-*])|(\d+)\.)\s+(.*)$/.exec(line);
    if (li) {
      endPara();
      const ordered = !!li[2], items: Inline[][] = [];
      for (; i < lines.length; i++) {
        const m = /^\s*(?:([-*])|(\d+)\.)\s+(.*)$/.exec(lines[i]!);
        if (m && !!m[2] === ordered) items.push(parseInline(m[3]!));
        else if (m) break;
        else if (/^\s{2,}\S/.test(lines[i]!) && items.length) items[items.length - 1]!.push(plain(" "), ...parseInline(lines[i]!.trim()));
        else break;
      }
      i--;
      blocks.push({ t: ordered ? "ol" : "ul", items });
      continue;
    }
    if (/^>\s?/.test(line)) {
      endPara();
      const q: string[] = [];
      for (; i < lines.length && /^>\s?/.test(lines[i]!); i++) q.push(lines[i]!.replace(/^>\s?/, ""));
      i--;
      blocks.push({ t: "quote", c: parseInline(q.join(" ")) });
      continue;
    }
    para.push(line.trim());
  }
  endPara();
  return blocks;
}

export interface DocSection { id: string; title: string; blocks: Block[]; text: string }
/** The text before the first heading is the intro (id ""), every level 2 heading starts a section. */
export function splitSections(blocks: Block[]): DocSection[] {
  const out: DocSection[] = [];
  let cur: DocSection = { id: "", title: "", blocks: [], text: "" };
  const text = (b: Block): string => (b.t === "h" ? b.text : b.t === "p" || b.t === "quote" ? inlineText(b.c) : b.t === "ul" || b.t === "ol" ? b.items.map(inlineText).join(" ") : b.t === "code" ? b.v : "");
  for (const b of blocks) {
    if (b.t === "h" && b.level === 2) { if (cur.blocks.length) out.push(cur); cur = { id: b.id, title: b.text, blocks: [b], text: "" }; continue; }
    cur.blocks.push(b);
  }
  if (cur.blocks.length) out.push(cur);
  for (const s of out) s.text = s.blocks.map(text).join(" ");
  return out;
}
