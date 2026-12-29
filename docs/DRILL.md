# On-call drill

A repeatable incident exercise that measures how fast someone who has never seen Nebula gets from a pager message to the cause. Design: `docs/superpowers/specs/2026-12-29-oncall-drill-design.md`. It is not part of `npm test` (the player is a model); the seed, driver, scorer and orchestration have unit tests (`tests/drill/`).

## Prerequisites

- The dev data stack is up: `deploy/dev/datastack` (OpenSearch, ClickHouse, the demo Prometheus and the drill Prometheus `nebula-dev-drill-prometheus` on port 19091, `NEBULA_DEV_DRILL_PROM_PORT`). Ports come from `NEBULA_DEV_OS_PORT` (19200), `NEBULA_DEV_CH_HTTP_PORT` (18123).
- Go, Node, the Playwright chromium of this repo. The binary is built into a temp directory unless `NEBULA_UI_BIN` is set.

## Run it

1. `npm run drill:prepare` (`node scripts/drill.mjs prepare`) seeds the incident (`go run ./cmd/nebula-devdata seed-incident`), boots a throwaway Nebula on a loopback port with its own data directory, starts the browser driver and prints three lines: `cd <player directory>`, the driver command (`node scripts/drill/cli.mjs <port> <cmd>`) and the ticket. The player directory is a fresh temp directory (`nebula-drill-player-*`) holding only `scripts/drill/cli.mjs` and its helper `steps.mjs`, so the pinned command runs there unchanged and the player has no repository to read. It refuses while a previous run still has live processes (`finish --force` that run first).
2. Play: give a fresh agent the printed player directory as its working directory, the ticket, the driver command and `scripts/drill/player-prompt.md`. Nothing else: no hints, no knowledge of where things are. Save its tool calls to a file, one `<Tool>: <input>` line per call (for example `Bash: node scripts/drill/cli.mjs 4123 look`).
3. `npm run drill:finish -- --transcript <file>` (`finish [--force] [--transcript <file>] [--run <private dir>]`) validates the transcript path, stops exactly the recorded processes (it checks each command line before signalling, in every case, even when the key is gone), scores, checks the evidence, writes `result.md` and prints it. `--force` stops and scores a run with no answer as a dead end; with the key gone it reports "key missing: not scored". If a recorded pid now runs a different command, finish does not signal it, exits non-zero and keeps the run record. `finish --sweep` removes stale drill temp directories whose processes are dead (a crashed run can then no longer be scored). Without `--transcript` the result says "Transcript audit: NOT RUN" and the run is unaudited: do not use it as a baseline.

Re-running is safe: `seed-incident` first clears the previous drill series with the Prometheus admin API (`delete_series` with the fixed matcher `{job="drill"}`, then `clean_tombstones`), and every run tags its series with a `drill_run` label (the head block keeps deleted samples, so the same labels at the same timestamp with another value would be rejected as a duplicate). The admin API (`--web.enable-admin-api`) is ON only for the throwaway `drill-prometheus` container, bound to loopback; the demo Prometheus keeps it off, and the seeder refuses `--prom` equal to the demo Prometheus. If your drill Prometheus predates this, recreate that one container: `docker compose --env-file ~/.config/nebula/devdata.env up -d --no-deps --force-recreate drill-prometheus`. When the host fails to start, `prepare` prints a safe first line of the reason (no stack, paths or tokens, at most 200 characters).

The alert rule uses a 15 minute `rate()` window: the seeded series end at seed time (30 s samples), the evaluation runs minutes later, and a 1 minute window held fewer than two samples by then ("the alert did not fire (states: normal)"). The setup server runs at service identity level `open` (test mode, loopback, throwaway); the restart that the player gets drops that variable, so the player's server runs at the standard level.

The editor the player acts as is signed in by cookies only, exactly like a browser. The driver injects both the session cookie and the readable `nebula_csrf` cookie: the shell copies the latter into `X-CSRF-Token` on every POST and PUT, and without it each query, preference save and other write is answered 401 "missing or invalid credentials" (the first baseline play: every data page empty). Setup also saves, as the editor, the two source preferences a configured colleague would have (`trace.sources`, `explorer.prefs`): Traces and Explorer otherwise start on the demo indices (`otel-traces-demo`, `otel-logs-demo`, `otel.otel_*`) and would show nothing, or the demo data, instead of the `-drill` data.

## Reading the scorecard

`result.md` has the verdict line (PASS, FAIL, DEAD END, INVALID when the audit found problems, and flags UNAUDITED and EVIDENCE PROBLEMS), a scorecard (time to first useful view, actions against the cap of 60, wrong turns, backtracks, hints always 0, dead end, evidence size against the 3 MB budget), the answer against the key in its three parts (service exact, cause contains a key word, first bad minute within 3 minutes, UTC), friction points with screenshots, what the player said about being lost, audit problems and evidence problems. Targets (a proposal until run 1): cause in under 5 minutes and under 25 actions, no dead end. Friction counts only what is plausible for a person (a label that does not say what it does, a missing link, an empty state with no next step), not model slips.

## Calibration run

The first baseline is calibrated once by a human: the user or a colleague plays the same drill by hand (same ticket, same prompt rules, `scripts/drill/cli.mjs` or the browser) and the scorecard is compared with the agent's. Friction only the agent had is discounted.

## Evidence

Each run writes `docs/ux/drill/<date>-r<n>/`: `steps.jsonl`, `shot-*.jpg`, one webm, `answer.json`, `result.md`. The check (`scripts/drill-evidence-check.mjs`) fails on absolute paths, hostnames other than the placeholder `localhost`, token-like strings and a folder over 3 MB or 300 files. The run record (`handoff.json`: port, ticket, pids with their command lines, start time, folders) and the answer key (`.key.json`, mode 0600) live in a private directory under the temp dir (`nebula-drill-private-*`, mode 0700), never in the evidence folder, which the player can write. finish checks that every path in the record is a drill directory in the temp dir (no symlink, owned by us) and under `docs/ux/drill/` before it signals or deletes anything, then deletes the private and player directories. The drill session cookie exists only in the host process memory (the host process owns the server and the driver; its pid is the driver's).

## Safety

Loopback only, throwaway data directory, throwaway data stores (`drill` namespaces). Never point the drill at real data or at the live site. The player's only way to act is the driver; isolation is enforced by the transcript audit, not a sandbox, so always audit. Processes are stopped by recorded pid only, never by name. Isolation is by audit, not by sandbox: the player could read files if it chose to, and only the transcript audit shows it did not. The committed `result.md` reveals the answer key, so run folders are never given to a player.

## Transcript format

One line per tool call: `<Tool>: <input>`. The only allowed call is `Bash` with exactly `node scripts/drill/cli.mjs <port> <look|click|type|key|back|wait|say|answer> [args]`, no chaining or redirects. Any other tool, or any other command, is an audit problem.

## Live run notes

2026-12-29, real dev stack (no stubs): `source ~/.config/nebula/devdata.env` (not printed), recreate the drill Prometheus with the admin API, `go run ./cmd/nebula-devdata seed-incident` twice in a row (second one clears and re-seeds, no HTTP 400), `npm run drill:prepare` (19 s; printed only `cd <dir>`, the driver command and the ticket; the alert was firing, frozen and the server restarted without the `open` level), `npm run drill:finish -- --force` (stopped what prepare started, DEAD END as expected with no player, evidence folder not kept).
