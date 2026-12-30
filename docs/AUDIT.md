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

| Tampering | Chain alone | With a checkpoint |
|---|---|---|
| A row edited | found | found |
| A row removed from the middle | found | found |
| The end of the log cut | **not found** (a shorter chain is still a chain) | found: the log ends before a recorded row |
| The chain rewritten from some row with new hashes | **not found** | found: the recorded hash of a row no longer matches |
| The checkpoint file edited or forged without the key | | found |
| The checkpoint file deleted | | not found by the server alone; the copy in `audit.anchor_file` still compares |

A start-up check of the last rows sees edits near the end; an edit further back is found by the scheduled full check, the route or the command.

## What it does not prove

- Someone who controls the database **and** the checkpoint file **and** the vault key (or the vault itself) **and** every anchor target can rewrite all of them together. The check then says the chain is sound. The anchor outside the writer's reach is what turns "rewrite one file" into "rewrite files you cannot reach"; without `audit.anchor_file` or `audit.anchor_command` the protection is only as good as the file permissions of the data directory.
- Checkpoints are written after a row is committed. After a power failure the database may have lost its last rows while a checkpoint line, fsynced, still names them: the check then says the end of the log was removed. The message names that cause too.
- Without a vault key (a site that has no vault yet) the lines are not keyed: they guard against accident, not against someone who edits the files. The server logs a warning, and the result says `checkpointKeyed: false`.
- The check proves the log was not changed **after** it was written. It does not prove that every action was written: only code that records an audit row appears in it.
- A remote anchor service that countersigns the head (so even the operator's host cannot rewrite it) is X37.4a in docs/BACKLOG.md and is not built.

## The route and the tenants

`GET /v1/audit/verify` (administrator, one check at a time, not more often than every 30 seconds) answers for the caller's workspace: `state`, the kind of break, and the first bad row's number and words **only when that row belongs to the caller's workspace**. A break in another workspace's row says `elsewhere: true` and nothing else. Counts of rows and the head of the log are not given (they would show other workspaces' activity); `nebula audit verify` prints them for the operator. The route only reads: it raises no alarm and no notice (the scheduled check does).

## Settings

`audit.verify_interval`, `audit.verify_startup_rows`, `audit.checkpoint_every`, `audit.anchor_file`, `audit.anchor_command` in docs/CONFIG.md.
