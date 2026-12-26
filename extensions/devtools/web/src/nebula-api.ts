// Typed view of the public browser API this extension uses (window.nebula, docs/AUTOMATION.md and docs/DEVTOOLS.md). Nothing else of the shell is touched.
import type { Req } from "./logic";

export interface CommandInfo { id: string; description: string; input: Record<string, unknown>; scope: string | null; destructive: boolean; source: string; available: boolean; reason?: string; allowed: boolean }
export interface HistoryItem { id: string; source: "ui" | "automation"; ok: boolean; error?: string; at: number }
export interface ExtTiming { id: string; version: string; importMs: number; activateMs: number; at: number; error?: string }
export interface Nebula {
  version: string;
  automation: { enabled: boolean };
  commands: { list(): CommandInfo[]; listAll(): CommandInfo[]; history(): HistoryItem[]; run(id: string, input?: unknown, o?: { confirm?: boolean }): Promise<unknown> };
  page: { describe(): Record<string, any> };
  theme: { name: string; list(): { id: string; label: string }[]; set(n: string): Promise<string> };
  diagnostics: { enabled: boolean; requests(): Req[]; extensions(): ExtTiming[]; clear(): void };
}
export const nebula = (): Nebula | undefined => (window as unknown as { nebula?: Nebula }).nebula;
/** The diagnostics are present, switched on (config ui.devtools.enabled) and the user is an administrator. */
export const devtoolsOn = (): boolean => nebula()?.diagnostics?.enabled === true;
