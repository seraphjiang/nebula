// Conformance kit for anomaly detectors (X34.2f, docs/ALERTING.md section 8): conformDetector(detector, { contribution }) checks the contract
// of `contributes.detectors`: pure (the same input gives the same output, no clock, no randomness, inputs untouched, nothing left behind on
// the global object), bounded (a model of at most 256 KiB, outputs the length of the input, a band with lower <= upper, a confidence in
// [0, 1], within `limits.maxPoints` and `limits.maxMillis`), and robust against numeric edge cases (NaN, gaps, constant series, a single point,
// huge values, an empty window). A detector that throws on a hostile series is wrong, one that returns an error value or a refusal result is not.
// Each check returns { check, ok, errors, warnings } like the other kits. The kit is for the pure parts, so a WASM detector passes the exports in.

const res = (check, errors = [], warnings = []) => ({ check, ok: errors.length === 0, errors, warnings });
export const MAX_MODEL_BYTES = 256 * 1024;

const series = (n, f, stepMs = 60_000, t0 = Date.UTC(2027, 0, 4)) => ({ v: Float64Array.from({ length: n }, (_, i) => f(i)), t: Float64Array.from({ length: n }, (_, i) => t0 + i * stepMs) });
const seasonal = (n) => series(n, (i) => 100 + 10 * Math.sin((2 * Math.PI * i) / 1440) + ((i * 7919) % 13) / 13);

function defaults(contribution) {
  const p = {};
  for (const d of contribution?.params ?? []) if (d.default !== undefined) p[d.key] = d.default;
  return p;
}
const same = (a, b) => JSON.stringify(a, (_, x) => (x instanceof Float64Array || x instanceof Uint8Array ? Array.from(x) : typeof x === "number" && Number.isNaN(x) ? "NaN" : x)) === JSON.stringify(b, (_, x) => (x instanceof Float64Array || x instanceof Uint8Array ? Array.from(x) : typeof x === "number" && Number.isNaN(x) ? "NaN" : x));

export function checkScore(r, n) {
  const e = [];
  if (!r || typeof r !== "object") return ["score returned no object"];
  for (const k of ["score", "expected", "lower", "upper", "anomalous"]) {
    if (!r[k] || r[k].length !== n) e.push(`${k} has ${r[k]?.length ?? "no"} entries for ${n} points`);
  }
  if (typeof r.confidence !== "number" || !(r.confidence >= 0 && r.confidence <= 1)) e.push(`confidence ${r.confidence} is not in [0, 1]`);
  if (!e.length) for (let i = 0; i < n; i++) {
    if (Number.isFinite(r.lower[i]) && Number.isFinite(r.upper[i]) && r.lower[i] > r.upper[i]) { e.push(`lower > upper at ${i}`); break; }
    if (typeof r.anomalous[i] !== "boolean") { e.push(`anomalous[${i}] is not a boolean`); break; }
  }
  return e;
}

