/** X25.p15-5: a sentence a person can read: complete sentences, and no operation name (searchStore) from the server's hint. */
const stop = (t: string) => { t = t.trim(); return t ? t.replace(/^[a-z](?=[a-z]*(\s|$))/, (c) => c.toUpperCase()) + (/[.!?]$/.test(t) ? "" : ".") : ""; };
export const problemText = (x: { message?: string; hint?: string }): string => {
  let h = (x.hint ?? "").trim().replace(/^Use searchStore to /i, "Search the Store to ");
  if (/\b[a-z]+[A-Z][A-Za-z]+\b/.test(h)) h = ""; // any other operation id: the hint is for developers
  return [stop(x.message ?? ""), stop(h)].filter(Boolean).join(" ") || "This extension cannot be installed.";
};
