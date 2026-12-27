// A small Markdown renderer that builds Preact nodes (never an HTML string), so nothing in the text can become markup or script.
// Supported: headings, paragraphs, bold, italic, inline and fenced code, links, ordered and bullet lists, quotes, rules. Raw HTML is shown as text.
import type { ComponentChildren } from "preact";

const SAFE_URL = /^(https?:\/\/|mailto:|\/(?!\/)|#)/i;
/** Only http(s), mailto, same-site paths and fragments become links; anything else (javascript:, data:, //host) is shown as text. */
export const safeUrl = (u: string): string | null => (SAFE_URL.test(u.trim()) ? u.trim() : null);

const RULES: { re: RegExp; make: (m: RegExpExecArray, k: string) => ComponentChildren }[] = [
  { re: /`([^`]+)`/, make: (m, k) => <code key={k}>{m[1]}</code> },
  { re: /\*\*(.+?)\*\*|__(.+?)__/, make: (m, k) => <strong key={k}>{inline(m[1] ?? m[2]!, k)}</strong> },
  { re: /\*([^*\s][^*]*)\*|(?<![A-Za-z0-9])_([^_\s][^_]*)_(?![A-Za-z0-9])/, make: (m, k) => <em key={k}>{inline(m[1] ?? m[2]!, k)}</em> },
  { re: /\[([^\]]+)\]\(([^)\s]+)\)/, make: (m, k) => { const u = safeUrl(m[2]!); return u ? <a key={k} href={u} target="_blank" rel="noopener noreferrer">{m[1]}</a> : <span key={k}>{m[1]}</span>; } },
];
export function inline(s: string, k = "i"): ComponentChildren[] {
  const out: ComponentChildren[] = [];
  let rest = s, n = 0;
  while (rest) {
    let best: { m: RegExpExecArray; rule: (typeof RULES)[number] } | null = null;
    for (const rule of RULES) { const m = rule.re.exec(rest); if (m && (!best || m.index < best.m.index)) best = { m, rule }; }
    if (!best) { out.push(rest); break; }
    if (best.m.index) out.push(rest.slice(0, best.m.index));
    out.push(best.rule.make(best.m, `${k}${n++}`));
    rest = rest.slice(best.m.index + best.m[0].length);
  }
  return out;
}

export function blocks(src: string): ComponentChildren[] {
  const lines = src.replace(/\r\n?/g, "\n").split("\n"), out: ComponentChildren[] = [];
  let i = 0, k = 0;
  const key = () => "b" + k++;
  while (i < lines.length) {
    const l = lines[i]!;
    if (!l.trim()) { i++; continue; }
    const fence = /^```/.exec(l);
    if (fence) { const body: string[] = []; i++; while (i < lines.length && !/^```/.test(lines[i]!)) body.push(lines[i++]!); i++; out.push(<pre key={key()}><code>{body.join("\n")}</code></pre>); continue; }
    const h = /^(#{1,4})\s+(.*)$/.exec(l);
    if (h) { const Tag = `h${h[1]!.length}` as "h1"; out.push(<Tag key={key()}>{inline(h[2]!)}</Tag>); i++; continue; }
    if (/^(-{3,}|\*{3,})\s*$/.test(l)) { out.push(<hr key={key()} />); i++; continue; }
    if (/^>\s?/.test(l)) { const q: string[] = []; while (i < lines.length && /^>\s?/.test(lines[i]!)) q.push(lines[i++]!.replace(/^>\s?/, "")); out.push(<blockquote key={key()}>{inline(q.join(" "))}</blockquote>); continue; }
    const ul = /^\s*[-*+]\s+/, ol = /^\s*\d+[.)]\s+/;
    if (ul.test(l) || ol.test(l)) {
      const re = ul.test(l) ? ul : ol, items: string[] = [];
      while (i < lines.length && re.test(lines[i]!)) items.push(lines[i++]!.replace(re, ""));
      const Tag = re === ul ? "ul" : "ol";
      out.push(<Tag key={key()}>{items.map((t, j) => <li key={j}>{inline(t)}</li>)}</Tag>); continue;
    }
    const para: string[] = [];
    while (i < lines.length && lines[i]!.trim() && !/^(#{1,4}\s|```|>\s?|\s*[-*+]\s+|\s*\d+[.)]\s+|-{3,}\s*$)/.test(lines[i]!)) para.push(lines[i++]!);
    out.push(<p key={key()}>{inline(para.join(" "))}</p>);
  }
  return out;
}

/** `${name}` from the dashboard variables; a list joins with commas; unknown names stay as written. */
export function interpolate(text: string, vars: Readonly<Record<string, string | string[]>> | undefined): string {
  return text.replace(/\$\{([A-Za-z_][A-Za-z0-9_.-]{0,63})\}/g, (all, name: string) => { const v = vars?.[name]; return v === undefined ? all : Array.isArray(v) ? v.join(", ") : String(v); });
}
