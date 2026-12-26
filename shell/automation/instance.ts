// The one command registry of the page. app.ts creates it with the real policy; code that runs without a shell (unit tests of the
// screens) gets a registry with automation off, which still serves clicks.
import { createCommands, type Commands, type Policy } from "./commands";

let inst: Commands | undefined;
export const initCommands = (p: Policy): Commands => (inst = createCommands(p));
export const getCommands = (): Commands => inst ?? (inst = createCommands({ automation: () => false, scopes: ["admin"] /* no shell: unit tests of the screens; the server still decides */ }));
