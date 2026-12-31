# Audit log: what it proves, and what it does not

The audit log (`audit.db`, `core/server/audit`) is append-only for the server: database triggers refuse an UPDATE or a DELETE, and every row carries a SHA-256 hash chained to the row before it. That protects against a bug or an application path that tries to change history. It does **not** protect against someone who can write the file: they can drop the triggers, edit a row, cut the end, or recompute every hash from some row on, and a chain made only of unkeyed hashes then verifies. R153-01 adds what makes that visible, and says plainly where it stops.

## What the server does

- **Checkpoints.** The head of the chain (row number and hash) is written to `<db dir>/audit.checkpoints` every `audit.checkpoint_every` rows (default 1000), at start (after a sound check) and at a clean shutdown. Every line carries a MAC with a key held in the vault (secret `audit/checkpoint-key`, 32 random bytes made once; it survives a master key rotation), and the MAC covers the MAC of the line before, so a line cannot be edited, removed from the middle or forged without the key. A broken chain is never anchored.
- **Where the writer cannot reach.** `audit.anchor_file` gets every line too, and `audit.anchor_command` (a program, no shell, the line on its standard input, 15 seconds) can post it elsewhere. Point them at a different mount, an append-only or write-once file, a log host. **This is the real protection**: a checkpoint file next to the database can be rewritten by whoever rewrites the database.
- **Check at start.** The last `audit.verify_startup_rows` rows (default 5000) are recomputed and every checkpoint is compared with the database.
- **Check on a schedule.** The whole chain is verified every `audit.verify_interval` (default 24 hours, 0 turns it off, hot reloadable). The result is an audit event `audit.verify`.
- **On a break.** The server logs an error that starts `AUDIT LOG INTEGRITY CHECK FAILED`, sends the notice `audit.chain_broken` to the administrators of every workspace (through the notification channels that receive system notices), and `/healthz` says `degraded`. `/healthz` carries the state word only, never a detail. The server keeps running: a log that cannot be trusted is still better read than a server that is down, and the next steps are for the operator.
- **On demand.** `nebula audit verify [--data DIR] [--from SEQ] [--anchor FILE]` on the server (read only, exit code 0 sound, 1 broken, 2 could not check), and `GET /v1/audit/verify` for an administrator.

## What each check can see

Four layers, each with what it needs to be defeated:

1. **The chain.** Every row hash chains to the row before. Since R155-01 a new row's hash is an **HMAC with a key held in the vault** (secret `audit/row-key`, separate from the checkpoint key; each row stores its scheme `hv` and the key id `kid`, so rotating the key never invalidates an old row). Rows written before the upgrade keep their unkeyed hash and verify as they were. Without a vault the rows stay unkeyed (`rowsKeyed: false`, a warning at start): the chain then guards against accident only.
2. **Checkpoints.** The head every `audit.checkpoint_every` rows in `audit.checkpoints`, each line with a MAC chained to the line before; each new row names the last checkpoint (`cp_ref`) inside its hash.
3. **The sealed head.** At every checkpoint, including the last one at a clean shutdown (the vault closes after every module, so the final head is sealed too; R156-02), the head (row number and hash) is also written into the vault (secret `audit/sealed-head`, written without an audit row). After a crash or a kill there is no shutdown checkpoint: the sealed head is then as old as the last periodic one. The check refuses a log, or a checkpoint file, that ends before it.
4. **An external copy** (`audit.anchor_file`, `audit.anchor_command`).

Once a keyed row exists, the check refuses an unkeyed row after it and an empty checkpoint reference after the first one (kind `scheme_downgrade`), so rewriting from some row on without the keys is found.

| Tampering | Found by (and what it needs) |
|---|---|
| A row edited, or removed from the middle | the chain alone |
| The end of the log cut | a checkpoint line, the sealed head or an external copy that records a later row |
| Chain rewritten from some row **with keys** (needs the vault and its master key) | outside the model; the external copy still finds it |
| Chain rewritten from some row without the keys | `scheme_downgrade` (unkeyed row after keyed ones), or `row_changed` |
| **Whole chain rewritten unkeyed, empty references, checkpoint file removed** (the R155-01 attack) | the sealed head (`chain_rewritten`: the row at the sealed number has another hash); `scheme_downgrade` for a rewrite from a middle row. On a site that has no vault nothing records the head: not found without an external copy |
| Checkpoint file edited or forged | its MAC (`checkpoint_altered`) |
| Checkpoint file cut or removed, rows kept | `checkpoint_missing` (the rows name it) and `head_rolled_back` (the file ends before the sealed head) |
| **Rows and checkpoint file cut together to an earlier checkpoint** | the sealed head (`head_rolled_back`) with `audit.verify_interval` or any start or `nebula audit verify`; the external copy likewise. **Hidden by** an older copy of `vault.db` restored with them |
| Rows, checkpoint file **and** vault restored from one older backup | **not found** by anything in the host: this is what a restore is. Say so with `nebula audit reseal --confirm`; an external copy still holds the later lines and finds it |
| Vault wiped or replaced | every checkpoint line fails its MAC (`checkpoint_altered`), and keyed rows name a key the new vault lacks (`row_key_missing`) |
| Only the sealed secret removed from the vault | not found (nothing compares); needs the master key, the same step as editing the vault. The next checkpoint seals again |
| Vault, rows, checkpoint file and every external target all rewritten | outside the model |

