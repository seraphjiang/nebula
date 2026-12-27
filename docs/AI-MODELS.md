# AI model extensions: the interface, the gateway, root cause analysis (design, X33.1)

Design only. Decision record: `docs/adr/0003-replay-journey-telemetry-ai-models.md`. Journeys and replay: `docs/REPLAY.md`. Security findings S-022 to S-030: `docs/SECURITY-DESIGN-REVIEW.md` section 7a. Rules this design must obey: `docs/SECURITY-POLICY.md`, S-012 and R43-03 (taint rule, approvals, no active markup), `docs/CREDENTIALS.md` (vault).

## 1. Goal

A new kind of extension, the **AI model extension**, with a core interface in `@nebula/sdk`, so that: a person can see exactly what the interface is, confirm it, and hook a model up; no model is hard coded; other extensions (AI chat, the agent panel, replay "explain this journey", root cause analysis) use one interface; every use is permissioned, audited, budgeted and approval gated; tenant data never leaves except through one reviewed path.

## 2. Roles

| Role | What it is | Runs where |
|---|---|---|
| **Gateway** (`core/server/aigw`) | Core. Single path to any model. Holds policy, vault access, redaction, budgets, audit, approvals. | server |
| **Model provider** | An AI model extension: contributes provider(s) and model(s) (Anthropic Messages, OpenAI compatible, a local runtime, the mock). Implements the provider contract. | server only: a declarative adapter (core runs the HTTP) or WASM (`wasmhost`) |
| **Consumer** | Any extension or core part that calls `ctx.ai` (AI chat, agent panel, replay, RCA). | browser (frame) or server (WASM agent code) |
| **Person / admin** | Confirms hook-up and each use | shell dialogs |

The existing agent (`core/server/agent`: `anthropic.go`, `openai.go`, resolver, guards, `agent.*` config) is the first consumer and the source of the first two providers. It is refactored onto the gateway in X33.3 so there is one path (S-025).

## 3. Manifest point: `contributes.aiModels`

```jsonc
"contributes": {
  "aiModels": [{
    "id": "acme.models.claude",                 // provider id, dotted, unique per tenant (like datasourceTypes)
    "title": "Claude (Messages API)",
    "engines": { "ai": "^1.0.0" },              // contract major
    "adapter": { "kind": "declarative", "protocol": "anthropic-messages", "baseUrl": "https://api.anthropic.com",
                 "credential": { "slot": "api-key" } },
        // or { "kind": "wasm", "module": "server/provider.wasm", "credential": { "slot": "api-key" } }
        // protocols implemented by core: anthropic-messages, openai-chat, openai-responses (compatible servers)
    "egress": { "hosts": ["api.anthropic.com"] },       // the only hosts it may reach; shown at install
    "models": [{
      "id": "claude-sonnet",                    // stable id inside the provider; policy refers to "acme.models.claude/claude-sonnet"
      "title": "Sonnet",
      "capabilities": ["chat", "stream", "tools", "json", "vision"],
      "contextTokens": 200000, "maxOutputTokens": 8192,
      "dataClassCeiling": "internal",           // public < internal < confidential < restricted: highest class the provider is declared for
      "price": { "inputPer1k": 3, "outputPer1k": 15, "unit": "milli-credits" },   // for budgets, may be 0
      "locality": "third-party-cloud"           // local | tenant-cloud | third-party-cloud: shown in dialogs
    }],
    "credentialSlots": [{ "slot": "api-key", "label": "API key", "kind": "bearer" }]
  }]
}
```

Rules: validated at install (size caps, hosts are exact names, no wildcards, no private ranges, `credentialSlots` names only); a provider id may not collide (ADR 0002 id rules); first-party namespace `nebula.` only for first-party signed; the install dialog lists egress hosts and the data class ceiling.

**Declarative adapters are the default and preferred**: core implements the wire protocol, so the extension holds no code that sees prompts. WASM adapters (a custom protocol or a local runtime behind `http:<host>`) are allowed but need a stronger approval because the code sees prompts and responses (S-024).

