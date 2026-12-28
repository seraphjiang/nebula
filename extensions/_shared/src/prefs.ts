// Reading a setting that may not be stored yet (P10-16). A direct read of a missing key answers 404, which the browser prints to the console as an
// error although nothing is wrong; listing by the key answers 200 with nothing in it. Writes are unchanged.
import type { ExtensionContext } from "@nebula/sdk";

export async function readPref<T>(ctx: Pick<ExtensionContext, "storage">, key: string): Promise<T | undefined> {
  const rows = await ctx.storage.list<T>("user", key, 20);
  return rows.find((r) => r.key === key)?.value;
}
