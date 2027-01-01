# Authorization audit: coverage matrix (X36.1 and the read-only part of X36.2, 2026-12-27)

Method: every operation of `api/openapi.yaml` (274, generated below by `scripts/authz-audit.mjs`, kept current by `tests/unit/authz-audit.test.mjs`), the routes the Go server mounts outside the spec, the MCP tool surface, and every path an extension has to data (storage, WASM host functions, datasource access, the agent). Code read: `core/server/httpapi/server.go` (`execute`, `opHandler`), `core/server/spec`, `core/server/tenant`, `core/server/auth`, `core/server/extkv`, `datasource`, `agent`, `feedback`, `wasmhost`. No code was run against a server; where a conclusion is reasoned and not exercised it says so. Design that answers the findings: `docs/adr/0004-authorization-and-sharing.md`, `docs/AUTHORIZATION.md`, `docs/SHARING.md`. Findings are S-031 to S-035 and S-036 in `docs/SECURITY-DESIGN-REVIEW.md` section 7b.

## 1. How authorization works today

1. **Authenticate** (`Server.authenticate`): session cookie, trusted proxy identity, API token, OAuth grant, or an operator configured static token. Result: `tenant.Principal{TenantID, UserID, Roles, Scopes, Datasources, AuthMethod}`. The tenant comes only from the credential.
2. **Scope check** (`Server.execute`, shared by REST and MCP): `p.HasScope(op.Scope)`. Scopes are `read`, `write`, `query`, `agent`, `admin` (admin implies the first four) plus `approve:auto` (never implied) and `mcp:call` (M6.2, never implied; checked in the handler of the MCP proxy routes so a refusal is audited). A role is a fixed list of scopes plus a datasource allowlist (`builtinRoles`: admin, editor, member, viewer; custom roles per tenant). Groups only exist as IdP group names mapped to roles (`/v1/auth/group-mappings`).
3. **Resource check**: none in the framework. Each service decides by itself, and only five do: datasource allowlist (`allowed()`), agent sessions and approvals (row owner), API tokens (owner or admin), feedback (submitter or admin), extension storage (the owner key is the caller, `tenant` scope needs admin to write).
4. **Spec default**: an operation without `x-nebula-scope` silently gets `read` (GET) or `write` (others) in `core/server/spec/spec.go`. Eleven operations rely on the default today (marked DEFAULT below, all GET plus `/mcp`).

So the model is: **tenant isolation (strong) plus scope by operation (coarse) plus a handful of hand written ownership checks (inconsistent)**. There is no resource model, no sharing, no groups of our own, no central `can`.

## 2. Summary of the matrix

| Resource level check | Operations | Meaning |
|---|---|---|
| admin | 68 | Admin scope, tenant wide. Fine for administration; it is also where "who can see what" has no answer (every admin sees everything). |
| scope | 16 | Scope only. Correct for catalog and static data; `listRoles` over discloses (S-036). |
| self | 11 | Result is derived from the principal (my tokens, my boot, my storage). |
| owner / owner-or-admin | 9 | Row owner check in the service (agent, tokens, feedback). |
| allowlist | 6 | Datasource allowlist of the role or token. |
| ext | 4 | `/v1/x/...`: the extension decides (S-035). |
| public | 1 | `/healthz`. |

Routes outside the spec (served by `httpapi` and the auth module): `GET /openapi.json` and `GET /llms.txt` (public, describe the API: S-036), `GET /ext/{id}/{version}/{path}` (authenticated, tenant scoped, type allowlisted, S-001 fixed), `POST|DELETE /ext/_session` (mints and clears the asset session; authenticated), `GET /` and `/_shell/*` (public static shell), `/auth/status|setup|login|logout|oidc/*` (login surface; `setup` only while no user exists), `/oauth/*` and the two `/.well-known` documents (OAuth server, each handler checks its own state; X30.14), `GET /integrations/oauth/callback` (M6.3: the redirect target of an outbound OAuth provider; public, accepts only a valid, unexpired, unused state that names the tenant and the administrator who started it, never takes a tenant or a destination from the request), the test mode login (`NEBULA_TEST_MODE`, refused in production by S-019). None of these touches tenant data without a credential, except the login surface by design.

MCP: `POST /mcp` needs `read`; `tools/list` shows only tools whose scope the caller has; `tools/call` checks the scope again and runs `execute`, so MCP cannot be looser than REST (the same code path). Tools marked `requiresApproval` stop unless the token has `approve:auto`. 82 of 125 operations are tools. Gap: the tool surface has no resource level rule either, so an agent with `query` and a datasource allowlist is the only resource scoped path.

Extension facing capabilities: storage (`/v1/ext-storage`, user and tenant scope, shared flag, `kv:read:<id>`), WASM host functions (`kv`, `datasource:<id>`, `events:<topic>`, `http` through the guard), `ctx.data` (datasource queries as the user, subject to the allowlist), `ctx.agent`, `ctx.page`, `ctx.ui`. Permissions are per extension and per tenant (admin approves), not per user or resource, and the extension identity on HTTP is the unauthenticated `X-Nebula-Ext` claim until S-002 (X32.2).

## 3. Findings (security gaps)

| S | Severity | Where | One line |
|---|---|---|---|
| S-031 | **major** | `idemCache` in `httpapi/server.go` | Idempotency replay is keyed by tenant, route and key only. A second principal with the same key and body gets the stored response without any scope or ownership check, including a minted token secret. |
| S-032 | **major** (design) | `core/server/spec/spec.go` | No rule is required per operation: a missing `x-nebula-scope` becomes `read` or `write`; nothing fails the build when a new operation, module route or MCP tool has no resource check. A class of holes is likely. |
| S-033 | **major** (design) | extension storage `tenant` scope, dashboards, saved queries | Stored documents have no ACL. The only sharing is "whole workspace readable", writable by admin only. Private documents cannot be shared with a person or group, an admin cannot see or reassign them, and every other first party object has the same shape. |
| S-034 | medium | `extkv.access`, `X-Nebula-Ext` | A signed in user can name any installed extension in the header and read that extension's `tenant` scope storage over HTTP (even a non core one) as long as that extension is installed and loading for the user. Until S-002 the claim is not authenticated. |
| S-035 | medium (reasoned) | `wasmhost/routes.go` | `/v1/x/{ext}/{path}`: GET needs only `read`, the others need `admin`; the extension server code decides everything else and the framework gives it no `can`. Every extension reinvents access control, or has none. |
| S-036 | minor | `listRoles`, `getBoot`, `/openapi.json`, `/llms.txt` | Any signed in user reads the full role table (names, scopes, datasource lists); the API description is public. Low value, but the role table is the map of who may do what. |

Blockers: none found. Majors S-031, S-032, S-033. S-031 is a bug with a precondition (the attacker must know the client chosen key and send an identical body), so it is a **major with an immediate fix**, not a design item; S-032 and S-033 are architecture and are answered by X36.2b and X36.3.

