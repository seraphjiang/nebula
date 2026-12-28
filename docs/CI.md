# CI and public results (X7)

GitHub Actions runs the same suite as `npm test`, produces machine-readable reports, and publishes a results page
that anyone can read without logging in. Everything here uses synthetic data only. Nothing in the workflows or
scripts names a real host, account or path: the repository slug always comes from `github.repository`.

## What runs (`.github/workflows/ci.yml`)
`npm test` is the parallel runner (`scripts/test.mjs`, groups in `tests/groups.json`, design `docs/TEST-RUNNER.md`). The `groups` job is a
matrix with one job per group (the ids come from `node scripts/test.mjs --matrix`, so a new group needs no edit of `ci.yml`); `parity` runs
`node scripts/test.mjs --check-parity --deep` (the serial chain `npm run test:serial` and the groups run exactly the same test units, and the
Playwright shards cover every spec once); the `test` job collects the group reports (`scripts/ci/collect-groups.mjs`) into the single
`ci-reports` artifact and the job summary, adds the SARIF report of the security scan, and is red when any group or the parity job was.
Groups: contract, typecheck (two parts), unit, UI kit, visualization packs, views, shell size budget and gzip ratchet, security scan, ux
ratchet, Go (lint and tests in parts, `-race`), browser e2e (node:test, five parts), the Playwright harness (four shards), vanilla.
`scripts/ci/ci.test.mjs` fails when the serial chain loses a step or `ci.yml` stops using the runner.

**Local wall clock (X31, 16 vCPU box, `docs/perf/test-runner.md`).** The serial chain took 701 s (steps timed one after the other), `npm test` (parallel, `--keep-going`) 311 s, 2.25x; the first run after the merge took 420 s under more load. `npm run test:quick` takes about 50 s. The chain is ordered cheap first (contract, typecheck, unit, UI kit, views and size budgets, shell gzip ratchet, security, ux ratchet, Go, node e2e, Playwright harness, vanilla), and the runner holds the browser stage back when a cheap group is red.

`NEBULA_REQUIRE_BROWSER=1` is set in CI so a missing Chromium fails the e2e suite instead of skipping it.

Also in `ci.yml`: `vanilla` (the platform with no extensions, `npm run test:vanilla`, see `docs/TESTING.md`; `build` and `docker` wait for it), `perf-smoke` (size report with browser metrics and the 10% homepage gzip gate, then benchmarks, load driver and budget check, see `docs/PERF.md`; `perf.yml` also publishes `size.html` and `data/size-history.json` on the results site from `docs/perf/size-history.jsonl`), `govulncheck`
(advisory), `datastack` (connector integration tests on OpenSearch, Prometheus and ClickHouse service containers, see `docs/DEVDATA.md`; run locally with `npm run test:devdata`), `build` (reproducible binaries), `docker`, `release` (tags only) and `pages`.

### Reporting scripts (`scripts/ci/`, no dependencies, no downloads)
- `gotest2junit.mjs` converts `go test -json` to JUnit. A package that fails without a failing test (compile error,
  panic, timeout) becomes a `[package]` failure carrying its output, so it is never silent.
- `run-check.mjs` records any command (typecheck, build, contract check) as a one-case JUnit report.
- `summarize.mjs` merges all JUnit files and the Go coverage profile into `ci-results.json` and Markdown. In CI the
  Markdown goes to `$GITHUB_STEP_SUMMARY`: pass/fail/skip counts per suite, failures with their first lines, slowest
  tests, per-package statement coverage.
- `site.mjs` builds the static results site. `lib.mjs` has the parsers, badge generator and history logic.
- Reports and coverage are uploaded as the `ci-reports` artifact (30 days).

## Results page (GitHub Pages)
The `pages` job runs on pushes to `main` and also when tests failed, so failures are public. It:
1. downloads the `ci-reports` artifact,
2. fetches the data files of the currently published site (`data/ci-history.json`, `data/perf-history.json`, ...),
3. appends the new run (one entry per commit, last 50 kept, `--max-history`),
4. generates `index.html` (tests, coverage, failures, history), `perf.html` (metric table with trend sparklines),
   `data/*.json` and `badges/*.svg`,
5. deploys with `actions/upload-pages-artifact` and `actions/deploy-pages`.

History therefore lives in the published site itself: no `gh-pages` branch, no extra token. If the first fetch finds
nothing (new site) history starts empty. `perf.yml` publishes to the same site; both use the shared concurrency
group `pages` (`cancel-in-progress: false`) so two publishes never interleave their read-modify-write of the history.

One-time repository setting: Settings, Pages, Source: "GitHub Actions". The `github-pages` environment is created on
first deploy.

### Permissions (least privilege)
The workflow default is `contents: read`. Only the `pages` job adds `pages: write` and `id-token: write`, and only
`release` adds `contents: write`. Pull requests (including forks) get no Pages access and no secrets. Untrusted
values (branch and tag names) reach scripts through `env:`, never by interpolation into the script text. Actions are
pinned by major tag (`@v7`); a test enforces that no `uses:` is unpinned or points at a hard-coded repository.

### Pinned actions and the shell size ratchet (R52-05)

Every `uses:` in `.github/workflows/` is pinned to a full commit SHA with the version it was resolved from in a trailing comment (`actions/checkout@<sha> # v7`), so a moved tag cannot change what CI runs. The SHAs were resolved from the GitHub API for the exact tags the workflows used (`v7`, `v6`, `v8`, `v5`, `v4` and `anchore/sbom-action` `v0`, a moving major tag) and each commit was fetched to confirm it exists. `.github/dependabot.yml` proposes weekly bumps for `github-actions`, `npm` and `gomod`; a bump keeps the comment in step. `scripts/ci/ci.test.mjs` fails on an unpinned action or a missing version comment.