Which setting protects what: the rows are keyed whenever the site has a vault. The sealed head needs a vault and `audit.checkpoint_every` (default 1000: a cut of fewer rows than that since the last checkpoint is not seen; lower it where that matters). An external copy needs `audit.anchor_file` or `audit.anchor_command`; **without one the route says `anchorConfigured: false` and the note `no_external_anchor`**, because every in-host record can be rolled back together by someone who restores an older copy of the whole data directory, vault included.

`nebula audit verify` on data written by an older version that the new server has not opened yet exits 2 with "this audit data was written by an older version: start the new server once ...". If the row key cannot be read from the vault at start, a keyed log refuses every row (fail closed): `/healthz` says `degraded`, the route and the command say `row_key_unreadable`, and the administrators get the inbox notice `audit.row_key_unreadable` (not the tampering notice).

A start-up check of the last rows sees edits near the end; an edit further back is found by the scheduled full check, the route or the command.

### Restoring from a backup

Restoring `audit.db` and its checkpoint file without the vault they were sealed with (or a vault newer than them) reads as `head_rolled_back`. If this is a real restore: stop the server and run `nebula audit reseal --confirm`. The command takes an exclusive lock on `<data dir>/.server.lock`, which every running server holds (shared, released by the kernel when the process ends, so a crash leaves nothing stale): with a server running it refuses and exits 2 (R156-01; a second writer would fork the checkpoint chain the server keeps in memory). It does something only when the log or its checkpoint file really ends before the sealed head (`head_rolled_back`): on a sound log whose head matches the vault it says "Nothing to reseal" and exits 0, writing nothing; a log that is broken in any other way, including a sealed head that disagrees with the row at its number (a different history), is refused (exit 1). The rest of this paragraph applies to a log that needs it (CLI only, with the master key: the same `--home`, `--vault-key-file` or `NEBULA_VAULT_MASTER_KEY` the server uses). It first runs every check except the sealed head, and refuses (exit 1, `REFUSED`) if the log is broken for any other reason. Then it writes an audit row `audit.reseal` that names the old sealed head and the head it found, and seals the new one. There is no route for this: a stolen administrator session must not be able to bless a rolled back log. Without `--confirm` it only says what it would do (exit 2).

### The copy

