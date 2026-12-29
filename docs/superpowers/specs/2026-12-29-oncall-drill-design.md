# On-call incident drill: measuring the experience first (design)

Status: proposed 2026-12-29, waiting for approval. Request: "i want best user experience on our web" (user, 2026-12-29), then "both [the on-call engineer and the person setting Nebula up], but start with the on-call engineer", then the choice of approach C below.

## Intent and why

The user wants the best possible experience on the whole web app, the on-call engineer first and the setup person second. Eleven UX passes found craft problems (labels, spacing, broken controls) by walking each screen with a checklist, as admin and editor roles, on fake data. None of that shows whether someone who has never seen Nebula can get from "something is wrong" to "this is the cause" quickly. The drill closes that gap: a repeatable, recorded incident exercise played by a fresh agent that knows nothing about Nebula, whose measured friction decides what we fix.

## Goals

1. A realistic incident on realistic data that anyone can start with one command.
2. A fresh agent plays an on-call engineer in a real browser against the real binary and must name the cause. It gets only the URL, a sign-in, and a ticket (a pager message). It cannot read the repo or the docs of the product beyond what the UI shows.
3. Every run is recorded: each action with a time, a screenshot, what the agent said it expected and what it saw, and the moments where it hesitated, backtracked, or gave up.
4. A scorecard per run: time to the first useful view, number of actions, wrong turns, backtracks, whether the answer was right, and a ranked list of friction points, each with its screenshot or short video (the existing X25 evidence rule).
5. The top friction points become backlog items under X25 and are fixed, then the drill is run again and compared with the previous run.
6. A target is set after the first run, from what the numbers look like (proposal: the cause found in under 5 minutes and under 25 actions, no dead end that needs a hint).

## Non-goals and anti-goals

- No new "Investigate" page and no redesign of Explorer, Metrics or Traces in this project. If the drill shows that the pivots between them are the bottleneck, that is a separate design afterwards (approach A, kept open on purpose).
- Not a replacement for the 4-hourly UX review. The drill is a different instrument (task and time, not checklist).
- Anti-goal: tuning Nebula to the quirks of one model. An agent is not a person. Mitigation: the first run is calibrated against the user (or a colleague) doing the same drill once by hand, and the scorecard counts only friction that is plausible for a person (a label that does not say what it does, a missing link, an empty state with no next step), not model-specific slips.
- Setup-person drill (install, connect data, access, extensions) is out of scope here; it reuses the same machinery and comes next.

## Constraints

- Security first: the drill runs on a throwaway server on a loopback port with throwaway data; it never touches the live site, its data or its tokens; no secrets in recordings (the existing recorder blacks out credential screens).
- The repo is public: scenario data is synthetic and generic.
- Uses what exists: the dev data stack (`scripts/devdata.sh`, `cmd/nebula-devdata`, containers `nebula-dev-*` only), Playwright, the UX flow runner (`scripts/lib/ux-flows.mjs`, `scripts/ux-metrics.mjs`) and the evidence folders under `docs/ux/review3/`.

## Approaches considered

- A. A new Investigate page that assembles alert, logs, metrics and traces on one time range. Biggest possible win, but a large new surface that may duplicate the existing pages, and built on a guess about where the time goes.
- B. Make the existing pages hand over cleanly (alerts deep link into logs, metrics and traces with service and time set). Cheap, but only helps if the pages are already good.
- C. Measure with a realistic incident first, then fix what it shows (chosen by the user, 2026-12-29). Costs about a day before any visible change; afterwards every change is aimed at observed friction, and A or B follow only if the numbers call for them.

## The design

**Scenario data** (`cmd/nebula-devdata`, new `incident` seed, synthetic): a small shop with services `web`, `checkout`, `payments`, `inventory`. At a known minute a bad deploy of `payments` raises its error rate and latency; `checkout` shows timeouts calling it; `web` shows slower pages. Logs in OpenSearch (error lines with a trace id, a deploy marker line), metrics in Prometheus (request rate, error ratio, latency histogram per service), traces in ClickHouse (a slow and failing trace through checkout to payments). One alert exists ("checkout error ratio above 5%") as the entry point. The correct answer is fixed and written down for scoring: service, cause, first bad minute.

**The ticket**: a short pager message, for example "checkout error rate alert fired about 10 minutes ago. Find out what is wrong and which service to look at." Nothing about Nebula's pages or terms.

**The player**: a fresh agent with a browser driver (Playwright wrapper exposing look, click, type, key, back, wait), plain observations of the page (text and accessibility tree plus a screenshot) and a short think-aloud after each step. It is told it is an engineer who has never used this tool, that it has no documentation other than what the app shows, and to say when it is lost. It has no access to the repository. A run is capped (time and number of actions) so a dead end ends the run and is scored as a dead end.

