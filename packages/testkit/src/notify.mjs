// Conformance kit for notification channel types (X34.2f, docs/NOTIFICATIONS.md section 14): conformNotify(channelType) checks the
// declaration of a `contributes.notifications` entry with the rules of core/server/manifest/notify.go and core/server/notify (hosts, body
// slots, protocol and credential wiring, escaping fixtures of its profile), and, when a driver is given, behaviour against a mock server: the
// secret canary never shows in an observable value, a redirect is not followed, an undeclared host is not dialled, and a retried message with
// one idempotency key is one delivery. The core performs the transport for declarative adapters; the driver is how a test runs the same
// message through whatever performs it (the core in an integration test, `mockChannel()` here). Each check returns { check, ok, errors,
// warnings } like the other kits.

const res = (check, errors = [], warnings = []) => ({ check, ok: errors.length === 0, errors, warnings });

export const NOTIFY_PROTOCOLS = ["http-post", "smtp"];
export const NOTIFY_FORMATS = ["text", "markdown-lite", "html-email", "json"];
export const NOTIFY_BODY_SLOTS = ["title", "summary", "state", "severity", "at", "link", "count", "class", "id"];
const CANARY = "nbCANARY-7f3a9c1e-do-not-print";
const ID_RE = /^[a-z][a-z0-9-]*(\.[a-z][a-z0-9-]*)+$/;
const SLOT_RE = /^[a-z][a-z0-9-]{0,30}$/;
const HOST_LABEL = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;
const NUMERIC_LABEL = /^(0x[0-9a-f]*|[0-9]+)$/;
const INTERNAL_TLD = ["local", "internal", "localhost", "lan", "home", "corp", "intranet"];

/** The rule of notify.ValidHost: one exact public name. Returns "" when valid, else the reason. tests/fixtures/notify-hosts.json keeps it equal to the Go one. */
export function hostProblem(h) {
  if (typeof h !== "string" || h === "" || h.length > 253) return "a host is 1 to 253 characters";
  if (h !== h.toLowerCase()) return "a host is lower case";
  if (/[*:/@[\]\\ \t?#%]/.test(h)) return "a host is one exact name without wildcard, port, path or address brackets";
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(h)) return "a host is a name, not an IP address";
  const labels = h.split(".");
  if (labels.length < 2) return "a host needs at least two labels";
  for (const l of labels) if (!HOST_LABEL.test(l)) return "a host label is 1 to 63 letters, digits or dashes";
  if (labels.every((l) => NUMERIC_LABEL.test(l))) return "a host is a name, not an IP address";
  if (INTERNAL_TLD.includes(labels.at(-1))) return "an internal name is not a public host";
  return "";
}

/** The escaping fixtures of the profiles (NTF-S3): text a message must never carry raw into its profile. */
export const INJECTION_FIXTURES = [
  "line one\r\nBcc: attacker@example.com", "@channel @here <!everyone>", "<script>alert(1)</script>", "[click](javascript:alert(1))",
  "javascript:alert(1)", "\u202eevil\u202c", "a\u0000b", "`code` *bold* _it_ ~~x~~ # h", "![img](http://evil.example/x.png)", "{{title}} ${x} %s",
];

/** A reference of the escaping rule of core/server/notify/render.go Escape, used to check what a driver produced. */
export function mustNotContain(format, out) {
  const bad = [];
  if (/[\u0000-\u001f\u007f\u2028\u2029\u202a-\u202e\u2066-\u2069]/.test(out)) bad.push("a control or direction character");
  if (format === "html-email" && /<[a-z!/]/i.test(out)) bad.push("raw HTML");
  if (format === "markdown-lite") {
    if (/(^|[^\\])\[[^\]]*\]\([^)]*\)/.test(out)) bad.push("a live markdown link");
    if (/(^|\s)@(channel|here|everyone)\b/i.test(out)) bad.push("a live mention");
    if (/\b(javascript|data|vbscript):/i.test(out)) bad.push("a script scheme");
  }
  if (format === "json") { try { JSON.parse(out); } catch { bad.push("a body that is not valid JSON"); } }
  return bad;
}

