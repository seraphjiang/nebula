// Slash commands typed in the agent input: "/name args". Core commands are fixed (/new, /max, /help); extensions add theirs through
// ctx.agent.registerSlashCommand. A core name always wins, a clashing extension name is reachable as /<extensionId>.<name>.
import type { HostRegistry } from "../../packages/sdk/src/host";

export interface SlashHost {
  registry: Pick<HostRegistry, "slash">;
  reset(): void;
  toggleMaximize(): void;
  /** `origin` is the extension whose command asked: the shell marks the message so the transcript shows it was not typed by the person. */
  ask(prompt: string, origin: string): void;
  notify(m: string): void;
}
export const CORE_SLASH = [
  { name: "new", description: "Start a new conversation" },
  { name: "max", description: "Maximize or restore the agent sidebar" },
  { name: "help", description: "List the slash commands" },
];

export const listSlash = (r: Pick<HostRegistry, "slash">) => [
  ...CORE_SLASH.map((c) => ({ ...c, source: "core" })),
  ...[...r.slash.values()].map((c) => ({ name: c.name, description: c.description, source: c.extensionId })),
];

/** Returns true when the text was a slash command (handled or refused), false when it is an ordinary message (including an unknown /word). */
export async function runSlash(h: SlashHost, text: string): Promise<boolean> {
  const m = /^\/([A-Za-z0-9_.-]{1,129})(?:\s+([\s\S]*))?$/.exec(text.trim());
  if (!m) return false;
  const [, name, rest] = m; const args = (rest ?? "").slice(0, 4000);
  if (name === "new") { h.reset(); return true; }
  if (name === "max") { h.toggleMaximize(); return true; }
  if (name === "help") { h.notify(listSlash(h.registry).map((c) => `/${c.name} - ${c.description}`).join("\n")); return true; }
  const all = [...h.registry.slash.values()];
  const hit = all.find((c) => c.key === name) ?? (all.filter((c) => c.name === name).length === 1 ? all.find((c) => c.name === name) : undefined);
  // Not a command we know: it is an ordinary message that happens to start with a slash (the scripted test model and some prompts do), so it goes to the model.
  if (!hit) { if (all.filter((c) => c.name === name).length > 1) { h.notify(`/${name} is ambiguous: use /<extension>.${name}`); return true; } return false; }
  // R107-02: the `ask` of a command is valid only while its run is pending and once: kept and called later, or in a loop, it sends nothing.
  let live = true, used = false;
  const ask = (p: string) => {
    if (!live) { console.warn(`[nebula] /${name}: ask() was called after the command finished; ignored`); return; }
    if (used) { console.warn(`[nebula] /${name}: ask() was called again; a command may ask once, ignored`); return; }
    used = true; h.ask(String(p).slice(0, 4000), hit.extensionId);
  };
  try { const out = await hit.run(args, { ask }); live = false; if (typeof out === "string" && out) h.notify(out.slice(0, 2000)); }
  catch (e) { live = false; h.notify(`/${name} failed: ${(e as Error).message ?? e}`); }
  return true;
}
