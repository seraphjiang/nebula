// Small semver range matcher. Twin of core/server/semver (Go); tests/unit/semver-parity.test.mjs runs the same
// case table (tests/unit/fixtures/semver-cases.json) against both. Zero dependencies.

export interface SemVer { major: number; minor: number; patch: number; pre: string[] }

const isNum = (s: string): boolean => /^[0-9]+$/.test(s);
function num(p: string): number {
  if (!isNum(p) || (p.length > 1 && p[0] === "0")) throw new Error(`${JSON.stringify(p)} is not a number without leading zeros`);
  return Number(p);
}

export function parseVersion(input: string): SemVer {
  let s = input.trim().replace(/^v/, "");
  const plus = s.indexOf("+");
  if (plus >= 0) s = s.slice(0, plus);
  const dash = s.indexOf("-");
  const core = dash >= 0 ? s.slice(0, dash) : s;
  const parts = core.split(".");
  if (parts.length !== 3) throw new Error(`semver: ${JSON.stringify(s)} is not MAJOR.MINOR.PATCH`);
  const [major, minor, patch] = parts.map(num) as [number, number, number];
  let pre: string[] = [];
  if (dash >= 0) {
    pre = s.slice(dash + 1).split(".");
    for (const id of pre) {
      if (!id || !/^[0-9A-Za-z-]+$/.test(id)) throw new Error(`semver: ${JSON.stringify(s)} has a bad pre-release identifier`);
      if (isNum(id) && id.length > 1 && id[0] === "0") throw new Error(`semver: ${JSON.stringify(s)} has a leading zero in a pre-release`);
    }
  }
  return { major, minor, patch, pre };
}

export function compareVersions(a: SemVer, b: SemVer): number {
  for (const [x, y] of [[a.major, b.major], [a.minor, b.minor], [a.patch, b.patch]] as const) if (x !== y) return x < y ? -1 : 1;
  if (!a.pre.length && !b.pre.length) return 0;
  if (!a.pre.length) return 1;
  if (!b.pre.length) return -1;
  for (let i = 0; i < Math.min(a.pre.length, b.pre.length); i++) {
    const x = a.pre[i]!, y = b.pre[i]!;
    if (x === y) continue;
    const xn = isNum(x), yn = isNum(y);
    if (xn && yn) return Number(x) < Number(y) ? -1 : 1;
    if (xn) return -1;
    if (yn) return 1;
    return x < y ? -1 : 1;
  }
  return a.pre.length === b.pre.length ? 0 : a.pre.length < b.pre.length ? -1 : 1;
}

export function compareStrings(a: string, b: string): number {
  let va: SemVer | undefined, vb: SemVer | undefined;
  try { va = parseVersion(a); } catch { /* unparsable sorts first */ }
  try { vb = parseVersion(b); } catch { /* unparsable sorts first */ }
  if (!va && !vb) return a < b ? -1 : a > b ? 1 : 0;
  if (!va) return -1;
  if (!vb) return 1;
  return compareVersions(va, vb);
}

type Op = "=" | "<" | "<=" | ">" | ">=";
interface Cmp { op: Op; v: SemVer }
interface Partial { maj: number; min: number; pat: number; pre: string[] }
const V = (major: number, minor: number, patch: number): SemVer => ({ major, minor, patch, pre: [] });

function partial(input: string): Partial {
  let s = input.trim().replace(/^v/, "");
  const plus = s.indexOf("+");
  if (plus >= 0) s = s.slice(0, plus);
  const dash = s.indexOf("-");
  const core = dash >= 0 ? s.slice(0, dash) : s;
  const hasPre = dash >= 0;
  const p: Partial = { maj: -1, min: -1, pat: -1, pre: [] };
  if (core === "" || core === "*" || core === "x" || core === "X") {
    if (hasPre) throw new Error(`${s}: a pre-release needs a full version`);
    return p;
  }
  const parts = core.split(".");
  if (parts.length > 3) throw new Error(`${s} has too many parts`);
  const keys = ["maj", "min", "pat"] as const;
  let wild = false;
  parts.forEach((part, i) => {
    if (part === "*" || part === "x" || part === "X") { wild = true; return; }
    if (wild) throw new Error(`${s}: a number follows a wildcard`);
    p[keys[i]!] = num(part);
  });
  if (hasPre) {
    if (p.pat < 0) throw new Error(`${s}: a pre-release needs a full version`);
    p.pre = parseVersion(core + "-" + s.slice(dash + 1)).pre;
  }
  return p;
}

