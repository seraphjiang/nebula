// The command registry (shell/automation/commands.ts) and the page context builder, without a browser.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createCommands, CommandError, type CommandSpec } from "../../shell/automation/commands";
import { summarize, toScriptJSON } from "../../shell/automation/context";
import { doc } from "./harness";

const spec = (o: Partial<CommandSpec> & { id: string }): CommandSpec => ({ description: "d", input: { type: "object", additionalProperties: false, properties: { n: { type: "integer", maximum: 5 } } }, run: (i) => ({ got: i }), ...o });
const mk = (scopes: string[] | undefined, enabled = true, extra: Record<string, unknown> = {}) => {
  const seen: { id: string; ok: boolean; error?: string }[] = [];
  const c = createCommands({ scopes, automation: () => enabled, onAutomation: (e) => seen.push(e), ...extra });
  return { c, seen };
};
const code = async (p: Promise<unknown>) => { try { await p; return "ok"; } catch (e) { assert.ok(e instanceof CommandError, String(e)); return e.code; } };

test("a registered command runs through the UI path and the automation path with the same validation", async () => {
  const { c } = mk(["read"]);
  c.register(spec({ id: "demo.run" }));
  assert.deepEqual(await c.ui("demo.run", { n: 3 }), { got: { n: 3 } });
  assert.deepEqual(await c.automation("demo.run", { n: 3 }), { got: { n: 3 } });
  for (const run of [c.ui, c.automation]) {
    assert.equal(await code(run("demo.run", { n: 9 })), "invalid_input");
    assert.equal(await code(run("demo.run", { extra: 1 })), "invalid_input");
    assert.equal(await code(run("demo.nope", {})), "unknown_command");
  }
  assert.equal(await code(c.automation("demo.run", [1] as never)), "invalid_input");
});

test("scopes: a command that needs a scope the user lacks is refused on both paths; admin implies every scope; unknown scopes fail closed", async () => {
  const { c } = mk(["read"]);
  c.register(spec({ id: "demo.admin", scope: "admin" }));
  assert.equal(await code(c.ui("demo.admin", {})), "forbidden");
  assert.equal(await code(c.automation("demo.admin", {})), "forbidden");
  assert.deepEqual(c.all().map((x) => [x.id, x.allowed]), [["demo.admin", false]]);
  assert.deepEqual(c.runnable(), [], "a command the user may not run is not offered");
  const a = mk(["admin"]); a.c.register(spec({ id: "demo.admin", scope: "query" }));
  assert.equal(await code(a.c.automation("demo.admin", {})), "ok");
  // unknown scopes fail closed for commands that need one; scope-less commands still run
  const u = mk(undefined); u.c.register(spec({ id: "demo.admin", scope: "admin" })); u.c.register(spec({ id: "demo.open" }));
  assert.equal(await code(u.c.automation("demo.admin", {})), "forbidden");
  assert.equal(await code(u.c.ui("demo.admin", {})), "forbidden");
  assert.equal(await code(u.c.automation("demo.open", {})), "ok");
  assert.deepEqual(u.c.all().map((x) => [x.id, x.allowed, x.reason]), [["demo.admin", false, "scopes unknown"], ["demo.open", true, undefined]]);
});

test("a server refusal (403) while running becomes forbidden for automation; a click keeps the original error", async () => {
  const { c } = mk(["admin"]);
  const err = Object.assign(new Error("denied by server"), { status: 403 });
  c.register(spec({ id: "demo.srv", run: () => { throw err; } }));
  assert.equal(await code(c.automation("demo.srv", {})), "forbidden");
  await assert.rejects(c.ui("demo.srv", {}), (e) => e === err);
});

test("destructive commands from automation wait for a person; confirm:true from a script does not approve them", async () => {
  const asked: string[] = [];
  let answer = false;
  const mkc = (extra: Record<string, unknown> = {}) => {
    const c = createCommands({ scopes: ["admin"], automation: () => true, confirm: async (r) => { asked.push(r.id); return answer; }, ...extra });
    let ran = 0;
    c.register(spec({ id: "demo.delete", destructive: true, run: () => { ran++; } }));
    return { c, ran: () => ran };
  };
  const { c, ran } = mkc();
  assert.equal(await code(c.automation("demo.delete", {})), "confirm_declined");
  assert.equal(await code(c.automation("demo.delete", {}, { confirm: true })), "confirm_declined", "a caller asserted confirm is not an approval");
  assert.equal(await code(c.automation("demo.delete", { confirm: true } as never)), "invalid_input", "confirm is not an input field either");
  assert.equal(ran(), 0);
  assert.deepEqual(asked, ["demo.delete", "demo.delete"], "the person was asked both times");
  answer = true;
  assert.equal(await code(c.automation("demo.delete", {})), "ok");
  assert.equal(ran(), 1);
  assert.equal(await code(c.ui("demo.delete", {})), "ok", "a click is its own confirmation");
  assert.equal(asked.length, 3, "a click does not ask");
  // no dialog available: refused
  const n = createCommands({ scopes: ["admin"], automation: () => true });
  n.register(spec({ id: "demo.delete", destructive: true }));
  assert.equal(await code(n.automation("demo.delete", {}, { confirm: true })), "confirm_required");
});

