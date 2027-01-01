// R194-01: text an extension supplied (a title, label, group, hint) is shown as plain, clipped text or not at all. A value that is not a string (a hand-made Preact vnode
// with a ref callback, say) would otherwise render as a child of the dock's closed root and hand the extension an element inside it. The host refuses such a value at
// registration (packages/sdk/src/host.ts); this is the second line, at the points where the shell draws it.
export const plain = (x: unknown, max = 120): string => (typeof x === "string" ? x.slice(0, max) : "");