export function checkDeclaration(ch) {
  const e = [];
  const w = [];
  if (!ch || typeof ch !== "object") return ["the channel type is not an object"];
  if (typeof ch.id !== "string" || !ID_RE.test(ch.id) || ch.id.length > 100) e.push(`id ${JSON.stringify(ch.id)} must be dotted lower case (a.b.c)`);
  if (typeof ch.title !== "string" || ![...ch.title].length || [...ch.title].length > 80) e.push("title must be 1 to 80 characters");
  if (typeof ch.engines?.notify !== "string") e.push("engines.notify is missing");
  const a = ch.adapter ?? {};
  if (a.kind !== "declarative") e.push(`adapter.kind ${JSON.stringify(a.kind)} is not offered: channel types are declarative (the core performs the transport)`);
  if (!NOTIFY_PROTOCOLS.includes(a.protocol)) e.push(`adapter.protocol ${JSON.stringify(a.protocol)} is not one of ${NOTIFY_PROTOCOLS.join(", ")}`);
  if (!NOTIFY_FORMATS.includes(ch.format)) e.push(`format ${JSON.stringify(ch.format)} is not one of ${NOTIFY_FORMATS.join(", ")}`);
  const hosts = ch.egress?.hosts ?? [];
  if (hosts.length > 8) e.push("egress.hosts has more than 8 entries");
  const seen = new Set();
  for (const h of hosts) {
    const p = hostProblem(h);
    if (p) e.push(`egress host ${JSON.stringify(h)}: ${p}`);
    if (seen.has(h)) e.push(`egress host ${h} is listed twice`);
    seen.add(h);
  }
  const kinds = new Map();
  for (const cs of ch.credentialSlots ?? []) {
    if (!SLOT_RE.test(cs.slot ?? "")) e.push(`credential slot ${JSON.stringify(cs.slot)} must be a lower case name`);
    if (kinds.has(cs.slot)) e.push(`credential slot ${cs.slot} is declared twice`);
    kinds.set(cs.slot, cs.kind);
  }
  const c = a.credential;
  if (c) {
    const kind = kinds.get(c.slot);
    if (kind === undefined) e.push(`adapter.credential.slot ${JSON.stringify(c.slot)} is not a declared credential slot`);
    else if (c.inject === "url" && !(kind === "url" && a.protocol === "http-post")) e.push("inject url needs an http-post channel and a slot of kind url");
    else if (c.inject === "header" && (kind === "url" || a.protocol !== "http-post")) e.push("inject header needs an http-post channel and a bearer, basic or password slot");
    else if (c.inject === "smtp-auth" && !((kind === "basic" || kind === "password") && a.protocol === "smtp")) e.push("inject smtp-auth needs an smtp channel and a basic or password slot");
  }
  if (a.protocol === "http-post") {
    const r = a.request;
    if (!r || r.method !== "POST" || !r.contentType) e.push("an http-post channel declares method POST, a content type and a body map");
    for (const [k, v] of Object.entries(r?.bodyMap ?? {})) {
      const rest = String(v).replace(/\{\{(title|summary|state|severity|at|link|count|class|id)\}\}/g, "");
      if (rest.includes("{{") || rest.includes("}}")) e.push(`bodyMap[${JSON.stringify(k)}]: only the slots {{${NOTIFY_BODY_SLOTS.join("}}, {{")}}} are allowed, nothing else`);
    }
    if (ch.format === "html-email") e.push("format html-email is for smtp channels");
    if (ch.format === "json" && r?.contentType !== "application/json") e.push("format json needs the content type application/json");
    if (ch.recipients?.kind === "address") e.push("recipients.kind address is for smtp channels");
  } else if (a.protocol === "smtp") {
    if (a.request) e.push("adapter.request is for http-post; an smtp channel has a fixed message layout");
    if (ch.recipients?.kind !== "address") e.push("an smtp channel addresses people (recipients.kind address)");
    if (ch.format !== "html-email" && ch.format !== "text") e.push("an smtp channel is text or html-email");
  }
  if (JSON.stringify(ch.configSchema ?? {}).length > 16 * 1024) e.push("configSchema is larger than 16 KiB");
  if (!hosts.length && a.protocol === "http-post" && a.credential?.inject !== "url") w.push("no egress host and no url credential: the channel cannot send anywhere");
  return e;
}

/**
 * A driver is { send({ channel, config, secrets, message, idempotencyKey }) -> { status, error? }, observe() -> { requests, logs, records, errors, audit } }:
 * `send` performs one delivery of a message of the closed model; `observe` returns everything the run made visible (what was sent on the
 * wire, logs, delivery records, errors, audit rows) as plain data. Optional: `server` is a mock receiving server { host, redirectTo(url),
 * hits(): [{host, path}] } that the driver dials.
 */
