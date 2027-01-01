// X25.p45-2: where focus goes back to when a shell dialog closes. A closed root hides its focused element from `document.activeElement` (it reads as the root's host),
// so a root that wants its focus restored registers a function for its host here. The map is module private: nothing can read a root's focus through it.
export const focusBack = new WeakMap<Element, () => void>();

let fallback: (() => void) | null = null;
/** X25.p45-2-reopen: where focus goes when nothing had it as a dialog opened (the palette input, which held it, was removed) and nothing has it when the dialog closes: the dock's message box while the dock is open. */
export const setFocusFallback = (fn: (() => void) | null): void => { fallback = fn; };

/** The element to give focus back to after a dialog: call it when the dialog opens, and the result when it closes. */
export function rememberFocus(): () => void {
  const a = document.activeElement;
  if (!a || a === document.body) return () => { if (!document.activeElement || document.activeElement === document.body) fallback?.(); };
  return () => { if (!a.isConnected) return; const back = focusBack.get(a); if (back) back(); else (a as HTMLElement).focus?.(); };
}
