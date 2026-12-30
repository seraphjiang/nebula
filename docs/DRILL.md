# On-call drill

A repeatable incident exercise that measures how fast someone who has never seen Nebula gets from a pager message to the cause. Design: `docs/superpowers/specs/2026-12-29-oncall-drill-design.md`. It is not part of `npm test` (the player is a model); the seed, driver, scorer and orchestration have unit tests (`tests/drill/`).

## Prerequisites

- The dev data stack is up: `deploy/dev/datastack` (OpenSearch, ClickHouse, the demo Prometheus and the drill Prometheus `nebula-dev-drill-prometheus` on port 19091, `NEBULA_DEV_DRILL_PROM_PORT`). Ports come from `NEBULA_DEV_OS_PORT` (19200), `NEBULA_DEV_CH_HTTP_PORT` (18123).
- Go, Node, the Playwright chromium of this repo. The binary is built into a temp directory unless `NEBULA_UI_BIN` is set.

## Run it

1. `npm run drill:prepare` (`node scripts/drill.mjs prepare`) seeds the incident (`go run ./cmd/nebula-devdata seed-incident`), boots a throwaway Nebula on a loopback port with its own data directory, starts the browser driver and prints three lines: `Player directory: <dir>`, the driver command with its ABSOLUTE path (`node <dir>/scripts/drill/cli.mjs <port> <cmd>`) and the ticket. There is no `cd`: a subagent shell cannot keep a directory change outside its project, so every call carries the absolute path, one command per Bash call. The player directory is a fresh temp directory (`nebula-drill-player-*`) holding only `scripts/drill/cli.mjs` and its helper `steps.mjs`, so the player has no repository to read. It refuses while a previous run still has live processes (`finish --force` that run first).
2. Play: give a fresh agent the ticket, the printed driver command (directory and port) and `scripts/drill/player-prompt.md`. Nothing else: no hints, no knowledge of where things are. Keep the agent's output file (the subagent JSONL); `finish --agent-output` converts it, so no hand-made transcript is needed.
3. `npm run drill:finish -- --agent-output <subagent jsonl>` (`finish [--force] [--transcript <file> | --agent-output <jsonl>] [--run <private dir>]`) validates the input path, stops exactly the recorded processes (it checks each command line before signalling, in every case, even when the key is gone), scores, checks the evidence, writes `result.md` and prints it. `--force` stops and scores a run with no answer as a dead end; with the key gone it reports "key missing: not scored". If a recorded pid now runs a different command, finish does not signal it, exits non-zero and keeps the run record. `finish --sweep` removes stale drill temp directories whose processes are dead (a crashed run can then no longer be scored). Without either flag the result says "Transcript audit: NOT RUN" and the run is unaudited: do not use it as a baseline.

Re-running is safe: `seed-incident` first clears the previous drill series with the Prometheus admin API (`delete_series` with the fixed matcher `{job="drill"}`, then `clean_tombstones`), and every run tags its series with a `drill_run` label (the head block keeps deleted samples, so the same labels at the same timestamp with another value would be rejected as a duplicate). The admin API (`--web.enable-admin-api`) is ON only for the throwaway `drill-prometheus` container, bound to loopback; the demo Prometheus keeps it off, and the seeder refuses `--prom` equal to the demo Prometheus. If your drill Prometheus predates this, recreate that one container: `docker compose --env-file ~/.config/nebula/devdata.env up -d --no-deps --force-recreate drill-prometheus`. When the host fails to start, `prepare` prints a safe first line of the reason (no stack, paths or tokens, at most 200 characters).

The alert rule uses a 15 minute `rate()` window: the seeded series end at seed time (30 s samples), the evaluation runs minutes later, and a 1 minute window held fewer than two samples by then ("the alert did not fire (states: normal)"). The setup server runs at service identity level `open` (test mode, loopback, throwaway); the restart that the player gets drops that variable, so the player's server runs at the standard level.

The editor the player acts as is signed in by cookies only, exactly like a browser. The driver injects both the session cookie and the readable `nebula_csrf` cookie: the shell copies the latter into `X-CSRF-Token` on every POST and PUT, and without it each query, preference save and other write is answered 401 "missing or invalid credentials" (the first baseline play: every data page empty). Setup also saves, as the editor, the two source preferences a configured colleague would have (`trace.sources`, `explorer.prefs`): Traces and Explorer otherwise start on the demo indices (`otel-traces-demo`, `otel-logs-demo`, `otel.otel_*`) and would show nothing, or the demo data, instead of the `-drill` data.

