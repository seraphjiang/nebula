// Log in per role and install/approve extensions through the real API. Logging in uses the test login endpoint
// (POST /_test/login), which exists only when the server runs in test mode on loopback.
export const ROLES = ["admin", "editor", "viewer"];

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

/**
 * Sign in as admin | editor | viewer in a tenant (default acme). Returns
 * { role, tenant, token, storageState, headers, call(method, path, body?) }; `call` returns the Response and adds the
 * Idempotency-Key header on writes.
 */
export async function loginAs(server, role = "admin", tenant = "acme") {
  if (!ROLES.includes(role)) throw new Error(`testkit: unknown role ${role}`);
  if (!server.testMode) throw new Error("testkit: loginAs needs a server in test mode");
  const res = await fetch(server.origin + "/_test/login", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ role, tenant }) });
  if (!res.ok) throw new Error(`testkit: test login as ${role} failed: HTTP ${res.status} ${(await res.text()).slice(0, 200)}`);
  const { token } = await res.json();
  const host = new URL(server.url).hostname;
  const storageState = { cookies: res.headers.getSetCookie().map((l) => parseSetCookie(l, host)), origins: [] };
  const headers = { Authorization: "Bearer " + token };
  const call = (method, path, body) => fetch(server.url + path, {
    method,
    headers: { ...headers, ...(body !== undefined ? { "Content-Type": "application/json" } : {}), ...(method !== "GET" ? { "Idempotency-Key": Math.random().toString(36).slice(2) } : {}) },
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  return { role, tenant, token, storageState, headers, call };
}

/**
 * Install an extension (it starts blocked) and approve it: policy default-on unless given, and grant: "requested"
 * (default, every permission it asks for), [] (none) or a list. Returns the extension as the API reports it.
 */
export async function installAndApprove(server, id, { policy = "default-on", grant = "requested", role = "admin", tenant = "acme" } = {}) {
  const who = await loginAs(server, role, tenant);
  let r = await who.call("POST", "/v1/extensions", { id, allowUnsigned: true });
  if (r.status !== 201) throw new Error(`testkit: install ${id}: ${r.status} ${await r.text()}`);
  const ext = await r.json().catch(() => ({}));
  let perms = grant;
  if (grant === "requested") {
    const cur = await (await who.call("GET", "/v1/extensions/" + id)).json();
    perms = cur.requestedPermissions ?? ext.requestedPermissions ?? [];
  }
  r = await who.call("PATCH", "/v1/extensions/" + id, { policy, grantPermissions: perms });
  if (r.status !== 200) throw new Error(`testkit: approve ${id}: ${r.status} ${await r.text()}`);
  return r.json();
}
