// Environment contract of the UI harness. Every knob is an environment variable; nothing environment specific
// (hosts, accounts, tokens) is written in code.
import { resolve, dirname, join } from "node:path";
import { tmpdir } from "node:os";
import { createHash } from "node:crypto";
import { fileURLToPath } from "node:url";

export const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");

/** Directory for everything a run writes (reports, traces, auth state). Overridable so nested runs do not collide. */
export const reportDir = process.env.NEBULA_UI_REPORT_DIR ? resolve(process.env.NEBULA_UI_REPORT_DIR) : join(root, "reports");
export const artifactDir = join(reportDir, "ui-artifacts");
// Login state holds session tokens, so it lives outside reports/ (which CI uploads as an artifact), in a temp directory
// that is private to this report directory and cleared at the start of every run.
export const stateDir = join(tmpdir(), "nebula-ui-state-" + createHash("sha1").update(reportDir).digest("hex").slice(0, 10));

/** BASE_URL set: test that target (remote or already running); no server is built or started. */
export const remoteBase = () => (process.env.BASE_URL ? process.env.BASE_URL.replace(/\/+$/, "") : "");
/** The URL the tests use: BASE_URL, else the server the global setup started. */
export const baseURL = () => remoteBase() || process.env.NEBULA_UI_BASE_URL || "";

/** Tenants that get pre-built login state for each role. */
export const tenants = () => (process.env.NEBULA_UI_TENANTS || "acme,globex").split(",").map((s) => s.trim()).filter(Boolean);
export const roles = ["admin", "editor", "viewer"];
