// The `when` grammar (G6.1): a small condition language for manifests and commands. It is parsed, never evaluated as code: a hand written
// tokenizer and a recursive descent parser, bounded length, tokens and depth. The Go twin is core/server/when; both read the vectors in
// tests/unit/fixtures/when-vectors.json, so they accept, refuse and evaluate the same inputs the same way (docs/INTERFACES.md section 2f).
//
//   or    := and ( "||" and )*
//   and   := unary ( "&&" unary )*
//   unary := "!" unary | cmp
//   cmp   := atom [ ( "==" | "!=" ) atom | "in" atom ]
//   atom  := "(" or ")" | string | key | "true" | "false" | "[" [ string { "," string } ] "]"
//   key   := route | datasource.type | user.roles | selection.kind
//   string := 'text' or "text"  (a backslash escapes a backslash or a quote)

// Frozen (R202-02): the built sdk.js is what extensions import, so a writable array here could be emptied or extended by any of them.
export const WHEN_KEYS = Object.freeze(["route", "datasource.type", "user.roles", "selection.kind"] as const);
export type WhenKey = (typeof WHEN_KEYS)[number];
export const WHEN_MAX_LENGTH = 512, WHEN_MAX_TOKENS = 128, WHEN_MAX_DEPTH = 16, WHEN_MAX_LIST = 32;

export type WhenNode =
  | { t: "or" | "and"; a: WhenNode[] }
  | { t: "not"; a: WhenNode }
  | { t: "eq" | "ne" | "in"; l: WhenNode; r: WhenNode }
  | { t: "key"; k: WhenKey }
  | { t: "str"; v: string }
  | { t: "bool"; v: boolean }
  | { t: "list"; v: string[] };
export type WhenParse = { ok: true; ast: WhenNode } | { ok: false; error: string; at: number };
/** What the keys hold: `user.roles` is a list, the others are text; a key that is not set is left out. */
export interface WhenContext { route?: string; "datasource.type"?: string; "user.roles"?: string[]; "selection.kind"?: string }

type Tok = { k: "(" | ")" | "!" | "&&" | "||" | "==" | "!=" | "[" | "]" | "," | "in" | "true" | "false" | "key" | "str"; v?: string; at: number };
class Bad extends Error { constructor(m: string, readonly at: number) { super(m); } }

function lex(src: string): Tok[] {
  const out: Tok[] = [];
  for (let i = 0; i < src.length;) {
    const c = src[i]!;
    if (c === " " || c === "\t") { i++; continue; }
    if (out.length >= WHEN_MAX_TOKENS) throw new Bad("the condition is too long (more than " + WHEN_MAX_TOKENS + " parts)", i);
    const two = src.slice(i, i + 2);
    if (two === "&&" || two === "||" || two === "==" || two === "!=") { out.push({ k: two, at: i }); i += 2; continue; }
    if (c === "(" || c === ")" || c === "!" || c === "[" || c === "]" || c === ",") { out.push({ k: c, at: i }); i++; continue; }
    if (c === "'" || c === '"') {
      let j = i + 1, v = "";
      for (;; j++) {
        if (j >= src.length) throw new Bad("a text is not closed", i);
        const d = src[j]!;
        if (d === c) break;
        if (d === "\\") { j++; const e = src[j]; if (e !== "\\" && e !== "'" && e !== '"') throw new Bad("a backslash must be followed by a backslash or a quote", j - 1); v += e; continue; }
        v += d;
      }
      out.push({ k: "str", v, at: i }); i = j + 1; continue;
    }
    if (c >= "a" && c <= "z") {
      let j = i; while (j < src.length && /[a-z.]/.test(src[j]!)) j++;
      const w = src.slice(i, j);
      if (w === "in" || w === "true" || w === "false") out.push({ k: w, at: i });
      else if ((WHEN_KEYS as readonly string[]).includes(w)) out.push({ k: "key", v: w, at: i });
      else throw new Bad(`unknown name "${w}"; the names are ${WHEN_KEYS.join(", ")}`, i);
      i = j; continue;
    }
    throw new Bad(`unexpected "${c}"`, i);
  }
  return out;
}

