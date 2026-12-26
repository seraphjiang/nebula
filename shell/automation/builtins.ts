// Shell level commands: navigation, panels, theme. Each one is also what the matching button or link does.
import type { Commands } from "./commands";
import { isSafePath } from "./paths";
import type { ThemeManager } from "../theme/manager";
import type { Layout, NavMode } from "../layout";
import { NAV_LIMITS } from "../layout";

export interface ShellDeps {
  layout: Layout;
  commands: Commands;
  navigate(path: string): void | Promise<void>;
  theme: ThemeManager;
  setMode(m: "system" | "light" | "dark"): void | Promise<void>;
  getDensity(): "default" | "compact" | "comfortable";
  setDensity(d: "default" | "compact" | "comfortable"): void;
  setDrawer(open: boolean | undefined): void;
  /** Open or close the agent panel (and palette); undefined until the lazy agent chunk has reported in. */
  agent(): { open: boolean; maximized?: boolean; width?: number } | undefined;
  /** Resize, maximize or restore the agent sidebar (the agent chunk owns the panel and answers on core.agent.state). */
  agentLayout(p: { width?: number; maximized?: boolean; reset?: boolean }): void;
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
    async run(i) { const p = i.path as string; if (!isSafePath(p)) throw new Error("path must be an absolute path inside the app"); await d.navigate(p); return { path: p }; } });
  r({ id: "nav.drawer", description: "Open or close the navigation drawer (narrow screens). Without open it toggles.", input: obj({ open: { type: "boolean" } }),
    run(i) { d.setDrawer(i.open as boolean | undefined); return null; } });
  // ---- layout (docs/AUTOMATION.md): the same code the buttons, the separators and the shortcut use ----
  r({ id: "layout.nav.toggle", description: "Collapse the navigation to an icon rail, or expand it again (Ctrl/Cmd+B). A hidden navigation comes back expanded.", input: obj(), run() { d.layout.toggle(); return { nav: d.layout.mode() }; } });
  r({ id: "layout.nav.set", description: "Set the navigation to expanded, rail (icons only) or hidden.", input: obj({ mode: { type: "string", enum: ["expanded", "rail", "hidden"] } }, ["mode"]),
    run(i) { d.layout.setMode(i.mode as NavMode); return { nav: d.layout.mode() }; } });
  r({ id: "layout.pane.toggle", description: "Hide or show a pane of the main page: nav (left) or agent (right sidebar).", input: obj({ pane: { type: "string", enum: ["nav", "agent"] } }, ["pane"]),
    available: () => true,
    run(i) {
      if (i.pane === "nav") { d.layout.setMode(d.layout.mode() === "hidden" ? "expanded" : "hidden"); return { pane: "nav", visible: d.layout.mode() !== "hidden" }; }
      if (!d.agent()) throw new Error("the agent panel is not available (no agent configured, or still loading)");
      d.toggleAgent(); return { pane: "agent" };
    } });
  r({ id: "layout.pane.resize", description: `Set the width in pixels of a pane (nav ${NAV_LIMITS.min} to ${NAV_LIMITS.max}; agent 320 to 70% of the window). The value is clamped.`,
    input: obj({ pane: { type: "string", enum: ["nav", "agent"] }, size: { type: "integer", minimum: 0, maximum: 4000 } }, ["pane", "size"]),
    run(i) {
      if (i.pane === "nav") return { pane: "nav", size: d.layout.setWidth(i.size as number) };
      if (!d.agent()) throw new Error("the agent panel is not available (no agent configured, or still loading)");
      d.agentLayout({ width: i.size as number }); return { pane: "agent" };
    } });
  r({ id: "layout.pane.reset", description: "Restore a pane to its default size and visibility.", input: obj({ pane: { type: "string", enum: ["nav", "agent"] } }, ["pane"]),
    run(i) { if (i.pane === "nav") d.layout.reset(); else { if (!d.agent()) throw new Error("the agent panel is not available"); d.agentLayout({ reset: true }); } return null; } });
  // agent.open and agent.close are the first names of these commands; they stay as aliases
  for (const id of ["agent.panel.open", "agent.open"]) r({ id, description: "Open the agent sidebar (the right-hand pane).", input: obj(), available: agentReady, run() { if (!d.agent()!.open) d.toggleAgent(); return null; } });
  for (const id of ["agent.panel.close", "agent.close"]) r({ id, description: "Close the agent sidebar.", input: obj(), available: agentReady, run() { if (d.agent()!.open) d.toggleAgent(); return null; } });
  r({ id: "agent.panel.maximize", description: "Maximize the agent sidebar to fill the page next to the navigation (opens it first if needed).", input: obj(), available: agentReady, run() { d.agentLayout({ maximized: true }); return null; } });
  r({ id: "agent.panel.restore", description: "Restore the agent sidebar from maximized to its docked size.", input: obj(), available: agentReady, run() { d.agentLayout({ maximized: false }); return null; } });
  r({ id: "palette.open", description: "Open the command palette.", input: obj(), available: agentReady, run() { d.openPalette(); return null; } });
  r({ id: "theme.set", description: "Switch the look and feel to another theme. Behaviour is unchanged.",
    input: obj({ name: { type: "string", enum: d.theme.list().map((t) => t.id) } }, ["name"]), run: async (i) => ({ theme: await d.theme.set(i.name as string) }) });
  r({ id: "density.set", description: "Choose the interface density: default, compact (more rows per screen, for data views) or comfortable (more air).", input: obj({ density: { type: "string", enum: ["default", "compact", "comfortable"] } }, ["density"]),
    run(i) { d.setDensity(i.density as "default" | "compact" | "comfortable"); return { density: d.getDensity() }; } });
  r({ id: "theme.mode", description: "Choose light, dark or follow the system colour scheme.", input: obj({ mode: { type: "string", enum: ["system", "light", "dark"] } }, ["mode"]),
    async run(i) { await d.setMode(i.mode as "system" | "light" | "dark"); return null; } });
}
