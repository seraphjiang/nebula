// Bootstrap of the throwaway Nebula the on-call drill runs against (docs/superpowers/specs/2026-12-29-oncall-drill-design.md).
// It starts the real binary on an ephemeral loopback port with its own temp data directory, signs an administrator in only to set the
// workspace up (data sources, the five extensions, the alert), and hands back the session cookie of an `editor` user. Nothing here
// prints a token, a password or a cookie.
import { randomBytes } from "node:crypto";
import { readFileSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { startServer, installExtension, installCoreExtensions, buildBinary } from "../../tests/harness/server.mjs";

/** The extensions an on-call engineer has in the drill workspace (spec, "Builder check: answers" point 3): Explorer, Metrics, Traces, Dashboards, Alerting. */
export const DRILL_EXTENSIONS = ["nebula.explorer", "nebula.metrics", "nebula.trace", "nebula.dashboards", "nebula.alerting"];

/** The one alert of the drill (the ticket names it, not where it lives). */
export const ALERT_NAME = "checkout error ratio above 5%";
export const RATE_WINDOW = "15m";
const GROUP_NAME = "Checkout health";
const TENANT = "drill";

/**
 * @typedef {object} DataEndpoints
 * Base URLs of the stores the incident was seeded into (cmd/nebula-devdata seed-incident). Every data source of the drill
 * workspace points at one of them and at nothing else.
 * @property {string} opensearch  OpenSearch base URL (logs and spans live in the indices `otel-logs-drill` and `otel-traces-drill`).
 * @property {string} clickhouse  ClickHouse HTTP URL (database `drill`).
 * @property {string} prometheus  Prometheus base URL of the drill container (job label `drill`, port 19091 by default).
 */

const dirOf = (extId) => extId.replace(/^nebula\./, "");

/** An HTTP client for one signed-in session (cookie plus CSRF token). The cookie string never leaves this closure except into requests. */
function sessionApi(base, cookies) {
  const header = cookies.map((c) => `${c.name}=${c.value}`).join("; ");
  const csrf = cookies.find((c) => c.name === "nebula_csrf")?.value ?? "";
  return async (method, path, body) => {
    const r = await fetch(base + path, { method, headers: { Cookie: header, "X-CSRF-Token": csrf, Origin: new URL(base).origin, "Content-Type": "application/json", "Idempotency-Key": "d" + randomBytes(8).toString("hex") }, body: body === undefined ? undefined : JSON.stringify(body) });
    const t = await r.text();
    let json = null;
    try { json = t ? JSON.parse(t) : null; } catch { /* not JSON */ }
    return { status: r.status, json };
  };
}
const must = (r, what, ok = [200, 201, 204]) => {
  if (!ok.includes(r.status)) throw new Error(`drill setup: ${what} failed with HTTP ${r.status} ${r.json?.code ?? ""} ${(r.json?.message ?? "").slice(0, 160)}`);
  return r.json;
};

const cookiesOf = (res) => res.headers.getSetCookie().map((l) => l.split(";")[0]).map((p) => ({ name: p.slice(0, p.indexOf("=")), value: p.slice(p.indexOf("=") + 1) }));

/**
 * Boot the drill Nebula.
 *
 * The scheduler only lets a person approve a job without step-up at security level `open`, which the server reaches only in test or dev
 * mode. Test mode also serves `POST /_test/login` (an admin session for any loopback caller), so the setup runs in test mode and the
 * server is then restarted on the same data directory with test mode off. What the player can reach has no test login and no dev surface.
 * The alert is evaluated once during setup and is static afterwards (the seeded incident is fixed data); see the note at the restart.
 *
 * @param {{ keyFile?: string, dataEndpoints: DataEndpoints, bin?: string }} opts `keyFile` (the answer key written by seed-incident) is accepted
 *   for the interface and not read: the evaluator fires the alert from the live data, so nothing of the key is needed. `onSpawn(pid)` is called when the server process starts (and after the restart), so a caller can record it before boot returns. `bin` defaults to
 *   NEBULA_UI_BIN, else the binary is built into a temp directory that stop() removes.
 * @returns {Promise<{ url: string, dir: string, cookie: { name: string, value: string }, csrf: string, jobState: string, stop: () => Promise<void>, pids: number[] }>}
 *   `cookie` is the editor's session cookie, for injection into a browser context (never put it in a URL). `csrf` is the editor's
 *   `nebula_csrf` cookie value: the driver injects it next to the session cookie (the shell needs it for every POST and PUT); never print it or hand it to the player as text. `pids` are the processes this
 *   call started (the server; the current one after the restart). stop() is idempotent and removes every temp directory.
 */
export async function bootDrill({ keyFile, dataEndpoints, bin, onSpawn, noise } = {}) {
  void keyFile; void noise; // the noise is in the seeded data (seed-incident --noise), not in how the server boots: accepted so a caller can pass it through
  for (const k of ["opensearch", "clickhouse", "prometheus"]) if (!dataEndpoints?.[k]) throw new Error(`bootDrill: dataEndpoints.${k} is missing`);
  const adminPw = randomBytes(18).toString("base64url") + "-9aZ", editorPw = randomBytes(18).toString("base64url") + "-9aZ";
  const loopback = { NEBULA_CONNECTORS_ALLOWED_RANGES: "127.0.0.1/32" }; // operator policy: connectors may reach loopback (the drill stores run there)
  let srv = null, binDir = null, stopped = null;
  const stop = () => (stopped ??= (async () => {
    try { await srv?.stop(); } finally { if (binDir) rmSync(binDir, { recursive: true, force: true }); }
  })());
  try {
    if (!bin) {
      bin = process.env.NEBULA_UI_BIN;
      if (!bin) { binDir = mkdtempSync(join(tmpdir(), "nebula-drill-bin-")); bin = await buildBinary(binDir); }
    }
    srv = await startServer({ bin, testMode: true, isolateEnv: true, onSpawn, env: { ...loopback, NEBULA_SERVICEIDENTITY_LEVEL: "open" }, args: ["--auth", "--auth-insecure-cookies", "--auth-tenant", TENANT], core: true, extensions: ["explorer", "metrics", "trace", "dashboards", "alerting"] });
    const login = async (user, pw) => {
      const r = await fetch(srv.url + "/auth/login", { method: "POST", headers: { "Content-Type": "application/json", Origin: new URL(srv.url).origin }, body: JSON.stringify({ username: user, password: pw }) });
      if (!r.ok) throw new Error(`drill setup: login as ${user} failed: HTTP ${r.status}`);
      return cookiesOf(r);
    };
    const setup = /"token":"([^"]+)"/.exec(srv.stdout())?.[1];
    const s = await fetch(srv.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "drill-admin", password: adminPw }) });
    if (s.status !== 201) throw new Error("drill setup: first administrator was refused: HTTP " + s.status);
    const admin = sessionApi(srv.url, await login("drill-admin", adminPw));

    const tok = must(await admin("POST", "/v1/tokens", { scopes: ["admin"], label: "drill-setup", ttlSeconds: 600 }), "setup token");
    // The core extensions are what `nebula provision` installs; then the five. The editor gets no right to install more.
    await installCoreExtensions(srv.url, tok.token);
    const perms = (d) => JSON.parse(readFileSync(new URL(`../../extensions/${d}/nebula.json`, import.meta.url), "utf8")).permissions ?? [];
    for (const id of DRILL_EXTENSIONS) await installExtension(srv.url, tok.token, id, perms(dirOf(id)));

    // The rules are authored by this administrator, and an evaluation is narrowed to what the author may query: the setup account also holds the editor role.
    const me = must(await admin("GET", "/v1/auth/me"), "read the setup account");
    must(await admin("PATCH", "/v1/auth/users/" + me.id, { roles: ["admin", "editor"] }), "give the setup account the editor role");

    const ds = {};
    ds.prometheus = must(await admin("POST", "/v1/datasources", { name: "drill-prometheus", type: "prometheus", config: { baseUrl: dataEndpoints.prometheus } }), "prometheus data source");
    ds.opensearch = must(await admin("POST", "/v1/datasources", { name: "drill-opensearch", type: "opensearch", config: { baseUrl: dataEndpoints.opensearch } }), "opensearch data source");
    ds.clickhouse = must(await admin("POST", "/v1/datasources", { name: "drill-clickhouse", type: "clickhouse", config: { url: dataEndpoints.clickhouse, database: "drill", allowLoopback: true } }), "clickhouse data source");

    const si = must(await admin("POST", "/v1/service-identities", { name: "drill-alert-eval", purpose: "Evaluates the drill alert rules", purposeKind: "alert", scopes: ["query"], datasources: [ds.prometheus.id] }), "service identity");
    let group = must(await admin("POST", "/v1/alerting/groups", { name: GROUP_NAME, interval: "1m", identity: si.id }), "alert group");
    // The seeded series END at the seed time (30 s samples), and the evaluation runs minutes later (build, boot, setup). rate() needs two samples inside
    // its window, so [1m] came back empty ("the alert did not fire (states: normal)"). A 15m window still holds samples for a quarter of an hour.
    const ratio = (extra) => `sum(rate(http_server_requests_total{job="drill",service="checkout"${extra}}[${RATE_WINDOW}]))`;
    const rule = must(await admin("POST", "/v1/alerting/rules", { group: group.id, name: ALERT_NAME, expr: { kind: "query", datasource: ds.prometheus.id, query: `${ratio(',status=~"5.."')} / ${ratio("")}`, language: "promql" }, condition: { op: "gt", value: 0.05, reduce: "last" }, severity: "critical" }), "alert rule");
    // the objects belong to the administrator who made them: the whole workspace (so the editor) may read them, nothing more
    for (const [type, id] of [["nebula.alerting.group", group.id], ["nebula.alerting.rule", rule.id]]) must(await admin("PUT", `/v1/resources/${type}/${id}/grants`, { kind: "everyone", level: "read" }), "share " + type);
    group = must(await admin("GET", "/v1/alerting/groups/" + group.id), "read the group");
    const approved = must(await admin("POST", `/v1/alerting/groups/${group.id}/approve`, { hash: group.hash }), "approve the group");
    // Approving a group makes its evaluation job (X25.p13-1): use that one, run it now, and pause it below. Without one (an older server) make the old one-shot job.
    const made = approved?.schedule?.jobId;
    let jobId;
    if (made && approved.schedule.state === "scheduled") {
      jobId = made;
      must(await admin("POST", `/v1/jobs/${jobId}/runs`), "run the evaluation");
      await waitFiring(admin, rule.id);
    } else {
      jobId = await fireAlert(admin, group.id, si.id);
      await waitFiring(admin, rule.id);
      await waitSpent(admin, jobId);
    }
    // a paused job is skipped without a state change; an active one is moved to review by the restarted server (level_raised)
    must(await admin("POST", `/v1/jobs/${jobId}/pause`, { until: new Date(Date.now() + 24 * 3600e3).toISOString(), reason: "the drill alert is static after setup" }), "pause the evaluation job");

    // From here on the server has no test login. The alert is evaluated during setup and then frozen: the job was approved at level `open`, which the
    // restarted server (level `standard`) no longer has, so the job would be denied (level_raised) and go to review. It therefore has
    // a single occurrence, already behind us (waitSpent), and is paused (not visible to the editor anyway); the firing instance stays in the store.
    await srv.restart({ testMode: false, env: { NEBULA_SERVICEIDENTITY_LEVEL: null } }); // the player's server runs at the standard level, not open
    const admin2 = sessionApi(srv.url, await login("drill-admin", adminPw));
    await new Promise((r) => setTimeout(r, 2500)); // longer than one scheduler tick: whatever would go wrong with the job has happened by now
    await waitFiring(admin2, rule.id);
    const job = must(await admin2("GET", "/v1/jobs/" + jobId), "read the job after the restart");
    must(await admin2("POST", "/v1/auth/users", { username: "editor", password: editorPw, roles: ["editor"] }), "create the editor");
    const edCookies = await login("editor", editorPw);
    await configureSources(sessionApi(srv.url, edCookies), ds);
    const session = edCookies.find((c) => c.name === "nebula_session");
    if (!session) throw new Error("drill setup: the editor login set no session cookie");

    return { url: srv.url, dir: srv.dir, cookie: session, csrf: edCookies.find((c) => c.name === "nebula_csrf")?.value ?? "", jobState: job.state, stop, pids: [srv.pid] };
  } catch (e) { await stop(); throw e; }
}

