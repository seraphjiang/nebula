# Evaluation of X33 to X36 (and X37): value, complexity, risk, order (X37.1, 2026-12-27)

The user asked to evaluate all the new features for value and complexity and to order the work security first. Scores are 1 to 5 (value: 5 = the product is much less useful or less safe without it; complexity: 5 = several weeks, new subsystem, hard to test). They are judgement, with the reason stated, made from the designs (`docs/adr/0003-*`, `0004-*`, `0005-*`) and from the tree as of 2026-12-27 (what exists: audit chain, vault, agent with two adapters, OTLP, telemetry, extension store, WASM host, `x-nebula-scope`, no sandbox yet, no authorization engine, no scheduler). Sizes S under 1 day, M 1 to 3, L 3 to 7 (backlog convention). Honest remarks are marked "Honest".

## 1. Table

| Group | Value | Complexity | Risk (security and delivery) | Depends on | Verdict |
|---|---|---|---|---|---|
| **X32.2** sandboxed runtime and bridge (already planned) | 5: no third party code is safe without it; blocks replay stage, third party AI and viz | 5: new origin, frame loader, bridge, tokens, every extension rebuilds | High (blocker S-002) | none | Start now in parallel; it is the critical path of everything third party |
| **X32.3** step-up | 4: needed by levels, run-as, level raise | 3: WebAuthn plus fallback, digest binding | Medium | none | Start now, parallel |
| **X36.2c** rule on every operation (deny by default, compat mode) | 5: closes a class of holes (S-032) cheaply | 3: touches the whole spec, behaviour preserving | Low if mapped to today's scopes | types registry skeleton | First engine task |
| **X36.3a** engine, `Can`, `Filter`, cache | 5: everything else stands on it | 5: correctness critical, performance critical, must be provable | High if wrong; mitigated by T3 to T5 | X37.2 harness | Build with the harness, not before |
| X36.3b groups, roles, bindings | 4 | 3 | Medium (escalation) | 3a | Next |
| X36.3c extension resources and SDK | 5: makes extensions follow the design | 4 | Medium | 3a | Next, with conformance kit |
| X36.3d data migration and oracle | 5: without it nothing can be enforced | 4: must preserve behaviour provably | High if widened (S-045) | 3a, 3b | Required before enforcing at `standard` |
| X36.3e core types | 4 | 3 | Medium | 3a | Parallel with 3d |
| X36.4 admin UI (matrix, groups, simulator, history) | 4: the user's "easy access control UI"; without it the engine is an API only | 4: matrix UX is hard to make easy | Low (UI over the API) | 3b | After the API; ship matrix and simulator first, templates later |
| X36.5 per user sharing (Share dialog, defaults) | 5: the user's headline use case | 3 | Medium (S-040) | 3a to 3d | Early, first visible win |
| X36.6 OpenSearch Security import | 3: nice for migration, not needed for the core | 3 | Medium (S-046) | 3b | Defer until a migration customer needs it |
| X36.8 DLS/FLS row and field | 3: valued by regulated users, huge to do right | 5: per connector enforcement, query rewriting, adversarial tests | High (S-047) | 3a, connectors | Defer; refuse restrictions that cannot be enforced meanwhile |
| **X37.4 security levels** (store, one way door, impact report) | 4: gives sites an adoption path and a statement they can verify | 3: small code, large discipline; the impact report needs shadow data | Medium (S-049 to S-052) | X36.3a for shadow | Right after the engine exists; the level record and guard (without shadow) can land earlier |
| **X37.5 policy cache and decision log** | 3: performance and observability; correctness does not need it | 4: invalidation is where bugs live | High if wrong (stale allow) | 3a | Land the engine uncached first, then the cache with T5 green; ship cache off by default for one release |
| **X37.6 extension conformance kit and `blocked:level`** | 5: makes "all extensions follow auth" true and checkable | 3 | Low | 3c | With 3c |
| **X37.7 access search** | 3 | 2 to 3 | Low to medium (S-054) | 3b | After the admin UI basics |
| **X37.2 test harness and day one tests** | 5: you cannot trust the rest without it | 3 | Low | none | First task of all |
| **X35.3 service identities** | 5: scheduler, alerts, reports all need a non human identity; today there is none | 4: credential lifecycle, run-as, confused deputy rules | High (S-037) | X36.3a, X32.3 | Before any job runs unattended |
| X35.2 + X35.4 scheduler interface and built in implementation | 4: alerting and reporting both need it | 3: in process scheduler with persistence, retries, missed runs, concurrency | Medium | service identities, authz | After identities |
| X35.5 cloud scheduler adapters (EventBridge, cloud cron) | 2 now: proves openness but few use it first; **Honest**: a mock implementation proves the interface | 3 per real adapter (signing, triggers, IAM) | Medium (trigger forgery) | X35.2 | Ship the interface and a mock; real adapters on demand |
| X35.6 reporting | 4: scheduled exports are a common ask | 4 for PDF/PNG (headless renderer is the hard part), 2 for CSV/JSON | High for rendering (S-024 egress, renderer isolation) | scheduler, notifications | CSV and JSON first; PNG/PDF only after the renderer design is reviewed |
| **X34.2 to X34.4 alerting and notification channels** | 5: observability without alerting is a viewer | 4: rule evaluation load, state machine, silences, dedup; channels are egress | High (egress sinks, storms) | scheduler, service identities, authz | After scheduler; webhook and email first, one chat tool later |
| X34.5 anomaly detection | 3: **Honest**: seasonal baseline is useful, the "AI anomaly detection" label overpromises; statistical first | 3 statistical, 4 with AI | Low to medium | alerting, metrics | After alerting; statistical only, AI explanation optional later |
| X34.6 ties | 2 | 2 | Low | alerting | Fold into the features |
| **X33.2 journey telemetry** | 3: useful for UX and support; privacy and retention burden is real (S-030) | 4 (L plus four M) | High (privacy) | `core.journey` authz, X36.3a | After authorization; off in production by default (user answer) so adoption risk is lower |
| X33.3 AI gateway (3b to 3f) | 4: also closes S-024 and S-025 by moving all model egress to one pipeline | 4 | High (egress, injection) | X36.3a for `core.aimodel`; X32.13 | Start 3b early (security win), consumers later |
| X33.3g WASM provider path with credential injection | 2 | 3 | High | gateway, X32.2 | Defer until a provider needs it |
| X33.4 replay (Level 0: list, timeline, diff) | 3 | 3 (L but no sandbox) | Low | journeys | Build after journeys; useful without the stage |
| X33.4c to X33.4f replay stage in nested iframe | 3: **Honest**: highest wow and highest cost; its value depends on journeys existing in volume | 5: sandbox, replay tokens, stage runtime, fixtures, clickjacking | High | X32.2, X32.9, journeys | Defer to the last phase; do not start before X32.2 is built and the Level 0 replay shows demand |
| X33.5 root cause analysis | 3: **Honest**: valuable only with good evidence and a good model; high hype risk | 3 | Medium (injection S-026) | gateway, journeys, traces | After alerting and Level 0 replay; the evidence bundle builder is useful without a model |
| X33.6 ties and second review | 3 | 3 | Low | all | End of each phase |

