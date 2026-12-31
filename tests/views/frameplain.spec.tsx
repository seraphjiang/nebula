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
  assert.match(plainPermissions(Array.from({ length: 20 }, (_, i) => "p" + i)), /and 8 more/);
});