/**
 * The Traces and Explorer extensions start on the demo sources (`otel-traces-demo`, `otel-logs-demo`, and `otel.otel_*` in ClickHouse) until a person sets
 * their own in the page options. The drill incident lives in the `-drill` indices and the `drill` database, so a first-time on-call engineer would see
 * "No traces match" or, worse, the demo data. The editor is a colleague whose workspace is already set up: write the two preferences they would have saved,
 * as the editor, into their own user storage (the same keys and shapes the pages write; nothing server side changes).
 */
async function configureSources(editor, ds) {
  const put = async (ext, key, value) => must(await editor("PUT", `/v1/ext-storage/${ext}/user/${key}`, { value }), `save ${key}`);
  await put("nebula.trace", "trace.sources", { opensearch: { traces: "otel-traces-drill", logs: "otel-logs-drill" }, clickhouse: { traces: "drill.otel_traces", logs: "drill.otel_logs" } });
  // where the "changes around this time" strip looks for deploy lines (X25.dr-2): the drill logs, not the demo index
  for (const ext of ["nebula.alerting", "nebula.trace", "nebula.metrics"]) await put(ext, "changes.config", { datasource: ds.opensearch.id, source: "otel-logs-drill" });
  await put("nebula.explorer", "explorer.prefs", { sources: { [ds.opensearch.id]: "otel-logs-drill", [ds.clickhouse.id]: "drill.otel_logs" } });
}