export async function conformDetector(detector, { contribution, skip = [], params = defaults(contribution), history = seasonal(5000) } = {}) {
  const out = [];
  const check = async (name, fn) => {
    if (skip.includes(name)) { out.push({ check: name, ok: true, errors: [], warnings: [], skipped: "skipped by the caller" }); return; }
    const errors = [], warnings = [];
    try { await fn(errors, warnings); } catch (e) { errors.push("threw: " + (e?.message ?? e)); }
    out.push(res(name, errors, warnings));
  };
  const maxMillis = contribution?.limits?.maxMillis ?? 2000;
  const maxPoints = contribution?.limits?.maxPoints ?? 50000;
  let model;
  const fit = (h = history) => detector.fit(h.v, h.t, params);

  await check("detector-shape", async (errors) => {
    if (typeof detector?.fit !== "function" || typeof detector?.score !== "function") { errors.push("a detector exports fit and score"); return; }
    const f = fit();
    if (!(f?.model instanceof Uint8Array)) errors.push("fit must return { model: Uint8Array, points }");
    else {
      model = f.model;
      if (f.model.byteLength > MAX_MODEL_BYTES) errors.push(`the model is ${f.model.byteLength} bytes, the limit is ${MAX_MODEL_BYTES}`);
    }
    if (typeof f?.points !== "number" || f.points < 0) errors.push("fit must return the number of points it used");
  });
  await check("detector-is-deterministic", async (errors) => {
    const a = fit(), b = fit();
    if (!same(a, b)) errors.push("fit gave different results for the same input");
    const rec = seasonal(60);
    const s1 = detector.score(a.model, rec.v, rec.t, params), s2 = detector.score(a.model, rec.v, rec.t, params);
    if (!same(s1, s2)) errors.push("score gave different results for the same input");
  });
  await check("detector-has-no-side-effects", async (errors) => {
    const h = seasonal(3000), hv = Float64Array.from(h.v), ht = Float64Array.from(h.t);
    const before = Object.getOwnPropertyNames(globalThis).join(",");
    const realNow = Date.now, realRandom = Math.random;
    let touched = "";
    Date.now = () => { touched = "the clock"; return realNow(); };
    Math.random = () => { touched = "Math.random"; return realRandom(); };
    try {
      const f = detector.fit(h.v, h.t, params);
      detector.score(f.model, h.v.subarray(0, 100), h.t.subarray(0, 100), params);
    } finally { Date.now = realNow; Math.random = realRandom; }
    if (touched) errors.push(`the detector used ${touched}`);
    if (!same(h.v, hv) || !same(h.t, ht)) errors.push("the detector changed its input arrays");
    if (Object.getOwnPropertyNames(globalThis).join(",") !== before) errors.push("the detector left a global behind");
  });
  await check("detector-output-bounds", async (errors) => {
    model ??= fit().model;
    for (const n of [1, 10, 500]) {
      const rec = seasonal(n);
      errors.push(...checkScore(detector.score(model, rec.v, rec.t, params), n).map((x) => `${n} points: ${x}`));
    }
  });
  await check("detector-numeric-edge-cases", async (errors) => {
    model ??= fit().model;
    const cases = {
      "NaN in the window": (() => { const r = seasonal(50); r.v[10] = NaN; r.v[11] = Infinity; r.v[12] = -Infinity; return r; })(),
      "a gap of a day": (() => { const r = seasonal(50); for (let i = 25; i < 50; i++) r.t[i] += 86_400_000; return r; })(),
      "a constant series": series(50, () => 5),
      "a single point": series(1, () => 5),
      "huge values": series(50, (i) => 1e300 * (i + 1)),
      "negative values": series(50, (i) => -100 - i),
      "unsorted times": (() => { const r = seasonal(50); r.t.reverse(); return r; })(),
    };
    for (const [name, rec] of Object.entries(cases)) {
      try { errors.push(...checkScore(detector.score(model, rec.v, rec.t, params), rec.v.length).map((x) => `${name}: ${x}`)); }
      catch (e) { errors.push(`${name}: threw ${e?.message ?? e}`); }
    }
    const fits = { "a constant history": series(2000, () => 7), "a history with NaN": (() => { const r = seasonal(2000); r.v[5] = NaN; return r; })(), "an empty history": series(0, () => 0), "a history shorter than minHistory": series(5, () => 1) };
    for (const [name, h] of Object.entries(fits)) {
      try {
        const f = fit(h);
        if (!(f?.model instanceof Uint8Array) || f.model.byteLength > MAX_MODEL_BYTES) errors.push(`${name}: no valid model`);
        else errors.push(...checkScore(detector.score(f.model, ...(({ v, t }) => [v.subarray(0, 5), t.subarray(0, 5)])(seasonal(5)), params), 5).map((x) => `${name}: ${x}`));
      } catch (e) { errors.push(`${name}: threw ${e?.message ?? e}`); }
    }
  });
  await check("detector-limits", async (errors, warnings) => {
    const big = series(maxPoints, (i) => 100 + (i % 17));
    const t0 = performance.now();
    const f = detector.fit(big.v, big.t, params);
    const ms = performance.now() - t0;
    if (ms > maxMillis) errors.push(`fit of ${maxPoints} points took ${Math.round(ms)} ms, the limit is ${maxMillis} ms`);
    if (f.model.byteLength > MAX_MODEL_BYTES) errors.push("the model of a maximum history is larger than 256 KiB");
    const t1 = performance.now();
    detector.score(f.model, big.v.subarray(0, 1000), big.t.subarray(0, 1000), params);
    if (performance.now() - t1 > maxMillis) errors.push("score of 1000 points is over the time limit");
    if (ms > maxMillis / 2) warnings.push(`fit used more than half of limits.maxMillis (${Math.round(ms)} of ${maxMillis} ms)`);
  });
  await check("detector-sees-no-labels", async (errors) => {
    // the contract passes numbers and timestamps only: a score that depends on an extra argument is reading something it must not see
    model ??= fit().model;
    const rec = seasonal(40);
    const a = detector.score(model, rec.v, rec.t, params);
    const b = detector.score(model, rec.v, rec.t, params, { labels: { host: "a" }, query: "select 1", tenant: "A" });
    if (!same(a, b)) errors.push("score changed when it was given labels, a query and a tenant id");
  });
  return out;
}

/** A small reference detector (rolling median and MAD band), the sample of the kit: passes every check. */
export const referenceDetector = {
  fit(history, times, params = {}) {
    const vals = Array.from(history).filter(Number.isFinite).sort((a, b) => a - b);
    const med = vals.length ? vals[Math.floor(vals.length / 2)] : 0;
    const dev = vals.map((x) => Math.abs(x - med)).sort((a, b) => a - b);
    const mad = dev.length ? dev[Math.floor(dev.length / 2)] : 0;
    const k = { low: 5, medium: 4, high: 3 }[params.sensitivity ?? "medium"] ?? 4;
    const model = new TextEncoder().encode(JSON.stringify({ med, mad: Math.max(mad * 1.4826, 1e-9), k }));
    return { model, points: vals.length };
  },
  score(model, recent, times) {
    const { med, mad, k } = JSON.parse(new TextDecoder().decode(model));
    const n = recent.length;
    const score = new Array(n), expected = new Array(n), lower = new Array(n), upper = new Array(n), anomalous = new Array(n);
    let ok = 0;
    for (let i = 0; i < n; i++) {
      const v = recent[i];
      expected[i] = med; lower[i] = med - k * mad; upper[i] = med + k * mad;
      const fin = Number.isFinite(v);
      score[i] = fin ? Math.abs(v - med) / mad : 0;
      anomalous[i] = fin && (v < lower[i] || v > upper[i]);
      if (fin) ok++;
    }
    return { score, expected, lower, upper, anomalous, confidence: n ? ok / n : 0 };
  },
};
