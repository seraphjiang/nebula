// Which extensions run on their own bundled copy of preact and the kit because the shared kit was out of their engines.ui range (R31-02).
// Written by the shell when it loads an extension, read by the admin extensions screen to show a badge.
const own = new Set<string>();
export const markOwnKit = (id: string) => { own.add(id); };
export const hasOwnKit = (id: string) => own.has(id);
