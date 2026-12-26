// Shell level commands: navigation, panels, theme. Each one is also what the matching button or link does.
import type { Commands } from "./commands";
import { isSafePath } from "./paths";
import type { ThemeManager } from "../theme/manager";

export interface ShellDeps {
  commands: Commands;
  navigate(path: string): void;
  theme: ThemeManager;
  setMode(m: "system" | "light" | "dark"): void;
  setDrawer(open: boolean | undefined): void;
  /** Open or close the agent panel (and palette); undefined until the lazy agent chunk has reported in. */
  agent(): { open: boolean } | undefined;
  toggleAgent(): void;
  openPalette(): void;
  routes(): string[];
}

const obj = (properties: Record<string, unknown> = {}, required: string[] = []) => ({ type: "object", additionalProperties: false, properties, ...(required.length ? { required } : {}) });

export function registerShellCommands(d: ShellDeps) {
  const r = d.commands.register;
  const agentReady = () => (d.agent() ? true : "the agent panel is not available (no agent configured, or still loading)");
  r({ id: "nav.go", description: "Go to a page inside Nebula by its path, for example /me/extensions or /admin/extensions. The page context lists the navigation entries.",
    input: obj({ path: { type: "string", maxLength: 512 } }, ["path"]),
    run(i) { const p = i.path as string; if (!isSafePath(p)) throw new Error("path must be an absolute path inside the app"); d.navigate(p); return { path: p }; } });
  r({ id: "nav.drawer", description: "Open or close the navigation drawer (narrow screens). Without open it toggles.", input: obj({ open: { type: "boolean" } }),
    run(i) { d.setDrawer(i.open as boolean | undefined); return null; } });
  r({ id: "agent.open", description: "Open the agent panel.", input: obj(), available: agentReady, run() { if (!d.agent()!.open) d.toggleAgent(); return null; } });
  r({ id: "agent.close", description: "Close the agent panel.", input: obj(), available: agentReady, run() { if (d.agent()!.open) d.toggleAgent(); return null; } });
  r({ id: "palette.open", description: "Open the command palette.", input: obj(), available: agentReady, run() { d.openPalette(); return null; } });
  r({ id: "theme.set", description: "Switch the look and feel to another theme. Behaviour is unchanged.",
    input: obj({ name: { type: "string", enum: d.theme.list().map((t) => t.id) } }, ["name"]), run: async (i) => ({ theme: await d.theme.set(i.name as string) }) });
  r({ id: "theme.mode", description: "Choose light, dark or follow the system colour scheme.", input: obj({ mode: { type: "string", enum: ["system", "light", "dark"] } }, ["mode"]),
    run(i) { d.setMode(i.mode as "system" | "light" | "dark"); return null; } });
}