**The recorder**: writes `docs/ux/drill/<date>-<run>/` with `steps.jsonl` (time, action, target, expected, saw), screenshots at each step, a webm of the whole run (small, compressed) and `result.md`.

**The scorecard** (`scripts/drill-score.mjs`): time to first useful view (the first page showing data about the failing service), actions, wrong turns (page changes that did not move toward the answer), backtracks, hints needed, correct or not, plus friction points the agent flagged and the ones the scorer derives (long hesitation after a page load, repeated looking at the same page, an empty or error state).

**Using it**: run 1 is the baseline. The coordinator reads the scorecard and the evidence, ranks friction, adds items to `docs/BACKLOG.md` under X25 with evidence, delegates fixes, merges behind a green `npm test`, then runs the drill again and writes the delta into `docs/UX-REVIEW-3.md`. The drill runs on demand and as part of the 4-hourly UX review once it is stable.

## Decided by the user

- On-call engineer first, setup person next. Approach C.

## My calls (for you to check)

- The target (5 minutes, 25 actions) is a proposal, to be set properly after run 1.
- The player is an agent, calibrated once against a human run.
- Evidence kept under `docs/ux/drill/` and committed small (screenshots at reduced size, one compressed video per run).
- Synthetic data stays generic (no real hostnames or names).


## Builder check: answers (all settled as my calls, marked for review)

1. **Entry point alert.** The evaluator, `ctx.alerts` and the Alerting page are built on main (X34.2e, X34.2d-3, X34.3a); `docs/ALERTING.md` still has older "not built" wording in places, to be corrected by the builder. The incident seed creates a service identity, an approved rule group (checkout error ratio above 5%) and lets the evaluator fire it, so the alert is a real object the agent can find in the Alerting page. If the evaluator cannot be driven deterministically in the throwaway server, the seed writes the firing instance and its history directly (still a real object in the store). The ticket text names the alert but not where to find it.
2. **Stack.** No second stack. The incident lives beside the demo data in its own namespace (OpenSearch index prefix `drill-`, its own ClickHouse database, a distinct Prometheus job label), and the drill's Nebula instance has only data sources scoped to that namespace, so the agent sees no unrelated services. The drill instance runs on its own loopback port with its own data directory; it never shares state with a concurrent UX review. *Builder decision (X25 task 2):* a Prometheus data source is only a base URL (no label or job scoping in `core/server/connector/prometheus`), and the drill series reuse the demo service names, so the drill has its own container `nebula-dev-drill-prometheus` on port 19091 (`NEBULA_DEV_DRILL_PROM_PORT`); the drill data source points there. OpenSearch (per-query index) and ClickHouse (per-database) need no second instance. The seeder validates its names and refuses `--prom` pointing at the demo Prometheus.
3. **Role and setup.** The player signs in as an editor (can query and read alerts, cannot administer), in a workspace already configured with the data sources and the extensions an on-call engineer would have (Explorer, Metrics, Traces, Dashboards, Alerting). Setup is the second drill.
4. **Player runtime.** A fresh Claude subagent launched by the coordinator, working in an empty directory, whose only way to act is a small driver CLI (`look`, `click`, `type`, `key`, `back`, `wait`, `answer`) wrapping Playwright. It is told to use nothing else. Isolation is enforced by audit, not by sandbox: the scorer fails a run whose transcript shows reads outside the driver (any file read of the repository, any web fetch). Not part of `npm test` (it needs a model); only the driver, the seed and the scorer have unit tests there.
5. **Evidence in git.** Screenshots at reduced size, one compressed webm per run, kept under `docs/ux/drill/`; a size budget per run (target 3 MB) checked by a small test; the existing credential blackout is reused; the seed uses generic synthetic names, and a scan of the run folder for hostnames, tokens and absolute paths runs before commit.
6. **Scoring the answer.** The agent submits a short structured answer through the driver (`answer service=... cause=... first_bad=HH:MM`). Service must match exactly, the first bad minute within 3 minutes, and the cause must contain one of the words of the scenario key (deploy, release, rollout, version). The key lives in the seed definition, not in the product UI; since the repo is readable, the audit in point 4 is what protects it.
7. **Hints.** None. A run that hits the action or time cap ends as a dead end, scored as failed, and the hints field is always 0.

## Left to the builder

File layout of the drill tooling, the wire format of the browser driver, how the incident seed is generated (fixed random seed, relative timestamps so the scenario is always "ten minutes ago"), and how the scorer decides a wrong turn.
