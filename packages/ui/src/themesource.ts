// Where a kit instance gets its theme sheet (R32-01). Separate from styles.ts so the shell can bind it at boot without pulling the kit's CSS into its first chunk.
type ThemeSource = (Ctor: typeof CSSStyleSheet) => CSSStyleSheet | undefined;
let bound: ThemeSource | undefined;
/** One-shot: the first caller (the shell, before it imports any extension) wins. Not exported from the package entry. */
export function bindThemeSource(src: ThemeSource): boolean { if (bound) return false; bound = src; return true; }
const HOOK = Symbol.for("nebula.ui.themeClone");
export const themeSheet = (Ctor: typeof CSSStyleSheet): CSSStyleSheet | undefined => {
  try { const t = (bound ?? (globalThis as unknown as Record<symbol, ThemeSource | undefined>)[HOOK])?.(Ctor); return t instanceof Ctor ? t : undefined; } catch { return undefined; }
};
