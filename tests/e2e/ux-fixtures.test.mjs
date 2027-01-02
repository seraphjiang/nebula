// X25.p47-3: the UX fixtures (scripts/ux-fixtures.mjs) really raise the two notice kinds the review had never seen, with no cloud and no real
// credential: notify.channel_no_recipients (an email channel whose last recipient was removed) and store.version_blocked (a newer version of an installed
// extension that a subscribed https center blocked). Also proves the relay records mail (plain and STARTTLS), that the center's throwaway certificate
// is trusted only where it was handed out, and that everything started is stopped. Needs Go; the browser part needs Chromium like the rest of this suite.
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { connect as tlsConnect } from "node:tls";
import { connect as netConnect } from "node:net";
import { request } from "node:https";
import { X509Certificate } from "node:crypto";
import { existsSync, readFileSync } from "node:fs";
import { startUxFixtures } from "../../scripts/lib/ux-fixtures-lib.mjs";
import { chromiumPath } from "../../scripts/lib/ux-env.mjs";
import { httpLogin } from "../harness/auth.mjs";

let f;
before(async () => { f = await startUxFixtures({ bin: process.env.NEBULA_BIN || process.env.NEBULA_UI_BIN }); }, { timeout: 240000 });
after(async () => { await f?.stop(); });

const alive = (pid) => { try { process.kill(pid, 0); return true; } catch { return false; } };

test("both notice kinds are in the notices list, in plain words, with a link", async () => {
  const { items } = await f.notices();
  const by = Object.fromEntries(items.map((n) => [n.kind, n]));
  assert.ok(by["notify.channel_no_recipients"], "no channel_no_recipients notice: " + JSON.stringify(items.map((n) => n.kind)));
  assert.ok(by["store.version_blocked"], "no version_blocked notice: " + JSON.stringify(items.map((n) => n.kind)));
  assert.match(by["notify.channel_no_recipients"].text + by["notify.channel_no_recipients"].title, /Ops mail/);
  assert.match(by["store.version_blocked"].text + by["store.version_blocked"].title, /acme\.reports 1\.1\.0/);
  for (const n of [by["notify.channel_no_recipients"], by["store.version_blocked"]]) assert.equal(n.resolved, false);
  assert.doesNotMatch(JSON.stringify(items), /withdrew this version/, "the reason stays in the audit log, not in the notice");
});

test("the blocked version is the newer one and the older is left alone", async () => {
  const r = await f.api("GET", "/v1/store/revocations");
  assert.equal(r.status, 200);
  const rows = r.json.items ?? r.json;
  assert.ok(JSON.stringify(rows).includes("1.1.0") && !JSON.stringify(rows).includes('"1.0.0"'), JSON.stringify(rows));
});

test("the center can lift the block again: unblocking lifts the block and its notice resolves", async () => {
  assert.equal(await f.fixtureCmd("unblock"), "ok");
  assert.equal((await f.api("POST", "/v1/store/revocations/refresh", {})).status, 200);
  const n = (await f.notices()).items.find((x) => x.kind === "store.version_blocked");
  assert.equal(n.resolved, true);
  await f.blockVersion(); // raise it again (the notice key is the same: it opens again)
  const again = (await f.notices()).items.find((x) => x.kind === "store.version_blocked");
  assert.equal(again.resolved, false);
});

