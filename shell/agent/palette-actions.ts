// Running an extension action chosen in the palette (R27-02). An action that is not declared `safe` is the destructive kind, the same
// flag that makes the shell command registry ask first; the palette asks through the shell-owned confirm dialog too, and fails
// closed when there is no way to ask.
import type { ActionSpec } from "./actions";

export interface PaletteConfirm { (req: { id: string; description: string; input: Record<string, unknown> }): Promise<boolean> }

export async function runPaletteAction(a: Pick<ActionSpec, "id" | "title" | "description" | "safe" | "run">, confirm: PaletteConfirm | undefined, signal: AbortSignal): Promise<{ ran: boolean; result?: unknown }> {
  if (a.safe !== true) {
    if (!confirm || !(await confirm({ id: a.id, description: a.description || a.title, input: {} }))) return { ran: false };
  }
  return { ran: true, result: await a.run({}, signal) };
}
