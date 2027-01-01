// R185-03: the automation id of an extension's command or agent action. `ext.<extension>.<command>` joins two ids with a dot, so extension `a.b` + command `c.d`
// and extension `a.b.c` + command `d` compute the same id and the later one silently replaced the first in the palette, the agent and automations. An id that
// two different commands compute is given to neither of them: both use "/" between the two parts (in neither id's charset, like the commands of a framed page),
// so both are listed and each runs its own, whatever the order. A command nobody else collides with keeps its id (saved automations refer to it).
// ASCII lower case only, as the server's Slug does (U+0130 is not a letter here, R187-04); shared table: core/server/manifest/testdata/surface-canon.json
export const slug = (s: string) => s.replace(/[A-Z]/g, (c) => String.fromCharCode(c.charCodeAt(0) + 32)).replace(/[^a-z0-9_.-]+/g, "-").replace(/^-+|-+$/g, "");
const dotted = (ext: string, cmd: string) => `ext.${slug(ext)}.${slug(cmd)}`;

/** The ids that more than one (extension, command) pair computes. */
export function autoClashes(pairs: Iterable<readonly [string, string]>): Set<string> {
  const owner = new Map<string, string>(), clash = new Set<string>();
  for (const [ext, cmd] of pairs) {
    const id = dotted(ext, cmd), who = ext + "\0" + cmd, prev = owner.get(id);
    if (prev === undefined) owner.set(id, who); else if (prev !== who) clash.add(id);
  }
  return clash;
}

export const autoId = (ext: string, cmd: string, clash: ReadonlySet<string>): string => (clash.has(dotted(ext, cmd)) ? `ext.${slug(ext)}/${slug(cmd)}` : dotted(ext, cmd));
