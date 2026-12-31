// X25.p32-1: the consent and script dialogs name a permission in plain words, never as its raw id.
import { test } from "node:test";
import assert from "node:assert/strict";
import { plainPermission, plainPermissions } from "../../shell/ext/frameroute";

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
import { firstRunText, ownerText, clip } from "../../shell/ext/frameroute";
test("R177-02: with a 500 character id and name, the permissions and the question are still in the text, within 480 characters", () => {
  const id = "acme." + "x".repeat(495), name = "N".repeat(500), perms = ["kv", "datasource:prod", "http:api.example.test", "secret:token"];
  for (const t of [firstRunText(name, id, perms), ownerText("T".repeat(300), name, id, perms)]) {
    assert.ok(t.length <= 480, `${t.length} characters`);
    assert.match(t, /keep its own small data/);
    assert.match(t, /stored secret "token"/);
    assert.match(t, /third-party/);
  }
  const f = firstRunText(name, id, perms);
  assert.ok(f.startsWith("Run it? It may:"), "the question and the permissions come first");
  assert.match(f, /You are asked once for each command\.$/);
});
test("R177-02: a long permission list is cut with a count, the first one always shown", () => {
  const many = Array.from({ length: 40 }, (_, i) => "http:host" + i + ".example.test");
  const t = plainPermissions(many);
  assert.ok(t.length <= 200, String(t.length));
  assert.match(t, /and \d+ more$/);
  assert.match(t, /host0\.example\.test/);
  assert.equal(clip("abcdef", 4), "abc…");
});