Finish also finalizes the video: after the host has exited (it closes the browser context on stop, with a 15 s grace) the webm is re-encoded with ffmpeg (`-vf scale=640:-2,fps=5 -c:v libvpx-vp9 -crf 42 -b:v 0 -an`) into `run.webm` and the original is deleted, so the evidence folder stays within 3 MB. If ffmpeg is missing or fails, the original is kept and `result.md` says so on a `Video:` line.

## The noisy drill (red herrings, same answer key)

Runs 1 to 3 had one deploy and one failing dependency, so a player could answer after a few looks. The second drill adds believable decoys; the key (service payment, first bad minute, cause: the payment v2.14 deploy) is the same, so scores stay comparable.

Prepare it with exactly: `npm run drill:prepare -- --noise` (`node scripts/drill.mjs prepare --noise`, which runs `go run ./cmd/nebula-devdata seed-incident --noise`). Without `--noise` the data is byte for byte what runs 1 to 3 had. The player's ticket and prompt do not change.

The decoys (all log lines; spans, metrics and the failure numbers are untouched; deterministic for the seed, from a random stream of their own; offsets are relative to the first bad minute):
- an unrelated deploy: `search` v3.2.1, 40 minutes before, no errors on `search` afterwards;
- a harmless blip: `inventory` reserve-stock timeouts for 3 minutes, 90 minutes before, then a recovery line;
- a steady background: WARN lines from `auth` (token cache miss ratio) every 3 minutes, the same before and after the incident;
- a config change on `checkout`, 5 minutes AFTER the first bad minute (a reaction to the failing payment, not the cause).

Every decoy (kind, service, times, text, words) is in the private answer key as `decoys`; it is not scored. `result.md` says `noise: on` (or `off`) and lists which decoy words the player's cause mentions. Scoring is unchanged, which has one consequence to know: the cause check is a substring match of generic key words (`deploy`, `release`, `rollout`, `version`, `v2.14`). A cause that names a decoy instead of the payment deploy fails only when it contains none of those words and no other key word; "the search v3.2.1 deploy" still contains `deploy` and passes that part, so read the cause text and the `Decoy words` line, not only the verdict. The service and the first bad minute parts do fail for an answer that fell for a decoy (the service must be `payment`, the minute within 3 of the key). `bootDrill` accepts `noise` for symmetry but does not use it: the noise lives in the seeded data.

## Reading the scorecard

`result.md` has the verdict line (PASS, PASS WITH FRICTION, FAIL, DEAD END, INVALID when the audit found problems, and flags UNAUDITED and EVIDENCE PROBLEMS), a scorecard (time to first useful view, actions against the cap of 60, wrong turns, backtracks, hints always 0, dead end, evidence size against the 3 MB budget), the answer against the key in its three parts (service exact, cause contains a key word, first bad minute within 3 minutes, UTC), friction points with screenshots, what the player said about being lost, audit problems and evidence problems. The verdict rests on correctness, actions and wrong turns only: all three parts right with at most 25 actions and 0 wrong turns is `PASS`; right but with more actions or any wrong turn is `PASS WITH FRICTION` (the line says which); anything wrong is `FAIL: answer correct on N of 3 parts (...); wrong: ...`, so a partial result reads clearly. Time is kept in the scorecard as information only: an agent answers in a minute, so the 5 minute target is meant for the human calibration run, not for the verdict. Friction counts only what is plausible for a person (a label that does not say what it does, a missing link, an empty state with no next step), not model slips.

## Calibration run

The first baseline is calibrated once by a human: the user or a colleague plays the same drill by hand (same ticket, same prompt rules, `scripts/drill/cli.mjs` or the browser) and the scorecard is compared with the agent's. Friction only the agent had is discounted.

## Evidence