## 4. Permissions

| Permission | Who | Meaning |
|---|---|---|
| `ai:provide` | model extension (server side) | contribute models; implied by `contributes.aiModels`, shown at install with the egress hosts and data class ceiling |
| `ai:use` | consumer | call `ctx.ai.*`; an extension declares `purpose` text and the data classes it may send (`ai.purpose` in manifest `contributes.aiUse`: `{ purpose, dataClasses, tools: [...] }`) |
| `ai:tools` | consumer | allow the gateway to expose the named tools to the model for this consumer (read only tools by default) |
| `ai:admin` | tenant admin scope | manage models, allowlist, budgets, view audit |
| `journey:read` | RCA, replay | read journeys (REPLAY.md) |

Scope names for tokens: `ai` (use), `ai:admin`. Browser extensions reach the gateway only through the bridge operations in section 6 (`x-nebula-ext-permission: ai:use`). A model extension has **no REST scope and no tools**: it cannot call `/v1`; the gateway calls it, not the other way round.

## 5. Core interface in `@nebula/sdk` (`packages/sdk/src/ai.ts`)

```ts
export type DataClass = "public" | "internal" | "confidential" | "restricted";

export interface AiApi {                             // ctx.ai, permission ai:use
  /** What the tenant allows for this consumer: models (id, title, locality, dataClassCeiling), budgets left. */
  models(): Promise<readonly AiModelInfo[]>;
  /** One request. Streaming by default (events); use .result() for the final message. */
  generate(req: AiRequest, opts?: { signal?: AbortSignal }): AiStream;
  /** Ask the person to confirm what will be sent (the shell draws the dialog). Resolves with a ticket for generate({ticket}). */
  preview(req: AiRequest): Promise<AiPreview>;       // redacted payload, model, classes, estimate, budget
  usage(): Promise<AiUsage>;                         // this consumer, this period
}

export interface AiRequest {
  model?: string;                       // "provider/model"; absent = tenant default for this purpose
  purpose: string;                      // one of the consumer's declared purposes ("rca.explain"); audited
  messages: AiMessage[];                // roles: system (consumer instruction), user, assistant, tool
  tools?: string[];                     // names of tools registered with the agent surface; the gateway executes them (section 7)
  responseFormat?: { type: "text" } | { type: "json"; schema?: object };
  maxOutputTokens?: number;             // capped by policy
  temperature?: number;
  data?: AiData[];                      // attachments with provenance (below): the way untrusted and classed content enters
  ticket?: string;                      // from preview(); required when policy says "confirm each use"
}
export interface AiMessage { role: "system" | "user" | "assistant" | "tool"; content: string; toolCallId?: string }

/** Content with a source. All content from telemetry, tools, web, pages, other extensions MUST come in as data, never as messages. */
export interface AiData {
  id: string;                           // evidence id, cited back in answers
  label: string;                        // "journey 01J.. step 3"
  text: string;                         // plain text; size capped
  source: "user" | "telemetry" | "tool" | "extension" | "page" | "web" | "datasource";
  class: DataClass;                     // the consumer's claim; the gateway computes max(claim, source default)
  trust: "trusted" | "untrusted";       // `source` != "user" is forced untrusted; consumers cannot raise trust
}

export type AiEvent =
  | { type: "start"; requestId: string; model: string; dataClass: DataClass; redactions: number }
  | { type: "text"; delta: string }
  | { type: "tool_call"; id: string; name: string; input: unknown; needsApproval: boolean; provenance: string[] }
  | { type: "tool_result"; id: string; summary: string; error?: string }
  | { type: "approval"; id: string; reason: string }         // the run waits for the person (shell dialog)
  | { type: "usage"; inputTokens: number; outputTokens: number; costUnits: number; budgetLeft: number }
  | { type: "refused"; code: AiRefusal; message: string }
  | { type: "end"; stopReason: "end" | "max_tokens" | "tool_limit" | "refused" | "cancelled" | "error" };
export type AiRefusal = "model_not_allowed" | "class_too_high" | "budget" | "rate" | "disabled" | "approval_denied" | "no_ticket" | "policy" | "provider_error";

export interface AiStream extends AsyncIterable<AiEvent> { result(): Promise<AiResult>; cancel(): void }
export interface AiResult { text: string; json?: unknown; toolCalls: unknown[]; usage: AiUsage1; requestId: string }
```