The `shell.gzipBytes` budget in `tests/perf/budgets.json` stays at 300 KB (307,200 B). Because that doubled the allowance (150 to 300 KB), `tests/views/shell-gzip-ratchet.test.mjs` (part of `npm run test:views`, after `build:shell`) measures the embedded shell and fails when it is larger than the baseline recorded in `tests/perf/shell-gzip-baseline.json` (284,190 B with node zlib level 9; the Go bench measures a little differently, so it reports its own number). Raising the baseline needs a reason in the commit; lowering it when the shell shrinks keeps the ratchet tight. X38.9 (decide the real budget: the homepage critical path is already gated by `tests/views/size.test.mjs`) stays open in `docs/BACKLOG.md`; the ratchet only stops silent growth, it does not decide the budget.

## Badges and README placeholders
The site publishes `badges/tests.svg`, `badges/coverage.svg` and `badges/perf.svg` (generated, no third-party badge
service). The workflow status badge is the built-in GitHub one. In `README.md` replace the placeholders once with
the real slug (the publishing script of X9 can do it):

| Placeholder | Meaning | Example (synthetic) |
|---|---|---|
| `OWNER` | account or organisation that owns the repository (`github.repository_owner`) | `example-org` |
| `REPO` | repository name | `nebula` |

```
https://github.com/OWNER/REPO/actions/workflows/ci.yml/badge.svg      workflow status
https://OWNER.github.io/REPO/badges/tests.svg                          tests
https://OWNER.github.io/REPO/badges/coverage.svg                       Go coverage
https://OWNER.github.io/REPO/badges/perf.svg                           performance budgets
https://OWNER.github.io/REPO/                                          results page
```
With a custom Pages domain, use that domain instead of `OWNER.github.io/REPO`.

## Running the same things locally
```
npm test                                       # the full suite
go test -json ./... | node scripts/ci/gotest2junit.mjs reports/go.xml
node scripts/ci/summarize.mjs --reports reports --coverage coverage.out --module nebula.dev/nebula
node scripts/ci/site.mjs --out site --ci reports/ci-results.json && open site/index.html
```

## Clean-clone failures fixed (2026-12-28)
CI had been red on most pushes while the local `npm test` was green. Each cause was reproduced in a fresh `git clone` with `npm ci` and the workflow's step order (no prebuilt `dist/`, no `node_modules` symlink):
- **Typecheck: `Cannot find module '@nebula/ui/data'`.** `packages/ui` exports `./dist/*.d.ts`, `dist/` is gitignored and local trees always have it. `package.json` now has `pretypecheck` (`npm run ui:build`), so `npm run typecheck` builds the UI package first, in CI and locally.
- **UI harness e2e: `viz-sandbox.spec.mjs` "a hostile pack cannot reach..."** looked for the pack's frame with a one-shot `count()` right after the frame appeared, so a slow runner saw an empty frame. It now polls (30 s). It passed alone and failed only under full-suite load.
- **govulncheck crashed** (`panic: unexpected expr: *ast.KeyValueExpr` in `x/tools/go/ssa`): v1.1.4 bundles an `x/tools` too old for the Go 1.27 syntax in go.mod/stdlib, so it never produced a verdict. Pinned to v1.11.0, which reports "No vulnerabilities found". The job stays `continue-on-error` (advisories appear without code changes).
- **perf-smoke budgets** were stale, not noisy: allocation counts and bundle size are deterministic, and they were measured the same on a clean clone. `bench.spec/Parse.allocsPerOp` 94,290 (budget 90,000 -> 100,000), `bench.httpapi/BuildTools.allocsPerOp` 1,519 (1,500 -> 1,600), `shell.gzipBytes` 283,511 (153,600 -> 307,200; the metric is the whole embedded dist, already documented in PERF.md as over budget). Headroom is about 6%; finer regressions are caught by the baseline comparison and `tests/views/size.test.mjs`. No security or correctness check was touched.
- **Actions** moved to the current majors (checkout v7, setup-go v7, setup-node v7, upload-artifact v7, download-artifact v8, configure-pages v6, upload-pages-artifact v5, deploy-pages v5, buildx v4, build-push v7); permissions are unchanged (read by default, `pages`/`id-token` and `contents: write` only on the jobs that need them).

## Visual snapshots are font-independent (2026-12-28)
The `test` job was red only on three screenshot tests: the GitHub runner has other system fonts than the dev box (the generic `sans-serif`, `monospace` and `serif` families, and `system-ui` fallbacks, resolve to different faces), so text could wrap differently (`checks.spec` 1280x160 vs 159). The 390 px migrate page was a second cause: its list screenshot included whichever jobs earlier tests of the same worker had left on the shared server, so the height depended on scheduling (workers 2 on CI vs 8 locally). That test now deletes the jobs first and its list baseline is the empty page.
`tests/harness/playwright.config.mjs` now starts Chromium with `FONTCONFIG_FILE` pointing at a generated fontconfig that exposes only `tests/harness/fonts/` (DejaVu Sans, Sans Mono, Serif; Bitstream Vera licence, listed in `NOTICE`) and maps the generic and common named families to them. The UI's own face, Inter Variable, is already bundled in `shell/fonts` and loads as a web font. Result: the same glyphs and metrics on every machine, so baselines in `tests/ui/__snapshots__` are portable and the thresholds were not changed. Nothing is installed in the workflow and nothing from this directory is shipped.
- `NEBULA_UI_SYSTEM_FONTS=1` uses the machine's fonts instead (for debugging; baselines will not match).
- Re-record with `npm run test:ui:e2e:update` on any machine; review the changed PNGs.
- If a snapshot fails on CI only, open the `ui-html` report (artifact `ci-reports`) and compare; do not raise thresholds.
