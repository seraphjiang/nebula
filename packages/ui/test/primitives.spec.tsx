import { test } from "node:test";
import assert from "node:assert/strict";
import { useState } from "preact/hooks";
import { Button, Checkbox, Radio, Input, Select, Dialog, Tabs, Badge, Card, Tooltip, ToastProvider, useToast, DataTable, Panel, windowRange } from "../src/index.js";
import { CommandPalette, fieldsFromSchema } from "../src/palette.js";
import { mountShadow, click, key, type, fire, act } from "./harness.js";

test("Button: variants, disabled blocks click", async () => {
  let n = 0;
  const m = await mountShadow(<><Button onClick={() => n++}>A</Button><Button variant="danger" disabled onClick={() => n += 10}>B</Button></>);
  const [a, b] = m.qa("button");
  assert.ok(b.classList.contains("nb-btn-danger"));
  await click(a); await click(b);
  assert.equal(n, 1);
  m.unmount();
});

test("Input/Select: label association, error wiring", async () => {
  const m = await mountShadow(<><Input label="Name" error="Required" /><Select label="Kind" options={[{ value: "a", label: "A" }, { value: "b", label: "B" }]} /></>);
  const input = m.q<HTMLInputElement>("input");
  assert.equal(m.q("label").getAttribute("for"), input.id);
  assert.equal(input.getAttribute("aria-invalid"), "true");
  const desc = m.shadow.getElementById(input.getAttribute("aria-describedby")!);
  assert.equal(desc?.textContent, "Required");
  assert.equal(m.qa("option").length, 2);
  m.unmount();
});

test("Dialog: ARIA, focus in, Tab trap, Escape, backdrop, focus restore", async () => {
  let closed = 0;
  function App() {
    const [open, setOpen] = useState(false);
    return <><Button id="opener" onClick={() => setOpen(true)}>Open</Button>
      <Dialog open={open} onClose={() => { closed++; setOpen(false); }} title="Confirm" description="Sure?" actions={<><Button id="c1">Cancel</Button><Button id="c2">OK</Button></>} /></>;
  }
  const m = await mountShadow(<App />);
  assert.equal(m.q('[role="dialog"]'), null);
  const opener = m.q("#opener"); opener.focus(); await click(opener);
  const d = m.q('[role="dialog"]');
  assert.equal(d.getAttribute("aria-modal"), "true");
  assert.equal(m.shadow.getElementById(d.getAttribute("aria-labelledby")!)?.textContent, "Confirm");
  assert.equal(m.shadow.activeElement?.id, "c1");
  m.q("#c2").focus();
  await key(d, "Tab");
  assert.equal(m.shadow.activeElement?.id, "c1", "Tab from last wraps to first");
  await key(d, "Tab", { shiftKey: true });
  assert.equal(m.shadow.activeElement?.id, "c2", "Shift+Tab from first wraps to last");
  await key(d, "Escape");
  assert.equal(closed, 1);
  assert.equal(m.q('[role="dialog"]'), null);
  assert.equal(m.shadow.activeElement?.id, "opener", "focus restored");
  m.unmount();
});

test("Tabs: roving tabindex, arrow keys, panel switches", async () => {
  const m = await mountShadow(<Tabs label="t" tabs={[{ id: "a", label: "A", content: "pa" }, { id: "b", label: "B", content: "pb" }, { id: "c", label: "C", content: "pc", disabled: true }]} />);
  const tabs = () => m.qa('[role="tab"]');
  assert.deepEqual(tabs().map((t) => t.getAttribute("aria-selected")), ["true", "false", "false"]);
  assert.deepEqual(tabs().map((t) => t.getAttribute("tabindex")), ["0", "-1", "-1"]);
  assert.equal(m.q('[role="tabpanel"]').textContent, "pa");
  await key(m.q('[role="tablist"]'), "ArrowRight");
  assert.equal(m.q('[role="tabpanel"]').textContent, "pb");
  await key(m.q('[role="tablist"]'), "ArrowRight"); // skips disabled, wraps
  assert.equal(m.q('[role="tabpanel"]').textContent, "pa");
  assert.equal(m.q('[role="tabpanel"]').getAttribute("aria-labelledby"), tabs()[0].id);
  m.unmount();
});

test("Tabs: an id with quotes and brackets does not break the selector (R197-04)", async () => {
  const odd = 'a"] [x=\'y\'] b\\';
  const errs: unknown[] = [];
  const onErr = (e: unknown) => errs.push(e);
  process.on("uncaughtException", onErr);
  const m = await mountShadow(<Tabs label="t" tabs={[{ id: odd, label: "Odd", content: "po" }, { id: "b", label: "B", content: "pb" }]} />);
  await new Promise((r) => setTimeout(r, 10));
  await key(m.q('[role="tablist"]'), "ArrowRight");
  await key(m.q('[role="tablist"]'), "ArrowLeft"); // back onto the odd id: the arrow path looks it up as well
  await new Promise((r) => setTimeout(r, 10));
  process.off("uncaughtException", onErr);
  assert.deepEqual(errs, [], "no SyntaxError from the selector");
  assert.equal(m.q('[role="tabpanel"]').textContent, "po");
  m.unmount();
});

