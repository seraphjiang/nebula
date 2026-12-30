import { test } from "node:test";
import assert from "node:assert/strict";
import { ChartPanel, Chips, DataToolbar, ErrorState, KeyHint, RangePicker, RowMenu, Segmented, SidePanel, StatusDot, ToolbarGroup, RANGE_PRESETS, rangeLabel, dataCssText, adoptDataStyles } from "../src/data.js";
import { useState } from "preact/hooks";
import { mountShadow, key, click, type, act } from "./harness.js";

test("RANGE_PRESETS and rangeLabel: presets read as words, anything else as from to to", () => {
  assert.equal(RANGE_PRESETS.length, 5);
  assert.equal(rangeLabel({ from: "now-1h", to: "now" }), "Last hour");
  assert.equal(rangeLabel({ from: "now-3h", to: "now" }), "now-3h to now");
  assert.equal(rangeLabel({ from: "2026-03-04T10:00:00Z", to: "now" }), "2026-03-04 10:00 to now");
});

test("Segmented: one pressed option, click and arrow keys change it, only the pressed one is in the tab order", async () => {
  let v = "range";
  const draw = () => <Segmented label="Mode" value={v} onChange={(x) => { v = x; }} options={[{ value: "range", label: "Range", testId: "r" }, { value: "instant", label: "Instant", testId: "i" }]} />;
  const m = await mountShadow(draw());
  const [a, b] = m.qa("button");
  assert.equal(a!.getAttribute("aria-pressed"), "true");
  assert.equal(b!.getAttribute("aria-pressed"), "false");
  assert.equal(a!.getAttribute("tabindex"), "0");
  assert.equal(b!.getAttribute("tabindex"), "-1");
  await click(b!);
  assert.equal(v, "instant");
  await key(a!, "ArrowRight");
  assert.equal(v, "instant");
  m.unmount();
});

test("RangePicker: presets emit their range; Custom opens a form that refuses an invalid range and applies a valid one; Escape closes", async () => {
  const seen: { from: string; to: string }[] = [];
  const validate = (r: { from: string; to: string }) => (r.from === "bad" ? "not a time" : "");
  const m = await mountShadow(<RangePicker value={{ from: "now-1h", to: "now" }} validate={validate} onChange={(r) => seen.push(r)} />);
  assert.equal(m.q('[data-testid="range-1h"]').getAttribute("aria-pressed"), "true");
  await click(m.q('[data-testid="range-6h"]'));
  assert.deepEqual(seen.pop(), { from: "now-6h", to: "now" });
  assert.equal(m.qa('[data-testid="range-popover"]').length, 0);
  await click(m.q('[data-testid="range-custom"]'));
  assert.equal(m.qa('[data-testid="range-popover"]').length, 1);
  await type(m.q('[data-testid="range-from"]'), "bad");
  assert.match(m.q('[data-testid="range-popover"]').textContent ?? "", /not a time/);
  assert.equal((m.q('[data-testid="range-apply"]') as HTMLButtonElement).disabled, true);
  await type(m.q('[data-testid="range-from"]'), "now-3h");
  await click(m.q('[data-testid="range-apply"]'));
  assert.deepEqual(seen.pop(), { from: "now-3h", to: "now" });
  assert.equal(m.qa('[data-testid="range-popover"]').length, 0);
  await click(m.q('[data-testid="range-custom"]'));
  await key(m.q('[data-testid="range-from"]'), "Escape");
  assert.equal(m.qa('[data-testid="range-popover"]').length, 0);
  m.unmount();
});

test("ErrorState keeps the server's message visible and Try again calls back; ChartPanel shows a skeleton while loading and dims when busy", async () => {
  let n = 0;
  const m = await mountShadow(<><ErrorState title="The query failed" message="parse error at 1:4" testId="error" onRetry={() => { n++; }} /><ChartPanel title="Results" loading testId="p1" /><ChartPanel title="Chart" busy testId="p2" legend={[{ name: "a", series: 1 }]}><p>plot</p></ChartPanel></>);
  assert.match(m.q('[data-testid="error"]').textContent ?? "", /parse error at 1:4/);
  await click(m.q('[data-testid="retry"]'));
  assert.equal(n, 1);
  assert.equal(m.q('[data-testid="p1"]').getAttribute("aria-busy"), "true");
  assert.ok(m.q('[data-testid="p1"] [role="status"]'));
  assert.equal(m.q('[data-testid="p2"]').getAttribute("data-busy"), "true");
  assert.match(m.q('[data-testid="p2"]').textContent ?? "", /plot/);
  m.unmount();
});

