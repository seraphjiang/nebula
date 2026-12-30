# Test runner (X31)

`npm test` runs the whole suite as independent **groups** scheduled in parallel along a dependency graph. The old serial chain is kept as
`npm run test:serial` and is the reference: a script proves that both run exactly the same test units. Measured speed-up and the load the box
was under: `docs/perf/test-runner.md`.

## Commands

| Command | What it does |
|---|---|
| `npm test` | every group, in parallel by the DAG, one summary table |
| `npm run test:group -- go-auth ui-e2e` | named groups plus whatever they need (a sharded id such as `ui-e2e` means all its shards) |
| `npm run test:changed` | `--changed`: only the groups affected by the diff since the merge base with `main` (plus untracked files) |
| `npm run test:quick` | `--quick`: only the `quick` groups (about 50 s: contract, typecheck, unit, UI kit, visualization packs, views and size budget, shell gzip ratchet, security scan; no Go, no browser, no ux) |
| `--jobs N` | at most N groups at once (default: cores minus 2, or `NEBULA_TEST_JOBS`; the load aware cpu budget keeps two cores free of our own work and follows the load of other processes, never below three quarters of the cores) |
| `--keep-going` | by default a red group holds the browser tier (tier 2) back: groups not started are reported `not-run` and count as red. `--keep-going` runs them anyway |
| `NEBULA_TEST_SERIAL=1 npm test` | the old serial chain (`npm run test:serial`; with `--quick` its twin `test:quick:serial`) |
| `--fail-fast` | no new group starts after the first red one; unstarted groups are reported `not-run` and the run is red |
| `--no-retry` | switch the flake policy off |
| `--list`, `--matrix` | print the group ids / the ids the CI matrix runs |
| `npm run test:parity` | `--check-parity [--deep]`: serial chain and groups run the same units (`--deep` also lists every Playwright shard) |
| `npm run test:serial` | the old chain, one step after the other |

Output: `reports/test-runner/<id>.log` per group, `summary.txt`, `summary.json` (statuses, timings, flaky retries, load), `junit.xml` (one test
case per group, failing groups carry the log tail), and `reports/test-runner/<id>/` with the tool's own reports (Playwright JUnit, HTML, traces).
The exit code is 0 only when every selected group passed. A group that failed, was skipped because something it needs failed, or did not
run (`--fail-fast`) makes the run red.

## The manifest: `tests/groups.json`

Fields of a group:

- `id` (lower case, digits, dashes), `title`, `command` (run with `bash -c` in the repository root; placeholders `{{run}}`, `{{reports}}`, `{{group}}`, `{{shard}}`, `{{variant}}`, `{{go}}`, `{{gocover}}`).
- `needs`: group ids that must have passed first. `produces`: artifact names (see "Artifacts"). A cycle, an unknown id or a duplicate fails validation.
- `tier` (0 cheap deterministic checks and builds, 1 Go tests, 2 the slow browser stage; default 1): ready groups start lowest tier first, longest chain first within a tier. `quick: true` puts the group in `npm run test:quick`.
- `cpu` (cores it is expected to use, default 1), `browser` (needs a Chromium; limited separately), `exclusive` (runs alone), `weight` (rough seconds; the scheduler starts the longest remaining chain first), `timeoutSec`.
- `shards: N` (Playwright `--shard=i/N`) or `variants: [...]` (one command, N argument sets, used to split a slow Go package by `-run`/`-skip`) expand to `<id>-1..N`. Other groups that list the template id in `needs` depend on all parts. The manifest never lists the shards by hand.
- `go`: the Go packages of a group (`["./core/server/auth"]`) or `"rest"` (everything no other group names). The union is checked against `go list ./...`.
- `env`: extra environment. `retry`: `{ specs: [files], command: "... {{files}}" }` (flake policy below).
- `paths` and `graph`: what selects the group under `--changed`. `ci`: a CI job that runs the group outside the matrix (the vanilla groups).

## Preflight: esbuild's native binary (X25.incident-esbuild)