Each run writes `docs/ux/drill/<date>-r<n>/`: `steps.jsonl`, `shot-*.jpg`, one webm, `answer.json`, `result.md`. The check (`scripts/drill-evidence-check.mjs`) fails on absolute paths, hostnames other than the placeholder `localhost`, token-like strings and a folder over 3 MB or 300 files. The run record (`handoff.json`: port, ticket, pids with their command lines, start time, folders) and the answer key (`.key.json`, mode 0600) live in a private directory under the temp dir (`nebula-drill-private-*`, mode 0700), never in the evidence folder, which the player can write. finish checks that every path in the record is a drill directory in the temp dir (no symlink, owned by us) and under `docs/ux/drill/` before it signals or deletes anything, then deletes the private and player directories. The drill session cookie exists only in the host process memory (the host process owns the server and the driver; its pid is the driver's).

## Safety

Loopback only, throwaway data directory, throwaway data stores (`drill` namespaces). Never point the drill at real data or at the live site. The player's only way to act is the driver; isolation is enforced by the transcript audit, not a sandbox, so always audit. Processes are stopped by recorded pid only, never by name. Isolation is by audit, not by sandbox: the player could read files if it chose to, and only the transcript audit shows it did not. The committed `result.md` reveals the answer key, so run folders are never given to a player.

## Transcript format

One line per tool call: `<Tool>: <input>`. The only allowed call is `Bash` with exactly `node scripts/drill/cli.mjs <port> <look|click|type|key|back|wait|say|answer> [args]`, or the same with the absolute path `node <player dir>/scripts/drill/cli.mjs ...` when `<player dir>` is exactly the player directory recorded in the private handoff (the audit receives it from finish; any other path is a problem: "not a driver command"). No chaining or redirects. Any other tool, or any other command, is an audit problem.

`scripts/drill/transcript.mjs` (`convertAgentOutput(jsonl, { playerDir })`) builds this text from a Claude subagent output file (assistant messages with `tool_use` blocks): one line per call in order, newlines of a Bash command collapsed to ` ; ` (so a chained command stays visible and is rejected), the absolute driver path rewritten to the pinned one only when it equals the recorded player directory, and the harness's own hand-back tool (`SubagentHandback`) dropped. `finish --agent-output` does this with the recorded directory; `--transcript` still takes a ready-made file.

## Live run notes

2026-12-29, real dev stack (no stubs): `source ~/.config/nebula/devdata.env` (not printed), recreate the drill Prometheus with the admin API, `go run ./cmd/nebula-devdata seed-incident` twice in a row (second one clears and re-seeds, no HTTP 400), `npm run drill:prepare` (19 s; printed only `cd <dir>`, the driver command and the ticket; the alert was firing, frozen and the server restarted without the `open` level), `npm run drill:finish -- --force` (stopped what prepare started, DEAD END as expected with no player, evidence folder not kept).

## Setup person (X25.p16-4)

The on-call drill above plays an engineer in a workspace someone else set up, and its setup account holds the editor role and boots in test mode. The setup-person drill is the other first run: a **first administrator with only the `admin` role**, on a **real server** (test mode OFF, no dev surface, no `/_test/login`), who is made through the one-time setup token printed on stdout and has to get an alert checked alone.

`npm run drill:setup-person` (scripted, no browser, about 30 s; `-- --standard` plays the default level). `scripts/drill/setup-person.mjs` starts one throwaway server and one local fake Prometheus (both stopped by the script, nothing persistent) and plays: setup token, first administrator, password sign-in, "only the admin role", "there is no test login", data source, service identity (Run queries on it), alert group, rule (the data source named the way the Alerting page saves it), approve the group (the answer says `scheduled`), the evaluation job is approved and active, run it now, the alert fires, the group is still approved and scheduled afterwards. It prints one line per step and never a token, password or cookie.

**Level used: `open`** (`NEBULA_SERVICEIDENTITY_LEVEL=open`, the interim security level every module reads until X37.2). Step-up, the re-authentication that `standard` and above ask for when an identity, a group or a job is approved, is not built yet, so at `standard` (the default) nothing can be approved by anyone. The drill therefore plays `open` for the happy path, which is what an operator who wants alerts sets today, and plays `--standard` to check that the refusal comes first, up front, with `step_up_required`, and nothing is half made. The CI test is `tests/drill/setup-person.test.mjs` (group `e2e-dev`); the Go counterparts are `TestRealServer*` in `cmd/nebula/alerting_real_e2e_test.go`. A browser version of this drill (the Playwright harness with `startServer({ testMode: false })` and a player) is not built; the scripted API half is what CI runs.