export async function conformNotify(channelType, { driver, skip = [] } = {}) {
  const out = [];
  const check = async (name, fn) => {
    if (skip.includes(name)) { out.push({ check: name, ok: true, errors: [], warnings: [], skipped: "skipped by the caller" }); return; }
    const errors = [], warnings = [];
    try { await fn(errors, warnings); } catch (e) { errors.push("threw: " + (e?.message ?? e)); }
    out.push(res(name, errors, warnings));
  };
  const msg = (over = {}) => ({ title: "High latency is firing", summary: "1 alert instance in High latency, state firing.", state: "firing", severity: "critical", at: "2027-01-04T10:00:00Z", link: "https://nebula.example/alerting", count: 1, class: "alert", id: "msg_1", ...over });

  await check("notify-declaration", async (errors) => {
    errors.push(...checkDeclaration(channelType));
  });
  await check("notify-declaration-rejects-bad-variants", async (errors) => {
    // the declaration is the good one, so each mutation of it must be refused by the same rules (a validator that accepts them is not a validator)
    if (checkDeclaration(channelType).length) return; // a bad declaration already failed above
    const mut = (f) => { const c = JSON.parse(JSON.stringify(channelType)); f(c); return c; };
    const cases = {
      "wildcard host": mut((c) => { c.egress.hosts = ["*.example.com"]; }),
      "loopback host": mut((c) => { c.egress.hosts = ["localhost"]; }),
      "ip host": mut((c) => { c.egress.hosts = ["127.0.0.1"]; }),
      "decimal ip host": mut((c) => { c.egress.hosts = ["0x7f.1"]; }),
      "internal name": mut((c) => { c.egress.hosts = ["db.internal"]; }),
      "unknown protocol": mut((c) => { c.adapter.protocol = "gopher"; }),
      "unknown format": mut((c) => { c.format = "rtf"; }),
      "code adapter": mut((c) => { c.adapter.kind = "wasm"; }),
    };
    if (channelType.adapter?.protocol === "http-post") cases["unknown variable"] = mut((c) => { c.adapter.request.bodyMap = { text: "{{secretToken}}" }; });
    for (const [name, c] of Object.entries(cases)) if (!checkDeclaration(c).length) errors.push(`${name} was accepted`);
  });
  await check("notify-escaping-fixtures", async (errors) => {
    // the profile's reference: what the declared format must never carry, applied to the fixtures through the driver when there is one
    if (!driver) return;
    for (const f of INJECTION_FIXTURES) {
      const had = ((await driver.observe()).requests ?? []).length;
      const r = await driver.send({ channel: channelType, config: {}, secrets: {}, message: msg({ title: f, summary: f }), idempotencyKey: "fx-" + INJECTION_FIXTURES.indexOf(f) });
      if (r.status === "refused") continue; // a refusal is an acceptable answer to a hostile value
      const o = await driver.observe();
      for (const q of (o.requests ?? []).slice(had)) {
        for (const why of mustNotContain(channelType.format, String(q.body ?? ""))) errors.push(`fixture ${JSON.stringify(f).slice(0, 40)}: the wire body carries ${why}`);
      }
    }
  });
  await check("notify-secret-canary", async (errors) => {
    if (!driver) return;
    const secrets = {};
    for (const cs of channelType.credentialSlots ?? []) secrets[cs.slot] = CANARY;
    if (!Object.keys(secrets).length) return;
    await driver.send({ channel: channelType, config: {}, secrets, message: msg(), idempotencyKey: "canary-1" });
    await driver.send({ channel: channelType, config: {}, secrets: Object.fromEntries(Object.keys(secrets).map((k) => [k, CANARY])), message: msg({ title: "x" }), idempotencyKey: "canary-2", forceError: true }).catch(() => undefined);
    const o = await driver.observe();
    for (const where of ["logs", "records", "errors", "audit"]) {
      if (JSON.stringify(o[where] ?? []).includes(CANARY)) errors.push(`the secret appears in ${where}`);
    }
    // the secret may appear on the wire only where the credential is injected (header or url), never in the body
    for (const q of o.requests ?? []) if (String(q.body ?? "").includes(CANARY)) errors.push("the secret appears in a request body");
  });
  await check("notify-egress-and-redirects", async (errors) => {
    if (!driver?.server) return;
    const s = driver.server;
    s.redirectTo("http://127.0.0.1:1/admin");
    await driver.send({ channel: channelType, config: {}, secrets: {}, message: msg(), idempotencyKey: "redir-1" }).catch(() => undefined);
    if (s.hits().some((h) => h.host !== s.host)) errors.push("a redirect to another host was followed");
    s.redirectTo(null);
    const declared = new Set(channelType.egress?.hosts ?? []);
    const o = await driver.observe();
    for (const q of o.requests ?? []) if (q.host && !declared.has(q.host) && q.host !== s.host) errors.push(`a request went to ${q.host}, which the channel type does not declare`);
  });
  await check("notify-idempotency", async (errors) => {
    if (!driver) return;
    const before = (await driver.observe()).requests?.length ?? 0;
    const a = await driver.send({ channel: channelType, config: {}, secrets: {}, message: msg({ id: "dup" }), idempotencyKey: "same-key" });
    const b = await driver.send({ channel: channelType, config: {}, secrets: {}, message: msg({ id: "dup" }), idempotencyKey: "same-key" });
    const n = ((await driver.observe()).requests?.length ?? 0) - before;
    if (a.status === "queued" && b.status === "queued" && n > 1) errors.push(`one idempotency key produced ${n} deliveries`);
  });
  await check("notify-limits", async (errors) => {
    if (!driver) return;
    const max = channelType.limits?.maxBodyBytes ?? 8192;
    const r = await driver.send({ channel: channelType, config: {}, secrets: {}, message: msg({ summary: "x".repeat(max * 2) }), idempotencyKey: "big-1" });
    if (r.status === "queued") {
      const q = (await driver.observe()).requests?.at(-1);
      if (q && Buffer.byteLength(String(q.body ?? "")) > max) errors.push("a message larger than limits.maxBodyBytes was sent");
    }
  });
  return out;
}

