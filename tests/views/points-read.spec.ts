// R165-02: the extension points are read again after an extension write; only the newest read counts, and a failed read leaves nothing showing.
import { test } from "node:test";
import assert from "node:assert/strict";
import { pointsReader } from "../../shell/points-read";

const item = (id: string) => ({ id }) as never;
const later = (ms: number) => new Promise((r) => setTimeout(r, ms));
const deferred = <T,>() => { let res!: (v: T) => void, rej!: (e: unknown) => void; const p = new Promise<T>((a, b) => { res = a; rej = b; }); return { p, res, rej }; };

test("an older read that lands last does not bring back an entry the newer read removed", async () => {
  const d = [deferred<never[] | null>(), deferred<never[] | null>()]; let n = 0;
  const applied: string[][] = [];
  const read = pointsReader(() => d[n++]!.p, (l) => applied.push(l.map((x) => (x as { id: string }).id)));
  const first = read(), second = read(); // two writes in a row
  d[1]!.res([]); await second;           // the second read (the contributor is gone) answers first
  d[0]!.res([item("old") as never]); await first; // the older answer arrives last
  assert.deepEqual(applied, [[]], "the older answer is dropped");
});

test("a failed read applies no contributions and tries again; the retry's answer is used", async () => {
  const answers: (never[] | "fail")[] = ["fail", [item("x") as never]];
  const applied: string[][] = [];
  const read = pointsReader(async () => { const a = answers.shift()!; if (a === "fail") throw new Error("network"); return a; }, (l) => applied.push(l.map((x) => (x as { id: string }).id)), 5);
  await read();
  assert.deepEqual(applied, [[]], "fail closed: nothing shows after a failed read");
  await later(40);
  assert.deepEqual(applied, [[], ["x"]], "the retry applied the new answer");
});

test("a non-ok answer (null) is a failed read, retries stop after the given number of tries, and a newer read cancels a pending retry", async () => {
  let calls = 0; const applied: unknown[][] = [];
  const read = pointsReader(async () => { calls++; return null; }, (l) => applied.push(l), 2, 2);
  await read(); await later(60);
  assert.equal(calls, 3, "one read and two retries");
  assert.ok(applied.every((l) => l.length === 0));
  calls = 0;
  const r2 = pointsReader(async () => { calls++; return calls === 1 ? null : []; }, () => {}, 20, 3);
  await r2(); await r2(); await later(60); // the second read succeeded and cancelled the retry of the first
  assert.equal(calls, 2);
});

test("a read that never answers is aborted after the limit and fails closed, then retries (R166-01)", async () => {
  const applied: string[][] = []; let aborted = 0, calls = 0;
  const read = pointsReader((signal) => { calls++; if (calls === 1) { signal.addEventListener("abort", () => aborted++); return new Promise(() => {}); } return Promise.resolve([item("x") as never]); },
    (l) => applied.push(l.map((x) => (x as { id: string }).id)), 5, 3, 20);
  await read();
  assert.equal(aborted, 1, "the hung request was aborted");
  assert.deepEqual(applied, [[]], "nothing shows after the hung read");
  await later(40);
  assert.deepEqual(applied, [[], ["x"]], "the retry applied the answer");
});

test("a hung newer read does not leave the older answer standing (R166-01)", async () => {
  const applied: string[][] = []; let n = 0;
  const read = pointsReader(() => (n++ === 0 ? Promise.resolve([item("old") as never]) : new Promise(() => {})), (l) => applied.push(l.map((x) => (x as { id: string }).id)), 1000, 0, 20);
  await read(); await read();
  assert.deepEqual(applied, [["old"], []], "the hung read ended with an empty list");
});
