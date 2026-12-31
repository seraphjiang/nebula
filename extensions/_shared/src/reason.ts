import { plain } from "./plain";

/** X25.p24-3: a connection failure without the code words: no "upstream:" or "blocked:" prefix, no configuration key, no API route. */
export function cleanReason(text: string | undefined): string {
  const t = plain((text ?? "").trim().replace(/^(upstream|blocked): /i, "").replace(/destination address is blocked:/i, "This address is not allowed:").replace(/; an operator must allow its range in [\w.]+/i, ". Ask the person who runs this server to allow its range"));
  return t && !/[.!?]$/.test(t) ? t + "." : t;
}
