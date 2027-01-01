// Local fixtures for the UX review (X25.p47-3): a Nebula server from the current build, a loopback SMTP relay and a loopback https extension
// center, with both notice kinds the review had never seen already raised. Usage:
//   node scripts/ux-fixtures.mjs [--plain] [--smtp-port=<port>] [--json]
// Needs a built binary (npm run build) or NEBULA_BIN; without either it builds one into a temp directory. Loopback only, no cloud, no real
// credential. Prints the server URL, the sign-in (a throwaway password made at start), the relay and center ports and the notices now in the
// inbox, then waits. Ctrl-C (or SIGTERM) stops everything it started, by the pid it spawned, and removes its temp directory.
//   --plain  start the server and both fixtures but raise nothing (subscribe, install and the empty channel are left to you; see docs/TESTING.md)
//   --json   print the same facts as one JSON line
// The throwaway certificate of the center is generated at start and trusted by the fixture server process only (SSL_CERT_FILE); it is never
// committed and never put in a system or browser store.
import { startUxFixtures } from "./lib/ux-fixtures-lib.mjs";

const args = process.argv.slice(2);
const flag = (n) => (args.find((a) => a.startsWith(`--${n}=`)) || "").split("=").slice(1).join("=");
const f = await startUxFixtures({ seed: !args.includes("--plain"), smtpPort: +flag("smtp-port") || undefined, bin: process.env.NEBULA_BIN });
let stopping = false;
const stop = async (code) => { if (stopping) return; stopping = true; await f.stop().catch((e) => console.error("stop:", e.message)); process.exit(code); };
process.on("SIGINT", () => stop(0)); process.on("SIGTERM", () => stop(0));
const kinds = (await f.notices().catch(() => ({ items: [] }))).items?.map((n) => n.kind) ?? [];
if (args.includes("--json")) console.log(JSON.stringify({ url: f.url, user: f.user, password: f.password, tenant: f.tenant, smtp: f.smtp, center: f.center.url, pids: f.pids, notices: kinds }));
else console.log([
  `Nebula:  ${f.url}   sign in as ${f.user} / ${f.password} (tenant ${f.tenant}; a session sign-in, real auth, nothing forced open)`,
  `Relay:   smtp ${f.smtp.host}:${f.smtp.port} (records mail, accepts any login; a Nebula server dials only 465 and 587, so the channel is set to 587 and cannot deliver, see docs/TESTING.md)`,
  `Center:  ${f.center.url} (https, throwaway certificate, subscribed as "ux-center" for ${f.center.namespaces.join(", ")}; ${f.center.extension} ${f.center.versions.join(" and ")})`,
  `Notices: ${kinds.length ? kinds.join(", ") : "none raised (--plain)"}`,
  `Open ${f.url}/notices or the bell in the top bar; Store: ${f.url}/store. Press Ctrl-C to stop (pids ${f.pids.server}, ${f.pids.fixtures}).`,
].join("\n"));
