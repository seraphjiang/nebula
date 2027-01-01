import { test } from "node:test";
import assert from "node:assert/strict";
import { useState } from "preact/hooks";
import { ChatPanel, ToolCallCard, ApprovalPrompt, Citation, StreamingText, foldEvents, type StreamEntry } from "../src/index.js";
import { mountShadow, click, type, fire } from "./harness.js";

test("foldEvents: chunks merge, tool_result joins its call, shapes follow AgentEvent", () => {
  const items = foldEvents([
    { type: "user", text: "hi" },
    { type: "message", text: "Hel" }, { type: "message", text: "lo" },
    { type: "tool_call", id: "t1", name: "query", input: { q: 1 } },
    { type: "tool_call", id: "t2", name: "other", input: {} },
    { type: "tool_result", id: "t2", error: { message: "nope" } },
    { type: "tool_result", id: "t1", output: [1] },
    { type: "ui_block", component: "chart", props: { a: 1 } },
    { type: "approval_request", approvalId: "a1", action: "delete", diff: "-x" },
    { type: "done", usage: { tokens: 5 } },
  ]);
  assert.deepEqual(items.map((i) => i.kind), ["user", "agent", "tool", "tool", "block", "approval", "done"]);
  assert.equal((items[1] as { text: string }).text, "Hello");
  assert.equal((items[2] as { status: string }).status, "ok");
  assert.equal((items[3] as { status: string }).status, "error");
});

test("StreamingText: caret only while streaming, renders text not HTML, citations resolve", async () => {
  const m = await mountShadow(<><StreamingText text="<b>x</b> see [1] and [9]" streaming sources={[{ id: 1, title: "Doc", url: "https://e.x/d" }]} /></>);
  assert.ok(m.q("[data-testid=caret]"));
  assert.equal(m.q("b"), null, "no HTML injection");
  assert.ok(m.q(".nb-stream").textContent!.includes("<b>x</b>"));
  const a = m.q<HTMLAnchorElement>(".nb-cite a");
  assert.equal(a.getAttribute("href"), "https://e.x/d");
  assert.equal(a.getAttribute("rel"), "noopener noreferrer");
  assert.ok(m.q(".nb-stream").textContent!.includes("[9]"), "unknown marker left as text");
  assert.equal(m.qa(".nb-cite").length, 1);
  m.unmount();
  const m2 = await mountShadow(<StreamingText text="done" />);
  assert.equal(m2.q("[data-testid=caret]"), null);
  m2.unmount();
});

test("Citation refuses javascript: URLs", async () => {
  const m = await mountShadow(<Citation source={{ id: 1, title: "x", url: "javascript:alert(1)" }} />);
  assert.equal(m.q("a"), null);
  assert.ok(m.q(".nb-cite button"));
  m.unmount();
});

test("ToolCallCard: status states, error expanded", async () => {
  const m = await mountShadow(<><ToolCallCard name="run" input={{ a: 1 }} status="running" /><ToolCallCard name="run" input={1} status="ok" output={{ rows: 2 }} /><ToolCallCard name="run" input={1} status="error" error={{ message: "denied" }} /></>);
  const cards = m.qa("details");
  assert.equal(cards[0].querySelector("pre[aria-label=Output]"), null);
  assert.ok(cards[1].querySelector("pre[aria-label=Output]")!.textContent!.includes('"rows": 2'));
  assert.equal(cards[2].hasAttribute("open"), true);
  assert.equal(cards[2].querySelector('[role="alert"]')!.textContent, "denied");
  m.unmount();
});

test("ApprovalPrompt: decide callback; resolved state hides buttons", async () => {
  const got: string[] = [];
  const m = await mountShadow(<ApprovalPrompt approvalId="a1" action="delete_dashboard" diff="- old\n+ new" onDecide={(id, d) => got.push(`${id}:${d}`)} />);
  const [ok, no] = m.qa("button");
  await click(no); await click(ok);
  assert.deepEqual(got, ["a1:denied", "a1:approved"]);
  m.unmount();
  const m2 = await mountShadow(<ApprovalPrompt approvalId="a1" action="x" decision="approved" />);
  assert.equal(m2.qa("button").length, 0);
  assert.equal(m2.q(".nb-badge").textContent, "approved");
  m2.unmount();
});

test("ChatPanel: send flow, stream rendering, approval wiring, custom ui_block", async () => {
  const sent: string[] = []; const decided: string[] = [];
  const events: StreamEntry[] = [
    { type: "user", text: "q" }, { type: "message", text: "Working" }, { type: "tool_call", id: "1", name: "search", input: {} },
    { type: "ui_block", component: "stat", props: { v: 42 } }, { type: "ui_block", component: "mystery", props: {} },
    { type: "approval_request", approvalId: "ap", action: "write" },
  ];
  const m = await mountShadow(<ChatPanel events={events} streaming={false} onSend={(t) => sent.push(t)} onDecide={(id, d) => decided.push(id + d)}
    blocks={{ stat: (p) => <b id="stat">{(p as { v: number }).v}</b> }} />);
  assert.equal(m.q('[role="log"]').getAttribute("aria-label"), "Conversation");
  assert.equal(m.q(".nb-msg-user").textContent, "q");
  assert.equal(m.q("#stat").textContent, "42");
  assert.ok(m.qa("details").some((d) => d.textContent!.includes("ui:mystery")), "unknown block falls back");
  assert.ok(m.q("[data-status=running]"));
  const send = m.qa("form button")[0] as HTMLButtonElement;
  assert.equal(send.disabled, true, "empty input disables send");
  await type(m.q('textarea[aria-label="Message"]'), "  hello ");
  await fire(m.q("form"), "submit");
  assert.deepEqual(sent, ["hello"]);
  assert.equal(m.q<HTMLTextAreaElement>('textarea[aria-label="Message"]').value, "", "cleared after send");
  await click(m.qa(".nb-approval button")[0]);
  assert.deepEqual(decided, ["apapproved"]);
  m.unmount();
});

