# Test runner timings (X31)

Design: `docs/TEST-RUNNER.md`. Box: 16 vCPU, shared with other agents running their own suites, so every number is noisy; wall seconds, one run per row.

## Update 2026-12-28 (main merged, 38 groups, cheap checks first)

Load average at the start of each run is given; the runs of this table all had the `ux` ratchet red, which is red on `main` itself since the dashboards density lane (not caused by the runner), so the serial chain was timed step by step with a loop that does not stop at a red step, and the parallel runs used `--keep-going` (otherwise the browser tier is held back, see below).

| Run | What | Wall | Load at start |
|---|---|---:|---|
| S3 | the serial chain step by step (`test:serial` order, loop continues after the red `test:ux`) | 701 s | 2.0 |
| P5 | `node scripts/test.mjs --keep-going` (first full run, 38 groups; two reds: ux, and a migrate screenshot spec fixed afterwards) | 420 s | 3.1 |
| P6 | the same, second full run (reds: ux, plus two load flakes that passed alone, see below) | 311 s | 2.0 |
| Q1 | `npm run test:quick` (13 cheap groups, green) | 48 s | 3 to 4 |
| Q2 | `npm run test:quick` before `ux` was taken out of the quick set (and unit split in two) | 130 s | 3 |
| F1 | default `npm test` with `ux` red: the browser tier is held back, red groups are listed | 231 s | 3 |

Serial steps of S3 (seconds): contract 0, typecheck 46, unit 56, UI kit + viz 20, views 9, security 10, ux 121 (red), Go 97, node e2e 189, Playwright harness 142, vanilla 10 (sum 701).
Speed-up: 701 s serial against 311 s parallel is **2.25x** (P5, the first run, 1.7x, because Go and the browser groups started late behind the `ux` and unit groups and the box load went to 40 from our own groups). Under heavier outside load the runner's cpu budget (cores - 2, never below 12 cores worth, reduced by the load of other processes) keeps it from making things worse, but the groups then slow each other down and the ratio drops toward 1.5.

Longest groups in P6: `ui-e2e-1` 156 s, `ux` 135 s (go build of the binary, headless Chromium over 64 screens), `go-hygiene` 93 s (one test that scans the tree), `ui-e2e-3` 137 s, `ui-e2e-4` 112 s, `go-wasmhost-4` 66 s, `unit` 63 s (now two parts, 48 s and 14 s). The wall clock is the browser tier; every group before it together takes about 130 s.

Flakes seen while measuring, all passed when rerun alone, none hidden by a retry: `TestLogsCallerCancellation` (cloudwatch connector, a timing test) and the dashboards keyboard/pointer e2e in `e2e-views` (P6, box load above 30 from our own groups), and `feedback.spec.mjs` "admin inbox ... keyboard" (focused a row while the list was re-rendering; about one run in three, also on the untouched spec; an `expect(rows).toHaveCount(total)` wait was added before the focus). The pairs the task named (x25-phone, journey, x25-lane-g, trace) passed in every full run here.

## Original measurements (2026-12-27, branch of X31)

| Run | What | Wall | Load average at start, at end | Result |
|---|---|---:|---|---|
| S1 | `npm run test:serial` steps one after the other | 458 s | 5.8 / 18.2 | all steps green |
| S2 | serial, again | 538 s | 15.4 / 50.4 | all steps green |
| P2 | `node scripts/test.mjs`, first full green run | 348 s | 39.1 / 28.7 | green, 33 groups |
| P3 | `npm test` | 260 s | 26.9 / 18.7 | green, 33 groups |
| P4 | `npm test` (dev supervisor e2e split out, 34 groups) | 225 s | 9.5 / 18.4 | green |

Medians then: serial 498 s, parallel 260 s (1.9x).

## What was fixed to make concurrent runs safe

- Unit, size and shared-kit tests no longer rebuild `dist/shell` and `extensions/*/web` in the tree; they use their own output (`buildShell(root, {out})`, `buildExt(..., {outDir})`).
- Two repository-copying tests (`core/dev` parity and `tests/e2e/dev.test.mjs`) skip `reports/`, which other groups write to.
- `feedback.spec.mjs` counts relative to what earlier tests left and runs in file order; the `migrate` 390 px test uses main's own cleanup (empty page baseline).
- The UX ratchet writes its metrics into its own group report directory (`--out={{reports}}`) and uses the binary the runner built once (`NEBULA_BIN`).

## Reproduce

```
npm run test:serial        # or a loop over its steps that continues after a red step
npm test                   # parallel; reports/test-runner/summary.json has the per group seconds and the load at the end
npm run test:quick         # the cheap groups only
```
