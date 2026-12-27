// Theme layer: a theme is a CSS file under /_shell/themes/<name>.css (tokens plus an optional skin, in the nb-theme cascade layer).
// This file only fetches and applies it; no look and feel lives in code. Swapping is one replaceSync() on a shared constructable
// sheet, so the page chrome, the built-in views and every kit instance that adopted it change together, with no reload.
export interface ThemeInfo { id: string; label: string }
export interface ThemeManager {
  /** Resolves when the first theme is applied. */
  ready: Promise<void>;
  readonly name: string;
  list(): ThemeInfo[];
  set(name: string): Promise<string>;
  /** A fresh constructable sheet that follows theme changes, for ONE shell-owned root (sign-in, confirm, views). Never published on a global (R32-01). */
  sheetForShellRoot(Ctor?: typeof CSSStyleSheet): CSSStyleSheet;
}
export interface ThemeDeps {
  base: string;
  /** Theme configured for this tenant (boot payload ui.theme). */
  configured?: string;
  /** Tenant id: the remembered choice is stored per tenant, so a choice made in one workspace never leaks into another. */
  tenant?: string;
  fetchText?(url: string): Promise<string>;
  storage?: Pick<Storage, "getItem" | "setItem" | "removeItem">;
  doc?: Document;
}
export const DEFAULT_THEME = "nebula";
const KEY_PREFIX = "nebula.skin";
// Extension roots reach the theme through this function (kit instances an extension owns cannot see the shell's module state). It hands out a fresh
// clone per call and never exposes a shared sheet, so what an extension can reach is only a copy that it adopts into its own root (R32-01).
const EXT_HOOK = Symbol.for("nebula.ui.themeClone");
let activeExt: ((Ctor?: typeof CSSStyleSheet) => CSSStyleSheet) | undefined;
/** Sheets that follow the theme: each clone is held weakly, so a root that goes away takes its sheet with it. */
function follower(Default: typeof CSSStyleSheet, text: () => string) {
  const live = new Set<WeakRef<CSSStyleSheet>>();
  return {
    make(Ctor: typeof CSSStyleSheet = Default) { const s = new Ctor(); s.replaceSync(text()); live.add(new WeakRef(s)); return s; },
    update() { for (const r of live) { const s = r.deref(); if (s) s.replaceSync(text()); else live.delete(r); } },
  };
}
const LAYERS = "@layer nb-base, nb-theme;";

// Precedence: the user's own choice (window.nebula.theme.set, stored per tenant) beats the tenant's ui.theme, which beats "nebula".
// A tenant admin who changes ui.theme therefore does not restyle users who picked a theme themselves; clearing that choice is
// theme.set with the default or clearing the site data.
export function createThemeManager(d: ThemeDeps): ThemeManager {
  const KEY = d.tenant ? `${KEY_PREFIX}.${d.tenant}` : KEY_PREFIX;
  const doc = d.doc ?? document;
  const get = d.fetchText ?? (async (u: string) => { const r = await fetch(u, { credentials: "same-origin" }); if (!r.ok) throw new Error("HTTP " + r.status); return r.text(); });
  const store = d.storage ?? (() => { try { return localStorage; } catch { return undefined; } })();
  let themes: ThemeInfo[] = [{ id: DEFAULT_THEME, label: "Nebula" }];
  let current = DEFAULT_THEME;
  const Sheet = (doc.defaultView as (Window & typeof globalThis) | null)?.CSSStyleSheet ?? CSSStyleSheet;
  const sheet = new Sheet();
  sheet.replaceSync(LAYERS);
  let css = LAYERS;
  const shellRoots = follower(Sheet, () => css), extRoots = follower(Sheet, () => css);
  activeExt = (C) => extRoots.make(C);
  try { Object.defineProperty(globalThis, EXT_HOOK, { value: (C?: typeof CSSStyleSheet) => activeExt?.(C), writable: false, configurable: false, enumerable: false }); } catch { /* already installed by an earlier manager (tests) */ }
  doc.adoptedStyleSheets = [...doc.adoptedStyleSheets, sheet];
  const valid = (n: string | null | undefined): n is string => !!n && themes.some((t) => t.id === n);

  async function apply(name: string): Promise<string> {
    if (!valid(name)) throw new Error("unknown theme " + JSON.stringify(String(name).slice(0, 40)) + "; available: " + themes.map((t) => t.id).join(", "));
    const text = name === DEFAULT_THEME ? "" : await get(`${d.base}/_shell/themes/${encodeURIComponent(name)}.css`);
    css = LAYERS + "\n" + text;
    sheet.replaceSync(css); shellRoots.update(); extRoots.update();
    current = name;
    doc.documentElement.dataset.nebulaTheme = name;
    return name;
  }
  const ready = (async () => {
    try { const j = JSON.parse(await get(`${d.base}/_shell/themes/index.json`)) as { themes?: ThemeInfo[] }; if (Array.isArray(j.themes) && j.themes.length) themes = j.themes; } catch { /* only the built-in theme */ }
    let want: string | null | undefined; try { want = store?.getItem(KEY); } catch { /* storage blocked */ }
    if (!valid(want)) want = valid(d.configured) ? d.configured : DEFAULT_THEME;
    try { await apply(want); } catch { await apply(DEFAULT_THEME); } // a theme that cannot be loaded never breaks the shell
  })();
  return {
    ready,
    get name() { return current; },
    sheetForShellRoot: (C) => shellRoots.make(C),
    list: () => themes.map((t) => ({ ...t })),
    async set(name) {
      await ready;
      const n = await apply(name);
      try { store?.setItem(KEY, n); } catch { /* storage blocked */ }
      return n;
    },
  };
}
