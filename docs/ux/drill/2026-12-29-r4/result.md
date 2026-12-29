# Drill run 2026-12-29-r4

Verdict: PASS: answer correct on 3 of 3 parts in 10 actions, 0 wrong turns

Transcript audit: 11 line(s) audited, 0 problem(s).

## Scorecard

| measure | value | target (proposal) |
|---|---|---|
| correct | yes | yes |
| time to first useful view | 0:08 | informational: not part of the verdict (calibrate it on the human run) |
| actions | 10 (cap 60) | 25 or fewer |
| wrong turns | 0 | 0 |
| backtracks | 0 | 0 |
| hints | 0 | 0 |
| dead end | NO | no |
| evidence size | 355 KiB of 3072 KiB | within budget |

## Answer against the key

| part | given | expected | ok |
|---|---|---|---|
| service | payment | payment | yes |
| cause | payment v2.14.0 deployed at 14:01 lowered the gateway client timeout and resized the connection pool; payment.charge cal | contains one of: deploy, release, rollout, version, v2.14 | yes |
| first bad minute (UTC) | 14:01 | 14:01, within 3 minutes | yes |

noise: on

Decoy words in the cause: none. A cause that names a decoy still passes the cause check if it also contains a key word (deploy, release, rollout, version, v2.14 are generic); read the cause itself.

## Friction

None derived.

## What the player said when lost or confused

Nothing flagged.

## Audit problems

None.

## Evidence problems

None.

Steps, screenshots and the video of the run are in this folder (`steps.jsonl`, `shot-*.jpg`, `run.webm`).

Video: run.webm, re-encoded from 1167 KiB to 107 KiB (640 px wide, 5 fps).
