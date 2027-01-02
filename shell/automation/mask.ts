// Masks credential values before anything shows an action's input to a person or keeps it in history (approval cards and diffs,
// the confirmation dialog, tool-call blocks). Keys stay visible so a reviewer sees WHICH secret is touched; values become "***".
// `null` (a secret being removed) is kept as it is. Pure and dependency free.
export const SECRET_KEY = /secret|passw|token|credential|api.?key|private.?key|bearer|connection.?string|dsn/i;
export const MASK = "***";

export function maskSecrets(v: unknown, depth = 0, inSecret = false): unknown {
  if (depth > 8) return inSecret ? MASK : v;
  if (Array.isArray(v)) return v.map((x) => maskSecrets(x, depth + 1, inSecret));
  if (v && typeof v === "object") {
    const out: Record<string, unknown> = {};
    for (const [k, x] of Object.entries(v as Record<string, unknown>)) out[k] = maskSecrets(x, depth + 1, inSecret || SECRET_KEY.test(k));
    return out;
  }
  if (inSecret && v !== null && v !== undefined && v !== "") return MASK;
  return v;
}