HTTP surface (spec derived, MCP names where useful): `GET /v1/ai/models`, `POST /v1/ai/generate` (SSE of `AiEvent`, same transport as the agent stream), `POST /v1/ai/preview`, `GET /v1/ai/usage`, admin: `GET/PUT /v1/ai/policy`, `GET /v1/ai/audit`. `x-nebula-ext-permission: ai:use`. The `preview` ticket is a signed, 2 minute, single use reference to the exact redacted payload hash, so the person's confirmation binds to what is sent.

### 5.1 Provider contract (what a model extension implements)

Declarative adapters implement nothing; core executes. A WASM provider exports:

```
provide.describe() -> models            // optional dynamic list within the declared ones
provide.generate(request: ProviderRequest, emit: (ProviderEvent) => void) -> ProviderResult
```

`ProviderRequest` has only the **redacted** messages, tool schemas (names and JSON schema, not executors), the model id and limits. The credential is not in it: the host function `http.send` adds the vault credential for the slot to a request to a declared egress host, and returns the response without the header. The provider never sees the key value, can reach only declared hosts (guarded dialer shared with `wasmhost`, no private or metadata addresses, DNS pinned), has a CPU, memory and wall clock limit, and cannot see tenant data other than the request.

#### 5.1a Decision: WASM credential injection (X33.3a)

Read of `core/server/wasmhost/hostfuncs.go`: today's `http.fetch` checks the URL against the manifest `http:<host>[:port]` grants, drops `authorization`, `cookie`, `proxy-authorization` and `host` from guest headers, refuses private and loopback addresses in the dialer `Control` hook (checked on the resolved IP at connect time, so a DNS answer cannot redirect it), disables redirects, caps request and response bytes, and returns the whole body at once. It has no credential injection and no streaming. Guest supplied `x-api-key` style headers are not stripped, which is harmless today only because the guest holds no key.

Decision: add a separate host function, `http.send`, used only by provider modules, instead of widening `http.fetch`:

```
http.send {"slot": "api-key", "method": "POST", "path": "/v1/messages", "headers": {...}, "body": "..."}
   -> {"status", "headers", "body"}  (streamed variant: events as the body arrives, same caps)
```

1. The guest names a credential slot and a **path**; it never names a host. Core builds the URL from the single declared egress host of the provider's manifest entry (`egress[0]`, https only), so a provider cannot be turned against another host and cannot ask for a slot the manifest did not declare.
2. Core reads the slot from the vault (secretRef, `agent/` style namespace per tenant) at call time, sets the header the slot kind says (`bearer` becomes `Authorization`, `header:<name>` for `x-api-key`), and drops any guest supplied header of the same name and every header in the existing deny list. The value lives only in the host request object, is never copied into guest memory, and is zeroed after the call.
3. Responses are filtered: `set-cookie`, `authorization`, `www-authenticate` and any header echoing the credential are removed; the body is scanned for the credential value and refused (`provider_error`, audited, text not shown) when it appears. The credential canary test of the conformance kit (section 5.4) enforces this.
4. The dialer, redirect rule, byte caps and per call wall clock are the existing `wasmhost` ones plus DNS pinning (resolve once, dial the pinned address); the call goes through the same `model_egress` audit row as the declarative path (payload hash, size, host, tenant, principal; never text) and the redaction pass runs before the request reaches the guest, so the guest sees only redacted content.
5. `http.fetch` stays for ordinary extensions and gains the same rule: guest headers that match a credential slot name are dropped.

