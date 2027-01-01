// X25.p38-5: an agent tool or action can carry its whole description as its title ("Delete a data source. Destructive: dashboards and saved queries that use it stop
// working..."). The palette lists it by a short title: the first sentence, cut at a word, never more than MAX characters.
export const SHORT_TITLE_MAX = 48;

export function shortTitle(text: string, max = SHORT_TITLE_MAX): string {
  const t = text.replace(/\s+/g, " ").trim();
  const end = t.search(/[.:;!?](\s|$)/); // the first sentence ends at a full stop, colon, semicolon, ! or ? followed by a space or the end
  const first = (end > 0 ? t.slice(0, end) : t).trim();
  if (first.length <= max) return first;
  const cut = first.slice(0, max - 1), at = cut.lastIndexOf(" ");
  return (at > 12 ? cut.slice(0, at) : cut).replace(/[\s,;:-]+$/, "") + "…";
}
