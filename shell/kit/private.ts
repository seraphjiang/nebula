// The shell's PRIVATE Preact (R31-01). Extensions share one Preact instance served from /_shell/kit-*.js through the import map; the shell and
// everything it renders itself (sign-in, token reveal, confirm and approval dialogs, settings, admin) run on a separate copy bundled into the shell
// chunks, so an extension never sees the shell's vnodes or events. Extensions can still import a shell chunk by URL, so this module seals that copy:
// it imports preact and its hooks first (they install their hooks on `options` while they initialise) and then freezes everything an importer could
// use to observe or rewrite rendering. The shell awaits this module before it imports any extension (shell/app.ts) and every entry that renders imports it first.
import * as P from "preact";
import * as H from "preact/hooks";
import * as J from "preact/jsx-runtime";
import { sealPreact } from "./seal";

sealPreact(P);

// Referenced so the bundler keeps the hooks and the runtime (and their initialisation) ahead of the freeze.
export const sealed = [P.options, H.useState, J.jsx] as const;
