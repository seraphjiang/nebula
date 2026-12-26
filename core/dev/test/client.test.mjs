import { test } from "node:test";
import assert from "node:assert/strict";
import { Window } from "happy-dom";
import { createDevClient } from "../client.js";

class FakeES {
  static last;
  constructor(url) { this.url = url; this.l = {}; FakeES.last = this; }
  addEventListener(t, f) { (this.l[t] ||= []).push(f); }
  close() { this.closed = true; }
  emit(type, o = {}) { for (const f of this.l[type] ?? []) f({ data: JSON.stringify({ type, ...o }) }); }
}

function setup() {
  const w = new Window();
  const calls = [];
  const hooks = { reload: () => calls.push("reload"), reactivate: async (id) => { calls.push("reactivate:" + id); if (id === "bad") throw new Error("nope"); } };
  const c = createDevClient({ hooks, document: w.document, EventSource: FakeES });
  const sr = () => w.document.getElementById("nb-dev-overlay").shadowRoot;
  const overlay = () => sr().querySelector(".ov");
  return { w, c, calls, es: FakeES.last, sr, overlay, tick: () => new Promise((r) => setTimeout(r, 5)) };
}

test("a build error shows an overlay with the message as text, build-ok clears it", () => {
  const { es, overlay, sr } = setup();
  assert.equal(overlay().hidden, true);
  es.emit("build-error", { target: "ext:hello:web", message: "<img src=x onerror=alert(1)> error: unexpected token" });
  assert.equal(overlay().hidden, false);
  assert.equal(overlay().getAttribute("role"), "alert");
  assert.match(sr().querySelector("pre").textContent, /<img src=x onerror=alert\(1\)> error/);
  assert.equal(sr().querySelector("pre img"), null, "build output must never become markup");
  es.emit("build-error", { target: "server", message: "go build failed" });
  assert.match(sr().querySelector("h2").textContent, /2 builds failed/);
  es.emit("build-ok", { target: "ext:hello:web" });
  assert.equal(overlay().hidden, false, "one target is still broken");
  es.emit("build-ok", { target: "server" });
  assert.equal(overlay().hidden, true);
});

test("dismiss hides until the next error", () => {
  const { es, overlay, sr } = setup();
  es.emit("build-error", { target: "t", message: "m" });
  sr().querySelector("button").click();
  assert.equal(overlay().hidden, true);
  es.emit("build-error", { target: "t", message: "again" });
  assert.equal(overlay().hidden, false);
});

test("hot-swap re-activates the extension; a failed swap falls back to a reload", async () => {
  const { es, calls, tick } = setup();
  es.emit("hot-swap", { extension: "nebula.hello" });
  await tick();
  assert.deepEqual(calls, ["reactivate:nebula.hello"]);
  es.emit("hot-swap", { extension: "bad" });
  await tick();
  assert.deepEqual(calls, ["reactivate:nebula.hello", "reactivate:bad", "reload"]);
  es.emit("hot-swap", {});
  await tick();
  assert.equal(calls.at(-1), "reload", "no extension id: cannot swap, reload");
});

test("reload-shell and refresh-boot reload, but not into a broken build", async () => {
  const { es, calls, tick } = setup();
  es.emit("reload-shell");
  es.emit("refresh-boot");
  await tick();
  assert.deepEqual(calls, ["reload", "reload"]);
  calls.length = 0;
  es.emit("build-error", { target: "shell", message: "x" });
  es.emit("reload-shell");
  await tick();
  assert.deepEqual(calls, [], "must not reload while the build is broken");
  es.emit("build-ok", { target: "shell" });
  await tick();
  assert.deepEqual(calls, ["reload"], "the deferred reload happens once the build is fixed");
});

test("supervisor-stale shows a banner; close removes the overlay", () => {
  const { w, es, sr, c } = setup();
  es.emit("supervisor-stale", { message: "restart nebula dev" });
  assert.equal(sr().querySelector(".banner").hidden, false);
  assert.equal(sr().querySelector(".banner").textContent, "restart nebula dev");
  c.close();
  assert.equal(w.document.getElementById("nb-dev-overlay"), null);
  assert.equal(es.closed, true);
});

test("malformed events are ignored", () => {
  const { es, overlay } = setup();
  for (const f of es.l["build-error"]) f({ data: "{not json" });
  assert.equal(overlay().hidden, true);
});