test("the relay records mail, with and without STARTTLS", async () => {
  const ca = readFileSync(f.center.cert);
  const talk = (sock, script) => new Promise((res) => { let buf = ""; sock.on("data", (d) => { buf += d; }); sock.on("close", () => res(buf)); (async () => { for (const l of script) { await new Promise((r) => setTimeout(r, 60)); sock.write(l + "\r\n"); } })(); });
  const plain = netConnect({ host: f.smtp.host, port: f.smtp.port });
  await talk(plain, ["EHLO t", "MAIL FROM:<a@fixture.test>", "RCPT TO:<b@fixture.test>", "DATA", "Subject: plain\r\n\r\nhello\r\n.", "QUIT"]);
  const s = netConnect({ host: f.smtp.host, port: f.smtp.port });
  // read until the reply that ends the step (a final "NNN " line); one data event is not one reply under load, and starting TLS early gives "wrong version number"
  const reply = (sock, code) => new Promise((res) => { let buf = ""; const on = (d) => { buf += d; if (new RegExp("(^|\\r\\n)" + code + " [^\\r\\n]*\\r\\n$").test(buf)) { sock.off("data", on); res(buf); } }; sock.on("data", on); });
  await reply(s, "220");
  s.write("EHLO t\r\n"); await reply(s, "250");
  s.write("STARTTLS\r\n"); await reply(s, "220");
  const t = tlsConnect({ socket: s, ca, servername: "localhost" });
  await talk(t, ["EHLO t", "AUTH PLAIN AHVzZXIAcGFzcw==", "MAIL FROM:<a@fixture.test>", "RCPT TO:<c@fixture.test>", "DATA", "Subject: tls\r\n\r\nhello\r\n.", "QUIT"]);
  const mail = JSON.parse(await f.fixtureCmd("mail"));
  assert.deepEqual(mail.map((m) => m.to[0]), ["b@fixture.test", "c@fixture.test"]);
  assert.equal(mail[1].auth, true);
  assert.match(mail[0].data, /Subject: plain/);
});

test("the center answers https with the throwaway certificate only for a client that was given it", async () => {
  const get = (opts) => new Promise((res, rej) => request(f.center.url + "/index.json", opts, (r) => { r.resume(); r.on("end", () => res(r.statusCode)); }).on("error", rej).end());
  assert.equal(await get({ ca: readFileSync(f.center.cert) }), 200);
  await assert.rejects(get({}), /self.signed|unable to verify|certificate/i, "the system trusts nothing of ours");
  assert.ok(!existsSync("/etc/ssl/certs/" + f.center.cert.split("/").pop()));
});

test("in a real browser the Notices page shows both", { skip: !process.env.NEBULA_CHROMIUM && !chromiumPath() && "no Chromium found", timeout: 120000 }, async () => {
  const { chromium } = await import("@playwright/test");
  const { captureRoots } = await import("./lib.mjs");
  const browser = await chromium.launch({ executablePath: chromiumPath() });
  try {
    const { storageState } = await httpLogin(f.url, "admin", "acme", { user: f.user, password: f.password });
    const ctx = await browser.newContext({ baseURL: f.url, storageState, viewport: { width: 1440, height: 900 } });
    await captureRoots(ctx, { forceOpen: true }); // open shadow roots so the locators reach the page (the fixture server itself has nothing forced open)
    const page = await ctx.newPage();
    await page.goto(f.url + "/notices");
    await page.waitForSelector("html[data-ready]");
    await page.getByTestId("notices-page").waitFor();
    const kinds = await page.getByTestId("notice").evaluateAll((els) => els.map((e) => e.getAttribute("data-kind")));
    assert.ok(kinds.includes("notify.channel_no_recipients") && kinds.includes("store.version_blocked"), JSON.stringify(kinds));
    await ctx.close();
  } finally { await browser.close(); }
});

test("R199-02: the throwaway certificate is a leaf, not a CA, and the password is not exported into process.env", () => {
  const c = new X509Certificate(readFileSync(f.center.cert));
  assert.equal(c.ca, false, "a self-signed end-entity certificate is its own trust anchor; it must not be able to sign for other names");
  assert.ok(!/CA:TRUE|Certificate Sign/i.test(c.toString() + JSON.stringify(c.keyUsage ?? [])), "no CA basic constraint, no certSign key usage");
  assert.ok(c.checkHost("localhost") && c.checkIP("127.0.0.1"));
  assert.ok(!c.checkHost("example.com"));
  assert.ok(f.password.length >= 20 && !/^Fx-0\./.test(f.password));
  assert.notEqual(process.env.NEBULA_UI_PASSWORD_ADMIN, f.password);
  assert.notEqual(process.env.NEBULA_UI_USER_ADMIN, f.user);
});

test("stop ends exactly what was started and removes the certificate", async () => {
  const { server, fixtures } = f.pids, cert = f.center.cert;
  assert.ok(alive(server) && alive(fixtures));
  await f.stop();
  assert.ok(!alive(server) && !alive(fixtures));
  assert.ok(!existsSync(cert));
});