/** Parses a condition. It never throws: a refusal says why and where (a character offset). */
export function parseWhen(src: string): WhenParse {
  try {
    if (typeof src !== "string") throw new Bad("the condition must be text", 0);
    if (src.length > WHEN_MAX_LENGTH) throw new Bad("the condition is longer than " + WHEN_MAX_LENGTH + " characters", WHEN_MAX_LENGTH);
    const toks = lex(src);
    if (!toks.length) throw new Bad("the condition is empty", 0);
    let p = 0;
    const at = () => toks[p]?.at ?? src.length;
    const eat = (k: Tok["k"]) => (toks[p]?.k === k ? toks[p++]! : null);
    const need = (k: Tok["k"], what: string) => { const t = eat(k); if (!t) throw new Bad("expected " + what, at()); return t; };
    const or = (d: number): WhenNode => {
      if (d > WHEN_MAX_DEPTH) throw new Bad("the condition nests deeper than " + WHEN_MAX_DEPTH, at());
      const a = [and(d)]; while (eat("||")) a.push(and(d));
      return a.length === 1 ? a[0]! : { t: "or", a };
    };
    const and = (d: number): WhenNode => { const a = [unary(d)]; while (eat("&&")) a.push(unary(d)); return a.length === 1 ? a[0]! : { t: "and", a }; };
    const unary = (d: number): WhenNode => {
      if (eat("!")) { if (d + 1 > WHEN_MAX_DEPTH) throw new Bad("the condition nests deeper than " + WHEN_MAX_DEPTH, at()); return { t: "not", a: unary(d + 1) }; }
      const l = atom(d);
      if (eat("==")) return { t: "eq", l, r: atom(d) };
      if (eat("!=")) return { t: "ne", l, r: atom(d) };
      if (eat("in")) return { t: "in", l, r: atom(d) };
      return l;
    };
    const atom = (d: number): WhenNode => {
      const t = toks[p];
      if (!t) throw new Bad("expected a value", src.length);
      if (eat("(")) { const n = or(d + 1); need(")", '")"'); return n; }
      if (eat("str")) return { t: "str", v: t.v! };
      if (eat("key")) return { t: "key", k: t.v as WhenKey };
      if (eat("true")) return { t: "bool", v: true };
      if (eat("false")) return { t: "bool", v: false };
      if (eat("[")) {
        const v: string[] = [];
        if (!eat("]")) {
          do { const s = need("str", "a text"); if (v.length >= WHEN_MAX_LIST) throw new Bad("a list holds at most " + WHEN_MAX_LIST + " texts", s.at); v.push(s.v!); } while (eat(","));
          need("]", '"]"');
        }
        return { t: "list", v };
      }
      throw new Bad("expected a value", t.at);
    };
    const ast = or(0);
    if (p < toks.length) throw new Bad("unexpected " + (toks[p]!.v ?? toks[p]!.k), at());
    return { ok: true, ast };
  } catch (e) {
    if (e instanceof Bad) return { ok: false, error: e.message, at: e.message.startsWith("the condition is longer") ? e.at : Array.from(src.slice(0, e.at)).length }; // R169-05: code points, as the Go twin reports
    throw e;
  }
}

type Val = string | string[] | boolean | undefined;
const truthy = (v: Val) => (typeof v === "boolean" ? v : Array.isArray(v) ? v.length > 0 : !!v);
const same = (a: Val, b: Val) => (typeof a === "string" && typeof b === "string") || (typeof a === "boolean" && typeof b === "boolean") ? a === b : false;
function val(n: WhenNode, c: WhenContext): Val {
  switch (n.t) {
    case "or": return n.a.some((x) => truthy(val(x, c)));
    case "and": return n.a.every((x) => truthy(val(x, c)));
    case "not": return !truthy(val(n.a, c));
    case "eq": return same(val(n.l, c), val(n.r, c));
    case "ne": return !same(val(n.l, c), val(n.r, c));
    case "in": { const l = val(n.l, c), r = val(n.r, c); return typeof l === "string" && Array.isArray(r) && r.includes(l); }
    case "key": return Object.prototype.hasOwnProperty.call(c, n.k) ? (c as Record<string, Val>)[n.k] : undefined;
    case "str": return n.v;
    case "bool": return n.v;
    case "list": return n.v;
  }
}
/** Whether the condition holds for this context. A key that is not set is false, never an error. */
export const evalWhen = (ast: WhenNode, ctx: WhenContext): boolean => truthy(val(ast, ctx));
/** Parse and evaluate; a condition that does not parse never holds. */
export const when = (src: string, ctx: WhenContext): boolean => { const r = parseWhen(src); return r.ok && evalWhen(r.ast, ctx); };