Pattern in the scores: **the security foundations (sandbox, authz engine, levels, harness) score 5 on value and 3 to 5 on complexity, and everything else scores lower on value per unit of complexity**; the flashy features (replay stage, RCA, AI anomaly detection, cloud adapters, PNG/PDF reports, DLS/FLS) have the worst ratio and are scheduled last.

## 2. What to cut or defer (explicit)

1. Real cloud scheduler adapters: ship the interface and a mock (`X35.5` becomes "mock plus conformance"); real adapters on demand.
2. Replay stage in a nested iframe (X33.4c to f) until X32.2 is real and Level 0 replay shows use.
3. PNG and PDF reports until a renderer isolation design passes review; CSV and JSON now.
4. DLS/FLS (X36.8) and OpenSearch Security import (X36.6) until a customer needs them; fail closed on unsupported imports meanwhile.
5. "AI anomaly detection": ship statistical detectors; AI only as an optional explanation through the gateway.
6. WASM AI provider path (X33.3g).
7. In X37: no external policy engine, no link sharing, no explicit deny, no per resource time limited grants in v1 (list, not built: "grant expires" is a v1.1 candidate with high value and S-sized cost).
8. Merge X33.2e (first party extensions emit journeys) into each extension's own task so it is not a separate push.

## 3. Recommended roadmap (security first)

