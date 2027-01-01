// R190-01: buttons that approve or run something act only on a real person's click. A script's `el.click()` or
// `dispatchEvent(new MouseEvent("click"))` has `isTrusted === false` and does nothing.
export const trusted = <E extends Event>(f: (e: E) => void) => (e: E) => { if (e.isTrusted === true) f(e); };
