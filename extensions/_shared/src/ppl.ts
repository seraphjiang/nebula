// A small PPL scanner: it knows quotes, backticks, brackets and comments, so the Explorer can split a query into pipe commands
// and append one without regex surgery on user text (R11-01). It is not a parser: when the text is anything it does not
// fully understand (comment, unterminated string, unbalanced brackets) it answers null and callers leave the query alone.

/** Commands that keep one row per event. Anything else (stats, head, join, ...) changes the row set, so a histogram would lie. */
const ROW_PRESERVING = new Set(["where", "fields", "sort", "eval", "rename", "parse", "grok", "patterns", "regex"]);

/** Top-level pipe segments of a PPL query, trimmed, or null when the text cannot be split safely. */
export function splitPipes(text: string): string[] | null {
  const segs: string[] = [];
  let cur = "", depth = 0, i = 0;
  const n = text.length;
  while (i < n) {
    const c = text[i]!;
    if (c === "'" || c === '"' || c === "`") {
      // A quoted run. In '...' and "..." a backslash escapes the next character and a doubled quote is a quote; in `...` only a doubled backtick is.
      let j = i + 1, closed = false;
      while (j < n) {
        const d = text[j]!;
        if (d === "\\" && c !== "`") { j += 2; continue; }
        if (d === c) { if (text[j + 1] === c) { j += 2; continue; } closed = true; break; }
        j++;
      }
      if (!closed) return null;
      cur += text.slice(i, j + 1); i = j + 1; continue;
    }
    if ((c === "/" && (text[i + 1] === "*" || text[i + 1] === "/")) || (c === "-" && text[i + 1] === "-")) return null; // comments are never rewritten around
    if (c === "(" || c === "[") depth++;
    else if (c === ")" || c === "]") { depth--; if (depth < 0) return null; }
    if (c === "|" && depth === 0) { segs.push(cur.trim()); cur = ""; i++; continue; }
    cur += c; i++;
  }
  if (depth !== 0) return null;
  segs.push(cur.trim());
  while (segs.length > 1 && segs[segs.length - 1] === "") segs.pop(); // a dangling pipe is dropped
  return segs.some((s, k) => s === "" && !(segs.length === 1 && k === 0)) ? null : segs;
}

const SOURCE = /^(?:search\s+)?source\s*=/i;
export const commandName = (seg: string): string => /^[A-Za-z_]+/.exec(seg)?.[0]?.toLowerCase() ?? "";

/** The segments of a plain search: a source followed only by row-preserving commands. Null otherwise. */
export function plainSearch(text: string): string[] | null {
  const segs = splitPipes(text);
  if (!segs || !segs[0] || !SOURCE.test(segs[0])) return null;
  return segs.slice(1).every((s) => ROW_PRESERVING.has(commandName(s))) ? segs : null;
}

/** A PPL field reference: bare when it is a plain dotted name, backticked otherwise. Null when it cannot be quoted (it holds a backtick or a control character). */
export function fieldRef(name: string): string | null {
  if (!name || /[`\u0000-\u001f]/.test(name)) return null;
  return /^[A-Za-z_@][\w@.]*$/.test(name) ? name : "`" + name + "`";
}

/** A PPL single-quoted string literal. The grammar takes a backslash as an escape and a doubled quote as a quote. Null for control characters (a newline cannot be said portably). */
export function stringLiteral(v: string): string | null {
  if (/[\u0000-\u001f\u007f]/.test(v)) return null;
  return "'" + v.replace(/\\/g, "\\\\").replace(/'/g, "''") + "'";
}

/** `<search> | stats count() by span(<timeField>, <interval>)`, or null when the text is not a plain search. */
export function histogram(text: string, timeField: string, interval: string): string | null {
  const segs = plainSearch(text), tf = fieldRef(timeField);
  if (!segs || !tf || !/^\d+[smhdw]$/.test(interval)) return null;
  return [...segs, `stats count() by span(${tf}, ${interval})`].join(" | ");
}

/** `<search> | where <field> = '<value>'` for any splittable PPL search (a filter after `head` is still meaningful to the reader). */
export function filter(text: string, field: string, value: string, negate: boolean): string | null {
  const segs = splitPipes(text), f = fieldRef(field), v = stringLiteral(value);
  if (!segs || !segs[0] || !SOURCE.test(segs[0]) || !f || v === null) return null;
  return [...segs, `where ${f} ${negate ? "!=" : "="} ${v}`].join(" | ");
}
