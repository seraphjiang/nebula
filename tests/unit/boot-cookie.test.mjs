// R44-02: the /ext/ bearer cookie. The shell asks the server to set it (HttpOnly), bounds the fallback it writes itself, clears it
// when there is no token, and warns when another tab replaced it. Static checks on shell/boot.js; the server side is
// core/server/httpapi/extasset_security_test.go.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const src = readFileSync(new URL("../../shell/boot.js", import.meta.url), "utf8");

test("boot.js has the server mint the /ext/ cookie and never writes an unbounded one", () => {
  assert.match(src, /\/ext\/_session/);
  for (const line of src.split("\n").filter((l) => l.includes("document.cookie") && l.includes("nebula_ext_token"))) {
    assert.match(line, /Max-Age=" \+ MAXAGE|Max-Age=\d+/, "a script-written /ext/ cookie must carry Max-Age: " + line.trim());
  }
  assert.match(src, /MAXAGE = 8 \* 60 \* 60/);
});

test("boot.js clears the cookie without a token and tells tabs apart without storing the token", () => {
  assert.match(src, /method: "DELETE"/);
  assert.match(src, /addEventListener\("storage"/);
  assert.doesNotMatch(src, /localStorage\.setItem\([^)]*token\)/, "the token itself never goes to localStorage");
  assert.match(src, /extCookieReady\.then\(function \(\) \{ return fetch\(base \+ "\/v1\/boot"/, "boot waits for the cookie before extension modules can load");
});
