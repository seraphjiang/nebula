# On-call drill

A repeatable incident exercise that measures how fast someone who has never seen Nebula gets from a pager message to the cause. Design: `docs/superpowers/specs/2026-12-29-oncall-drill-design.md`. It is not part of `npm test` (the player is a model); the seed, driver, scorer and orchestration have unit tests (`tests/drill/`).

## Prerequisites

- The dev data stack is up: `deploy/dev/datastack` (OpenSearch, ClickHouse, the demo Prometheus and the drill Prometheus `nebula-dev-drill-prometheus` on port 19091, `NEBULA_DEV_DRILL_PROM_PORT`). Ports come from `NEBULA_DEV_OS_PORT` (19200), `NEBULA_DEV_CH_HTTP_PORT` (18123).
- Go, Node, the Playwright chromium of this repo. The binary is built into a temp directory unless `NEBULA_UI_BIN` is set.

## Run it

1. `npm run drill:prepare` (`node scripts/drill.mjs prepare`) seeds the incident (`go run ./cmd/nebula-devdata seed-incident`), boots a throwaway Nebula on a loopback port with its own data directory, starts the browser driver and prints two lines: the driver command (`node scripts/drill/cli.mjs <port> <cmd>`) and the ticket. It refuses while a previous run still has live processes (`finish --force` that run first).
2. Play: give a fresh agent (empty directory, no repo access) the ticket, the driver command and `scripts/drill/player-prompt.md`. Nothing else: no hints, no knowledge of where things are. Save its tool calls to a file, one `<Tool>: <input>` line per call (for example `Bash: node scripts/drill/cli.mjs 4123 look`).
3. `npm run drill:finish -- --transcript <file>` (`finish [--force] [--transcript <file>] [--run <folder>]`) stops exactly the recorded processes (it checks each command line before signalling), scores, checks the evidence, writes `result.md` and prints it. `--force` stops and scores a run with no answer as a dead end. Without `--transcript` the result says "Transcript audit: NOT RUN" and the run is unaudited: do not use it as a baseline.

## Reading the scorecard

`result.md` has the verdict line (PASS, FAIL, DEAD END, INVALID when the audit found problems, and flags UNAUDITED and EVIDENCE PROBLEMS), a scorecard (time to first useful view, actions against the cap of 60, wrong turns, backtracks, hints always 0, dead end, evidence size against the 3 MB budget), the answer against the key in its three parts (service exact, cause contains a key word, first bad minute within 3 minutes, UTC), friction points with screenshots, what the player said about being lost, audit problems and evidence problems. Targets (a proposal until run 1): cause in under 5 minutes and under 25 actions, no dead end. Friction counts only what is plausible for a person (a label that does not say what it does, a missing link, an empty state with no next step), not model slips.

## Calibration run

The first baseline is calibrated once by a human: the user or a colleague plays the same drill by hand (same ticket, same prompt rules, `scripts/drill/cli.mjs` or the browser) and the scorecard is compared with the agent's. Friction only the agent had is discounted.

## Evidence

Each run writes `docs/ux/drill/<date>-r<n>/`: `steps.jsonl`, `shot-*.jpg`, one webm, `answer.json`, `result.md`. The check (`scripts/drill-evidence-check.mjs`) fails on absolute paths, hostnames other than the placeholder `localhost`, token-like strings and a folder over 3 MB or 300 files. `handoff.json` (port, ticket, pids, private directory) exists only while the run is live and is git-ignored; finish deletes it. The answer key lives in a private mode 0700 temp directory outside the folder and is deleted by finish. The drill session cookie exists only in the host process memory.

## Safety

Loopback only, throwaway data directory, throwaway data stores (`drill` namespaces). Never point the drill at real data or at the live site. The player's only way to act is the driver; isolation is enforced by the transcript audit, not a sandbox, so always audit. Processes are stopped by recorded pid only, never by name.

## Transcript format

One line per tool call: `<Tool>: <input>`. The only allowed call is `Bash` with exactly `node scripts/drill/cli.mjs <port> <look|click|type|key|back|wait|say|answer> [args]`, no chaining or redirects. Any other tool, or any other command, is an audit problem.
