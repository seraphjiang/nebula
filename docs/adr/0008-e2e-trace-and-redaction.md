# ADR 0008: end to end correlation and trace, dev debug mode, and one redaction engine for every sink

Status: proposed (backlog X43.1), 2026-12-28. Design only. Details: `docs/OBSERVABILITY-E2E.md`. Related: ADR 0003 (journeys, AI), ADR 0005 (levels), ADR 0006 (workflows), ADR 0007 (query engine). Threats: `docs/SECURITY-DESIGN-REVIEW.md` section 7e (S-069 to S-072, S-075).

## 1. Context

Requests are identified per HTTP call only. There is no way to follow an action from the shell through the query engine, a workflow run, an extension and a connector. Developers lack a mode with full request, response and spans; production has no guarantee that logs, traces and audit rows are free of personal data and secrets, only call site discipline and three separate redaction implementations (journeys, agent egress, connector error scrubbing). The new workflow engine and query engine (ADR 0006, 0007) multiply the hops and the data that flows through them.

## 2. Decisions

1. **Two ids on every hop**: a `correlationId` (created by the shell per user action, minted by the server otherwise) and W3C trace context. Client supplied values are parsed strictly, never trusted for authorization or sampling, never echoed raw. The response returns both so the shell and the journey recorder can store them. Context propagates through the API middleware, query engine, workflow envelope and RPC, executors, extension bridge and host calls, scheduler triggers and agent tool calls; outbound to a datasource only when that datasource opts in (OE 3.1).
2. **Dev debug mode** keeps full request and response and all span attributes in a memory ring on a developer machine. It is eligible only when dev or test mode, every listener on loopback, level `open`, no OIDC and no proxy evidence; it is checked at start and at each capture; hosted deployments cannot enable it by any setting; level `standard` and above remove the code path from production builds (SECURITY-LEVELS C16). The credential floor of the redaction engine stays on in debug mode.
3. **Production mode redacts before the write.** One library `core/server/redact` with floor rules (credentials, never configurable), field name rules, pattern rules with validators, allow lists (cannot override the floor), per sink registries and profiles; fail closed (drop on error, timeout, oversize). Sinks (logger, trace exporter, audit append, telemetry, journeys, agent egress, metric labels) accept values only through the library, enforced by wrapper types, a static scan rule and a completeness test.
4. **Deterministic tokenization is optional** (HMAC with a per tenant vault key, off by default, never for secrets), documented as pseudonymization with its dictionary risk; required for user identifiers at `hardened` in place of masking.
5. **Optional diagnostic capture in production**: time boxed, scoped, redacted, memory only, audited, step-up at `standard`, four eyes at `strict`, off at `hardened`. (Decision 3 of the user list to confirm: default recommended is to include it.)
6. **Reuse, do not fork**: journey redaction and agent egress redaction move into the library with golden tests that prove unchanged behavior, then all three consumers share the canary corpus.
7. **Retention and access**: Nebula does not store production logs itself; the operator's collector does; a self observability datasource gives tenant admins their own tenant's view through the query engine's row restrictions. New authorization type `core.diagnostics`; reads audited; export is step-up.
8. **Tests first**: a canary corpus sweep across every sink (including a mutation run that proves the sweep can fail) is the acceptance gate of X43.3; debug mode guards and propagation tests are the gate of X43.4 and X43.2.

## 3. Alternatives considered

| Alternative | Why not |
|---|---|
| Redact at read time (viewer) | The sensitive value is already stored and exported; a logging backend outside our control receives it. Redaction must precede the write. |
| Redact only with patterns | Misses names and free text; field names and sink registries (drop unregistered fields) are the stronger base, patterns the safety net. |
| Hash everything instead of masking | Hashes of low entropy values (emails, IPs) are reversible by dictionary; tokenization is therefore opt in with a keyed HMAC and stated as pseudonymization. |
| Debug mode as a config flag in production builds | One misconfiguration exposes bodies. A conjunction of loopback, dev mode and level, checked at runtime and removed from production builds, makes that a code change. |
| Separate redaction per component | Rules drift (already three copies); a new secret shape would be fixed in one place only. |
| Propagate trace context to every datasource | Leaks internal ids to third parties and can let a hostile datasource correlate tenants; opt in per datasource. |

## 4. Consequences

- New packages `core/server/redact` (library, rules, canary tests) and context helpers in `core/server/httpapi` and `core/server/telemetry`; SDK changes in `@nebula/sdk` (fetch wrapper, action ids); `extensions/devtools` gains the debug viewer.
- Existing behavior of journeys and agent egress must not change at the move (golden tests of their current suites); they gain the shared rules after.
- New config keys under `observability.*`, proposed control rows for SECURITY-LEVELS (OE 4.3), audit events `diagnostics.read`, `redaction.rules.change`, `debug.capture.refused`.
- Performance budgets are part of acceptance (OE 10.2 item 8).
- Dependencies: X43.2 needs nothing but can start now; X43.3 should land before X41.2 and X42.2 write their first run and query logs (so the new services are born wrapped); the vault per tenant HMAC key needs X35 or X36 vault work only for tokenization (not for masking).