What was checked and holds: tenant comes from the credential in every handler read (no request input); `/ext` assets are authenticated and tenant scoped; token listing, rotation and revocation are owner or admin and a token never exceeds its owner's current scopes (`ValidateToken` narrows on each use, so revoking a role revokes its tokens); the minting cap (`CreateToken` checks every requested scope and datasource against the caller); agent sessions and approvals are keyed by (tenant, user); extension storage owner keys come from the principal; the datasource allowlist hides ids it denies; feedback by another admin is audited; `admin` does not imply `approve:auto`; MCP and REST share `execute`.

## 4. Matrix (generated: `node scripts/authz-audit.mjs`)

Scope source DEFAULT meant the spec default applied (S-032); since X38 the build refuses it, so none remain. Resource level check kinds: public, tools (the MCP endpoint), scope (scope only), self (derived from the principal), owner and owner-or-admin (row ownership), allowlist (datasource allowlist), admin (tenant wide admin), ext (the extension decides), resource (the object level engine of `core/server/authz` decides: type and id from the path; X36.3a).

<!-- matrix:begin -->
| Method and path | operationId | Scope | Scope source | MCP | Resource level check | Note |
|---|---|---|---|---|---|---|
| GET `/healthz` | getHealth | none | public | no | public | liveness only |
| GET `/v1/version` | getVersion | read | explicit | no | scope | static; open to service credentials (x-nebula-service) |
| GET `/v1/boot` | getBoot | read | explicit | no | self | per user extension list, role names |
| GET `/v1/extensions` | listExtensions | read | explicit | tool | scope | tenant catalog; blocked extensions hidden from non admin |
| POST `/v1/extensions` | installExtension | admin | explicit | tool, approval | admin | tenant wide |
| GET `/v1/extensions/{id}` | getExtension | read | explicit | tool | scope | same |
| PATCH `/v1/extensions/{id}` | updateExtensionPolicy | admin | explicit | tool, approval | admin | tenant wide |
| DELETE `/v1/extensions/{id}` | uninstallExtension | admin | explicit | tool, approval | admin | purges extension storage of the tenant |
| PUT `/v1/me/extensions/{id}` | setMyExtensionEnabled | read | explicit | no | self | per user preference |
| GET `/v1/store/extensions` | searchStore | read | explicit | tool | scope | catalog |
| GET `/v1/datasources` | listDatasources | read | explicit | tool | allowlist | role and token datasource list, hidden ids not revealed; open to service credentials, whose list is the identity's explicit set (an empty set lists none) |
| POST `/v1/datasources` | createDatasource | admin | explicit | tool, approval | admin |  |
| GET `/v1/datasources/health` | getDatasourceHealth | query | explicit | tool | allowlist | filtered |
| POST `/v1/datasources/health/refresh` | refreshDatasourceHealth | admin | explicit | no | admin |  |
| GET `/v1/datasources/{id}` | getDatasource | read | explicit | tool | allowlist |  |
| PATCH `/v1/datasources/{id}` | updateDatasource | admin | explicit | tool, approval | admin |  |
| DELETE `/v1/datasources/{id}` | deleteDatasource | admin | explicit | tool, approval | admin |  |
| POST `/v1/datasources/{id}/test` | testDatasource | query | explicit | tool | allowlist |  |
| GET `/v1/datasource-types` | listDatasourceTypes | read | explicit | tool | scope | type gate per tenant |
| GET `/v1/datasource-types/{type}` | getDatasourceType | read | explicit | tool | scope |  |
| GET `/v1/datasources/{id}/schema` | getDatasourceSchema | query | explicit | tool | allowlist | the connector's discovery query runs through the datasource query path: query scope, token list, rate, cost and row guards, audit; a hidden datasource is 404; names are untrusted data, capped and paged (M8.11) |
| POST `/v1/datasources/{id}/query` | queryDatasource | query | explicit | tool | allowlist | plus rate, cost and row guards |
| POST `/v1/query` | runQuery | query | explicit | tool | allowlist | datasource id in body |
| POST `/v1/query/analyze` | analyzeQuery | read | explicit | tool | scope | no data access |
| POST `/v1/query/explain` | explainQuery | query | explicit | tool | allowlist | no datasource contact; a named datasource must be visible (404 as a run); variables bound by the language layer (M8.11) |
| GET `/v1/query-languages` | listQueryLanguages | read | explicit | tool | scope |  |
| POST `/v1/agent/sessions` | createAgentSession | agent | explicit | no | self | session row owned by (tenant, user) |
| POST `/v1/agent/sessions/{id}/messages` | sendAgentMessage | agent | explicit | no | owner | session owner |
| GET `/v1/agent/sessions/{id}/events` | resumeAgentRun | agent | explicit | no | owner | session owner; replays only the events of the running turn |
| POST `/v1/agent/sessions/{id}/approvals/{approvalId}` | resolveApproval | agent | explicit | no | owner | approval owner |
| GET `/v1/tokens` | listTokens | read | explicit | tool | owner-or-admin | own tokens |
| POST `/v1/tokens` | createToken | read | explicit | no | self | scopes and datasources capped by the caller's own |
| POST `/v1/extensions/plan` | planExtensionChange | admin | explicit | tool | admin | read only plan |
| GET `/v1/extensions/{id}/dependencies` | getExtensionDependencies | read | explicit | tool | scope |  |
| GET `/v1/extension-points` | listExtensionPoints | read | explicit | tool | scope |  |
| GET `/v1/visualizations` | listVisualizations | read | explicit | tool | scope |  |
| GET `/v1/visualizations/{id}` | getVisualization | read | explicit | tool | scope |  |
| PATCH `/v1/visualizations/{id}` | setVisualizationState | admin | explicit | tool, approval | admin |  |
| PATCH `/v1/visualization-packs/{id}` | setVisualizationPackState | admin | explicit | tool, approval | admin |  |
| GET `/v1/audit` | listAuditEvents | admin | explicit | tool | admin | tenant wide |
| GET `/v1/audit/verify` | verifyAuditChain | admin | explicit | no | admin | tenant wide: the first bad row is named only to the workspace it belongs to, no counts or head of the log; one instance wide check at a time and at most every 30 seconds, cached and filtered per workspace, never 429 (R153-01, R154-03) |
| GET `/v1/notices` | listNotices | admin | explicit | no | admin | tenant wide: only the caller's workspace; the text holds no address, reason or person name (p22-5) |
| POST `/v1/notices/{id}/read` | markNoticeRead | admin | explicit | no | admin | tenant wide: a notice of another workspace is 404 |
| POST `/v1/store/extensions/{id}/install` | installRegistryExtension | admin | explicit | tool, approval | admin |  |
| GET `/v1/extensions/{id}/versions` | listExtensionVersions | admin | explicit | tool | admin |  |
| POST `/v1/extensions/{id}/update` | stageExtensionUpdate | admin | explicit | tool, approval | admin |  |
| POST `/v1/extensions/{id}/update/approve` | approveExtensionUpdate | admin | explicit | tool, approval | admin |  |
| POST `/v1/extensions/{id}/rollback` | rollbackExtension | admin | explicit | tool, approval | admin |  |
| GET `/v1/store/revocations` | listRevocations | admin | explicit | tool | admin |  |
| POST `/v1/store/revocations/refresh` | refreshRevocations | admin | explicit | tool, approval | admin |  |
| GET `/v1/store/policy` | getStorePolicy | admin | explicit | tool | admin |  |
| PUT `/v1/store/policy` | setStorePolicy | admin | explicit | tool, approval | admin |  |
| POST `/v1/store/trust` | addTrustedKey | admin | explicit | tool, approval | admin |  |
| DELETE `/v1/store/trust/{keyId}` | removeTrustedKey | admin | explicit | tool, approval | admin |  |
| POST `/v1/extensions/upload` | uploadExtension | admin | explicit | no | admin |  |
| GET `/v1/center` | getCenterInfo | admin | explicit | no | admin | administrators only; the public index key and counts, never a secret |
| POST `/v1/center/invites` | createCenterInvite | admin | explicit | no | admin | single use code shown once, only its hash is stored; bound to a user and an end date; audited |
| GET `/v1/center/publishers` | listCenterPublishers | admin | explicit | no | admin | keys, namespaces and contact addresses (private); audited reads are not needed |
| POST `/v1/center/publishers` | createCenterPublisher | read | explicit | no | self | needs a valid invite for this person (unknown, used, expired and foreign invites read the same); one account per person; a key is registered for one publisher only; audited |
| GET `/v1/center/publishers/me` | getMyCenterPublisher | read | explicit | no | self | the caller's own account only; ?optional=true answers 200 {registered:false} instead of 404 when there is none (p70a) |
| POST `/v1/center/publishers/{id}/status` | setCenterPublisherStatus | admin | explicit | no | admin | reason required; suspended stops submissions and publishing; audited |
| POST `/v1/center/publishers/me/keys` | addCenterPublisherKey | read | explicit | no | self | own account only; at most 8 keys; a suspended publisher cannot; audited |
| DELETE `/v1/center/publishers/me/keys/{keyId}` | retireCenterPublisherKey | read | explicit | no | self | own keys only; the last active key stays; the key keeps verifying what it signed; audited |
| POST `/v1/center/publishers/me/keys/{keyId}/rotate` | rotateCenterPublisherKey | read | explicit | no | self | own active key only; every statement is checked against the old key; the old key is retired not revoked; a new signed index in the same step; audited before the swap |
| POST `/v1/center/publishers/keys/{keyId}/revoke` | revokeCenterPublisherKey | read | explicit | no | owner-or-admin | the key's publisher or an administrator, anybody else gets 404; reason required; revokes every version the key signed, removes the key from the namespace map, deletes rotation statements from or to it; one new signed index; audited before the swap |
| POST `/v1/center/publishers/me/namespaces` | claimCenterNamespace | read | explicit | no | self | must start with the publisher id; nebula. and overlaps with another publisher are refused; pending until an administrator verifies; audited |
| POST `/v1/center/namespaces/verify` | verifyCenterNamespace | admin | explicit | no | admin | a note saying how it was checked is required; audited |
| GET `/v1/center/submissions` | listCenterSubmissions | read | explicit | no | owner-or-admin | a publisher sees only his own; an administrator sees all |
| POST `/v1/center/submissions` | submitCenterVersion | read | explicit | no | self | verified publisher only; size read before parsing; gate: limits, namespace, manifest publisher, signature by an active key bound to id and version, version order, quotas; nothing is published |
| GET `/v1/center/submissions/{id}` | getCenterSubmission | read | explicit | no | owner-or-admin | anybody else gets 404 (drafts and rejected packages are private) |
| POST `/v1/center/submissions/{id}/approve` | approveCenterSubmission | admin | explicit | no | admin | not for a submission of the reviewer's own publisher account; the digest is recomputed from the stored bytes; audited |
| POST `/v1/center/submissions/{id}/reject` | rejectCenterSubmission | admin | explicit | no | admin | a reason is required; final for this digest; audited |
| POST `/v1/center/submissions/{id}/publish` | publishCenterSubmission | admin | explicit | no | admin | the core signer signs only an attestation and an index whose every version has an approval record for exactly that digest, with a serial above every earlier one; the audit row is written before the swap; idempotent |
| POST `/v1/center/publishers/me/namespaces/check` | checkCenterNamespace | read | explicit | no | self | own claim only; the center reads the domain proof itself through the guarded client (loopback, private, link-local and metadata addresses refused at connect, no redirects, port 443, 4 KiB); once per 30 seconds; audited |
| POST `/v1/center/submissions/{id}/comment` | commentCenterSubmission | read | explicit | no | owner-or-admin | the publisher of the submission or an administrator; anybody else gets 404 |
| POST `/v1/center/submissions/{id}/request-changes` | requestChangesCenterSubmission | admin | explicit | no | admin | a reason is required; ends this version; audited |
| GET `/v1/center/extensions` | listCenterExtensions | read | explicit | no | owner-or-admin | a publisher sees his own extensions; an administrator all |
| POST `/v1/center/extensions/{id}/versions/{version}/yank` | yankCenterVersion | read | explicit | no | owner-or-admin | the publisher of the extension or an administrator, anybody else gets 404; reason required; hides from new installs only (not a revocation); a new signed index is cut in the same step; audited before the swap |
| POST `/v1/center/extensions/{id}/versions/{version}/unyank` | unyankCenterVersion | read | explicit | no | owner-or-admin | what a reviewer yanked only an administrator brings back; a revoked version stays out; audited |
| POST `/v1/center/extensions/{id}/versions/{version}/deprecate` | deprecateCenterVersion | read | explicit | no | owner-or-admin | one line of at most 200 characters; audited |
| POST `/v1/center/extensions/{id}/versions/{version}/revoke` | revokeCenterVersion | read | explicit | no | owner-or-admin | a publisher revokes only his own versions, an administrator any; reason required; no withdrawal; the signer signs an index only when every revocation in it is recorded; audited before the swap |
| GET `/v1/store/registry-types` | listRegistryTypes | admin | explicit | tool | admin |  |
| GET `/v1/store/registries` | listRegistries | admin | explicit | tool | admin |  |
| POST `/v1/store/registries` | addRegistry | admin | explicit | tool, approval | admin |  |
| DELETE `/v1/store/registries/{name}` | removeRegistry | admin | explicit | tool, approval | admin |  |
| PUT `/v1/store/registries/{name}/credentials` | setRegistryCredentials | admin | explicit | no | admin | write only secret |
| GET `/v1/store/registries/{name}/extensions` | listRegistryExtensions | admin | explicit | tool | admin |  |
| GET `/v1/store/registries/{name}/extensions/{id}/review` | reviewRegistryExtension | admin | explicit | tool | admin |  |
| GET `/v1/agent/sessions/{id}` | getAgentSession | agent | explicit | no | owner |  |
| DELETE `/v1/agent/sessions/{id}` | deleteAgentSession | agent | explicit | no | owner-or-admin | the owner or an administrator of the tenant; anyone else, and a session that does not exist, answer 404; messages and approvals go with it; not an MCP tool (R143-03) |
| POST `/v1/agent/sessions/{id}/cancel` | cancelAgentRun | agent | explicit | no | owner |  |
| POST `/v1/tokens/{id}/rotate` | rotateToken | read | explicit | no | owner-or-admin |  |
| DELETE `/v1/tokens/{id}` | revokeToken | read | explicit | tool, approval | owner-or-admin |  |
| GET `/v1/auth/me` | getMe | read | explicit | tool | self |  |
| GET `/v1/auth/roles` | listRoles | read | explicit | tool | scope | any signed in user reads the whole role table (S-036) |
| PUT `/v1/auth/roles/{name}` | putRole | admin | explicit | no | admin | built in roles immutable |
| DELETE `/v1/auth/roles/{name}` | deleteRole | admin | explicit | no | admin |  |
| GET `/v1/auth/group-mappings` | listGroupMappings | admin | explicit | no | admin |  |
| PUT `/v1/auth/group-mappings` | putGroupMapping | admin | explicit | no | admin |  |
| DELETE `/v1/auth/group-mappings` | deleteGroupMapping | admin | explicit | no | admin |  |
| GET `/v1/auth/users` | listUsers | admin | explicit | no | admin | signInLockedUntil is set only for a person the administrator may manage (the unlock hold rule), of the administrator's own workspace, while the lock has not expired (p70a) |
| POST `/v1/auth/users` | createUser | admin | explicit | no | admin |  |
| PATCH `/v1/auth/users/{id}` | updateUser | admin | explicit | no | admin |  |
| DELETE `/v1/auth/users/{id}` | deleteUser | admin | explicit | no | admin | session only, the administrator's own password again (step-up), cannot remove yourself or the last administrator, must hold what the person holds, audited before anything is erased, another tenant answers 404 (R143-02); ?dryRun=true runs every one of these checks and answers 200 with counts, changing nothing (R150-01) |
| POST `/v1/auth/users/{id}/unlock` | unlockUser | admin | explicit | no | admin | session only (never a token or a service identity), the administrator's own password again (step-up), must hold what the person holds, audited before the lock is cleared (access.user.unlock), another tenant answers 404; ?dryRun=true runs every check and clears nothing; Idempotency-Key replays one unlock (R158-03) |
| GET `/v1/x/{extId}/{path}` | callExtensionGet | read | explicit | no | ext | read scope only; the extension decides (S-035) |
| POST `/v1/x/{extId}/{path}` | callExtensionPost | admin | explicit | no | ext | admin scope; the extension decides |
| PUT `/v1/x/{extId}/{path}` | callExtensionPut | admin | explicit | no | ext | admin scope |
| DELETE `/v1/x/{extId}/{path}` | callExtensionDelete | admin | explicit | no | ext | admin scope |
| GET `/v1/integrations` | listIntegrations | admin | explicit | no | admin | tenant from the credential; secrets and tokens never returned |
| PUT `/v1/integrations/{name}` | putIntegration | admin | explicit | no | admin | client secret write only (vault); new integration disabled and granted to nobody; changing endpoint, client or scopes drops stored tokens; audited |
| DELETE `/v1/integrations/{name}` | deleteIntegration | admin | explicit | no | admin | removes the client secret and tokens from the vault; audited |
| POST `/v1/integrations/{name}/authorize` | authorizeIntegration | admin | explicit | no | admin | state bound to the administrator and workspace, PKCE S256, single use, 10 minute expiry; the answer is a secret response (never replayed from the idempotency cache); audited |
| POST `/v1/integrations/{name}/test` | testIntegration | admin | explicit | no | admin | reports only ok and expiry, never the token; audited |
| POST `/v1/integrations/{name}/revoke` | revokeIntegration | admin | explicit | no | admin | removes tokens and disables; audited |
| GET `/v1/webhooks` | listWebhooks | admin | explicit | no | admin | signing secret never returned |
| PUT `/v1/webhooks/{name}` | putWebhook | admin | explicit | no | admin | secret write only (vault); https URL without credentials, checked again by the network guard at every delivery; audited |
| DELETE `/v1/webhooks/{name}` | deleteWebhook | admin | explicit | no | admin | removes the secret and pending deliveries; audited |
| POST `/v1/webhooks/{name}/test` | testWebhook | admin | explicit | no | admin | sends the fixed webhook.test event once; no effect under server.no_effects; audited |
| GET `/v1/webhooks/{name}/deliveries` | listWebhookDeliveries | admin | explicit | no | admin | outcome, sizes and a keyed digest only |
| GET `/v1/agent/mcp-servers` | listAgentMcpServers | admin | explicit | no | admin |  |
| PUT `/v1/agent/mcp-servers/{name}` | putAgentMcpServer | admin | explicit | no | admin |  |
| DELETE `/v1/agent/mcp-servers/{name}` | deleteAgentMcpServer | admin | explicit | no | admin |  |
| GET `/v1/agent/mcp-servers/{name}/tools` | listAgentMcpTools | agent | explicit | no | scope | needs the agent scope and, checked in the handler so a refusal is an audit row, the mcp:call scope (never implied, not even by admin); only the tenant's own servers (tenant from the credential); lists only tools named in the server's proxyTools (default deny); guarded egress; one audit row (mcp_proxy) per request, refusals included; result marked untrusted-data; not MCP, not open to service credentials |
| POST `/v1/agent/mcp-servers/{name}/call` | callAgentMcpTool | agent | explicit | no | scope | needs the agent scope and, checked in the handler so a refusal is an audit row, the mcp:call scope (never implied, not even by admin); default deny: the tool must be in proxyTools; runs as the signed-in person; guarded egress, timeout, concurrency and size caps; one audit row (mcp_proxy) per call, refusals included, arguments by size and redacted digest only; result marked untrusted-data with a truncation flag; server token never returned or audited |
| GET `/v1/agent/provider` | getAgentProvider | admin | explicit | tool | admin |  |
| PUT `/v1/agent/provider/key` | putAgentProviderKey | admin | explicit | no | admin | write only secret |
| DELETE `/v1/agent/provider/key` | deleteAgentProviderKey | admin | explicit | no | admin |  |
| GET `/v1/config` | listConfig | admin | explicit | tool | admin |  |
| PATCH `/v1/config` | patchConfig | admin | explicit | tool, approval | admin |  |
| GET `/v1/flags` | listFlags | admin | explicit | tool | admin |  |
| GET `/v1/flags/evaluate` | evaluateFlags | read | explicit | tool | self | subject is the caller |
| PUT `/v1/flags/{key}` | upsertFlag | admin | explicit | tool, approval | admin |  |
| DELETE `/v1/flags/{key}` | deleteFlag | admin | explicit | tool, approval | admin |  |
| GET `/v1/correlations` | listCorrelations | read | explicit | tool | scope | any signed in reader of the workspace; a record holds no credential (names and literal text are checked on every write); updatedBy only for administrators; other workspaces' records are never visible |
| POST `/v1/correlations/expand` | expandCorrelations | read | explicit | tool | scope | any signed in reader of the workspace; changes nothing; the links are built by Input.Expand, which refuses a value that looks like a credential, a key or an address (the value is never echoed); at most 100 rows of 64 fields; the workspace's records and the defaults only |
| PUT `/v1/correlations/{name}` | putCorrelation | admin | explicit | tool, approval | admin | data only: a match rule and parameter templates with named substitutions; unknown names, nesting, credential names and credential shaped text refused; size, depth and count capped (200 per workspace, transactional); audited (correlation.put, denied too) |
| DELETE `/v1/correlations/{name}` | deleteCorrelation | admin | explicit | tool, approval | admin | own workspace only; audited |
| GET `/v1/ext-settings/{extId}` | getExtSettings | read | explicit | tool | self | a signed in reader sees the settings of an installed, approved extension: tenant values, their own user values, datasource values only for a datasource the credential may use; an extension (token or header) reads only its own id and needs the settings permission; other workspaces and other people's values are never read |
| PUT `/v1/ext-settings/{extId}` | putExtSettings | read | explicit | tool, approval | self | checked in the handler: user scope is the caller's own row (never another person's, none for a service identity) and needs the write scope or the person's own session (a viewer may set their own; a read-only token, OAuth grant or extension token may not; the operation scope is read, p112b); tenant and datasource scope need the admin scope, never an extension-bound token; the extension may touch only its own id; keys must be declared (prototype names cannot be), values are validated against the closed schema subset, credential shaped text refused, body and per extension size capped; all or none; audited (extsettings.put, denied too) with key names, never values |
| POST `/v1/extensions/{id}/sandbox-token` | mintExtensionToken | read | explicit | no | self | extension bound token for the caller only; read and write scope at most, never admin; needs the kv grant (X32.2) |
| GET `/v1/resources/{type}/{id}/access` | getResourceAccess | read | explicit | tool | resource | needs visible on the object; 404 otherwise; the ACL only for a caller who may share |
| PUT `/v1/resources/{type}/{id}/grants` | setResourceGrant | write | explicit | no | resource | session only (R50-04); needs share; never above the granter's own level; principals must exist; everyone capped by the type and the workspace policy; 409 dashboard_provisioned for a provisioned document unless a provisioning request (R180-03); audited |
| DELETE `/v1/resources/{type}/{id}/grants` | removeResourceGrant | write | explicit | no | resource | session only (R50-04); needs share; 409 dashboard_provisioned for a provisioned document unless a provisioning request (R180-03); audited |
| GET `/v1/access/types` | listAccessTypes | read | explicit | tool | scope | catalog of resource types, no object data |
| GET `/v1/access/groups` | listAccessGroups | admin | explicit | tool | admin | tenant wide |
| POST `/v1/access/groups` | createAccessGroup | admin | explicit | no | admin | session only (R50-04); audited before commit |
| GET `/v1/access/groups/{id}` | getAccessGroup | admin | explicit | tool | admin |  |
| PATCH `/v1/access/groups/{id}` | updateAccessGroup | admin | explicit | no | admin | session only; local groups only |
| DELETE `/v1/access/groups/{id}` | deleteAccessGroup | admin | explicit | no | admin | session only; last administrator guard |
| PUT `/v1/access/groups/{id}/members/{user}` | addAccessGroupMember | admin | explicit | no | admin | session only; escalation refused for roles the actor lacks |
| DELETE `/v1/access/groups/{id}/members/{user}` | removeAccessGroupMember | admin | explicit | no | admin | session only; last administrator guard |
| GET `/v1/access/roles` | listAccessRoles | admin | explicit | tool | admin |  |
| GET `/v1/access/role-templates` | listAccessRoleTemplates | admin | explicit | tool | admin |  |
| GET `/v1/access/roles/{name}` | getAccessRole | admin | explicit | tool | admin |  |
| PUT `/v1/access/roles/{name}` | putAccessRole | admin | explicit | no | admin | session only; escalation refused |
| DELETE `/v1/access/roles/{name}` | deleteAccessRole | admin | explicit | no | admin | session only; last administrator guard |
| GET `/v1/access/bindings` | listAccessBindings | admin | explicit | tool | admin |  |
| PUT `/v1/access/bindings` | putAccessBinding | admin | explicit | no | admin | session only; escalation refused; no ghost principals |
| DELETE `/v1/access/bindings` | deleteAccessBinding | admin | explicit | no | admin | session only; last administrator guard |
| GET `/v1/ext-storage/{extId}/{scope}` | extStorageList | read | explicit | no | self | owner key from principal; tenant scope readable by every reader; X-Nebula-Ext claim (S-033, S-034) |
| GET `/v1/ext-storage/{extId}/{scope}/{key}` | extStorageGet | read | explicit | no | self | same |
| PUT `/v1/ext-storage/{extId}/{scope}/{key}` | extStoragePut | write | explicit | no | self | tenant scope needs admin |
| DELETE `/v1/ext-storage/{extId}/{scope}/{key}` | extStorageDelete | write | explicit | no | self | tenant scope needs admin |
| GET `/v1/ext-objects/kinds` | extObjectKinds | read | explicit | no | self | the declared kinds (schema and limits) of the extensions installed for the caller's tenant; a token bound to an extension sees only that extension's; a blocked extension is hidden from non admin; nothing about any object (G10.1) |
| GET `/v1/ext-objects/{kind}` | extObjectList | read | explicit | no | self | each object is listed only when the authorization engine allows this caller to read it (own, shared with the caller or the workspace's); another extension needs kv:read:<owner> and its reads are audited; X-Nebula-Ext claim as for extStorageList (G10.1) |
| GET `/v1/ext-objects/{kind}/export` | extObjectExport | read | explicit | no | self | each object is included only when the authorization engine allows this caller to read it, as for the list; at most 500 objects and 768 KiB a page, more pages by an opaque `next` token that is only a position (each page asks the engine again); another extension needs kv:read:<owner>; audited as extobjects.export |
| POST `/v1/ext-objects/{kind}/import` | extObjectImport | write | explicit | no | self | a write: an extension imports only its own kinds (a foreign write is refused as for a put); every object is checked as a put would be (the kind's schema and limits, the caller's right to create or change it, the provisioning mark) and each page as a whole against the room of the kind before anything of it is written (a larger bundle goes in pages; a dry run carries the earlier pages); tenant scope needs an administrator; dryRun answers the same report; audited as extobjects.import |
| GET `/v1/sampledata/datasets` | sampledataDatasets | read | explicit | tool | scope |  |
| POST `/v1/sampledata/plan` | sampledataPlan | admin | explicit | tool | admin |  |
| POST `/v1/sampledata/install` | sampledataInstall | admin | explicit | tool, approval | admin |  |
| GET `/v1/sampledata/status` | sampledataStatus | admin | explicit | tool | admin |  |
| POST `/v1/sampledata/remove` | sampledataRemove | admin | explicit | tool, approval | admin |  |
| GET `/v1/sampledata/export` | sampledataExport | admin | explicit | tool | admin |  |
| GET `/v1/feedback` | feedbackList | read | explicit | tool | owner-or-admin | own items for non admin |
| POST `/v1/feedback` | feedbackSubmit | read | explicit | no | self | rate limited |
| GET `/v1/feedback/export` | feedbackExport | admin | explicit | tool | admin |  |
| GET `/v1/feedback/{id}` | feedbackGet | read | explicit | tool | owner-or-admin | image and context reads by another admin are audited |
| PATCH `/v1/feedback/{id}` | feedbackUpdate | admin | explicit | tool, approval | admin |  |
| DELETE `/v1/feedback/{id}` | feedbackDelete | admin | explicit | tool, approval | admin |  |
| GET `/v1/journeys` | journeyList | read | explicit | tool | owner-or-admin | own journeys; other people only for an admin, audited |
| POST `/v1/journeys` | journeyIngest | read | explicit | no | self | session only; tenant and person from the credential |
| DELETE `/v1/journeys` | journeyDelete | read | explicit | tool, approval | owner-or-admin | own, or any for admin; audited |
| GET `/v1/journeys/pause` | journeyPauseGet | read | explicit | no | self | own recording pause |
| PUT `/v1/journeys/pause` | journeyPauseSet | read | explicit | no | self | session only |
| GET `/v1/journeys/{id}` | journeyGet | read | explicit | tool | owner-or-admin | same |
| GET `/v1/migrate/types` | migrateTypes | read | explicit | tool | scope |  |
| GET `/v1/migrate/jobs` | migrateJobList | admin | explicit | tool | admin |  |
| POST `/v1/migrate/jobs` | migrateJobCreate | admin | explicit | tool, approval | admin |  |
| GET `/v1/migrate/jobs/{id}` | migrateJobGet | admin | explicit | tool | admin |  |
| DELETE `/v1/migrate/jobs/{id}` | migrateJobDelete | admin | explicit | tool, approval | admin |  |
| POST `/v1/migrate/jobs/{id}/plan` | migrateJobPlan | admin | explicit | tool | admin |  |
| POST `/v1/migrate/jobs/{id}/run` | migrateJobRun | admin | explicit | tool, approval | admin |  |
| POST `/v1/migrate/jobs/{id}/pause` | migrateJobPause | admin | explicit | tool, approval | admin |  |
| POST `/v1/migrate/jobs/{id}/cancel` | migrateJobCancel | admin | explicit | tool, approval | admin |  |
| POST `/v1/migrate/jobs/{id}/verify` | migrateJobVerify | admin | explicit | tool, approval | admin |  |
| GET `/v1/migrate/jobs/{id}/report` | migrateJobReport | admin | explicit | tool | admin |  |
| POST `/v1/migrate/queries/translate` | migrateQueriesTranslate | admin | explicit | tool | admin |  |
| POST `/v1/migrate/dashboards/import` | migrateDashboardsImport | admin | explicit | tool, approval | admin |  |
| POST `/mcp` | mcp | read | explicit | tool | tools | read to connect; each tool re-checks its own scope and approval |
| GET `/v1/workflows` | listWorkflows | read | explicit | tool | resource | filtered by the engine: only workflows the caller may see |
| POST `/v1/workflows` | createWorkflow | write | explicit | no | resource | caller becomes owner; definition validated; no credentials or URLs; audit before commit |
| POST `/v1/workflows/validate` | validateWorkflow | read | explicit | tool | scope | no storage, no data access |
| GET `/v1/workflows/{id}` | getWorkflow | read | explicit | tool | resource | needs read; 404 otherwise |
| PUT `/v1/workflows/{id}` | updateWorkflow | write | explicit | no | resource | needs write; If-Match version; stale delegations |
| DELETE `/v1/workflows/{id}` | deleteWorkflow | write | explicit | no | resource | needs manage; cancels runs in progress |
| GET `/v1/workflows/{id}/runs` | listWorkflowRuns | read | explicit | tool | resource | reader of the workflow sees all runs, others their own |
| POST `/v1/workflows/{id}/runs` | startWorkflowRun | run | explicit | tool, approval | resource | needs execute (never implied); session or the run scope (R55-02); identity, quotas and parameters checked; audit before the run exists |
| GET `/v1/workflow-runs/{runId}` | getWorkflowRun | read | explicit | tool | resource | starter or reader; 404 otherwise; output redacted and bounded |
| GET `/v1/workflow-runs/{runId}/steps/{stepId}/output` | getWorkflowStepOutput | read | explicit | tool | resource | same; paged, redacted |
| POST `/v1/workflow-runs/{runId}/cancel` | cancelWorkflowRun | write | explicit | tool, approval | resource | starter or writer of the workflow |
| GET `/v1/workflows/{id}/delegations` | listWorkflowDelegations | read | explicit | tool | resource | needs read on the workflow |
| POST `/v1/workflows/{id}/delegations` | createWorkflowDelegation | write | explicit | no | resource | session only; needs write; version and hash required, bound to what was shown (409 if the workflow or a called one changed); needs read on each called workflow, capped at the creator's scopes, expiring; dryRun previews the ceiling |
| DELETE `/v1/workflows/{id}/delegations/{delegationId}` | revokeWorkflowDelegation | write | explicit | no | resource | session only; needs write; cancels runs using it |
| GET `/v1/service-identities` | listServiceIdentities | read | explicit | tool | resource | filtered by the engine (owner, grant, administrator); metadata only, no credential or hash |
| POST `/v1/service-identities` | createServiceIdentity | admin | explicit | no | resource | session only; create needs the admin scope; step-up at standard and strict, four eyes at hardened (fail closed until X32.3, X37.4); scopes from the service set; datasources required, null refused; audit before commit |
| GET `/v1/service-identities/{id}` | getServiceIdentity | read | explicit | tool | resource | needs read; 404 otherwise |
| PATCH `/v1/service-identities/{id}` | updateServiceIdentity | write | explicit | no | resource | session only; needs write; widening needs admin, held scopes and step-up; null datasources refused |
| POST `/v1/service-identities/{id}/state` | setServiceIdentityState | write | explicit | no | resource | session only; needs write; revoke is final and immediate; enable needs the strength of a widening |
| GET `/v1/service-identities/{id}/credentials` | listServiceIdentityCredentials | read | explicit | no | resource | needs read; kid, dates and use only, never a secret or a hash |
| POST `/v1/service-identities/{id}/credentials` | issueServiceIdentityCredential | admin | explicit | no | resource | session only; off unless serviceidentity.credentials; needs write, admin and step-up; secret shown once, never replayed from the idempotency cache; audit row names the kid only |
| POST `/v1/service-identities/{id}/disable` | disableServiceIdentity | write | explicit | tool, approval | resource | needs write; the safe direction, no step-up; a person or their token, never a service principal; an MCP write tool with approval |
| POST `/v1/service-identities/{id}/revoke` | revokeServiceIdentity | write | explicit | tool, approval | resource | needs write; final and immediate; a person or their token; an MCP write tool with approval |
| GET `/v1/service-identity-bindings/{kind}/{subject}` | getServiceIdentityBinding | read | explicit | tool | resource | needs read on the identity; 404 otherwise; the hash is the content hash of what was approved |
| PUT `/v1/service-identity-bindings/{kind}/{subject}` | bindServiceIdentity | write | explicit | no | resource | session only; needs use on the identity and write on the subject; step-up at standard and strict (refused while none exists), four eyes at hardened (501); ceiling cut by the binder's rights; hash computed by the server |
| DELETE `/v1/service-identity-bindings/{kind}/{subject}` | unbindServiceIdentity | write | explicit | no | resource | session only; needs write on the subject; removes authority only, no step-up |
| POST `/v1/service-identity-bindings/{kind}/{subject}/review` | reviewServiceIdentityBinding | write | explicit | no | resource | session only; same approval as bind; refuses a changed hash; never widens |
| POST `/v1/scheduler/triggers` | triggerScheduler | none | public | no | signed-trigger | no cookie or bearer; HMAC envelope of a vault held per tenant and provider key; tenant from the key; single use; time must be a real occurrence; limits by source address (failures only), then global, then per key after the MAC (SCHEDULER 5); identical 401 for every refusal |
| POST `/v1/scheduler/trigger-keys/{provider}/rotate` | rotateTriggerKey | admin | explicit | no | admin | session only; step-up at standard and strict; secret returned once; audited before commit |
| DELETE `/v1/scheduler/trigger-keys/{kid}` | revokeTriggerKey | admin | explicit | no | admin | session only; audited before commit; no step-up (it only removes authority) |
| GET `/v1/reports` | listReports | read | explicit | tool | resource | filtered by the engine (owner, grant, administrator); metadata only, never the data of a run |
| POST `/v1/reports` | createReport | write | explicit | no | resource | needs the write scope; a person or their token, never a service principal; name and description are plain text; the source is resolved with the caller's own rights |
| GET `/v1/reports/{id}` | getReport | read | explicit | tool | resource | needs read; 404 otherwise |
| PUT `/v1/reports/{id}` | updateReport | write | explicit | no | resource | needs write; the version must be the stored one; a change of source, format or options changes the content hash, which sends the job that runs the report back to review |
| DELETE `/v1/reports/{id}` | deleteReport | write | explicit | no | resource | session only; needs delete; removes every artifact |
| GET `/v1/reports/{id}/runs` | listReportRuns | read | explicit | tool | resource | needs read; metadata of the stored files only |
| GET `/v1/reports/{id}/recipients` | listReportRecipientApprovals | read | explicit | no | resource | needs write on the report; live approvals of external addresses |
| POST `/v1/reports/{id}/recipients/approve` | approveReportRecipient | admin | explicit | no | admin | session only; admin permission and read on the report; step-up at standard and strict (fail closed while it is not wired), refused at hardened; days capped by the level; audited before commit with a hash of the address; guarded under access:admin in ctx.api |
| DELETE `/v1/reports/{id}/recipients/{approvalId}` | revokeReportRecipientApproval | admin | explicit | no | admin | session only; admin permission; ends the approval at once; audited before commit; guarded under access:admin in ctx.api |
| GET `/v1/report-runs/{runId}` | getReportRun | read | explicit | no | resource | session only; the link page of a delivered report: metadata only; needs read now, a run the caller cannot see is 404; the first open of a person is recorded as a hash |
| GET `/v1/report-runs/{runId}/deliveries` | listReportDeliveries | read | explicit | no | resource | needs write on the report; per recipient state of one run (the recipients are named here, so it is not a read right) |
| GET `/v1/report-runs/{runId}/artifact` | getReportArtifact | read | explicit | no | resource | session only; raw attachment (type fixed by the format, nosniff, no-store); needs read on the report now (a revoked grant ends access); audited before any byte is sent; never a service principal; not an MCP tool |
| GET `/v1/jobs` | listJobs | read | explicit | tool | resource | filtered by the engine |
| POST `/v1/jobs` | createJob | write | explicit | no | resource | caller becomes owner; kind, parameters, schedules validated; no secrets; workflow.run needs execute on the workflow; audit before commit |
| GET `/v1/jobs/{id}` | getJob | read | explicit | tool | resource | needs read; 404 otherwise |
| GET `/v1/jobs/{id}/runs` | listJobRuns | read | explicit | tool | resource | needs read on the job; 404 otherwise; paged, newest first |
| POST `/v1/jobs/{id}/runs` | runJob | run | explicit | no | resource | needs execute on the job (never implied); stored version and parameters only; class man key with the person id; rate limited |
| GET `/v1/job-runs/{runId}` | getJobRun | read | explicit | tool | resource | needs read on the job; 404 otherwise |
| POST `/v1/job-runs/{runId}/cancel` | cancelJobRun | run | explicit | no | resource | needs execute on the job; cancels a waiting or running run; a finished run is unchanged |
| POST `/v1/jobs/{id}/pause` | pauseJob | write | explicit | no | resource | needs write; reason required; the pause has a level bound and ends by itself; audited |
| POST `/v1/jobs/{id}/approve` | approveJob | write | explicit | no | resource | needs write; session only; step-up at standard and strict, four eyes at hardened (fail closed); the hash shown must match; workflow jobs need execute of author and approver; identity kinds need a live binding; audited before commit |
| POST `/v1/jobs/{id}/resume` | resumeJob | write | explicit | no | resource | needs write; authority checked again; audited |
| GET `/v1/notify/channels` | listNotifyChannels | read | explicit | tool | resource | filtered by the engine (owner, grant, administrator); metadata and health, never a secret |
| POST `/v1/notify/channels` | createNotifyChannel | admin | explicit | no | resource | session only; create needs the admin scope; step-up at standard and strict, four eyes at hardened (fail closed until X32.3, X37.4); the host is checked against the platform policy at create and again at every send; audit before commit |
| GET `/v1/notify/channels/{id}` | getNotifyChannel | read | explicit | tool | resource | needs read; 404 otherwise |
| PATCH `/v1/notify/channels/{id}` | updateNotifyChannel | write | explicit | no | resource | session only; needs write; a change of host, settings or recipients sends the channel to review (it stops sending); step-up |
| DELETE `/v1/notify/channels/{id}` | deleteNotifyChannel | write | explicit | no | resource | session only; needs delete; refused while the routing policy uses it; removes the secret |
| PUT `/v1/notify/channels/{id}/secrets/{slot}` | setNotifyChannelSecret | write | explicit | no | resource | session only; needs write; write only, never returned or audited; a URL secret must name the channel's own host; step-up |
| POST `/v1/notify/channels/{id}/state` | setNotifyChannelState | write | explicit | no | resource | session only; needs write; disable is the safe direction, enable needs step-up |
| POST `/v1/notify/channels/{id}/review` | reviewNotifyChannel | write | explicit | no | resource | session only; needs write; refuses a changed hash; step-up |
| POST `/v1/notify/channels/{id}/test` | testNotifyChannel | write | explicit | no | resource | session only; needs use (never implied by write or admin); fixed message with no data; 5 an hour per person, 20 per workspace |
| POST `/v1/notify/send` | sendNotification | notify:send | explicit | no | resource | needs the notify:send scope (never implied, not even by admin) and use on the channel; a channel the caller may not use reads as unknown; closed template and typed variables, no free text, no host; refusals are codes |
| GET `/v1/notify/deliveries/{id}` | getNotifyDelivery | read | explicit | tool | resource | the sender, or read on the channel; 404 otherwise; status codes only, never the body or a provider response |
| GET `/v1/alerting/groups` | listAlertGroups | read | explicit | tool | resource | filtered by the engine (owner, grant, administrator) |
| POST `/v1/alerting/groups` | createAlertGroup | write | explicit | no | resource | creating needs the write scope; the identity must be an active one with purpose alert and the caller needs use on it; a new group waits for approval |
| GET `/v1/alerting/groups/{id}` | getAlertGroup | read | explicit | tool | resource | needs read; 404 otherwise |
| PATCH `/v1/alerting/groups/{id}` | updateAlertGroup | write | explicit | no | resource | needs write; a new identity (use checked) or interval needs a new approval, the approved version keeps evaluating |
| DELETE `/v1/alerting/groups/{id}` | deleteAlertGroup | write | explicit | no | resource | needs delete; removes rules, instances and authorization records; history stays until retention |
| POST `/v1/alerting/groups/{id}/approve` | approveAlertGroup | write | explicit | no | resource | session only; needs write on the group, use on the identity and query on the rules' data sources; step-up at standard and strict, four eyes at hardened (fail closed until X32.3, X37.4); refuses a changed hash |
| GET `/v1/alerting/rules` | listAlertRules | read | explicit | tool | resource | filtered by the engine (owner, grant, administrator) |
| POST `/v1/alerting/rules` | createAlertRule | write | explicit | no | resource | needs write on the group and the write scope; query on the data source now (R72-05); labels only from the registry; no recipient, channel or URL field exists; waits for the approval of its group |
| GET `/v1/alerting/rules/{id}` | getAlertRule | read | explicit | tool | resource | needs read; 404 otherwise |
| PATCH `/v1/alerting/rules/{id}` | updateAlertRule | write | explicit | no | resource | needs write; query on the data source; a changed query goes to review while the approved version runs |
| DELETE `/v1/alerting/rules/{id}` | deleteAlertRule | write | explicit | no | resource | needs delete; history stays until retention |
| GET `/v1/alerting/rules/{id}/instances` | listAlertInstances | read | explicit | tool | resource | needs read on the rule; label values only with query on the rule's data source |
| GET `/v1/alerting/instances` | listFiringAlerts | read | explicit | tool | resource | lists only the firing instances of rules the caller may read (read on each rule); no label values |
| GET `/v1/alerting/rules/{id}/history` | getAlertHistory | read | explicit | tool | resource | needs read on the rule; values and label values only with query on the rule's data source, otherwise masked |
| POST `/v1/alerting/rules/{id}/instances/{fingerprint}/ack` | ackAlertInstance | write | explicit | no | resource | needs write on the rule; a flag on a firing alert, mutes nothing |
| POST `/v1/alerting/groups/{id}/pause` | pauseAlertGroup | write | explicit | no | resource | needs write on the group; a reason and an end within the level maximum (C23); only an active group; audited |
| POST `/v1/alerting/groups/{id}/resume` | resumeAlertGroup | write | explicit | no | resource | needs write on the group |
| GET `/v1/alerting/silences` | listAlertSilences | read | explicit | tool | resource | filtered by the engine (owner, grant, administrator) |
| POST `/v1/alerting/silences` | createAlertSilence | write | explicit | no | resource | creating needs the write scope; write on every selected rule (the scope is computed and hashed); broad needs an alert admin with step-up; reason, end and the level maximum (C23); rights read again when applied |
| GET `/v1/alerting/silences/{id}` | getAlertSilence | read | explicit | tool | resource | needs read; 404 otherwise |
| DELETE `/v1/alerting/silences/{id}` | expireAlertSilence | write | explicit | no | resource | needs delete; the row stays 30 days |
| POST `/v1/alerting/system-silence` | createSystemSilence | admin | explicit | no | admin | session only; an administrator with step-up; at most four hours; audited as alerting.system.silence |
| DELETE `/v1/alerting/system-silence` | clearSystemSilence | admin | explicit | no | admin | session only; an administrator |
| GET `/v1/alerting/policy` | getAlertPolicy | admin | explicit | no | admin | administrators only; banner only when none was saved |
| PUT `/v1/alerting/policy` | putAlertPolicy | admin | explicit | no | admin | session only; an administrator with step-up; use on each channel, recipients on its allowlist; versions kept; audited with hashes |
| GET `/v1/alerting/policy/versions` | listAlertPolicyVersions | admin | explicit | no | admin | administrators only |
| POST `/v1/alerting/policy/dry-run` | dryRunAlertPolicy | admin | explicit | no | admin | session only; an administrator; stores nothing; rule ids, states and receiver ids only |
<!-- matrix:end -->

## 5. Coverage target

The target of X36.2b: the `ext` and `scope` rows that touch tenant or user data and every `admin` row that a delegated admin should have (read only audit view, datasource admin) get an explicit authorization rule (`x-nebula-authz`, `docs/AUTHORIZATION.md` section 6), and the CI test fails for any operation or MCP tool without one.
