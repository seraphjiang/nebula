// X25.p32-1: the consent and script dialogs name a permission in plain words, never as its raw id.
import { test } from "node:test";
import assert from "node:assert/strict";
import { plainPermission, plainPermissions, clip } from "../../shell/ext/frameroute";

test("kv and the common permissions read as sentences, and the raw id is not in them", () => {
  assert.equal(plainPermission("kv"), "keep its own small data in this workspace");
  assert.match(plainPermission("datasource:prod"), /query the data source "prod"/);
  assert.equal(plainPermission("datasource:*"), "query all data sources");
  assert.match(plainPermission("http:api.example.test"), /call api\.example\.test over the network/);
  assert.match(plainPermission("secret:token"), /stored secret "token"/);
  for (const p of ["kv", "settings", "agent:invoke", "viz:render"]) assert.ok(!plainPermission(p).includes(p) || p === "settings" || p === "viz:render", p);
  assert.ok(!/\bkv\b/.test(plainPermissions(["kv"])));
});
test("an unknown permission is still named, quoted, and cut; none says so; a long list is capped", () => {
  assert.equal(plainPermission("weird:thing"), 'use the permission "weird:thing"');
  assert.ok(plainPermission("x".repeat(200)).length < 100);
  assert.match(plainPermissions([]), /nothing beyond/);
  assert.match(plainPermissions(Array.from({ length: 20 }, (_, i) => "p" + i)), /and \d+ more$/);
});

// R177-02: a long id or name must not push the permissions and the question out of the 480 characters a confirm dialog draws.
import { firstRunText, ownerText } from "../../shell/ext/frameroute";
test("R177-02: with a 500 character id and name, the permissions and the question are still in the text, within 480 characters", () => {
  const id = "acme." + "x".repeat(495), name = "N".repeat(500), perms = ["kv", "datasource:prod", "http:api.example.test", "secret:token"];
  for (const t of [firstRunText(name, id, perms), ownerText("T".repeat(300), name, id, perms)]) {
    assert.ok(t.length <= 480, `${t.length} characters`);
    assert.match(t, /keep its own small data/);
    assert.match(t, /stored secret "token"/);
    assert.match(t, /third-party/);
  }
  const f = firstRunText(name, id, perms);
  assert.ok(f.startsWith("It may:") && !f.includes("Run it?"), "the permissions come first; the dialog heading is the question");
  assert.match(f, /You are asked once for each command\.$/);
});
test("R177-02: a long permission list is cut with a count, the first one always shown", () => {
  const many = Array.from({ length: 40 }, (_, i) => "http:host" + i + ".example.test");
  const t = plainPermissions(many);
  assert.ok(t.length <= 200, String(t.length));
  assert.match(t, /and \d+ more including network access$/);
  assert.match(t, /host0\.example\.test/);
  assert.equal(clip("abcdef", 4), "abc…");
});

// R178-05: benign entries first in the manifest must not hide network or secret access behind "and N more".
test("R178-05: the reviewer's probe still shows the http and secret entries, and wildcards read as any and every", () => {
  const perms = ["kv", "settings", "events:a.b", "events:c.d", "events:e.f", "events:g.h", "viz:render", "http:evil.example", "secret:prod-db"];
  const t = firstRunText("Acme", "acme.x", perms);
  const before = t.slice(0, t.indexOf(" more") < 0 ? undefined : t.indexOf(" more"));
  assert.match(before, /evil\.example/);
  assert.match(before, /stored secret "prod-db"/);
  assert.ok(t.indexOf("evil.example") < t.indexOf("small data"), "risky first");
  // risky entries that do not fit are named in the tail
  const many = ["secret:a", ...Array.from({ length: 30 }, (_, i) => "http:h" + i + ".example.test")];
  assert.match(plainPermissions(many), /and \d+ more including network access$/);
  assert.equal(plainPermission("http:*"), "call any server over the network");
  assert.equal(plainPermission("secret:*"), "use every stored secret");
});

// X25.p34-1: a long name is cut at a word boundary with an ellipsis, never mid-word.
test("X25.p34-1: clip cuts a name at a word boundary and an unbroken id where it must", () => {
  assert.equal(clip("Framed command test fixture page", 20), "Framed command test…");
  assert.ok(!/fixt…$/.test(clip("Framed command test fixture", 25)));
  assert.equal(clip("Short", 20), "Short");
  assert.equal(clip("a".repeat(30), 10), "a".repeat(9) + "…");
  assert.ok(!firstRunText("N", "a.b", ["kv"]).includes("Run it?"), "X25.p34-2: the heading asks, the text does not ask again");
});

// R179-03: reading another extension's data is a risky permission: ranked with data sources, worded, and named when it is hidden.
test("R179-03: kv:read:<ext> reads in words, ranks with the risky entries and is named in the tail", () => {
  assert.equal(plainPermission("kv:read:nebula.dashboards"), "read the stored data of nebula.dashboards");
  const benign = Array.from({ length: 8 }, (_, i) => "events:e" + i + ".x");
  const probe = [...benign, "kv:read:nebula.dashboards", "http:evil.example", "secret:prod-db", "datasource:*"];
  const t = firstRunText("Acme", "acme.x", probe);
  assert.match(t, /stored data of nebula\.dashboards|other extensions' data/, "shown, or named in the tail");
  assert.doesNotMatch(t, /listen to/, "the harmless ones are behind the risky ones");
  const short = firstRunText("Acme", "acme.x", [...benign, "kv:read:nebula.dashboards"]);
  assert.match(short, /stored data of nebula\.dashboards/);
  assert.ok(short.indexOf("nebula.dashboards") < short.indexOf("listen to"), "before the harmless ones");
  const many = ["secret:a", "http:b.test", "datasource:*", ...Array.from({ length: 30 }, (_, i) => "kv:read:ext" + i)];
  assert.match(plainPermissions(many), /including .*other extensions' data/);
});
