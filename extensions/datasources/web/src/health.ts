// What the page says about a data source's health. The server keeps one record per data source (GET /v1/datasources/health, refreshed by a
// background probe); the page only reads it and never probes on its own. A manual Test replaces the record for that row until the next load.
import { ago } from "../../../_shared/src/ago";
import { cleanReason } from "../../../_shared/src/reason";

export interface HealthItem { id: string; type?: string; status: "ok" | "error" | "unknown" | "skipped" | string; reason?: string; message?: string; checkedAt?: string }
export interface HealthView { tone: "success" | "danger" | "warning" | "neutral"; label: string; detail: string }

const REASON: Record<string, string> = {
  unreachable: "Cannot be reached", auth_failed: "Sign-in was refused", blocked: "Blocked by the network policy", timeout: "Timed out",
};

/** One health record as a dot colour, a short label and a quiet detail line ("checked 3 min ago"). */
export function describeHealth(h: HealthItem | undefined, opts: { noTest?: boolean; now?: number } = {}): HealthView {
  if (opts.noTest) return { tone: "neutral", label: "No test available", detail: "" };
  if (!h || h.status === "unknown") return { tone: "neutral", label: "Not checked yet", detail: "" };
  if (h.status === "skipped") return { tone: "neutral", label: h.reason === "metered" ? "Not checked automatically" : "No test available", detail: h.reason === "metered" ? "Billed per call. Use Test." : "" };
  const when = h.checkedAt ? `checked ${ago(h.checkedAt, opts.now)}` : "";
  if (h.status === "ok") return { tone: "success", label: "Healthy", detail: when };
  return { tone: "danger", label: REASON[h.reason ?? ""] ?? "Failing", detail: [when, cleanReason(h.message)].filter(Boolean).join(". ") };
}
