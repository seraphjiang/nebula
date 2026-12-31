// The kit's stylesheet for the shell's private kit (X48.1). The page already loaded it: shell.css is the kit's styles.css followed by the shell-only rules
// (build.mjs puts an empty `.nb-shell-rules` rule between them). Embedding a second copy of the 59 KB text in the first paint cost 12 KB gzip on the wire,
// so the shadow roots of the shell's own views copy the kit part from the sheet the page holds. @font-face rules are left out (fonts are loaded by the
// page; a copy in a shadow root does nothing) and so is everything after the marker (the shell's own chrome rules must not reach into the views).
// The shell build swaps this module in for packages/ui/src/styles.css (scripts/build.mjs, shellKitCss); the kit files for extensions keep the text.
function fromPage(): string {
  try {
    for (const s of Array.from(document.styleSheets)) {
      if (!/\/_shell\/shell\.css(\?|#|$)/.test(s.href ?? "")) continue;
      const out: string[] = [];
      for (const r of Array.from(s.cssRules)) {
        if (r.cssText.startsWith(".nb-shell-rules")) break;
        if (r.type !== CSSRule.FONT_FACE_RULE) out.push(r.cssText);
      }
      return out.join("\n");
    }
  } catch { /* a sheet that cannot be read: the views stay unstyled rather than the shell failing */ }
  return "";
}
export default fromPage();