const full = (p: Partial): SemVer => ({ major: Math.max(p.maj, 0), minor: Math.max(p.min, 0), patch: Math.max(p.pat, 0), pre: p.pre });

function primitive(op: Op, p: Partial): Cmp[] {
  if (p.maj < 0) return op === "<" || op === ">" ? [{ op: "<", v: V(0, 0, 0) }] : [];
  if (p.min >= 0 && p.pat >= 0) return [{ op, v: full(p) }];
  const lo = V(p.maj, Math.max(p.min, 0), 0);
  const hi = p.min < 0 ? V(p.maj + 1, 0, 0) : V(p.maj, p.min + 1, 0);
  switch (op) {
    case "=": return [{ op: ">=", v: lo }, { op: "<", v: hi }];
    case ">": return [{ op: ">=", v: hi }];
    case ">=": return [{ op: ">=", v: lo }];
    case "<": return [{ op: "<", v: lo }];
    default: return [{ op: "<", v: hi }];
  }
}

function caret(p: Partial): Cmp[] {
  if (p.maj < 0) return [];
  const lo: Cmp = { op: ">=", v: full(p) };
  if (p.maj > 0 || p.min < 0) return [lo, { op: "<", v: V(p.maj + 1, 0, 0) }];
  if (p.min > 0 || p.pat < 0) return [lo, { op: "<", v: V(0, p.min + 1, 0) }];
  return [lo, { op: "<", v: V(0, 0, p.pat + 1) }];
}

function tilde(p: Partial): Cmp[] {
  if (p.maj < 0) return [];
  const lo: Cmp = { op: ">=", v: full(p) };
  return [lo, { op: "<", v: p.min < 0 ? V(p.maj + 1, 0, 0) : V(p.maj, p.min + 1, 0) }];
}

function term(t: string): Cmp[] {
  if (t.replace(/[\^~<>=]/g, "") === "") throw new Error(`operator ${JSON.stringify(t)} has no version`);
  if (t.startsWith("^")) return caret(partial(t.slice(1)));
  if (t.startsWith("~")) return tilde(partial(t.slice(1).replace(/^>/, "")));
  let op: Op = "=", rest = t;
  if (t.startsWith(">=")) { op = ">="; rest = t.slice(2); }
  else if (t.startsWith("<=")) { op = "<="; rest = t.slice(2); }
  else if (t.startsWith(">")) { op = ">"; rest = t.slice(1); }
  else if (t.startsWith("<")) { op = "<"; rest = t.slice(1); }
  else if (t.startsWith("=")) rest = t.slice(1);
  return primitive(op, partial(rest));
}

function parseSet(s: string): Cmp[] {
  if (s === "") return [];
  const toks = s.split(/\s+/);
  if (toks.length === 3 && toks[1] === "-") {
    const lo = partial(toks[0]!), hi = partial(toks[2]!);
    const out: Cmp[] = lo.maj < 0 ? [] : [{ op: ">=", v: full(lo) }];
    if (hi.maj < 0) return out;
    if (hi.min < 0) out.push({ op: "<", v: V(hi.maj + 1, 0, 0) });
    else if (hi.pat < 0) out.push({ op: "<", v: V(hi.maj, hi.min + 1, 0) });
    else out.push({ op: "<=", v: full(hi) });
    return out;
  }
  const norm: string[] = [];
  for (let i = 0; i < toks.length; i++) {
    let t = toks[i]!;
    if (["<", "<=", ">", ">=", "=", "^", "~"].includes(t) && i + 1 < toks.length) { t += toks[i + 1]; i++; }
    norm.push(t);
  }
  return norm.flatMap(term);
}

export class Range {
  private readonly sets: Cmp[][];
  constructor(readonly source: string) {
    this.sets = source.trim().split("||").map((a) => parseSet(a.trim()));
  }
  test(v: SemVer): boolean {
    return this.sets.some((set) => {
      for (const c of set) {
        const r = compareVersions(v, c.v);
        const ok = c.op === "=" ? r === 0 : c.op === "<" ? r < 0 : c.op === "<=" ? r <= 0 : c.op === ">" ? r > 0 : r >= 0;
        if (!ok) return false;
      }
      if (!v.pre.length) return true;
      return set.some((c) => c.v.pre.length > 0 && c.v.major === v.major && c.v.minor === v.minor && c.v.patch === v.patch);
    });
  }
}

/** Parses a range expression; throws on a malformed one. */
export function parseRange(s: string): Range { return new Range(s); }

/** True when `version` satisfies `range`. Throws on malformed input. */
export function satisfies(version: string, range: string): boolean { return parseRange(range).test(parseVersion(version)); }