This keeps the declarative adapter as the default (S-024) and makes the WASM path no more powerful than it. Implementation is X33.3g; third party providers stay blocked until X32.2 and the G1 egress statement exist.

### 5.2 Mock / echo sample

`extensions/ai-mock` (id `nebula.ai-mock`, first party, default off): provider `nebula.ai-mock` with models `echo` (returns the last user message and a list of the data ids it received, plus the number of redactions), `scripted` (replies from a JSON script keyed by purpose, can emit tool calls and an injection payload for tests), `fail` (errors, rate limits). No egress, no credentials, deterministic token counts (chars/4). It is the CI fixture for the gateway tests, the conformance kit's reference, and the demo a person uses to **hook up and see the interface before any real model**: the admin enables it, runs "test request", sees the redacted payload and the audit row.

### 5.3 Conformance kit

`conformAiModel(provider)` in `@nebula/testkit`, and Go `aigw/conformance`: streaming order (`start` ... `end`), cancel stops within 1 s and bills only produced tokens, tool schema round trip, usage always present, refuses payload over the ceiling, never echoes the credential (canary secret in the slot must not appear in any event, log or audit row), respects `maxOutputTokens`, error mapping to `provider_error` without provider text beyond a code, no outbound call to a non declared host (egress canary), deterministic JSON mode behaviour, budget accounting. Provider packs run it in `test/conform` like the visualization packs; core runs it against first party providers in CI.

## 6. The gateway: policy, limits, audit, approvals

### 6.1 Request pipeline (all steps are core, in this order)

1. **Authenticate and scope**: principal and tenant from the credential; `ai` scope; extension binding (`via ext:<id>@<ver>`) once X32.2 tokens exist (until then the claim is forgeable by in-realm code, S-003 pattern; the interface is therefore enabled for third party consumers only after X32.2).
2. **Policy**: tenant policy decides model, purpose, consumer allowed (`ai.policy`, below).
3. **Classify**: request class = max over messages (default `internal`) and `data[].class` and the source defaults (`telemetry` internal, `datasource` confidential, `page` confidential, `tool` per tool, `web` public). Class above the model's ceiling or the tenant's ceiling for that provider locality is refused (`class_too_high`).
4. **Redact**: secrets (vault values for this tenant, token shapes, the page capture detectors), configured identifier patterns (emails, IPs, tenant names if policy says), and for class below `restricted` nothing else; replaced by stable placeholders `[SECRET-1]`, with the count in the `start` event. Redaction happens **before** the adapter and before the preview is shown; what the person confirms is the redacted payload.
5. **Taint**: any `untrusted` data in the request marks the run tainted (section 7).
6. **Budget and rate**: per tenant, consumer, principal (see 6.3); estimate input tokens (chars/3.5 conservative) and reserve; refuse before sending when the reservation exceeds the budget.
7. **Approval gate** (6.4).
8. **Call** the adapter; stream events; enforce `maxOutputTokens` and wall clock (`agent.call_timeout` semantics); retries only before any output (existing `agent.retries`).
9. **Post**: usage and cost recorded, audit row, output scanned (markup is not interpreted, provider text capped), tool calls routed (section 7).

### 6.2 Tenant policy (`ai.policy`, admin, tighten only below operator ceilings)

```jsonc
{
  "enabled": true,
  "models": { "allow": ["nebula.ai-mock/echo", "acme.models.claude/claude-sonnet"], "default": { "chat": "acme.models.claude/claude-sonnet", "rca.explain": "acme.models.claude/claude-sonnet" } },
  "consumers": { "nebula.rca": { "purposes": ["rca.explain"], "classCeiling": "internal", "monthlyBudget": 50000, "confirm": "each-session" } },
  "classCeilingByLocality": { "local": "restricted", "tenant-cloud": "confidential", "third-party-cloud": "internal" },
  "egressStatements": [ { "provider": "acme.models.claude", "acceptedBy": "admin-id", "at": "...", "text-hash": "..." } ],
  "redaction": { "emails": true, "ips": false, "extraPatterns": [] },
  "auditContent": "hash"            // hash | none | redacted-text (default hash)
}
```