/** Make the evaluator run the group once, through the scheduler (bind, approve, run now). */
async function fireAlert(admin, groupId, identityId) {
  const spec = { name: "drill alert evaluation", kind: "alert.evaluate", params: { groupId }, schedules: [{ type: "once", at: new Date(Date.now() + 5000).toISOString() }], identity: { type: "service", id: identityId } };
  const job = must(await admin("POST", "/v1/jobs", spec), "create the evaluation job");
  const prev = must(await admin("PUT", `/v1/service-identity-bindings/job/${job.id}?dryRun=true`, { identity: identityId, scopes: ["query"] }), "preview the binding");
  must(await admin("PUT", `/v1/service-identity-bindings/job/${job.id}`, { identity: identityId, scopes: ["query"], expectHash: prev.hash }), "bind the identity");
  const fresh = must(await admin("GET", "/v1/jobs/" + job.id), "read the job");
  must(await admin("POST", `/v1/jobs/${job.id}/approve`, { hash: fresh.hash }), "approve the job");
  must(await admin("POST", `/v1/jobs/${job.id}/runs`), "run the evaluation");
  return job.id;
}

/** Wait until the one occurrence of the job is behind us, so that the job never has a next run (it cannot be denied after the restart). */
async function waitSpent(admin, jobId) {
  for (let i = 0; i < 100; i++) {
    const j = must(await admin("GET", "/v1/jobs/" + jobId), "read the job");
    if (!j.nextRun) return j;
    await new Promise((r) => setTimeout(r, 300));
  }
  throw new Error("drill setup: the evaluation job still has a next run");
}

/** The run is asynchronous: wait until the rule has a firing instance (the evaluator wrote it), or fail with the state it reached. */
async function waitFiring(admin, ruleId) {
  let last = "none";
  for (let i = 0; i < 100; i++) {
    const items = (await admin("GET", `/v1/alerting/rules/${ruleId}/instances`)).json?.items ?? [];
    if (items.some((x) => x.state === "firing")) return;
    last = items.map((x) => x.state).join(",") || "none";
    await new Promise((r) => setTimeout(r, 300));
  }
  throw new Error("drill setup: the alert did not fire (states: " + last + ")");
}