test("ChatPanel: blocks sending while streaming and shows caret on last agent message", async () => {
  const sent: string[] = [];
  const m = await mountShadow(<ChatPanel events={[{ type: "message", text: "abc" }]} streaming onSend={(t) => sent.push(t)} />);
  assert.ok(m.q("[data-testid=caret]"));
  await type(m.q('textarea[aria-label="Message"]'), "x");
  await fire(m.q("form"), "submit");
  assert.deepEqual(sent, []);
  m.unmount();
});

test("ChatPanel live: appending stream events re-renders", async () => {
  let push!: (e: StreamEntry) => void;
  function App() { const [ev, set] = useState<StreamEntry[]>([]); push = (e) => set((l) => [...l, e]); return <ChatPanel events={ev} onSend={() => {}} />; }
  const m = await mountShadow(<App />);
  const { act } = await import("./harness.js");
  await act(() => push({ type: "message", text: "a" })); await act(() => push({ type: "message", text: "b" }));
  assert.equal(m.qa(".nb-msg-agent").length, 1);
  assert.equal(m.q(".nb-msg-agent").textContent, "ab");
  m.unmount();
});

test("ChatPanel: renderApproval replaces the default approval card", async () => {
  const m = await mountShadow(<ChatPanel events={[{ type: "approval_request", approvalId: "a1", action: "doIt", diff: { x: 1 } }]} onSend={() => {}}
    renderApproval={(it) => <div data-testid="custom">custom {it.approvalId} {it.action}</div>} />);
  assert.match(m.q('[data-testid="custom"]').textContent ?? "", /custom a1 doIt/);
  assert.equal(m.qa(".nb-approval").length, 0, "default card not rendered");
  m.unmount();
});

// R196-01: a block name and an approval id come from the model / server. Names every object inherits must not select a function.
const PROTO_NAMES = [...Object.getOwnPropertyNames(Object.prototype), "__proto__"];

test("ChatPanel: inherited property names as block component or approval id draw the plain fallback, never throw (R196-01)", async () => {
  for (const name of PROTO_NAMES) {
    const events: StreamEntry[] = [
      { type: "ui_block", id: "b1", component: name, props: { a: 1 } },
      { type: "approval_request", approvalId: name, action: "act" },
      { type: "ui_block", id: "b2", component: "good", props: { a: 2 } },
    ];
    const m = await mountShadow(<ChatPanel events={events} onSend={() => {}} blocks={{ good: () => <b data-testid="good">ok</b> }} decisions={{}} />);
    assert.ok(m.q("[data-testid=good]"), `valid block after ${name} is drawn`);
    assert.ok(m.qa(".nb-tool").length >= 1 || m.host.shadowRoot!.textContent!.includes(`ui:${name}`), `${name}: falls back to the tool card`);
    assert.equal(m.qa(".nb-approval").length, 1);
    assert.equal(m.q(".nb-approval").getAttribute("data-decision"), null, `${name}: an inherited key is not a decision`);
    m.unmount();
  }
});

test("ChatPanel: a block renderer that throws is replaced by a plain note and the chat stays alive (R196-01)", async () => {
  const events: StreamEntry[] = [
    { type: "ui_block", id: "b1", component: "bad", props: {} },
    { type: "message", text: "after" },
    { type: "ui_block", id: "b2", component: "good", props: {} },
  ];
  const m = await mountShadow(<ChatPanel events={events} onSend={() => {}} blocks={{ bad: () => { throw new Error("boom"); }, good: () => <b data-testid="good">ok</b> }} />);
  assert.ok(m.q("[data-testid=good]"));
  assert.ok(m.q(".nb-stream"), "the message after the bad block is drawn");
  assert.ok(m.q("[data-testid=block-error]"));
  assert.ok(m.q("[data-testid=block-error]").textContent!.includes("bad"));
  m.unmount();
});

test("ChatPanel: a failed block logs one time, not on every re-render (R197-03)", async () => {
  const logged: unknown[][] = [];
  const orig = console.error; console.error = (...a: unknown[]) => { logged.push(a); };
  try {
    const bad = { type: "ui_block", id: "bx1", component: "bad", props: {} } as StreamEntry;
    const blocks = { bad: () => { throw new Error("boom"); } };
    let tick: (n: number) => void = () => {};
    const App = () => { const [n, setN] = useState(0); tick = setN; return <ChatPanel events={[bad, { type: "message", text: "tick" + n } as StreamEntry]} onSend={() => {}} blocks={blocks} />; };
    const m = await mountShadow(<App />);
    for (let i = 1; i <= 5; i++) { tick(i); await new Promise((r) => setTimeout(r, 5)); }
    await new Promise((r) => setTimeout(r, 10));
    assert.ok(m.q("[data-testid=block-error]"));
    assert.equal(logged.filter((a) => String(a[0]).includes("chat block failed")).length, 1);
    m.unmount();
  } finally { console.error = orig; }
});