test("only the test-mode flag lets confirm:true pre-approve", async () => {
  let asked = 0, ran = 0;
  const c = createCommands({ scopes: ["admin"], automation: () => true, autoConfirm: () => true, confirm: async () => { asked++; return false; } });
  c.register(spec({ id: "demo.delete", destructive: true, run: () => { ran++; } }));
  assert.equal(await code(c.automation("demo.delete", {}, { confirm: true })), "ok");
  assert.equal([asked, ran].join(), "0,1");
  assert.equal(await code(c.automation("demo.delete", {})), "confirm_declined", "without confirm:true the person is still asked");
});

test("automation switched off: scripted calls are refused, clicks still work, nothing is run or reported as a run", async () => {
  const { c, seen } = mk(["admin"], false);
  let ran = 0;
  c.register(spec({ id: "demo.run", run: () => { ran++; } }));
  assert.equal(await code(c.automation("demo.run", {})), "automation_disabled");
  assert.equal(ran, 0);
  assert.equal(await code(c.ui("demo.run", {})), "ok");
  assert.deepEqual(seen.map((s) => s.error), ["automation_disabled"]);
  assert.deepEqual(c.history().map((h) => [h.source, h.ok]), [["automation", false], ["ui", true]]);
});

test("unavailable commands are hidden from runnable() and refused", async () => {
  const { c } = mk(["admin"]);
  c.register(spec({ id: "demo.panel", available: () => "no panel here" }));
  assert.deepEqual(c.runnable(), []);
  assert.equal(c.all()[0].reason, "no panel here");
  assert.equal(await code(c.automation("demo.panel", {})), "unavailable");
});

test("rate limit: more than the allowance per minute is refused, and the window slides", async () => {
  let t = 0;
  const { c } = mk(["admin"], true, { ratePerMinute: 3, now: () => t });
  c.register(spec({ id: "demo.run" }));
  for (let i = 0; i < 3; i++) assert.equal(await code(c.automation("demo.run", {})), "ok");
  assert.equal(await code(c.automation("demo.run", {})), "rate_limited");
  assert.equal(await code(c.ui("demo.run", {})), "ok", "clicks are never rate limited");
  t = 61_000;
  assert.equal(await code(c.automation("demo.run", {})), "ok");
});

test("ids must look like area.verb and a disposed command is gone", async () => {
  const { c } = mk(["admin"]);
  assert.throws(() => c.register(spec({ id: "nodots" })), /area\.verb/);
  const d = c.register(spec({ id: "demo.tmp" }));
  d.dispose();
  assert.equal(await code(c.ui("demo.tmp", {})), "unknown_command");
});

test("page context: credential fields are redacted, whatever their type", () => {
  const host = doc.createElement("div");
  host.innerHTML = `<input name="apiToken" value="tok-123"><input id="client_secret" value="s3"><input value="a" aria-label="Access key"><input value="b" autocomplete="off" name="x">
    <div data-nebula-redact><input name="plain" value="hidden-by-container"><textarea name="t">dsn://user:pw@h</textarea></div>
    <input type="password" value="pw"><input name="query" value="visible-ok"><input name="username" value="alice">`;
  doc.body.append(host);
  (globalThis as { CSS?: unknown }).CSS ??= { escape: (s: string) => s };
  const v = summarize(host);
  const json = JSON.stringify(v);
  for (const secret of ["tok-123", "s3", "hidden-by-container", "dsn://user:pw@h", '"pw"']) assert.ok(!json.includes(secret), "leaked " + secret);
  assert.ok(json.includes("visible-ok") && json.includes("alice"), "ordinary fields still show their value");
  assert.equal(v.controls.filter((c) => c.redacted).length, 6);
  host.remove();
});

test("page context: controls, tables and alerts are summarised with names, test ids and bounded text; hidden parts are left out", () => {
  const host = doc.createElement("div");
  host.innerHTML = `<h1>Extensions</h1><button data-testid="go" data-nebula-command="nav.go" aria-label="Go home">x</button>
    <button disabled>Nope</button><div hidden><button>Hidden</button></div>
    <label for="q">Search</label><input id="q" value="abc"><input type="password" value="secret">
    <input type="checkbox" role="switch" aria-label="On" checked>
    <table><caption>Rows</caption><thead><tr><th>Name</th></tr></thead><tbody>${"<tr><td>r</td></tr>".repeat(30)}</tbody></table>
    <div role="alert">${"long ".repeat(100)}</div>`;
  doc.body.append(host);
  (globalThis as { CSS?: unknown }).CSS ??= { escape: (s: string) => s };
  const v = summarize(host);
  assert.deepEqual(v.headings, ["Extensions"]);
  assert.deepEqual(v.controls.find((c) => c.testid === "go"), { testid: "go", role: "button", name: "Go home", command: "nav.go" });
  assert.ok(v.controls.some((c) => c.name === "Nope" && c.disabled));
  assert.ok(!v.controls.some((c) => c.name === "Hidden"));
  assert.equal(v.controls.find((c) => c.name === "Search")!.value, "abc");
  assert.equal(v.controls.find((c) => c.role === "textbox" && c.value === undefined)?.value, undefined, "a password field never reports its value");
  assert.equal(v.controls.find((c) => c.role === "switch")!.checked, true);
  assert.equal(v.tables[0].rowCount, 30);
  assert.equal(v.tables[0].rows.length, 10);
  assert.ok(v.alerts[0].length <= 200);
  host.remove();
});

test("the context block cannot be broken out of with </script>", () => {
  const s = toScriptJSON({ text: "</script><img src=x onerror=alert(1)>", ls: "\u2028" });
  assert.ok(!s.includes("</script"));
  assert.deepEqual(JSON.parse(s), { text: "</script><img src=x onerror=alert(1)>", ls: "\u2028" });
});
