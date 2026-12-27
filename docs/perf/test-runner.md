# Test runner timings (X31.4)

Design: `docs/TEST-RUNNER.md`. Box: 16 vCPU, shared with other agents running their own full suites, so the load average was 6 to 57 during these runs and every number is noisy. Wall seconds, measured once per row, in the order listed (2026-12-27, branch of X31).

| Run | What | Wall | Load average at start, at end | Result |
|---|---|---:|---|---|
| S1 | `npm run test:serial` steps one after the other (each step timed, a red step does not stop the loop) | 458 s | 5.8 / 18.2 | all steps green |
| P1 | `node scripts/test.mjs` (before two fixes below) | 186 s | 5.7 / 30.0 | red: `go-dev` and `e2e-isolation` (they copied `reports/` while other groups wrote to it); not counted in the medians |
| S2 | serial, again | 538 s | 15.4 / 50.4 | all steps green |
| P2 | `node scripts/test.mjs`, first full green run | 348 s | 39.1 / 28.7 (peaked at 57 during the run) | green, 33 groups |
| P3 | `npm test` | 260 s | 26.9 / 18.7 | green, 33 groups |
| P4 | `npm test` (dev supervisor e2e split into its own group, 34 groups) | 225 s | 9.5 / 18.4 | green |

Medians: serial 498 s (S1, S2), parallel 260 s (P2, P3, P4). **About 1.9x faster.** The two runs taken at the lowest load (S1 458 s, P4 225 s) give 2.0x. The target was "at least 2x"; it was reached only under the lightest load and not in every pairing, so do not read it as a guarantee: when the box is saturated by other jobs the runner's cpu budget keeps at least three quarters of the cores in use and the groups slow each other down. The sum of the group times in P4 is 1115 s, so the parallelism actually achieved is about 5 groups at a time.

Serial steps (seconds, S1 / S2): contract 1 / 0, typecheck 31 / 35, unit 11 / 11, UI kit 7 / 6, builds 1, views 9 / 9, Go 109 / 100, node e2e 187 / 204, Playwright harness 91 / 146, vanilla 11 / 26.

Longest groups in the green runs: `e2e-isolation` (isolation plus the dev supervisor test, 163 to 238 s) was the long pole until it was split (P4); then `ui-e2e-1..4` (55 to 142 s each), the `go-wasmhost` parts (up to 99 s), `go-hygiene` and `go-auth` (45 to 83 s). Further gains would come from splitting `go-hygiene` (one test that scans the tree) and the slowest Playwright specs.

## What was fixed to make concurrent runs safe

- Unit, size and shared-kit tests no longer rebuild `dist/shell` and `extensions/*/web` in the tree; they use their own output (`buildShell(root, {out})`, `buildExt(..., {outDir})`).
- Two repository-copying tests (`core/dev` parity and `tests/e2e/dev.test.mjs`) copied `reports/` while other groups were writing into it; they skip it now (this was the cause of the two red groups in P1).
- Playwright specs that only passed because of how the workers happened to split them (`feedback.spec.mjs`, `migrate.spec.mjs`): they failed in a 3 worker shard, in a 1 worker run and on an unmodified checkout, and passed with 8 workers. Both now run in file order in one worker, `feedback` counts relative to what earlier tests left, and the `migrate` 390 px test builds the two jobs its baseline screenshot shows through the API.

## Reproduce

```
npm run test:serial        # or the step loop used for S1/S2
npm test                   # parallel; reports/test-runner/summary.json has the per group seconds and the load at the end
```
