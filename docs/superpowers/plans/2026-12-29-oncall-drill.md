# On-call incident drill Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A repeatable, recorded incident exercise in which a fresh agent plays an on-call engineer in a real browser against a throwaway Nebula, and a scorer turns the run into friction evidence.

**Architecture:** A deterministic incident generator (extends `core/sampledata`) is seeded into a namespaced corner of the dev data stack; a drill bootstrap starts a throwaway Nebula on a loopback port with an editor user and a firing alert; a small driver (Playwright behind a local control port plus a CLI) is the only way the player acts; a scorer reads the recorded steps, the answer and the key.

**Tech Stack:** Go (generator, seeder, tests), Node 22 + Playwright (driver, bootstrap, scorer, `node --test`), the existing harness in `tests/harness`, the UX evidence conventions in `docs/ux/`.

**Spec:** `docs/superpowers/specs/2026-12-29-oncall-drill-design.md` (read its "Builder check: answers" section; they are decisions).

## Global Constraints

- Security first: the drill runs only on loopback ports, with throwaway data and a throwaway data directory; it never touches the live site, `~/.config/nebula`, or its tokens. Only containers named `nebula-dev-*` may be touched.
- The repo is public: scenario data is synthetic and generic; no hostnames, accounts, absolute home paths or tokens in code, docs or recordings.
- The player gets only a URL, a signed-in browser session, the ticket and the driver CLI. No token appears in a URL, a screenshot or the transcript.
- Player role: editor, workspace preconfigured (Explorer, Metrics, Traces, Dashboards, Alerting; data sources for logs, metrics, traces).
- No hints. A run ends at the cap (default 30 minutes or 60 actions) and is scored as a dead end.
- Answer scoring: service exact; first bad minute within 3 minutes; cause contains one of `deploy`, `release`, `rollout`, `version`.
- Evidence under `docs/ux/drill/<date>-<run>/`: reduced-size screenshots, one compressed webm, size budget 3 MB per run.
- Quick tests stay quick: the drill itself needs a model and is not part of `npm test`; its driver, bootstrap, seed and scorer have unit tests that are.
- Every shipped Go migration rule applies (none are touched here); `docs/BACKLOG.md` X25 gets the items; commits end with the Co-Authored-By trailer in AGENTS.md.
- Service naming: the generator's service is `payment` (not `payments`); the key and the ticket use `payment`.

## Review Focus

1. A run that crashes or is abandoned mid-way leaves servers and a browser running: `prepare` records pids, `finish --force` stops exactly those (never by name pattern).
2. The player types an answer in the wrong shape (missing field, minute as "ten past three", two services): refuse with a plain error, do not count it as the final answer until valid.
3. Time moves during a run (30 minutes): the scenario is anchored at seed time (alert fired 10 minutes before `now`, bad deploy 25 minutes before), and the default "last 1 hour" range still shows it at the end of the run.
4. The driver is asked to click something that is not on the page, or the page navigates mid-click: return a plain error, count it as a wrong action, keep the run alive.
5. Screenshots and the video can contain a session cookie, a token field or a path: the sign-in is done by cookie injection, and the evidence check scans the folder before commit.

---

## File structure

- `core/sampledata/incident.go` (+ `incident_test.go`): `GenerateIncident`, the key.
- `cmd/nebula-devdata/incident.go` (+ test): `seed-incident` subcommand, namespaced sinks.
- `scripts/drill/env.mjs`: boot a throwaway Nebula, data sources, editor user, alert rule group.
- `scripts/drill/driver.mjs` (server), `scripts/drill/cli.mjs` (client): the only way the player acts.
- `scripts/drill/steps.mjs`: step log format shared by the driver and the scorer.
- `scripts/drill-score.mjs`, `scripts/drill-evidence-check.mjs`, `scripts/drill.mjs` (`prepare` / `finish`).
- `scripts/drill/player-prompt.md`: the instruction text for the player.
- `tests/drill/*.test.mjs`: unit tests, registered in `tests/groups.json` and `package.json` `test:unit`.

