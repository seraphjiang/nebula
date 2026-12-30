// The setup-person drill (X25.p16-4, docs/DRILL.md "Setup person"): a first administrator with ONLY the `admin` role gets from a fresh install to a checked alert on
// a REAL server, alone. Test mode OFF (no /_test/login, no dev surface), the first administrator made through the one-time setup token printed on stdout, and
// the interim security level `open` (NEBULA_SERVICEIDENTITY_LEVEL=open). That level is what an operator sets today for a site that wants alerts: step-up (the
// re-authentication at `standard` and above) does not exist yet, so at `standard` every approval is refused up front (that refusal is checked too, see `level`).
// The on-call drill (env.mjs) gives its setup account the editor role and boots in test mode, which is why X25.p16-1 hid for 15 passes; this one does neither.
// Nothing here prints a token, a password or a cookie. It starts one server (and one local fake Prometheus) and stops exactly those.
import { randomBytes } from "node:crypto";
import { mkdtempSync, rmSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { startServer, buildBinary } from "../../tests/harness/server.mjs";
import { startFakeProm } from "../../tests/harness/fakeprom.mjs";

const TENANT = "setup";
const cookiesOf = (res) => res.headers.getSetCookie().map((l) => l.split(";")[0]).map((p) => ({ name: p.slice(0, p.indexOf("=")), value: p.slice(p.indexOf("=") + 1) }));

/** An HTTP client for one signed-in session; the cookie never leaves this closure. */
function sessionApi(base, cookies) {
  const header = cookies.map((c) => `${c.name}=${c.value}`).join("; ");
  const csrf = cookies.find((c) => c.name === "nebula_csrf")?.value ?? "";
  return async (method, path, body) => {
    const r = await fetch(base + path, { method, headers: { Cookie: header, "X-CSRF-Token": csrf, Origin: new URL(base).origin, "Content-Type": "application/json", "Idempotency-Key": "s" + randomBytes(8).toString("hex") }, body: body === undefined ? undefined : JSON.stringify(body) });
    const t = await r.text();
    let json = null;
    try { json = t ? JSON.parse(t) : null; } catch { /* not JSON */ }
    return { status: r.status, json };
  };
}
/** The start time (field 22 of /proc/<pid>/stat) of a process that is a CHILD of this one, or "" when it is not (gone, another parent, reused pid, no /proc). */
export function ownChildStart(pid, readStat = (p) => readFileSync(`/proc/${p}/stat`, "utf8"), self = process.pid) {
  try {
    const st = readStat(pid);
    const after = st.slice(st.lastIndexOf(")") + 2).split(" "); // fields from 3 on: state, ppid, ...
    return Number(after[1]) === self ? after[19] : "";
  } catch { return ""; }
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

/**
 * Play the setup person's alert path.
 * A SIGINT or SIGTERM at any moment stops the server and the fake Prometheus this run started and removes the data directory and the binary directory it made,
 * then exits 130 (a plain `kill` leaves nothing behind; R120-04). `signals` and `exit` are injectable for a test; `onSecret(value)` is told of every secret the
 * run makes or receives (the password, the setup token, each cookie value) so a test can check that none of them reached `log` or the result.
 * @param {{ bin?: string, level?: "open"|"standard", onSpawn?: (pid:number)=>void, log?: (line:string)=>void, onSecret?: (v:string)=>void, signals?: NodeJS.EventEmitter, exit?: (code:number)=>void }} opts `level` is the interim security level the operator set
 *   (default `open`). At `standard` the run expects the first refusal (`step_up_required`) and stops there: `outcome` is "refused-up-front".
 * @returns {Promise<{ outcome: "checked"|"refused-up-front", steps: {step:string, ok:boolean, note?:string}[], roles: string[], jobState?: string, instanceStates?: string[], pids: number[] }>}
 */
export async function runSetupPerson({ bin, level = "open", onSpawn, log = () => {}, onSecret = () => {}, signals = process, exit = (c) => process.exit(c) } = {}) {
  const pw = randomBytes(18).toString("base64url") + "-9aZ"; // never printed
  onSecret(pw);
  const steps = [];
  const step = (name, ok, note) => {
    steps.push({ step: name, ok, ...(note ? { note } : {}) });
    log(`${ok ? "ok  " : "FAIL"} ${name}${note ? " (" + note + ")" : ""}`);
    if (!ok) throw Object.assign(new Error(`setup person: ${name} failed${note ? ": " + note : ""}`), { steps });
  };
  let srv = null, prom = null, binDir = null;
  const pids = [];
  let booting = null, building = null, stopping = null;
  const built = new AbortController(); // stops a Go build in progress
  const born = new Map(); // pid -> start time, recorded when the child was spawned
  const stopAll = async (signalled) => {
    if (signalled) built.abort();
    // A server still booting is signalled so its health check fails and startServer removes its directory. A pid is signalled only if it is still the very child we started (same
    // parent, same start time): a pid that exited and was reused by another process is left alone. Without /proc nothing is signalled and the boot simply finishes and is stopped below.
    if (signalled) for (const [p, start] of born) { if (start && ownChildStart(p) === start) { try { process.kill(p, "SIGTERM"); } catch { /* already gone */ } } }
    await building?.catch(() => {}); // the Go build, if one was running, has exited before its directory is removed
    const up = await booting?.catch(() => null); // a server that came up just as the signal arrived is stopped too
    srv ??= up ?? null;
    try { await srv?.stop(); } catch { /* keep going */ }
    try { await prom?.stop(); } catch { /* keep going */ }
    if (binDir) rmSync(binDir, { recursive: true, force: true });
  };
  const onSig = () => { if (stopping) return; stopping = stopAll(true); stopping.catch(() => {}).finally(() => exit(130)); };
  signals.once("SIGINT", onSig);
  signals.once("SIGTERM", onSig);
  try {
    if (!bin) { bin = process.env.NEBULA_UI_BIN; if (!bin) { binDir = mkdtempSync(join(tmpdir(), "nebula-setup-person-bin-")); building = buildBinary(binDir, { signal: built.signal }); bin = await building; } }
    if (stopping) throw new Error("stopped by a signal");
    prom = await startFakeProm();
    if (stopping) throw new Error("stopped by a signal");
    booting = startServer({ bin, testMode: false, isolateEnv: true, onSpawn: (p) => { pids.push(p); born.set(p, ownChildStart(p)); log(`the server was started (pid ${p})`); onSpawn?.(p); }, env: { NEBULA_CONNECTORS_ALLOWED_RANGES: "127.0.0.1/32", NEBULA_SERVICEIDENTITY_LEVEL: level }, args: ["--auth", "--auth-insecure-cookies", "--auth-tenant", TENANT], core: true, extensions: [] });
    srv = await booting;
    const setupToken = /"token":"([^"]+)"/.exec(srv.stdout())?.[1];
    if (setupToken) onSecret(setupToken);
    step("the server prints a one-time setup token", !!setupToken);
    const su = await fetch(srv.url + "/auth/setup", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: setupToken, username: "first-admin", password: pw }) });
    step("the first administrator is made with the setup token", su.status === 201, "HTTP " + su.status);
    const lg = await fetch(srv.url + "/auth/login", { method: "POST", headers: { "Content-Type": "application/json", Origin: new URL(srv.url).origin }, body: JSON.stringify({ username: "first-admin", password: pw }) });
    step("sign-in with a password", lg.ok, "HTTP " + lg.status);
    const cookies = cookiesOf(lg);
    for (const c of cookies) onSecret(c.value);
    const api = sessionApi(srv.url, cookies);
    const me = (await api("GET", "/v1/auth/me")).json;
    const roles = me?.roles ?? [];
    step("the person holds only the admin role", roles.length === 1 && roles[0] === "admin", roles.join(","));
    const tm = await fetch(srv.url + "/_test/login", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ role: "admin", tenant: TENANT }) });
    step("there is no test login on this server", tm.status === 404 || tm.status === 401 || tm.status === 403, "HTTP " + tm.status);

    const ds = await api("POST", "/v1/datasources", { name: "metrics", type: "prometheus", config: { baseUrl: prom.url } });
    step("a data source", ds.status === 201, "HTTP " + ds.status);
    const si = await api("POST", "/v1/service-identities", { name: "alert-checks", purpose: "Checks the alert rules", purposeKind: "alert", scopes: ["query"], datasources: [ds.json?.id] });
    if (level !== "open") { // the interim level asks for a step-up that does not exist: the person is told so up front, nothing is half made
      step("at this level the first identity is refused up front, with the reason", si.status === 403 && si.json?.code === "step_up_required", `HTTP ${si.status} ${si.json?.code ?? ""}`);
      return { outcome: "refused-up-front", steps, roles, pids };
    }
    step("a service identity that may run queries on the data source", si.status === 200, "HTTP " + si.status);
    const grp = await api("POST", "/v1/alerting/groups", { name: "First checks", interval: "1m", identity: si.json?.id });
    step("an alert group", grp.status === 200, "HTTP " + grp.status);
    // `up` is 1 in the fake, so "up > 0" is a breach: a check that finds it proves the whole path ran as the identity
    const rule = await api("POST", "/v1/alerting/rules", { group: grp.json?.id, name: "Target is up", expr: { kind: "query", datasource: "metrics", query: "up", language: "promql" }, condition: { op: "gt", value: 0, reduce: "last" }, severity: "warning" });
    step("an alert rule (the data source named the way the Alerting page saves it)", rule.status === 200, "HTTP " + rule.status);
    const cur = (await api("GET", "/v1/alerting/groups/" + grp.json?.id)).json;
    const ap = await api("POST", `/v1/alerting/groups/${grp.json?.id}/approve`, { hash: cur?.hash });
    step("the group is approved", ap.status === 200, `HTTP ${ap.status} ${ap.json?.code ?? ""}`);
    const jobId = ap.json?.schedule?.jobId;
    step("the answer says the group is scheduled", ap.json?.schedule?.state === "scheduled" && !!jobId, ap.json?.schedule?.state);
    const job = (await api("GET", "/v1/jobs/" + jobId)).json;
    step("the evaluation job is approved and active", job?.state === "active", job?.state);
    const run = await api("POST", `/v1/jobs/${jobId}/runs`);
    step("the job is run now", run.status < 300, "HTTP " + run.status);
    let states = [];
    for (let i = 0; i < 100 && !states.includes("firing"); i++) {
      states = ((await api("GET", `/v1/alerting/rules/${rule.json?.id}/instances`)).json?.items ?? []).map((x) => x.state);
      if (!states.includes("firing")) await sleep(300);
    }
    step("a check happened and the alert fires", states.includes("firing"), states.join(",") || "no instance");
    const g2 = (await api("GET", "/v1/alerting/groups/" + grp.json?.id)).json;
    step("the group is still approved and scheduled afterwards", g2?.state === "active" && g2?.schedule?.state === "scheduled", `${g2?.state}/${g2?.schedule?.state}`);
    return { outcome: "checked", steps, roles, jobState: job?.state, instanceStates: states, pids };
  } finally {
    signals.removeListener("SIGINT", onSig);
    signals.removeListener("SIGTERM", onSig);
    try { await stopping; } catch { /* reported by the handler */ }
    await stopAll(false); // idempotent: whatever a signal that came early did not yet see
  }
}
