// The security scan sentences of the Extensions screens (split from logic.ts so the initial app bundle, which shares logic.ts, does not carry them).
import type { SecurityScan } from "./types";
import type { Tone } from "./logic";

/** One plain sentence for the approval dialogs (X29.3). Null when there is no scan result (scanning off, or an older install). */
export function scanLine(sec: SecurityScan | undefined): { text: string; tone: Tone } | null {
  if (!sec || sec.status === "skipped") return null;
  const n = (k: string) => sec.counts?.[k] ?? 0;
  const high = n("high") + n("critical"), med = n("medium");
  if (sec.status === "fail") return { text: `Security scan found ${high} serious ${high === 1 ? "issue" : "issues"}. Do not approve unless you reviewed them.${SCAN_CAVEAT}`, tone: "danger" };
  if (sec.status === "warn") return { text: `Security scan: ${med} ${med === 1 ? "point" : "points"} to review (for example ${sec.findings?.[0]?.message ?? "see the details"}).${SCAN_CAVEAT}`, tone: "warning" };
  return { text: `Security scan: nothing found.${SCAN_CAVEAT}`, tone: "success" };
}

/**
 * The scan sentence an approval or install dialog always shows (X25.39, P4-08): the result when there is one (clean, points to review, serious issues), and a
 * plain statement when there is none, so a missing line never reads as a clean scan. `before-install` is the Store dialog: no result exists until the server scans the package.
 */
export function scanSentence(sec: SecurityScan | undefined, phase: "before-install" | "review", mode?: string): { text: string; tone: Tone } {
  // X25.49: the sentence follows the operator's scan mode, so the dialog never promises a stop that the mode does not make
  if (phase === "before-install" && mode === "off") return { text: "The security scan is off in this workspace: this extension is installed without a scan, so there is no result to read. Only install what you trust.", tone: "warning" };
  if (phase === "before-install" && mode === "warn") return { text: `Nebula scans this extension when you install it. In warn mode a serious finding is shown but does not stop the install: read the result under Installed before you approve.${SCAN_CAVEAT}`, tone: "warning" };
  if (phase === "before-install") return { text: `Nebula scans this extension when you install it. A serious finding stops the install; the result appears under Installed.${SCAN_CAVEAT}`, tone: "neutral" };
  const l = scanLine(sec);
  if (l) return l;
  return { text: sec?.status === "skipped" ? "The security scan was turned off when this version was added, so there is no scan result." : "No security scan result is stored for this version.", tone: "neutral" };
}

/** R44-04: a scan is a screen, not a boundary; "nothing found" must not read as "safe". */
const SCAN_CAVEAT = " A scan is a screen, not proof that the extension is safe.";

/** Persistent notice for admins when the operator turned the extension scan down (extensions.scan.mode). Null when it enforces. */
export function scanModeNotice(mode: string | undefined): string | null {
  if (mode === "warn") return "Scan mode is warn: serious findings are shown but no longer refuse an extension. The operator sets extensions.scan.mode.";
  if (mode === "off") return "Scan mode is off: extensions are installed and updated with no scan. The operator sets extensions.scan.mode.";
  return null;
}