- The copy is checked by its MAC and by the chain link between neighbouring lines **where both are present**. Lines it never received (a new copy file, a delivery that failed) are reported as information (`anchor_gap` in `notes`, `anchorGaps` in the route), never as a break. A line that contradicts the log, or an altered line, is a break.
- A new `audit.anchor_file` is seeded with every line of the local checkpoint file the first time it is used, so it starts complete.
- Delivery never drops a line silently. The checkpoint file is the queue: the worker sends lines the file, copy or command has not confirmed, remembers the last confirmed line (the command's in `<checkpoint file>.sent`), retries every 30 seconds and when the next line is written, counts failures (`anchorFailures`), logs each one and reports lines still waiting (`anchorBehind`). A command used for the first time receives only the current head, not the history.

## What it does not prove

- Someone who controls the database **and** the checkpoint file **and** the vault key (or the vault itself) **and** every anchor target can rewrite all of them together. The check then says the chain is sound. The anchor outside the writer's reach is what turns "rewrite one file" into "rewrite files you cannot reach"; without `audit.anchor_file` or `audit.anchor_command` the protection is only as good as the file permissions of the data directory.
- Checkpoints are written after a row is committed. After a power failure the database may have lost its last rows while a checkpoint line, fsynced, still names them: the check then says the end of the log was removed. The message names that cause too.
- Without a vault key (a site that has no vault yet) the lines and rows are not keyed: they guard against accident, not against someone who edits the files. The server logs a warning, and the result says `checkpointKeyed: false`.
- The check proves the log was not changed **after** it was written. It does not prove that every action was written: only code that records an audit row appears in it.
- A remote anchor service that countersigns the head (so even the operator's host cannot rewrite it) is X37.4a in docs/BACKLOG.md and is not built.

## The route and the tenants

`GET /v1/audit/verify` (administrator) answers for the caller's workspace from one check for the whole instance: the server runs at most one full check at a time and at most one every 30 seconds, callers who arrive meanwhile share the running check or read the last result, and nobody gets a 429 (p65a; the page can call it on every view). `cached` says the answer comes from an earlier check and `checkedAt` when that ran; without `fresh` a result up to 5 minutes old is answered, `?fresh=1` asks for a new check, which it gets only when the last is older than 30 seconds, so no workspace can force more than one check per 30 seconds (otherwise the cached result with `cached: true`). The raw result is cached once and filtered for each caller, so another workspace never sees the first one's row detail. The answer has `state`, the kind of break, and the first bad row's number and words **only when that row belongs to the caller's workspace**. A break in another workspace's row says `elsewhere: true` and nothing else. The result also carries `rowsKeyed`, `headSealed` (the head sealed in the vault was compared) and `anchorConfigured` (with the note `no_external_anchor: no external anchor is configured ...` in `notes` when false). Counts of rows and the head of the log are not given (they would show other workspaces' activity); `nebula audit verify` prints them for the operator. The route only reads: it raises no alarm and no notice (the scheduled check does).

## Settings

`audit.verify_interval`, `audit.verify_startup_rows`, `audit.checkpoint_every`, `audit.anchor_file`, `audit.anchor_command` in docs/CONFIG.md.

Several processes on one data directory (p69a): the command line (`nebula auth unlock`) writes an audit row next to a running server. Rows are written under `BEGIN IMMEDIATE`, so a second process waits (busy timeout) rather than failing. A checkpoint line is appended under an exclusive lock on the checkpoint file after re-reading its last valid line, so the MAC chain cannot fork however many writers there are. Commands that are not the server close the log with `Detach`, which writes no final checkpoint; the server's shutdown still does.

Check now and the notice (p70a): a check that the verify route runs (not a cached answer) keeps its result as the state of the log and goes through the same path as the scheduled and start-up checks: a break logs, turns /healthz to degraded and raises the `audit.chain_broken` notice once per break (same key rules), and a sound result resolves it.

A repaired row is not latched (X25.p25-2, p81a). The state of the log, `/healthz` and the notice follow the newest check, and nothing waits for a restart. What can look like a latch is the bound on checks: a Check now within 30 seconds of the last check is answered with that last result (`cached: true`), so a row restored right after a check that found it changed still reads Broken. The answer carries `nextCheckAt`, the time from which a new check runs,. The first check after that finds the chain sound, `/healthz` returns to `ok` and the notice resolves. A change that cannot be repaired by restoring the row (a cut end, a rewritten chain) stays Broken until the operator reseals (`nebula audit reseal`). The test is `TestAnEditedRowRestoredWhileTheServerRunsClearsEverywhere`.

A checkpoint append waits at most 5 seconds for the checkpoint file lock (R159-03). If another process holds it longer (a command stopped in the middle of an append), the audit row is kept, the checkpoint is not written, an error "AUDIT CHECKPOINT NOT WRITTEN" is logged and `anchorFailures` counts it, the next 15 seconds of rows do not wait again, and the newest head is written by the delivery worker (every 30 seconds) as soon as the lock is free.

Late checkpoints (p75a, R160-01): a request never waits for the checkpoint file. The writer tries the lock once without waiting; if another process holds it, the head is kept and the delivery worker (and the audit watch pass) retries, so the next free moment writes the newest head. The old 15 second fail-fast window is gone. The wait is only at clean shutdown (5 seconds at most). When the newest head has gone unwritten longer than `audit.checkpoint_late_after` (default 2m, 0 off), `/healthz` says `degraded` and the administrators get the notice `audit.checkpoint_late` once; it resolves when the file is written. The chain itself is never affected: a late checkpoint only means the tamper evidence trails the log.

The reseal and the data directory lock (X49.1): `nebula audit reseal` takes the exclusive lock of the data directory (`<data dir>/.server.lock`) that every server holds while it runs, so it refuses (exit 2) with a server running and a server refuses to start while it runs; a second server on the same directory is refused at start, which also ends the state of two servers writing one audit chain. `nebula audit verify` and `nebula auth unlock` take no lock and work beside the server. On Windows no lock is taken: stop the server first.

"Late" starts only when a checkpoint was due and could not be written (X25.p24-8). Checkpoints are due every `audit.checkpoint_every` rows (default 1000), at start and at shutdown. A process that holds the lock while fewer rows than that are written (a drill, a stopped command) leaves nothing waiting, so `/healthz` stays `ok` and there is no notice: no head is behind. To see `audit.checkpoint_late` in a drill, lower `audit.checkpoint_every` (for example 5) or write that many rows while the lock is held. `TestAHeldCheckpointLockWithNoCheckpointDueIsNotLate` pins the first case and `TestAHeldCheckpointLockIsVisibleAndClearsAfterTheRelease` the second.