Operator config keys (new, `docs/CONFIG.md` generated): `ai.enabled` (default false), `ai.max_class` (ceiling), `ai.allow_third_party_models` (default false), `ai.audit_content_max` (`hash`), `ai.guard.*` as `agent.guard.*` (calls and cost per minute, concurrent). A tenant's model allowlist defaults to **empty**: nothing is usable until an admin names models.

### 6.3 Budgets and rate limits

Per request: max input tokens (context limit and policy cap), max output (`agent.max_tokens`), tool step limit (`agent.max_steps`), wall clock. Per consumer per principal per day and per tenant per month: token and `costUnits` budgets from the model `price` (a model with price 0 still counts tokens). Rate: reuse `agent.guard.calls_per_minute`, `cost_per_minute`, `max_concurrent`, `token_calls_per_minute`; add `per consumer`. Over limit: `refused` event with code, nothing sent. Budgets are enforced from reservation (before) and settled by usage (after); a crash settles at the reservation. Usage is visible to the consumer (`usage()`), to the person (badge in the dialog) and to the admin (`/v1/ai/usage` by consumer, model, day).

### 6.4 Approval gates (a person confirms hook-up and each use)

| Gate | When | Shown |
|---|---|---|
| G1 Provider hook-up | Admin enables an AI model extension (and each update that widens egress hosts, data ceiling, adds WASM code) | author, signer, locality, egress hosts, data class ceiling, whether code sees prompts, credential slots; for third party: the egress statement text to accept; step-up (S-002 item 3) |
| G2 Credential | Admin binds a vault secret to a slot | slot name, secret name (never value); step-up |
| G3 Model allowlist | Admin adds a model to the allowlist and sets defaults, budgets, class ceilings | cost estimate per 1000 requests |
| G4 Consumer use | First `ai:use` by a consumer (admin or person per policy): purpose text, model, classes, budget; revocable in one click | |
| G5 Payload confirm | `confirm: each-use` or `each-session` (default each-session for RCA and replay explain, `never` for the user's own typed chat to the default model): the shell dialog shows the **redacted payload** with data labels, the model, locality, the estimate | |
| G6 Tool approvals | tool call needing approval (writes, egress, tenant-wide) or any such call in a tainted run | tool, input, provenance (which data ids were in context) |

`confirm` can only be raised by tenants above an operator floor. The dialog is drawn by the shell outside the extension's document (S-011 attribution rules); the consumer cannot auto accept.

**G5 is bound to what was shown (R47-01, ADR 0003 requirement 16).** `preview(req)` is answered by the server: it computes the redacted payload, its SHA-256, the class and the size, and the shell renders that response itself; text supplied by the consumer is never what the dialog shows. The ticket is a MAC over tenant, principal, consumer (extension@revision), purpose, model, payload hash, class, expiry and nonce. `each-use` tickets are single use and `generate({ticket})` must present exactly the previewed hash. `each-session` tickets bind consumer, purpose, model, a class ceiling and a size cap; anything that adds a data label or source not previewed, raises the class, switches the model or exceeds the cap needs a new preview. `no_ticket` and `ticket_mismatch` refusals are audited.

### 6.5 Audit rows

Each request writes to the audit store: time, tenant, principal, `via` (consumer extension and revision), purpose, model, provider extension and revision, request class, redaction count, data ids (labels only), approvals (gate, who, when), decision, `inputTokens`, `outputTokens`, `costUnits`, latency, stop reason, request id, `payloadSha256` of the redacted payload and the ticket id. **By default no prompt or response text is stored** (`auditContent: hash`); `redacted-text` (admin opt in, capped, retention 7 days, same classification as the data) exists for investigations. Provider calls also log host, status, bytes. Audit failure fails the request (S-018 rule). Hash chain as the existing audit.

## 7. Tools and the taint rule (S-012, R43-03)

- **Tool use**: the model may request calls to tools registered with the agent surface (`contributes.agent` tools, MCP tools, first party tools such as `find_traces`). The provider extension only translates schemas and calls. **The gateway executes tools** under the principal's scopes with the agent scope ceiling, calling the same approval machinery as the agent today (`needsApproval` comes from the server side review of the operationId, `safe` from an extension is ignored).
- **Taint**: a run is tainted as soon as any `untrusted` data (telemetry, tool results from extension or MCP tools, page captures, web, datasource rows) is in the context. In a tainted run **every tool call that writes or egresses (including any non read tool, any `http`, any export) requires approval showing provenance (data ids)**; read only tools of the tenant are allowed with a per run budget. Tool results are `untrusted` data again.
- The system instruction the gateway prepends states the data blocks are untrusted, but that text is a mitigation, not a control; the controls are the taint approvals, the scope ceiling, no active markup and no auto actions.
- Model output: plain text, markdown restricted to the safe subset (no raw HTML, no images, links only same site or https and shown with the host), never executed, never navigated, never auto applied. A "proposal" is a typed object `{command, input}` the consumer may *offer* as a button; clicking runs the normal command with its own approval.
- Injection test set (X33.3): pages and span attributes containing instruction payloads run through the scripted model with a destructive tool available; CI asserts an approval is demanded, nothing runs without it, and the output has no active markup.

## 8. Data egress rules

1. Only the gateway calls a provider. Source scan rule: provider client packages and `agent.key_*` / vault reads for `ai/*` secrets only inside `core/server/aigw`.
2. Data class is computed, not declared by the consumer alone; ceilings per model and per locality; default third party ceiling `internal` (journey metadata, route templates, error codes, counts; no datasource rows, no log bodies).
3. Redaction precedes preview and send; the preview is the redacted payload.
4. Egress hosts are per provider, exact, resolved through the guarded dialer (private, loopback, metadata blocked), TLS required for non local providers; `ai.allow_third_party_models` false by default; a local provider (`locality: local`) may use a loopback host only when the operator lists it (`ai.local_hosts`).
5. No provider receives credentials of other systems, the session, user email (unless policy), or tenant names (unless policy).
6. Provider responses are size capped; unknown fields dropped; provider error text is not shown (code only), because it can echo the prompt.
7. Training/retention terms are the operator's to check; the install dialog links the provider's declared `terms` URL (shown, not fetched).

## 9. Root cause analysis (`nebula.rca`)

### 9.1 What it reads

| Signal | Source | Class | Notes |
|---|---|---|---|
| The journey: steps, expected vs observed, outcomes, error codes | journey store (`journey:read`) | internal | allowlisted fields only. **Default evidence is the requester's own journeys (R47-06).** Other people's journeys need `journey:read`, appear in the confirm dialog as their own data class (count of people, never names), are audited with the subject ids, and are excluded when the model is third party unless the egress statement names behavioural data |
| Server spans of the failing step | trace datasource through the Trace extension API (`/v1/query`, read) | internal | status, duration, operation names, `exception.type`; span attribute values only if allowlisted by a tenant list; log bodies are **excluded** by default |
| Correlated server logs | same, by trace id | confidential | off by default, opt in per run by the person, shown in the confirm dialog |
| Recent changes | flags changed, extension installs and updates, config changes (audit store), deploy marker events if any | internal | |
| Health at the time | metrics from `/v1/query` (error ratio, latency of the services in the trace) | internal | numbers only |
| Replay result | Level 1 replay outcome of the same steps against the current revision ("still reproduces?") | internal | optional |

### 9.2 Flow

1. Entry points: "Analyse" on a `mismatch` or `error` step in Replay, on an error trace in Trace, on an alert, or the agent (`/rca <journeyId>`).
2. Evidence bundle built **deterministically in code** (no model): selects the failing step, the previous 5 steps, the server spans of that step (max 100), at most 20 change events within the window before, metric summaries. Each item is an `AiData` with an evidence id `E1..En`, source and class. Size cap (default 24 KB of text).
3. Redaction in the gateway, then **G5 confirm**: the shell dialog lists the evidence items (labels and size), the redacted text on expand, model name and locality, estimated tokens and cost, remaining budget, and "Nothing is changed by this analysis". Buttons: Send, Edit selection (remove items), Cancel. The person's choices (removed items) are respected.
4. Request: `purpose: "rca.explain"`, consumer instruction in a `system` message (JSON output with hypotheses), evidence in `data`, `tools: []` for the first call (tools are not offered unless the person ticks "let it look up more", then read only tools `get_trace`, `find_traces`, `get_journey`, taint rules apply).
5. Output rendering: a ranked list of hypotheses, each `{ title, confidence (low/medium/high), evidenceIds, whatWouldConfirm, suggestedChecks }`; text shown with evidence ids resolved to links to the evidence (the trace, the step). Hypotheses citing no evidence id are labelled "unsupported by the evidence". The page states that it is model generated and may be wrong.
6. Follow ups are **proposals** (open this trace, run this read query in Explorer with the query filled not run, replay this step): each a normal command, run by the person.
7. Everything is audited with purpose `rca.explain`; the analysis result is kept on the journey as a note only if the person saves it (class internal, retention of the journey).

### 9.3 Non goals and limits

No automatic remediation, no write tools, no auto run on every error (no background spend; scheduled RCA is a separate backlog item with its own approval and budget), no raw logs by default, no training on tenant data by Nebula.

## 10. Consumers and what each declares

| Consumer | `ai:use` purposes | Default confirm | Tools |
|---|---|---|---|
| AI chat / agent panel (`nebula.agent-panel`, core agent) | `chat` | `never` for the person's own text to the default model; page context goes as `data` class confidential and triggers confirm each session | the agent's tools, taint rules |
| Replay "explain this journey" | `replay.explain` | each session | none |
| RCA | `rca.explain` | each session | optional read tools |
| Search "summarise" (later) | `search.summarise` | each session | none |

## 11. Hook-up flow for a person (what "confirm and hook up" means concretely)

1. Admin opens Extensions, installs "Mock model" (first party). Dialog G1: no egress, no code sees data, class ceiling public. Enable.
2. AI settings page (part of `nebula.admin` settings, core seam `ai.policy`): models list shows `echo`; admin adds it to the allowlist as default for all purposes; G3.
3. "Test request" button sends a fixed prompt with a canary secret; the dialog shows the redacted payload (secret replaced), the echoed response and the audit row. The admin sees the interface working with zero risk.
4. Later: install a real provider extension; G1 with egress hosts and statement; G2 binds a vault secret; G3 allowlist with budgets and class ceiling; the consumer's first use shows G4.
5. Every use afterwards follows the policy confirm mode; every use is in the audit list; one click disables a model, a consumer or the whole feature (`ai.enabled`, hot).

## 12. Decisions the user should confirm

1. **Provider code is server side only** (declarative adapter preferred; WASM with credential injection otherwise); browser extensions never call a provider or hold a key. Consequence: a purely browser side model extension (WebLLM style) is not supported in v1.
2. **The gateway is the only path**; the existing agent moves onto it (config `agent.*` keeps working as the default entry).
3. **Tenant model allowlist empty by default; third party models off by default; default class ceiling for third party clouds `internal`.**
4. **Audit stores hashes, not prompt text**, by default.
5. **Confirm each session** (redacted payload shown) for replay and RCA; chat to the default model is not confirmed per message.
6. Third party consumers of `ai:use` wait for X32.2 (extension bound tokens); first party consumers and the mock can ship earlier.
7. The `ai` contract version and name `contributes.aiModels` / `ai:use` / `ai:provide`.