### Task 1: Incident generator

**Files:** Create `core/sampledata/incident.go`, `core/sampledata/incident_test.go`. Modify nothing else.

**Interfaces:**
- Produces: `type IncidentKey struct { Service string; FirstBad time.Time; CauseWords []string; AlertFiredAt time.Time }` and `func GenerateIncident(now time.Time, seed int64) (*Dataset, IncidentKey)`; the dataset covers `[now-2h, now]`, services as in `Generate` (`frontend`, `checkout`, `auth`, `inventory`, `payment`).

- [ ] **Step 1: Write the failing tests** in `incident_test.go`: `TestIncidentIsDeterministic` (same seed, same span and log counts and first/last ids); `TestPaymentErrorsStartAtFirstBad` (payment server-span error ratio before `FirstBad-5m` is below 0.03, after `FirstBad+2m` is above 0.4; `FirstBad` equals `now-25m` truncated to the grid); `TestCheckoutTimeoutsFollow` (checkout error ratio after the incident is at least 3 times the ratio before it, and every failing checkout trace contains a failing payment span); `TestDeployMarkerLog` (exactly one log line, service `payment`, level INFO, body contains the word `deployed`, at `FirstBad`); `TestKeyHasCauseWordsAndAlertTime` (`AlertFiredAt == now-10m`, `CauseWords` contains `deploy`).
- [ ] **Step 2: Run** `go test ./core/sampledata -run Incident` and see it fail to compile.
- [ ] **Step 3: Implement** `GenerateIncident` by reusing the existing trace tree generator with a time-dependent override of `payment` (`failP` raised to 0.6, `selfMs` multiplied by 6 after `FirstBad`); add the deploy log; leave `Generate` unchanged and its tests green.
- [ ] **Step 4: Run** `go test -race ./core/sampledata` and see all pass.
- [ ] **Step 5: Commit** `X25: incident generator for the on-call drill`.

### Task 2: Namespaced seeding

**Files:** Create `cmd/nebula-devdata/incident.go`, `cmd/nebula-devdata/incident_test.go`. Modify `cmd/nebula-devdata/main.go` (subcommand switch) and `sinks.go` only to take names as parameters.

**Interfaces:**
- Consumes: `GenerateIncident` (Task 1).
- Produces: subcommand `nebula-devdata seed-incident [--key-out FILE] [--prom URL]`; names `otel-logs-drill`, `otel-traces-drill` (OpenSearch), database `drill` (ClickHouse), Prometheus job label `drill`; the key written as JSON to `--key-out` (mode 0600), never printed.