test("Badge and Card render content", async () => {
  const m = await mountShadow(<Card title="T" actions={<Badge tone="success">ok</Badge>}>body</Card>);
  assert.ok(m.q(".nb-badge-success"));
  assert.equal(m.q(".nb-card-body").textContent, "body");
  m.unmount();
});

test("Tooltip: shown on focus, describedby, hidden on blur", async () => {
  const m = await mountShadow(<Tooltip text="Help"><button>?</button></Tooltip>);
  assert.equal(m.q('[role="tooltip"]'), null);
  await fire(m.q("button"), "focusin");
  const tip = m.q('[role="tooltip"]');
  assert.equal(tip.textContent, "Help");
  assert.equal(m.q("[aria-describedby]").getAttribute("aria-describedby"), tip.id);
  await fire(m.q("button"), "focusout");
  assert.equal(m.q('[role="tooltip"]'), null);
  m.unmount();
});

test("Toast: appears in live region, dismiss and auto-expire", async () => {
  function Fire() { const t = useToast(); return <button id="go" onClick={() => { t.toast({ title: "Saved", durationMs: 20 }); t.toast({ title: "Bad", variant: "error", durationMs: 0 }); }}>go</button>; }
  const m = await mountShadow(<ToastProvider><Fire /></ToastProvider>);
  assert.equal(m.q('[role="region"]').getAttribute("aria-live"), "polite");
  await click(m.q("#go"));
  assert.equal(m.qa(".nb-toast").length, 2);
  assert.equal(m.q('[role="alert"]').textContent?.includes("Bad"), true);
  await act(() => new Promise<void>((r) => setTimeout(r, 60)));
  assert.equal(m.qa(".nb-toast").length, 1, "timed toast expired");
  await click(m.q('[aria-label="Dismiss"]'));
  assert.equal(m.qa(".nb-toast").length, 0);
  m.unmount();
});

test("CommandPalette: filter, arrow nav, Enter runs and closes", async () => {
  const ran: string[] = []; let closed = 0;
  const cmds = [{ id: "a", label: "Open dashboard", run: () => ran.push("a") }, { id: "b", label: "Open settings", run: () => ran.push("b") }, { id: "c", label: "Quit", run: () => ran.push("c") }];
  const m = await mountShadow(<CommandPalette open commands={cmds} onClose={() => closed++} />);
  const input = m.q<HTMLInputElement>('[role="combobox"]');
  assert.equal(m.qa('[role="option"]').length, 3);
  await type(input, "open");
  assert.equal(m.qa('[role="option"]').length, 2);
  await key(input, "ArrowDown");
  assert.equal(input.getAttribute("aria-activedescendant"), m.qa('[role="option"]')[1].id);
  assert.equal(m.qa('[role="option"]')[1].getAttribute("aria-selected"), "true");
  await key(input, "Enter");
  assert.deepEqual(ran, ["b"]); assert.equal(closed, 1);
  await type(input, "zzz");
  assert.equal(m.q('[role="status"]').textContent, "No results");
  m.unmount();
});

test("windowRange maths", () => {
  const v = { rowHeight: 10, height: 100, overscan: 2 };
  assert.deepEqual(windowRange(1000, v, 0), { start: 0, end: 12, padTop: 0, padBottom: 9880 });
  const w = windowRange(1000, v, 500);
  assert.deepEqual([w.start, w.end, w.padTop], [48, 62, 480]);
  assert.equal(windowRange(5, v, 0).end, 5);
  assert.equal(windowRange(0, v, 0).padBottom, 0);
});

test("DataTable: sorts client-side with aria-sort, selection", async () => {
  const rows = [{ id: "1", n: "b", v: 2 }, { id: "2", n: "a", v: 3 }, { id: "3", n: "c", v: 1 }];
  let sel = "";
  const m = await mountShadow(<DataTable caption="things" rows={rows} rowKey={(r) => r.id} onSelect={(r) => sel = r.id}
    columns={[{ key: "n", header: "Name", sortable: true }, { key: "v", header: "Val", sortable: true }]} />);
  const names = () => m.qa("tbody tr").map((r) => r.querySelector("td")!.textContent);
  assert.deepEqual(names(), ["b", "a", "c"]);
  await click(m.q("th button"));
  assert.deepEqual(names(), ["a", "b", "c"]);
  assert.equal(m.q("th").getAttribute("aria-sort"), "ascending");
  await click(m.q("th button"));
  assert.deepEqual(names(), ["c", "b", "a"]);
  await click(m.qa("tbody tr")[0]);
  assert.equal(sel, "3");
  m.unmount();
});