`npm test`, `npm run test:quick`, `npm run test:group` and every `scripts/build.mjs` command (so `npm run build`, `build:shell`, `build:ext`) first run `scripts/lib/esbuild-check.mjs`: the native esbuild binary must exist, run and print the version package-lock.json pins. If not, the command exits 1 within a second with "esbuild's native binary is missing or the wrong version (expected X). Run npm ci." and starts no work. The check only reads: it never repairs, installs or deletes anything under node_modules. `--list`, `--matrix` and `--check-parity` do not need esbuild and skip it. Tests: `tests/unit/esbuild-check.test.mjs` (a fake binary in a directory the test made; the real binary is never touched).

## Scheduling

1. The groups form a DAG through `needs`. A group is ready when everything it needs has passed. Ready groups are started by the length of the longest chain behind them (sum of `weight`), whatever their tier (`tier` only breaks ties), so `build-bin`, the Playwright shards and the big Go groups go before the quick checks and the browser stage starts as soon as the binary is built, not after the Go groups. A red group of a cheaper tier (0 or 1) still holds back every tier 2 group that has not started yet; a red tier 2 group does not (browser groups waiting for a free slot would otherwise report `not-run` because of one flaky sibling). `weight` is measured seconds of a clean run: re-measure it (`reports/test-runner/summary.json`) when a group changes a lot. `npm run test:group -- a b c` goes through the same scheduler and the same capacity as `npm test`; it never starts everything at once.
2. **Load aware**: before every start the runner reads the one minute load average, subtracts the cpu its own running groups account for, and uses the rest of the cores as the budget (never below three quarters of the cores, so a box that other jobs already saturate still makes progress). A group starts when its `cpu` fits the budget, `--jobs` is not reached, and for `browser` groups the browser budget (budget / 4, so at most 3 browser groups at once on 16 cores) allows it. A group always starts when nothing else is running, so nothing deadlocks.
3. **Failure propagation**: a red group marks everything that needs it, transitively, `skipped` with the reason. Independent groups keep running unless `--fail-fast`.
4. Every group gets its own `TMPDIR` (`<run dir>/tmp/<id>`), `NEBULA_UI_REPORT_DIR` (`reports/test-runner/<id>`, which also separates the Playwright login state), `NEBULA_TEST_GROUP`. Go build and module caches are pinned to the user's, so all groups share one build cache (safe for concurrent use). `HOME` is not replaced: some specs read the optional `~/.config/nebula/devdata.env`, and servers under test already get `--home <tmp>`.

## Artifacts and isolation

Shared mutable state was the reason the old chain had to be serial. Now:

- **Built once, read many.** `build-shell` (dist/shell and the copy Go embeds), `build-ext` (extensions/*/web/index.js) and `build-bin` (the binary, in the run directory) run first. Groups that need them (`needs`) get `NEBULA_PREBUILT=<absolute path of this checkout>` (a path, not a flag: the dev and parity tests run builds in scratch copies of the repository, which must still build for real; and `NEBULA_BIN`/`NEBULA_UI_BIN` for the binary). With that variable, `buildShell()` and `buildExt()` in `scripts/build.mjs` reuse the existing output instead of wiping and rewriting it in the source tree. The e2e files and the Playwright global setups keep calling them, so each also runs standalone.
- **Tests of the build write to their own directories.** `buildShell(root, { out })` writes to `out` and leaves dist/shell and the Go embed alone; `buildExt(dir, root, { outDir })` does the same for an extension. `tests/unit/theme.test.mjs`, `tests/ext/sharedkit.test.mjs`, `tests/ext/size.test.mjs` and `tests/views/size.test.mjs` use a private `dist/<name>-XXXX` directory and read their own result (`measureShell(root, out)`), so a unit test can no longer delete the shell another group is serving, and a size test measures what it built. `tests/views/run.mjs` bundles into `dist/views-<pid>`. The `packages/ui` tests use `packages/ui/dist` and `.test-build`, which only the `ui-test` group touches.
- **Ports and directories.** Servers bind port 0 / a free port found at start; every server gets a temp `--home`; the Playwright harness already keeps its login state under a per report-directory path.
- **Go.** Packages are independent test binaries; `-race` builds share the build cache. Tests that need a repository copy (`core/dev` parity, executor) work in scratch copies.

## Sharding

- `ui-e2e` (tests/ui, 28 spec files, fully parallel inside): 6 Playwright shards (127 to 231 s each in a measured run; four shards were 200 to 250 s: playwright splits by test count, not by duration), `NEBULA_UI_WORKERS=2` each. Every shard starts its own server from the one prebuilt binary. `--check-parity --deep` lists each shard and proves the union is the full list with no overlap.
- `go-wasmhost-1..4`: wasmhost is the longest package (three tests of 25 to 40 seconds each), split with `-run` and `-skip`; the last part is "everything named in none of the others", so a new test lands somewhere by construction. Other heavy packages (hygiene, auth, core/dev, extstore, datasource, httpapi with cmd/nebula and agent) get their own group; the rest share `go-rest`.
- The 8 browser e2e files (`node --test`) are split in five groups (the dev supervisor test, the longest, alone; the rest in pairs); `tsc` projects in two groups.
- `ux` (the density ratchet) is two parts, one per viewport width (`--widths=1440`, `--widths=390`), about 100 s each.
- Vanilla stays one Playwright group (small).

## Slow-machine headroom

The runner sets `NEBULA_TEST_SLOW` (default 2; set it yourself to override, 1 for none) in every group. The Playwright config multiplies the test and `expect` timeouts by it, and Go tests of `core/server/workflow` scale `waitFor` and wall-clock limits by it (`slowFactor()`). Only timeouts grow, no assertion changes. Prefer waiting on a condition (`waitFor`, a state to reach, `settled()` in the ux screens) over a sleep or a fixed number.

## Not done: skipping unchanged Go groups

A content hash of a Go group's packages and test inputs (the `-race` groups cost about 1,000 core-seconds) was considered and left out: the inputs of a test are not only the package (embedded dist, `testdata`, other packages' sources through imports, generated files, the environment), and a wrong skip is a silent hole in the suite. `go test` itself already caches nothing here (`-count=1`). If it is added, it must print every skip, hash the transitive imports from `go list -deps -test`, and `--no-cache` plus a clean checkout must run everything.

## Flake policy

No blanket retries. A group that fails is retried only when every failing spec file (Playwright `N) [chromium] › tests/...spec.mjs`, node:test `test at ...test.mjs`) is named in the group's `retry.specs`; only those files run again (`retry.command`), and a pass is reported as `flaky` with the file names in the table, `summary.json` and the JUnit file. Any failing spec that is not named leaves the group red. The lists are empty until a spec shows a timing flake with evidence; adding a name needs a reason in the commit message. `NEBULA_UI_RETRIES` stays 0 locally.

## What stays serial, and why

- **Inside a group**: node:test files of one group run with `--test-concurrency=1` as before. They start servers and a Chromium and some build the Go binary; running them in one process pool is what made timing assertions flaky. Parallelism comes from the groups, not from within a file.
- **Inside a Playwright shard** specs run in parallel workers exactly as before (`fullyParallel`).
- **Dependencies**: `build-shell` before `build-bin` (the binary embeds the shell), the builds before every browser group.
- **Nothing is `exclusive`** today. The flag exists for a group that measures wall-clock time and would be distorted by neighbours; benchmarks live in the perf workflow, not in `npm test`.

## Coverage parity

`scripts/test-runner/coverage.mjs` turns commands into units: test files (`node:`, `views:`, `ui:`), Playwright spec files (`pw:`, read from the config's `testMatch`), Go packages (`go:`, from `go list ./...`), type checks (`tsc:`), builds (`build:`) and checks (`check:`). It derives the set of the serial chain (`npm run test:serial`, expanded through `npm run` and `&&`) and the set of the groups from the same parser and fails on a unit that runs in no group (coverage dropped), runs only in a group, or runs in two groups. It runs in `tests/unit/test-runner.test.mjs`, in `npm run test:parity` and as a CI job. Adding a test file to a script of the serial chain without adding it to a group fails the unit test with the file named.

## CI

`.github/workflows/ci.yml`: `plan` reads the matrix from `node scripts/test.mjs --matrix`; `groups` runs `node scripts/test.mjs <id>` per group (the runner builds the artifacts the group needs); `parity` runs `--check-parity --deep`; `test` (the job the pages, build and docker jobs depend on) merges the group reports (`scripts/ci/collect-groups.mjs`) into `ci-reports`, the job summary and the Go coverage profile (groups write profiles when `CI` is set). The vanilla groups keep their own job so their result is visible on its own.