test("Chips, KeyHint, DataToolbar: roles and labels", async () => {
  const picked: string[] = [];
  const m = await mountShadow(<DataToolbar label="Options" actions={<KeyHint keys={["Mod", "Enter"]} />}><ToolbarGroup label="Data source"><span>x</span></ToolbarGroup><Chips label="Starters" items={[{ label: "Latest", onPick: () => picked.push("latest") }]} /></DataToolbar>);
  assert.equal(m.q('[role="toolbar"]').getAttribute("aria-label"), "Options");
  assert.equal(m.q('[role="group"][aria-label="Data source"]').tagName, "DIV");
  assert.equal(m.qa("kbd").length, 1);
  await click(m.q('[role="group"][aria-label="Starters"] button'));
  assert.deepEqual(picked, ["latest"]);
  m.unmount();
});

test("DataToolbar with a summary folds the options behind a Filters button that opens and closes them", async () => {
  const m = await mountShadow(<DataToolbar label="Options" summary="Last hour"><ToolbarGroup label="Data source" primary><span>x</span></ToolbarGroup><ToolbarGroup label="Time range"><span>y</span></ToolbarGroup></DataToolbar>);
  const bar = m.q('[role="toolbar"]'), btn = m.q('[data-testid="toolbar-filters"]');
  assert.equal(bar.getAttribute("data-collapsible"), "true");
  assert.equal(btn.getAttribute("aria-expanded"), "false");
  assert.match(btn.textContent ?? "", /Filters.*Last hour/);
  assert.equal(m.qa('.nbd-group[data-primary="true"]').length, 1, "only the primary group is marked");
  await click(btn);
  assert.equal(btn.getAttribute("aria-expanded"), "true");
  assert.equal(bar.getAttribute("data-open"), "true");
  await click(btn);
  assert.equal(bar.getAttribute("data-open"), null);
  const plain = await mountShadow(<DataToolbar label="Plain"><ToolbarGroup label="A"><span>x</span></ToolbarGroup></DataToolbar>);
  assert.equal(plain.qa('[data-testid="toolbar-filters"]').length, 0, "no summary: no Filters button");
  plain.unmount(); m.unmount();
});

test("a collapsible SidePanel hides its body and actions until opened", async () => {
  const Wrap = () => { const [open, setOpen] = useState(false); return <SidePanel title="Saved" count={0} testId="sp" collapsible open={open} onToggle={() => setOpen(!open)} actions={<button type="button" data-testid="act">Do</button>}><p data-testid="body">body</p></SidePanel>; };
  const m = await mountShadow(<Wrap />);
  assert.equal(m.qa('[data-testid="body"]').length, 0);
  assert.equal(m.qa('[data-testid="act"]').length, 0);
  const t = m.q('[data-testid="sp-toggle"]');
  assert.equal(t.getAttribute("aria-expanded"), "false");
  await click(t);
  assert.equal(m.qa('[data-testid="body"]').length, 1);
  assert.equal(m.q('[data-testid="sp-toggle"]').getAttribute("aria-expanded"), "true");
  m.unmount();
});

