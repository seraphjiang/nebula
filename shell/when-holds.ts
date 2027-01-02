// G6.2: does a `when` condition hold? A lazy chunk of the shell: it is loaded only when an installed manifest declares a `when` (nav, topbar or commands).
// Fail closed: a value that is not text, does not parse, or throws while it runs does not hold, so the entry stays hidden. It only hides; the server still checks every call.
// By relative path, never "@nebula/sdk" (R202-02): the import map serves extensions' sdk.js under that name, and the shell must not run on a module an extension can patch.
import { evalWhen, parseWhen, type WhenContext } from "../packages/sdk/src/when";

export function holds(src: unknown, ctx: WhenContext): boolean {
  try {
    if (typeof src !== "string") return false;
    const r = parseWhen(src);
    return r.ok && evalWhen(r.ast, ctx);
  } catch { return false; }
}
