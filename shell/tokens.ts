// R36-03 / R32-02: design tokens for shell-owned roots (confirm, dialogs, notices, consent). Custom properties inherit from <html>, so a
// page script that does document.documentElement.style.setProperty("--nb-card", ...) would restyle anything below it. The shell reads the
// values once at boot (before the first extension runs) and again after its own theme or density change, and writes them as inline
// custom properties on the root element of every shell-owned dialog, so the document-level values are never consulted there.
// Limit (docs/ISOLATION.md): a change made by a script before the shell's first read of a later theme or density is read with it.
const NAMES = "accent accent-fg bg border border-strong card control-h control-h-lg control-h-sm danger danger-bg danger-border danger-fg danger-solid dur-1 dur-2 dur-3 ease ease-in ease-spring fg font font-size gap hover info info-bg info-border input leading leading-tight link mono muted muted-fg nav-cur overlay primary primary-fg primary-hover radius radius-full radius-lg radius-sm radius-xl rail-w ring row-pad shadow shadow-1 shadow-2 sidebar sidebar-w space-1 space-10 space-2 space-3 space-4 space-5 space-6 space-8 splitter-w success success-bg success-border text-2xs text-lg text-md text-sm text-xl text-xs topbar-h warning warning-bg warning-border".split(" ");
import { native } from "./native";
let snap: Record<string, string> = {};
export const snapshotTokens = (): void => {
  const de = native.documentElement(), o: Record<string, string> = {};
  for (const n of NAMES) { const v = native.style(de, "--nb-" + n).trim(); if (v) o["--nb-" + n] = v; }
  o["color-scheme"] = native.style(de, "color-scheme").trim() || "light";
  snap = o;
};
/** Pin the boot-time token values (and the colour scheme) on an element of a shell-owned root. */
export const pinTokens = (el: HTMLElement): void => {
  for (const k in snap) el.style.setProperty(k, snap[k]!);
};