Dependency rules used: the sandbox before third party code; the harness before the engine; the engine before anything that stores owned data or runs as a non human identity; levels before enforcement is switched on for existing sites; identities before the scheduler; the scheduler before alerting and reports; the AI gateway before AI consumers; authorization before journeys.

| Phase | Content | Exit criteria |
|---|---|---|
| **P0 Foundations (now, parallel lanes)** | Lane A: X37.2 test harness and day one tests; X37.3 fix now holes (config floors, S-049, test endpoints, nothing else open). Lane B: X32.2 sandbox and X32.3 step-up continue (own team). Lane C: X31 runner design and runner (so groups can be wired). X36.2c rules on every operation in compat mode (no behaviour change) once the types skeleton exists | route coverage test green with a ratchet; harness green on today's behaviour; sandbox milestone M1 |
| **P1 Engine and levels** | X36.3a engine uncached (with T3, T4 green), X37.4 level store and guard (open and standard, no shadow yet), X36.3b groups and roles, X36.3c resources and SDK, X37.6 conformance kit, X36.3d migration with the oracle, X36.3e core types, X37.5 cache (flag off, T5 green, then on) | `standard` can be enforced on a migrated site; oracle green; property tests green; benchmarks within budget |
| **P2 People can use it** | X36.5 sharing and Share dialog, X36.4 admin UI (matrix, simulator), X37.7 access search, shadow mode and impact report (X37.4b), re-implementation of first party extensions to `engines.securityLevel` (parallel), strict and hardened controls as their dependencies land (step-up, pinning) | first party extensions `standard` conformant; a pilot site raised from `open` to `standard` through the real procedure |
| **P3 Unattended work** | X35.3 service identities, X35.2 and X35.4 scheduler, X34.2 to X34.4 alerting and channels (webhook, email), X33.3b AI gateway (security win, start in P2 if capacity), X35.6 reporting CSV/JSON, X34.5 statistical anomaly | scheduler, alerts, reports all run as identities with live authorization; storms bounded; hardened conformance for all first party |
| **P4 Insight features** | X33.2 journeys (after authz), X33.4 Level 0 replay, X33.3c to f AI consumers, X33.5 RCA, X34.6 ties | journeys off by default in production; RCA evidence limited to the requester's own |
| **P5 After the sandbox and on demand** | X33.4 stage, X33.6b third party AI, X35.5 real cloud adapters, PNG/PDF, X36.6, X36.8 | second security review passes |

Parallelism: P0 lanes and P1 can overlap by task not by phase; the critical path is harness, engine, migration, levels. The AI gateway (X33.3b) and X32.2 have no dependence on the engine and can proceed in parallel.

## 4. Cost and calendar reality (honest)

The total of X33 to X37 is on the order of 30 to 40 engineer weeks, of which the foundations (P0 to P2) are about 14 to 18 weeks. A team of two to three agents or engineers gives a usable `standard` site in roughly 2 to 3 months; the long tail (replay stage, cloud adapters, PNG/PDF, DLS/FLS) is another quarter and may never be worth it. The engine and migration are where an underestimate hurts most; their sizes carry a 30 percent buffer here.

## 5. Security review of this evaluation

Order is chosen so that no feature that stores data or runs unattended lands before the control that makes it safe (identities, authz, sandbox). Features that add egress (channels, AI, reports) land with their egress rules (R47-08, S-024) or not at all. Findings S-049 to S-060 (`docs/SECURITY-DESIGN-REVIEW.md` section 7d) and their fix-now items are in backlog X37.3.