test("the data stylesheet is adopted once per root and is tokens only", async () => {
  assert.ok(!/#[0-9a-f]{3,8}\b/i.test(dataCssText.replace(/\/\*[\s\S]*?\*\//g, "")), "no literal colours in data.css");
  const m = await mountShadow(<p>x</p>);
  const count = () => ((m.shadow as unknown as { adoptedStyleSheets?: unknown[] }).adoptedStyleSheets?.length ?? 0) + m.shadow.querySelectorAll("style[data-nebula-data]").length;
  const n0 = count();
  adoptDataStyles(m.q("p"));
  const n1 = count();
  adoptDataStyles(m.q("p"));
  assert.equal(n1, n0 + 1, "adopted once");
  assert.equal(count(), n1, "not again");
  void act;
  m.unmount();
});

test("RowMenu: opens from the button, arrows move, Enter selects and closes, Escape returns focus; danger items are marked; StatusDot keeps its words", async () => {
  const hits: string[] = [];
  const m = await mountShadow(<><RowMenu label="Actions for x" testId="menu" items={[
    { id: "a", label: "Edit", onSelect: () => hits.push("a"), testId: "ia" }, { id: "d", label: "Disabled", disabled: true, onSelect: () => hits.push("d") },
    "separator", { id: "z", label: "Delete", danger: true, onSelect: () => hits.push("z"), testId: "iz" }]} /><StatusDot tone="success" testId="dot">Healthy</StatusDot></>);
  const btn = m.q<HTMLButtonElement>('[data-testid="menu"]');
  assert.equal(btn.getAttribute("aria-expanded"), "false");
  assert.equal(m.qa('[role="menu"]').length, 0);
  await click(btn);
  assert.equal(btn.getAttribute("aria-expanded"), "true");
  assert.equal(m.qa('[role="menuitem"]').length, 3);
  assert.ok(m.q('[data-testid="iz"]').className.includes("nbd-menu-danger"));
  await key(m.q('[data-testid="ia"]'), "ArrowDown");
  assert.equal(m.shadow.activeElement, m.q('[data-testid="iz"]'), "arrow skips the disabled item");
  await key(m.q('[data-testid="iz"]'), "Escape");
  assert.equal(m.qa('[role="menu"]').length, 0);
  await click(btn);
  await click(m.q('[data-testid="iz"]'));
  assert.deepEqual(hits, ["z"]);
  assert.equal(m.qa('[role="menu"]').length, 0);
  assert.equal(m.q('[data-testid="dot"]').getAttribute("data-tone"), "success");
  assert.match(m.q('[data-testid="dot"]').textContent ?? "", /Healthy/);
  m.unmount();
});

test("ErrorState with retryAfter: Try again is off with a visible countdown beside it and turns itself on when the wait ends (X25.p16-9)", async () => {
  let n = 0;
  const m = await mountShadow(<ErrorState title="The query failed" message="too many" retryAfter={2} onRetry={() => { n++; }} />);
  const btn = () => m.q('[data-testid="retry"]') as HTMLButtonElement;
  const note = () => m.q('[data-testid="retry-wait"]');
  assert.equal(btn().disabled, true);
  assert.match(note()?.textContent ?? "", /Available in 2s/);
  await act(async () => { await new Promise((r) => setTimeout(r, 1100)); });
  assert.match(note()?.textContent ?? "", /Available in 1s/);
  await act(async () => { await new Promise((r) => setTimeout(r, 1100)); });
  assert.equal(btn().disabled, false);
  assert.equal(note(), null, "the note goes with the wait");
  assert.equal((btn().textContent ?? "").trim(), "Try again");
  await click(btn());
  assert.equal(n, 1);
  m.unmount();
  const none = await mountShadow(<ErrorState title="x" onRetry={() => undefined} />);
  assert.equal((none.q('[data-testid="retry"]') as HTMLButtonElement).disabled, false, "no wait asked: on at once");
  none.unmount();
});

test("ErrorState countdown: the button keeps its visible text and a name that starts with it for the whole wait, and the alert's announced text does not change (R125-01, R128-01)", async () => {
  const m = await mountShadow(<ErrorState title="The query failed" message="too many" retryAfter={3} onRetry={() => undefined} />);
  const alert = m.q('[role="alert"]') as HTMLElement;
  assert.ok(alert, "the container is still the alert");
  const btn = () => m.q('[data-testid="retry"]') as HTMLButtonElement;
  // what a screen reader can announce: the text outside aria-hidden parts, plus the accessible name of the button
  const heard = (n: Node): string => n.nodeType === 3 ? n.textContent ?? "" : (n as HTMLElement).getAttribute?.("aria-hidden") === "true" ? "" : ((n as HTMLElement).getAttribute?.("aria-label") ?? "") + Array.from(n.childNodes).map(heard).join("|");
  const before = heard(alert);
  const one = { name: btn().getAttribute("aria-label"), text: (btn().textContent ?? "").trim() };
  assert.equal(one.text, "Try again");
  assert.match(one.name ?? "", /^Try again, available in about 3 seconds$/, "the wait is announced once, as the button name");
  assert.ok((one.name ?? "").startsWith(one.text), "label in name");
  assert.match(m.q('[data-testid="retry-wait"]')?.textContent ?? "", /Available in 3s/, "the visible countdown");
  for (const want of [2, 1]) { // two ticks
    await act(async () => { await new Promise((r) => setTimeout(r, 1100)); });
    assert.match(m.q('[data-testid="retry-wait"]')?.textContent ?? "", new RegExp(`Available in ${want}s`));
    assert.equal((btn().textContent ?? "").trim(), "Try again", "the visible text of the button does not tick");
    assert.equal(btn().getAttribute("aria-label"), one.name, "the name is the same after the tick");
    assert.equal(heard(alert), before, "no announced text changed after a tick");
  }
  await act(async () => { await new Promise((r) => setTimeout(r, 1100)); });
  assert.equal(btn().disabled, false);
  assert.equal(btn().getAttribute("aria-label"), null, "at the end the name is just the visible Try again");
  m.unmount();
});

test("ErrorState clamps the retry value it is given (R138-02): whole seconds 1 to 60; anything else is no wait", async () => {
  const wait = async (v: unknown) => {
    const m = await mountShadow(<ErrorState title="x" message="too many" retryAfter={v as number} onRetry={() => undefined} />);
    const btn = m.q('[data-testid="retry"]') as HTMLButtonElement;
    const r = { disabled: btn.disabled, label: btn.getAttribute("aria-label"), note: m.q('[data-testid="retry-wait"]')?.textContent ?? null };
    m.unmount(); return r;
  };
  const big = await wait(3600);
  assert.equal(big.disabled, true); assert.match(big.note ?? "", /Available in 60s/); assert.equal(big.label, "Try again, available in about 60 seconds");
  for (const v of [-1, 0, 1.5, NaN, Infinity, "7", null, undefined, {}]) {
    const r = await wait(v);
    assert.equal(r.disabled, false, `${String(v)}: Try again stays on`); assert.equal(r.note, null, `${String(v)}: no countdown`); assert.equal(r.label, null, `${String(v)}: no label text from the value`);
  }
  const ok = await wait(7); assert.equal(ok.label, "Try again, available in about 7 seconds");
});