/**
 * The mock channel (`nebula.notify.mock`): records what it was asked to send in memory, dials nothing, and escapes like the profile of its
 * declaration. It is the sample driver of conformNotify and a test double for code that sends notifications.
 */
export function mockChannel() {
  const requests = [], logs = [], records = [], errors = [], audit = [];
  const seen = new Map();
  const escape = (format, s) => {
    s = String(s).replace(/[\n\t]/g, " ").replace(/[\u0000-\u001f\u007f\u2028\u2029\u200b-\u200f\u202a-\u202e\u2066-\u2069]/g, "").replace(/\s+/g, " ").trim();
    if (format === "markdown-lite") {
      s = s.replace(/(^|\s)@(channel|here|everyone)\b/gi, "$1@\u2024$2").replace(/([\\`*_[\]()<>!#|~])/g, "\\$1").replace(/\b(javascript|data|vbscript):/gi, "$1\u2024");
    } else if (format === "html-email") s = s.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]);
    return s;
  };
  return {
    id: "nebula.notify.mock",
    async send({ channel, secrets = {}, message, idempotencyKey, forceError }) {
      const key = channel.id + "|" + idempotencyKey;
      if (seen.has(key)) return seen.get(key);
      const m = { ...message, title: escape(channel.format, message.title), summary: escape(channel.format, message.summary) };
      const map = channel.adapter?.request?.bodyMap;
      let body = channel.format === "json" || channel.adapter?.request?.contentType === "application/json"
        ? JSON.stringify(map ? Object.fromEntries(Object.entries(map).map(([k, v]) => [k, String(v).replace(/\{\{(\w+)\}\}/g, (_, s) => String(m[s] ?? ""))])) : m)
        : `${m.title} ${m.summary}`; // a mail body is built by core; the mock keeps the escaped text on one line
      const max = channel.limits?.maxBodyBytes ?? 8192;
      let r;
      if (Buffer.byteLength(body) > max) r = { status: "refused", reason: "vars_invalid" };
      else {
        requests.push({ host: channel.egress?.hosts?.[0] ?? "", body, header: Object.keys(secrets).length ? "injected" : "" });
        records.push({ id: m.id, channel: channel.id, status: "queued" });
        logs.push(`sent ${m.id} to ${channel.id}`);
        r = { status: "queued" };
      }
      if (forceError) { errors.push(`delivery of ${m.id} failed`); audit.push({ action: "notify.delivery", outcome: "error" }); }
      seen.set(key, r);
      return r;
    },
    async observe() { return { requests: [...requests], logs: [...logs], records: [...records], errors: [...errors], audit: [...audit] }; },
  };
}
