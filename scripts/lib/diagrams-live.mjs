// Make the generated Archify viewers start in Live motion instead of Still. Archify 3.5 starts Still unless the
// reader saved `live`; we want the opposite: Live unless the reader paused it (stored as `still`). Idempotent,
// and it throws when the viewer code no longer matches, so an Archify upgrade cannot silently lose the default.
const EDITS = [
  ["readerPaused=readStored()!=='live';", "readerPaused=readStored()==='still';"],
  ["if(readerPaused)localStorage.removeItem(STORAGE_KEY);\nelse localStorage.setItem(STORAGE_KEY,'live');", "if(readerPaused)localStorage.setItem(STORAGE_KEY,'still');\nelse localStorage.removeItem(STORAGE_KEY);"],
];

export const isLive = (html) => EDITS.every(([, to]) => html.includes(to));

/** Returns the patched html (same string when already live). */
export function makeLive(html, name = "diagram") {
  if (isLive(html)) return html;
  let out = html;
  for (const [from, to] of EDITS) {
    if (out.split(from).length !== 2) throw new Error(`${name}: expected exactly one occurrence of the viewer motion default (Archify changed? update scripts/lib/diagrams-live.mjs): ${from.slice(0, 50)}`);
    out = out.replace(from, () => to);
  }
  return out;
}