test("DataTable virtualised: renders a window of 10k rows and follows scroll", async () => {
  const rows = Array.from({ length: 10000 }, (_, i) => ({ id: String(i), n: `row${i}` }));
  const m = await mountShadow(<DataTable caption="big" rows={rows} rowKey={(r) => r.id} columns={[{ key: "n", header: "N" }]} virtual={{ rowHeight: 20, height: 200, overscan: 3 }} />);
  const first = () => m.qa("tbody tr:not(.nb-dt-spacer) td")[0].textContent;
  assert.ok(m.qa("tbody tr").length < 30, "only a window is in the DOM");
  assert.equal(first(), "row0");
  const sc = m.q("[data-testid=dt-scroll]");
  Object.defineProperty(sc, "scrollTop", { value: 4000, configurable: true });
  await fire(sc, "scroll");
  assert.equal(first(), "row197"); // 4000/20 - overscan 3
  assert.ok(m.q(".nb-dt-spacer td").getAttribute("style")!.includes("3940px"));
  m.unmount();
});

test("Panel: loading, error, empty and content states", async () => {
  const m = await mountShadow(<><Panel title="L" loading /><Panel title="E" error="boom" /><Panel title="M" empty /><Panel title="C"><svg id="chart" /></Panel></>);
  const ps = m.qa("section");
  assert.equal(ps[0].getAttribute("aria-busy"), "true");
  assert.equal(ps[1].querySelector('[role="alert"]')!.textContent, "boom");
  assert.equal(ps[2].textContent!.includes("No data"), true);
  assert.ok(ps[3].querySelector("#chart"));
  m.unmount();
});

test("R27-03 palette forms: secret-like string properties become masked, redacted, non-autofilled inputs and are dropped after the run", async () => {
  const f = fieldsFromSchema({ type: "object", properties: {
    plain: { type: "string" }, pw: { type: "string", format: "password" }, wo: { type: "string", writeOnly: true }, apiToken: { type: "string" }, n: { type: "integer" },
  } })!;
  assert.deepEqual(f.map((x) => [x.name, !!x.secret]), [["plain", false], ["pw", true], ["wo", true], ["apiToken", true], ["n", false]]);
  const ran: unknown[] = [];
  const m = await mountShadow(<CommandPalette open commands={[{ id: "c", label: "Cmd", fields: f, run: (i) => { ran.push(i); } }]} onClose={() => {}} />);
  await key(m.q('[role="combobox"]'), "Enter");
  const input = (n: string) => m.q<HTMLInputElement>(`input[id$="-f-${n}"]`);
  assert.equal(input("plain").type, "text");
  assert.equal(input("plain").hasAttribute("data-nebula-redact"), false);
  for (const n of ["pw", "wo", "apiToken"]) {
    assert.equal(input(n).type, "password", n);
    assert.equal(input(n).getAttribute("autocomplete"), "new-password", n);
    assert.ok(input(n).hasAttribute("data-nebula-redact"), n);
  }
  await type(input("pw"), "hunter2");
  await fire(m.q("form"), "submit");
  await act(() => new Promise<void>((r) => setTimeout(r, 20)));
  assert.equal((ran[0] as { pw: string }).pw, "hunter2", "the command still receives the value");
  assert.equal(input("pw").value, "", "the secret does not stay in the field state");
  m.unmount();
});

test("Checkbox and Radio: kit-drawn inputs with label and description wiring, change events, disabled state", async () => {
  let c = false, r = "a";
  const m = await mountShadow(<>
    <Checkbox label="Logs" description="OpenTelemetry log records" data-testid="cb" checked={c} onChange={(e) => { c = (e.currentTarget as HTMLInputElement).checked; }} />
    <Radio name="mode" label="Deterministic" checked={r === "a"} data-testid="ra" onChange={() => { r = "a"; }} />
    <Radio name="mode" label="Random" description="New seed each time" data-testid="rb" onChange={() => { r = "b"; }} />
    <Checkbox label="Metrics" disabled data-testid="off" />
  </>);
  const cb = m.q<HTMLInputElement>('[data-testid="cb"]');
  assert.equal(cb.type, "checkbox");
  assert.ok(cb.classList.contains("nb-checkbox"));
  assert.equal(m.q('[data-testid="ra"]').className, "nb-radio");
  assert.equal(m.shadow.getElementById(cb.getAttribute("aria-describedby")!)?.textContent, "OpenTelemetry log records");
  assert.equal(m.q('[data-testid="ra"]').getAttribute("aria-describedby"), null, "no description, no describedby");
  assert.equal(m.q("label").getAttribute("for"), cb.id, "the label is bound to its input");
  cb.checked = true; await fire(cb, "change"); // a synthetic click does not toggle in happy-dom
  assert.equal(c, true);
  await fire(m.q('[data-testid="rb"]'), "change");
  assert.equal(r, "b");
  assert.ok(m.q('[data-testid="off"]').closest("label")!.classList.contains("nb-choice-off"));
  assert.equal((m.q('[data-testid="off"]') as HTMLInputElement).disabled, true);
  m.unmount();
});