- [ ] **Step 1: Write the failing test** `TestIncidentNamesNeverTouchDemoData`: the namespace constants differ from `osLogs`, `osSpans`, `chLogs`, `chTraces`, and the truncate statements only name the `drill` database.
- [ ] **Step 2: Run** `go test ./cmd/nebula-devdata`; it fails.
- [ ] **Step 3: Implement** the subcommand and parameterise the sink functions by name set; a live check is skipped unless `NEBULA_DEVDATA_LIVE=1`.
- [ ] **Step 4: Decide data source scoping** (decision for the implementer, record it in the spec's builder section): read how an OpenSearch and a Prometheus data source are configured (`core/server/connector`); if a data source cannot be limited to `drill-*` and the job label, run a second Prometheus container named `nebula-dev-drill-prometheus` on a separate port in `deploy/dev/datastack/compose.yml` and seed it, so the demo series do not mix with the incident series (same service names). Keep every name starting with `nebula-dev-`.
- [ ] **Step 5: Run** `go test -race ./cmd/nebula-devdata`, then `scripts/devdata.sh status` still passes. Commit.

### Task 3: Drill bootstrap

**Files:** Create `scripts/drill/env.mjs`, `tests/drill/env.test.mjs`.

**Interfaces:**
- Consumes: `startServer`, `installExtension` from `tests/harness/server.mjs`; `httpLogin` from `tests/harness/auth.mjs`.
- Produces: `export async function bootDrill({ keyFile, dataEndpoints }): Promise<{ url: string, cookie: { name: string, value: string }, stop: () => Promise<void>, pids: number[] }>`.

- [ ] **Step 1: Write the failing test** `bootDrill signs in an editor, shows the alert, and stops cleanly` against a fake endpoint set: after boot, `GET /v1/alerting/groups` with the editor's cookie lists one group whose rule is named "checkout error ratio above 5%" and one firing instance; `GET /v1/extensions` lists the five extensions; the editor gets 403 on `POST /v1/extensions`; after `stop()` the port refuses connections.
- [ ] **Step 2: Run** `node --test tests/drill/env.test.mjs`; it fails (module missing).
- [ ] **Step 3: Implement** `bootDrill`: start the binary with a temp data directory and loopback allowance; create an `editor` user; create the data sources against the drill endpoints; create a service identity, the rule group and its approval as admin through the API; make the evaluator fire the alert, and if that cannot be made deterministic write the firing instance and history through the store (spec point 1); return the editor session cookie (injected into the browser later, never placed in a URL).
- [ ] **Step 4: Run** the test and see it pass; run it twice to check ports are released. Commit.

### Task 4: Driver (server and CLI)

**Files:** Create `scripts/drill/driver.mjs`, `scripts/drill/cli.mjs`, `scripts/drill/steps.mjs`, `tests/drill/driver.test.mjs`, `tests/drill/fixture.html`.

**Interfaces:**
- Produces: `startDriver({ baseUrl, cookie, outDir, capActions = 60, capMs = 1_800_000 }): Promise<{ port: number, stop(): Promise<void> }>`; CLI `node scripts/drill/cli.mjs <port> <cmd> [args]` with commands `look`, `click <ref|text>`, `type <ref> <text>`, `key <name>`, `back`, `wait <seconds>`, `say <text>` (think-aloud, logged), `answer service=<s> cause=<c> first_bad=<HH:MM>`; `steps.mjs` exports `appendStep(outDir, step)` and `readSteps(dir)` with step shape `{ n, at, action, target, expected, saw, url, shot }`.
- `look` returns: page title, URL path, visible headings and text (trimmed), and a numbered list of interactive elements (role, name, ref) in reading order; it saves a reduced screenshot to `outDir`.

- [ ] **Step 1: Write failing tests** on `fixture.html`: `look lists controls with refs`; `click by ref changes the page and logs a step`; `click on a missing target returns an error and logs a wrong action but the run goes on`; `the cap ends the run (action 61 returns "run ended")`; `answer with a missing field is refused and is not final`; `the log never contains the cookie value`.
- [ ] **Step 2: Run** `node --test tests/drill/driver.test.mjs`; it fails.
- [ ] **Step 3: Implement** the driver over Playwright chromium (reuse `chromiumPath()` from `scripts/lib/ux-env.mjs`), cookie injected into the context, `recordVideo` on, control port bound to `127.0.0.1` with a random token the CLI reads from a file in `outDir` (not printed).
- [ ] **Step 4: Run** the tests; pass. Commit.

### Task 5: Scorer and evidence check

**Files:** Create `scripts/drill-score.mjs`, `scripts/drill-evidence-check.mjs`, `tests/drill/score.test.mjs`.

**Interfaces:**
- Consumes: `readSteps` (Task 4), the key JSON (Task 2).
- Produces: `export function score({ steps, answer, key }): { correct: boolean, firstUsefulMs: number | null, actions: number, wrongTurns: number, backtracks: number, hints: 0, deadEnd: boolean, friction: { n: number, kind: string, note: string }[] }`; `checkEvidence(dir)` returning `{ ok: boolean, problems: string[] }`.

- [ ] **Step 1: Write failing tests**: a hand-made steps list that reaches the payment service logs within 5 actions scores `firstUsefulMs` set and `wrongTurns 0`; a list that bounces between Explorer and Metrics three times scores `backtracks >= 3`; answers `service=payment first_bad=<key+2m>` with cause "bad deploy" is correct, `first_bad=<key+4m>` is not, `service=payments` is not; a run with 60 actions and no answer is `deadEnd`; a transcript line showing a file read outside the driver fails the audit (`problems` names it); evidence check flags a folder containing the strings `Bearer `, `/home/`, a cookie value, or more than 3 MB.
- [ ] **Step 2: Run** `node --test tests/drill/score.test.mjs`; fails.
- [ ] **Step 3: Implement**: a "useful view" is the first step whose URL path is Explorer, Metrics or Traces and whose `saw` text mentions the failing service; a wrong turn is a page change with no later step using it; a backtrack is `back` or a return to a page seen in the last 3 steps; friction also lists any step gap over 20 seconds and any repeated `look` of the same page.
- [ ] **Step 4: Run** tests; pass. Commit.

### Task 6: Orchestration, player prompt and docs

**Files:** Create `scripts/drill.mjs`, `scripts/drill/player-prompt.md`, `docs/DRILL.md`. Modify `package.json` (scripts `drill:prepare`, `drill:finish`, `test:unit` list), `tests/groups.json`, `core/dev/graph/default.go` (accounting), `AGENTS.md` (rule and row), `docs/BACKLOG.md`.

**Interfaces:**
- `node scripts/drill.mjs prepare` seeds, boots, starts the driver, writes `<run>/handoff.json` (driver port, ticket text, pids) and prints only the driver command and the ticket; `node scripts/drill.mjs finish [--force]` stops exactly the recorded pids, scores, runs the evidence check, writes `result.md` and prints the scorecard.

- [ ] **Step 1: Write the failing test** `finish --force stops only recorded pids and leaves others alone` (spawn a decoy process, run prepare against stubs, finish, assert decoy alive and the recorded one gone).
- [ ] **Step 2: Run** it; fails.
- [ ] **Step 3: Implement** `prepare` and `finish`, the player prompt (an engineer who has never used this tool, no documentation but the app, think aloud with `say`, say when lost, answer with `answer`), and `docs/DRILL.md` (how to run, how to read the scorecard, the calibration run).
- [ ] **Step 4: Run** `npm run test:quick` and see GREEN; register the new files in the dev graph and the groups. Commit.

### Task 7: Baseline run and findings (coordinator)

- [ ] **Step 1:** run `scripts/devdata.sh up`, then `node scripts/drill.mjs prepare`, spawn the player subagent with `player-prompt.md`, the ticket and the driver command, working in an empty directory.
- [ ] **Step 2:** `node scripts/drill.mjs finish`; read `result.md`, the video and the screenshots.
- [ ] **Step 3:** ask the user (or a colleague) to run the same drill once by hand and compare; keep only friction a person would plausibly hit.
- [ ] **Step 4:** add ranked findings to `docs/BACKLOG.md` under X25 with evidence links, delegate fixes, rerun, write the delta into `docs/UX-REVIEW-3.md`. Set the target from the baseline.

## Self-review

- Spec coverage: scenario data (Tasks 1, 2), ticket and role (Tasks 3, 6), player isolation and driver (Tasks 4, 6), recorder (Task 4 `recordVideo`, screenshots), scorecard and audit (Task 5), evidence rules (Task 5, 6), loop and delta (Task 7), targets after run 1 (Task 7).
- Names checked across tasks: `GenerateIncident`/`IncidentKey`, `bootDrill`, `startDriver`, `readSteps`/`appendStep`, `score`, `checkEvidence`.
- Proportion: tasks list signatures and test names; bodies are left to the implementer except where a rule is fixed by the spec.
