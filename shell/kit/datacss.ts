// The data components' stylesheet for the shell's private kit (p153a, shell-gzip-diet). The 16 KB text (3.5 KB gzip) is already in the shared kit file
// kit-ui-data, so the lazy screens that use the data components read it from there instead of carrying a second copy. Only a string is taken over:
// no code or component of the shared instance is used, so the sealed private kit (shell/kit/private.ts) is not affected. The specifier is not a literal,
// so the bundler leaves it for the import map. A module that cannot be loaded leaves the data components unstyled rather than failing the screen.
// The shell build swaps this module in for packages/ui/src/data/data.css (scripts/build.mjs, shellKitCss); the kit files for extensions keep the text.
const spec = "@nebula/ui/data";
let text = "";
try {
  const m = (await import(/* @vite-ignore */ spec)) as { dataCssText?: unknown };
  if (typeof m.dataCssText === "string") text = m.dataCssText;
} catch { /* unstyled, see above */ }
export default text;
