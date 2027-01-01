// Logging in without a browser. Produces a Playwright storageState file per (role, tenant, target), so tests start
// logged in. Credential sources, first match wins:
//   1. a bearer token:      NEBULA_UI_TOKEN_<ROLE> or NEBULA_UI_TOKEN          (remote targets, service accounts)
//   2. user and password:   NEBULA_UI_USER_<ROLE>/NEBULA_UI_PASSWORD_<ROLE> or NEBULA_UI_USER/NEBULA_UI_PASSWORD
//   3. the test login:      POST /_test/login, used when the harness started the server itself, or when
//                           NEBULA_UI_TEST_LOGIN=1 for a target that runs in test mode (loopback or a tunnel to it)
// Secrets come from the environment only and are never written into reports (the token sidecar sits in reports/ui-state,
// which is git ignored; CI uploads reports/ui-artifacts and the JUnit files, not ui-state).
import { mkdirSync, writeFileSync, existsSync, readFileSync, renameSync } from "node:fs";
import { join } from "node:path";
import { createHash } from "node:crypto";
import { stateDir, remoteBase } from "./env.mjs";

const envFor = (role, name) => process.env[`${name}_${role.toUpperCase()}`] || process.env[name] || "";

/** How a role will authenticate against this target: "token" | "password" | "testlogin" | null (no credential). */
export function credentialKind(role) {
  if (envFor(role, "NEBULA_UI_TOKEN")) return "token";
  if (envFor(role, "NEBULA_UI_USER") && envFor(role, "NEBULA_UI_PASSWORD")) return "password";
  if (!remoteBase() || process.env.NEBULA_UI_TEST_LOGIN === "1") return "testlogin";
  return null;
}

function parseSetCookie(line, host) {
  const [pair, ...attrs] = line.split(";").map((s) => s.trim());
  const i = pair.indexOf("=");
  const c = { name: pair.slice(0, i), value: pair.slice(i + 1), domain: host, path: "/", expires: -1, httpOnly: false, secure: false, sameSite: "Lax" };
  for (const a of attrs) {
    const [k, v = ""] = a.split("=");
    const key = k.toLowerCase();
    if (key === "path") c.path = v;
    else if (key === "httponly") c.httpOnly = true;
    else if (key === "secure") c.secure = true;
    else if (key === "samesite") c.sameSite = v[0].toUpperCase() + v.slice(1).toLowerCase();
    else if (key === "max-age" && Number(v) > 0) c.expires = Math.floor(Date.now() / 1000) + Number(v);
  }
  return c;
}

/** Log in over HTTP (optional creds {user, password} instead of the environment) and return { storageState, token }. Throws with a readable message on refusal. */
export async function httpLogin(base, role, tenant, creds) {
  const host = new URL(base).hostname;
  const kind = creds?.user && creds?.password ? "password" : credentialKind(role); // R199-02: explicit credentials need no process.env
  if (!kind) throw new Error(`no credential for role "${role}" on ${base} (set NEBULA_UI_TOKEN[_${role.toUpperCase()}], NEBULA_UI_USER/NEBULA_UI_PASSWORD or NEBULA_UI_TEST_LOGIN=1)`);
  if (kind === "token") return { storageState: { cookies: [], origins: [] }, token: envFor(role, "NEBULA_UI_TOKEN") };
  const origin = new URL(base).origin;
  const res = kind === "password"
    ? await fetch(base + "/auth/login", { method: "POST", headers: { "Content-Type": "application/json", Origin: origin }, body: JSON.stringify({ username: creds?.user ?? envFor(role, "NEBULA_UI_USER"), password: creds?.password ?? envFor(role, "NEBULA_UI_PASSWORD") }) })
    : await fetch(base + "/_test/login", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ role, tenant }) });
  if (!res.ok) throw new Error(`${kind} login as ${role} failed: HTTP ${res.status} ${(await res.text()).slice(0, 200)}`);
  const body = await res.json().catch(() => ({}));
  const cookies = res.headers.getSetCookie().map((l) => parseSetCookie(l, host));
  return { storageState: { cookies, origins: [] }, token: kind === "testlogin" ? body.token : "" };
}

export const stateFile = (base, role, tenant) =>
  join(stateDir, "auth", createHash("sha1").update(base).digest("hex").slice(0, 8), `${role}-${tenant}.json`);

/** Ensure the storageState (and token sidecar) for a role and tenant exist; returns their paths. */
export async function ensureState(base, role, tenant) {
  const file = stateFile(base, role, tenant);
  if (!existsSync(file)) {
    const { storageState, token } = await httpLogin(base, role, tenant);
    mkdirSync(join(file, ".."), { recursive: true });
    // token sidecar first: parallel workers treat the existence of `file` as "state is complete"
    writeFileSync(file + ".token", token, { mode: 0o600 });
    writeFileSync(file + ".tmp" + process.pid, JSON.stringify(storageState), { mode: 0o600 });
    renameSync(file + ".tmp" + process.pid, file); // atomic: a parallel worker never reads a half written state file
  }
  return { file, token: readFileSync(file + ".token", "utf8") };
}
