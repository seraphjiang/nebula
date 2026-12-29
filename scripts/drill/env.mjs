// Bootstrap of the throwaway Nebula the on-call drill runs against (docs/superpowers/specs/2026-12-29-oncall-drill-design.md).
// It starts the real binary on an ephemeral loopback port with its own temp data directory, signs an administrator in only to set the
// workspace up (data sources, the five extensions, the alert), and hands back the session cookie of an `editor` user. Nothing here
// prints a token, a password or a cookie.
import { randomBytes } from "node:crypto";
import { readFileSync, mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { startServer, installExtension, installCoreExtensions, buildBinary } from "../../tests/harness/server.mjs";
import { httpLogin } from "../../tests/harness/auth.mjs";

/** The extensions an on-call engineer has in the drill workspace (spec, "Builder check: answers" point 3): Explorer, Metrics, Traces, Dashboards, Alerting. */
export const DRILL_EXTENSIONS = ["nebula.explorer", "nebula.metrics", "nebula.trace", "nebula.dashboards", "nebula.alerting"];

/** The one alert of the drill (the ticket names it, not where it lives). */
export const ALERT_NAME = "checkout error ratio above 5%";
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

/**
 * Boot the drill Nebula.
 * @param {{ keyFile?: string, dataEndpoints: DataEndpoints, bin?: string }} opts keyFile is the answer key written by seed-incident; it is read only
 *   for the alert's firing time and never printed. bin defaults to NEBULA_UI_BIN, else the binary is built into a temp directory.
 * @returns {Promise<{ url: string, dir: string, cookie: { name: string, value: string }, csrf: string, stop: () => Promise<void>, pids: number[] }>}
 *   `csrf` is the value of the editor's `nebula_csrf` cookie, for clients that send writes without a browser. `cookie` is the editor's session cookie, for injection into a browser context (never put it in a URL). `pids` are the processes started.
 */
export async function bootDrill({ keyFile, dataEndpoints, bin }) {
  for (const k of ["opensearch", "clickhouse", "prometheus"]) if (!dataEndpoints?.[k]) throw new Error(`bootDrill: dataEndpoints.${k} is missing`);
  void keyFile; // the evaluator fires the alert from the live data, so the key (alertFiredAt) is not needed
  if (!bin) bin = process.env.NEBULA_UI_BIN || (await buildBinary(mkdtempSync(join(tmpdir(), "nebula-drill-bin-"))));
  const adminPw = randomBytes(18).toString("base64url") + "-9aZ", editorPw = randomBytes(18).toString("base64url") + "-9aZ";
  const loopback = { NEBULA_CONNECTORS_ALLOWED_RANGES: "127.0.0.1/32" }; // operator policy: connectors may reach loopback (the drill stores run there)
  const srv = await startServer({ bin, testMode: true, env: { ...loopback, NEBULA_SERVICEIDENTITY_LEVEL: "open" }, args: ["--auth", "--auth-insecure-cookies", "--auth-tenant", TENANT], core: true, extensions: ["explorer", "metrics", "trace", "dashboards", "alerting"] });
  let stopped = null;
  const stop = () => (stopped ??= srv.stop());
  try {
    const setup = /"token":"([^"]+)"/.exec(srv.stdout())?.[1];
    const s = await fetch(srv.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setup, username: "drill-admin", password: adminPw }) });
    if (s.status !== 201) throw new Error("drill setup: first administrator was refused: HTTP " + s.status);
    const login = async (user, pw) => {
      const r = await fetch(srv.url + "/auth/login", { method: "POST", headers: { "Content-Type": "application/json", Origin: new URL(srv.url).origin }, body: JSON.stringify({ username: user, password: pw }) });
      if (!r.ok) throw new Error(`drill setup: login as ${user} failed: HTTP ${r.status}`);
      return r;
    };
    // httpLogin reads its credentials from the environment: set them for this call only
    const saved = { u: process.env.NEBULA_UI_USER_ADMIN, p: process.env.NEBULA_UI_PASSWORD_ADMIN };
    Object.assign(process.env, { NEBULA_UI_USER_ADMIN: "drill-admin", NEBULA_UI_PASSWORD_ADMIN: adminPw });
    let adminLogin;
    try { adminLogin = await httpLogin(srv.url, "admin", TENANT); } finally {
      for (const [k, v] of [["NEBULA_UI_USER_ADMIN", saved.u], ["NEBULA_UI_PASSWORD_ADMIN", saved.p]]) v === undefined ? delete process.env[k] : (process.env[k] = v);
    }
    const admin = sessionApi(srv.url, adminLogin.storageState.cookies);

    const tok = must(await admin("POST", "/v1/tokens", { scopes: ["admin"], label: "drill-setup", ttlSeconds: 600 }), "setup token");
    // The core extensions are what `nebula provision` installs; then the five. The editor gets no right to install more.
    await installCoreExtensions(srv.url, tok.token);
    const perms = (d) => JSON.parse(readFileSync(new URL(`../../extensions/${d}/nebula.json`, import.meta.url), "utf8")).permissions ?? [];
    for (const id of DRILL_EXTENSIONS) await installExtension(srv.url, tok.token, id, perms(dirOf(id)));

    // The rules are authored by this administrator, and an evaluation is narrowed to what the author may query: the setup account also holds the editor role.
    const me = must(await admin("GET", "/v1/auth/me"), "read the setup account");
    must(await admin("PATCH", "/v1/auth/users/" + me.id, { roles: ["admin", "editor"] }), "give the setup account the editor role");
    must(await admin("POST", "/v1/auth/users", { username: "editor", password: editorPw, roles: ["editor"] }), "create the editor");
    const ed = await login("editor", editorPw);
    const edCookies = ed.headers.getSetCookie().map((l) => l.split(";")[0]).map((p) => ({ name: p.slice(0, p.indexOf("=")), value: p.slice(p.indexOf("=") + 1) }));
    const session = edCookies.find((c) => /session/i.test(c.name)) ?? edCookies[0];

    const ds = {};
    ds.prometheus = must(await admin("POST", "/v1/datasources", { name: "drill-prometheus", type: "prometheus", config: { baseUrl: dataEndpoints.prometheus } }), "prometheus data source");
    ds.opensearch = must(await admin("POST", "/v1/datasources", { name: "drill-opensearch", type: "opensearch", config: { baseUrl: dataEndpoints.opensearch } }), "opensearch data source");
    ds.clickhouse = must(await admin("POST", "/v1/datasources", { name: "drill-clickhouse", type: "clickhouse", config: { url: dataEndpoints.clickhouse, database: "drill", allowLoopback: true } }), "clickhouse data source");

    const si = must(await admin("POST", "/v1/service-identities", { name: "drill-alert-eval", purpose: "Evaluates the drill alert rules", purposeKind: "alert", scopes: ["query"], datasources: [ds.prometheus.id] }), "service identity");
    let group = must(await admin("POST", "/v1/alerting/groups", { name: GROUP_NAME, interval: "1m", identity: si.id }), "alert group");
    const ratio = (extra) => `sum(rate(http_server_requests_total{job="drill",service="checkout"${extra}}[1m]))`;
    const rule = must(await admin("POST", "/v1/alerting/rules", { group: group.id, name: ALERT_NAME, expr: { kind: "query", datasource: ds.prometheus.id, query: `${ratio(',status=~"5.."')} / ${ratio("")}`, language: "promql" }, condition: { op: "gt", value: 0.05, reduce: "last" }, severity: "critical" }), "alert rule");
    // the objects belong to the administrator who made them: the whole workspace (so the editor) may read them, nothing more
    for (const [type, id] of [["nebula.alerting.group", group.id], ["nebula.alerting.rule", rule.id]]) must(await admin("PUT", `/v1/resources/${type}/${id}/grants`, { kind: "everyone", level: "read" }), "share " + type);
    group = must(await admin("GET", "/v1/alerting/groups/" + group.id), "read the group");
    must(await admin("POST", `/v1/alerting/groups/${group.id}/approve`, { hash: group.hash }), "approve the group");
    await fireAlert(admin, group.id, si.id);
    await waitFiring(admin, rule.id);

    return { url: srv.url, dir: srv.dir, cookie: session, csrf: edCookies.find((c) => c.name === "nebula_csrf")?.value ?? "", stop, pids: [srv.pid] };
  } catch (e) { await stop(); throw e; }
}

/** Make the evaluator run the group once, through the scheduler (bind, approve, run now). */
async function fireAlert(admin, groupId, identityId) {
  const spec = { name: "drill alert evaluation", kind: "alert.evaluate", params: { groupId }, schedules: [{ type: "interval", everySec: 60 }], identity: { type: "service", id: identityId } };
  const job = must(await admin("POST", "/v1/jobs", spec), "create the evaluation job");
  const prev = must(await admin("PUT", `/v1/service-identity-bindings/job/${job.id}?dryRun=true`, { identity: identityId, scopes: ["query"] }), "preview the binding");
  must(await admin("PUT", `/v1/service-identity-bindings/job/${job.id}`, { identity: identityId, scopes: ["query"], expectHash: prev.hash }), "bind the identity");
  const fresh = must(await admin("GET", "/v1/jobs/" + job.id), "read the job");
  must(await admin("POST", `/v1/jobs/${job.id}/approve`, { hash: fresh.hash }), "approve the job");
  must(await admin("POST", `/v1/jobs/${job.id}/runs`), "run the evaluation");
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
