// R181-04b: the Explorer list asks for correlation links again after a failed call (a failure is not kept as "no links"), a few times, and starts over for a new frame.
import { test } from "node:test";
import assert from "node:assert/strict";
import { useCorr } from "../../extensions/explorer/web/src/events";
import { corrRetryMs } from "../../extensions/explorer/web/src/logic";
import { mountShadow, settle } from "./harness";

const rows = [{ service: "a" }];
function Probe(p: { x: { correlate(r: unknown[]): Promise<unknown[] | undefined> }; frame: unknown }) {
  const c = useCorr(p.x as never, rows, 10, p.frame);
  return <p data-testid="n">{c.length ? `links:${(c[0] as { links: { href: string }[] }).links[0]?.href ?? "none"}` : "waiting"}</p>;
}
const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));

test("the retry waits are short, three of them, then none", () => {
  assert.deepEqual([1, 2, 3, 4].map(corrRetryMs), [2000, 6000, 15000, undefined]);
});

test("a failed call is asked again after a short time and the links then show", async () => {
  let calls = 0;
  const x = { correlate: async () => (++calls === 1 ? undefined : [{ links: [{ href: "/traces?trace=t1" }] }]) };
  const m = await mountShadow(<Probe x={x} frame="f1" />);
  await settle();
  assert.equal(calls, 1); assert.equal(m.q('[data-testid="n"]').textContent, "waiting"); // not "no links"
  await wait(2300); await settle();
  assert.equal(calls, 2); assert.equal(m.q('[data-testid="n"]').textContent, "links:/traces?trace=t1");
  m.unmount();
});

test("a call that answers with no links is kept and not asked again", async () => {
  let calls = 0;
  const x = { correlate: async () => { calls++; return [{ links: [] }]; } };
  const m = await mountShadow(<Probe x={x} frame="f1" />);
  await settle(); await wait(2300); await settle();
  assert.equal(calls, 1); assert.equal(m.q('[data-testid="n"]').textContent, "links:none");
  m.unmount();
});
