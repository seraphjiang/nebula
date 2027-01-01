#!/usr/bin/env node
// X36.2 authorization audit: lists every operation of api/openapi.yaml with its effective scope (the spec default is
// applied exactly as core/server/spec does), MCP exposure, and the resource level check the audit found in the code.
// `node scripts/authz-audit.mjs`        prints the markdown table
// `node scripts/authz-audit.mjs --check` exits 1 when an operation has no entry in RESOURCE below (keeps the audit current)
// The rule itself is x-nebula-authz in api/openapi.yaml (enforced by spec.CheckAuthz in the server and the Go tests, S-032);
// this script renders it with the notes found by the audit.
import fs from "node:fs";
import { fileURLToPath } from "node:url";

// Resource level check per operationId: [kind, note]. Kinds: public, scope (scope only, no resource), self (derived
// from the principal), owner (row owner check), owner-or-admin, allowlist (role/token datasource allowlist), admin
// (admin scope only, tenant wide), ext (extension decides), tools (the MCP endpoint: read to connect, every tool re-checks its own scope).
export const RESOURCE = {
  journeyList: ["owner-or-admin", "own journeys; other people only for an admin, audited"], journeyGet: ["owner-or-admin", "same"], journeyIngest: ["self", "session only; tenant and person from the credential"],
  journeyDelete: ["owner-or-admin", "own, or any for admin; audited"], journeyPauseGet: ["self", "own recording pause"], journeyPauseSet: ["self", "session only"],
  getHealth: ["public", "liveness only"], getVersion: ["scope", "static; open to service credentials (x-nebula-service)"], getBoot: ["self", "per user extension list, role names"],
  listExtensions: ["scope", "tenant catalog; blocked extensions hidden from non admin"], getExtension: ["scope", "same"],
  installExtension: ["admin", "tenant wide"], updateExtensionPolicy: ["admin", "tenant wide"], uninstallExtension: ["admin", "purges extension storage of the tenant"],
  setMyExtensionEnabled: ["self", "per user preference"], searchStore: ["scope", "catalog"],
  listDatasources: ["allowlist", "role and token datasource list, hidden ids not revealed; open to service credentials, whose list is the identity's explicit set (an empty set lists none)"], createDatasource: ["admin", ""],
  getDatasourceHealth: ["allowlist", "filtered"], refreshDatasourceHealth: ["admin", ""], getDatasource: ["allowlist", ""],
  updateDatasource: ["admin", ""], deleteDatasource: ["admin", ""], testDatasource: ["allowlist", ""], listDatasourceTypes: ["scope", "type gate per tenant"],
  getDatasourceType: ["scope", ""], queryDatasource: ["allowlist", "plus rate, cost and row guards"], runQuery: ["allowlist", "datasource id in body"],
  analyzeQuery: ["scope", "no data access"], listQueryLanguages: ["scope", ""],
  getDatasourceSchema: ["allowlist", "the connector's discovery query runs through the datasource query path: query scope, token list, rate, cost and row guards, audit; a hidden datasource is 404; names are untrusted data, capped and paged (M8.11)"],
  explainQuery: ["allowlist", "no datasource contact; a named datasource must be visible (404 as a run); variables bound by the language layer (M8.11)"],
  createAgentSession: ["self", "session row owned by (tenant, user)"], sendAgentMessage: ["owner", "session owner"], resolveApproval: ["owner", "approval owner"],
  getAgentSession: ["owner", ""], cancelAgentRun: ["owner", ""], deleteAgentSession: ["owner-or-admin", "the owner or an administrator of the tenant; anyone else, and a session that does not exist, answer 404; messages and approvals go with it; not an MCP tool (R143-03)"], resumeAgentRun: ["owner", "session owner; replays only the events of the running turn"],
  listTokens: ["owner-or-admin", "own tokens"], createToken: ["self", "scopes and datasources capped by the caller's own"], rotateToken: ["owner-or-admin", ""], revokeToken: ["owner-or-admin", ""],
  planExtensionChange: ["admin", "read only plan"], getExtensionDependencies: ["scope", ""], listExtensionPoints: ["scope", ""],
  listVisualizations: ["scope", ""], getVisualization: ["scope", ""], setVisualizationState: ["admin", ""], setVisualizationPackState: ["admin", ""],
  listAuditEvents: ["admin", "tenant wide"], listNotices: ["admin", "tenant wide: only the caller's workspace; the text holds no address, reason or person name (p22-5)"], markNoticeRead: ["admin", "tenant wide: a notice of another workspace is 404"], verifyAuditChain: ["admin", "tenant wide: the first bad row is named only to the workspace it belongs to, no counts or head of the log; one instance wide check at a time and at most every 30 seconds, cached and filtered per workspace, never 429 (R153-01, R154-03)"], installRegistryExtension: ["admin", ""], listExtensionVersions: ["admin", ""], stageExtensionUpdate: ["admin", ""],
  approveExtensionUpdate: ["admin", ""], rollbackExtension: ["admin", ""], listRevocations: ["admin", ""], refreshRevocations: ["admin", ""],
  getStorePolicy: ["admin", ""], setStorePolicy: ["admin", ""], addTrustedKey: ["admin", ""], removeTrustedKey: ["admin", ""], uploadExtension: ["admin", ""],
  listRegistryTypes: ["admin", ""], listRegistries: ["admin", ""], addRegistry: ["admin", ""], removeRegistry: ["admin", ""], setRegistryCredentials: ["admin", "write only secret"],
  listRegistryExtensions: ["admin", ""], reviewRegistryExtension: ["admin", ""],
  getMe: ["self", ""], listRoles: ["scope", "any signed in user reads the whole role table (S-036)"], putRole: ["admin", "built in roles immutable"], deleteRole: ["admin", ""],
  listGroupMappings: ["admin", ""], putGroupMapping: ["admin", ""], deleteGroupMapping: ["admin", ""], listUsers: ["admin", "signInLockedUntil is set only for a person the administrator may manage (the unlock hold rule), of the administrator's own workspace, while the lock has not expired (p70a)"], createUser: ["admin", ""], updateUser: ["admin", ""], unlockUser: ["admin", "session only (never a token or a service identity), the administrator's own password again (step-up), must hold what the person holds, audited before the lock is cleared (access.user.unlock), another tenant answers 404; ?dryRun=true runs every check and clears nothing; Idempotency-Key replays one unlock (R158-03)"], deleteUser: ["admin", "session only, the administrator's own password again (step-up), cannot remove yourself or the last administrator, must hold what the person holds, audited before anything is erased, another tenant answers 404 (R143-02); ?dryRun=true runs every one of these checks and answers 200 with counts, changing nothing (R150-01)"],
  callExtensionGet: ["ext", "read scope only; the extension decides (S-035)"], callExtensionPost: ["ext", "admin scope; the extension decides"],
  callExtensionPut: ["ext", "admin scope"], callExtensionDelete: ["ext", "admin scope"],
  listIntegrations: ["admin", "tenant from the credential; secrets and tokens never returned"],
  putIntegration: ["admin", "client secret write only (vault); new integration disabled and granted to nobody; changing endpoint, client or scopes drops stored tokens; audited"],
  deleteIntegration: ["admin", "removes the client secret and tokens from the vault; audited"],
  authorizeIntegration: ["admin", "state bound to the administrator and workspace, PKCE S256, single use, 10 minute expiry; the answer is a secret response (never replayed from the idempotency cache); audited"],
  testIntegration: ["admin", "reports only ok and expiry, never the token; audited"],
  revokeIntegration: ["admin", "removes tokens and disables; audited"],
  listWebhooks: ["admin", "signing secret never returned"],
  putWebhook: ["admin", "secret write only (vault); https URL without credentials, checked again by the network guard at every delivery; audited"],
  deleteWebhook: ["admin", "removes the secret and pending deliveries; audited"],
  testWebhook: ["admin", "sends the fixed webhook.test event once; no effect under server.no_effects; audited"],
  listWebhookDeliveries: ["admin", "outcome, sizes and a keyed digest only"],
  listAgentMcpServers: ["admin", ""], putAgentMcpServer: ["admin", ""], deleteAgentMcpServer: ["admin", ""],
  listAgentMcpTools: ["scope", "needs the agent scope and, checked in the handler so a refusal is an audit row, the mcp:call scope (never implied, not even by admin); only the tenant's own servers (tenant from the credential); lists only tools named in the server's proxyTools (default deny); guarded egress; one audit row (mcp_proxy) per request, refusals included; result marked untrusted-data; not MCP, not open to service credentials"],
  callAgentMcpTool: ["scope", "needs the agent scope and, checked in the handler so a refusal is an audit row, the mcp:call scope (never implied, not even by admin); default deny: the tool must be in proxyTools; runs as the signed-in person; guarded egress, timeout, concurrency and size caps; one audit row (mcp_proxy) per call, refusals included, arguments by size and redacted digest only; result marked untrusted-data with a truncation flag; server token never returned or audited"], getAgentProvider: ["admin", ""],
  putAgentProviderKey: ["admin", "write only secret"], deleteAgentProviderKey: ["admin", ""], listConfig: ["admin", ""], patchConfig: ["admin", ""],
  listCorrelations: ["scope", "any signed in reader of the workspace; a record holds no credential (names and literal text are checked on every write); updatedBy only for administrators; other workspaces' records are never visible"],
  expandCorrelations: ["scope", "any signed in reader of the workspace; changes nothing; the links are built by Input.Expand, which refuses a value that looks like a credential, a key or an address (the value is never echoed); at most 100 rows of 64 fields; the workspace's records and the defaults only"],
  putCorrelation: ["admin", "data only: a match rule and parameter templates with named substitutions; unknown names, nesting, credential names and credential shaped text refused; size, depth and count capped (200 per workspace, transactional); audited (correlation.put, denied too)"],
  deleteCorrelation: ["admin", "own workspace only; audited"],
  listFlags: ["admin", ""], evaluateFlags: ["self", "subject is the caller"], upsertFlag: ["admin", ""], deleteFlag: ["admin", ""],
  extObjectKinds: ["self", "the declared kinds (schema and limits) of the extensions installed for the caller's tenant; a token bound to an extension sees only that extension's; a blocked extension is hidden from non admin; nothing about any object (G10.1)"],
  extObjectList: ["self", "each object is listed only when the authorization engine allows this caller to read it (own, shared with the caller or the workspace's); another extension needs kv:read:<owner> and its reads are audited; X-Nebula-Ext claim as for extStorageList (G10.1)"],
  extObjectExport: ["self", "each object is included only when the authorization engine allows this caller to read it, as for the list; at most 500 objects and 768 KiB a page, more pages by an opaque `next` token that is only a position (each page asks the engine again); another extension needs kv:read:<owner>; audited as extobjects.export"],
  extObjectImport: ["self", "a write: an extension imports only its own kinds (a foreign write is refused as for a put); every object is checked as a put would be (the kind's schema and limits, the caller's right to create or change it, the provisioning mark) and each page as a whole against the room of the kind before anything of it is written (a larger bundle goes in pages; a dry run carries the earlier pages); tenant scope needs an administrator; dryRun answers the same report; audited as extobjects.import"],
  extStorageList: ["self", "owner key from principal; tenant scope readable by every reader; X-Nebula-Ext claim (S-033, S-034)"],
  getExtSettings: ["self", "a signed in reader sees the settings of an installed, approved extension: tenant values, their own user values, datasource values only for a datasource the credential may use; an extension (token or header) reads only its own id and needs the settings permission; other workspaces and other people's values are never read"],
  putExtSettings: ["self", "checked in the handler: user scope is the caller's own row (never another person's, none for a service identity) and needs the write scope or the person's own session (a viewer may set their own; a read-only token, OAuth grant or extension token may not; the operation scope is read, p112b); tenant and datasource scope need the admin scope, never an extension-bound token; the extension may touch only its own id; keys must be declared (prototype names cannot be), values are validated against the closed schema subset, credential shaped text refused, body and per extension size capped; all or none; audited (extsettings.put, denied too) with key names, never values"],
  extStorageGet: ["self", "same"], extStoragePut: ["self", "tenant scope needs admin"], extStorageDelete: ["self", "tenant scope needs admin"],
  // extension center (X45.2a, EXTENSION-CENTER 13): everything session only; the center must be on (config center.enabled)
  getCenterInfo: ["admin", "administrators only; the public index key and counts, never a secret"],
  createCenterInvite: ["admin", "single use code shown once, only its hash is stored; bound to a user and an end date; audited"],
  listCenterPublishers: ["admin", "keys, namespaces and contact addresses (private); audited reads are not needed"],
  createCenterPublisher: ["self", "needs a valid invite for this person (unknown, used, expired and foreign invites read the same); one account per person; a key is registered for one publisher only; audited"],
  getMyCenterPublisher: ["self", "the caller's own account only; ?optional=true answers 200 {registered:false} instead of 404 when there is none (p70a)"],
  setCenterPublisherStatus: ["admin", "reason required; suspended stops submissions and publishing; audited"],
  addCenterPublisherKey: ["self", "own account only; at most 8 keys; a suspended publisher cannot; audited"],
  rotateCenterPublisherKey: ["self", "own active key only; every statement is checked against the old key; the old key is retired not revoked; a new signed index in the same step; audited before the swap"],
  revokeCenterPublisherKey: ["owner-or-admin", "the key's publisher or an administrator, anybody else gets 404; reason required; revokes every version the key signed, removes the key from the namespace map, deletes rotation statements from or to it; one new signed index; audited before the swap"],
  retireCenterPublisherKey: ["self", "own keys only; the last active key stays; the key keeps verifying what it signed; audited"],
  claimCenterNamespace: ["self", "must start with the publisher id; nebula. and overlaps with another publisher are refused; pending until an administrator verifies; audited"],
  verifyCenterNamespace: ["admin", "a note saying how it was checked is required; audited"],
  submitCenterVersion: ["self", "verified publisher only; size read before parsing; gate: limits, namespace, manifest publisher, signature by an active key bound to id and version, version order, quotas; nothing is published"],
  listCenterSubmissions: ["owner-or-admin", "a publisher sees only his own; an administrator sees all"],
  getCenterSubmission: ["owner-or-admin", "anybody else gets 404 (drafts and rejected packages are private)"],
  approveCenterSubmission: ["admin", "not for a submission of the reviewer's own publisher account; the digest is recomputed from the stored bytes; audited"],
  rejectCenterSubmission: ["admin", "a reason is required; final for this digest; audited"],
  checkCenterNamespace: ["self", "own claim only; the center reads the domain proof itself through the guarded client (loopback, private, link-local and metadata addresses refused at connect, no redirects, port 443, 4 KiB); once per 30 seconds; audited"],
  commentCenterSubmission: ["owner-or-admin", "the publisher of the submission or an administrator; anybody else gets 404"],
  requestChangesCenterSubmission: ["admin", "a reason is required; ends this version; audited"],
  listCenterExtensions: ["owner-or-admin", "a publisher sees his own extensions; an administrator all"],
  yankCenterVersion: ["owner-or-admin", "the publisher of the extension or an administrator, anybody else gets 404; reason required; hides from new installs only (not a revocation); a new signed index is cut in the same step; audited before the swap"],
  unyankCenterVersion: ["owner-or-admin", "what a reviewer yanked only an administrator brings back; a revoked version stays out; audited"],
  deprecateCenterVersion: ["owner-or-admin", "one line of at most 200 characters; audited"],
  revokeCenterVersion: ["owner-or-admin", "a publisher revokes only his own versions, an administrator any; reason required; no withdrawal; the signer signs an index only when every revocation in it is recorded; audited before the swap"],
  publishCenterSubmission: ["admin", "the core signer signs only an attestation and an index whose every version has an approval record for exactly that digest, with a serial above every earlier one; the audit row is written before the swap; idempotent"],
  sampledataDatasets: ["scope", ""], sampledataPlan: ["admin", ""], sampledataInstall: ["admin", ""], sampledataStatus: ["admin", ""], sampledataRemove: ["admin", ""], sampledataExport: ["admin", ""],
  feedbackList: ["owner-or-admin", "own items for non admin"], feedbackSubmit: ["self", "rate limited"], feedbackExport: ["admin", ""],
  feedbackGet: ["owner-or-admin", "image and context reads by another admin are audited"], feedbackUpdate: ["admin", ""], feedbackDelete: ["admin", ""],
  migrateTypes: ["scope", ""], migrateJobList: ["admin", ""], migrateJobCreate: ["admin", ""], migrateJobGet: ["admin", ""], migrateJobDelete: ["admin", ""],
  migrateJobPlan: ["admin", ""], migrateJobRun: ["admin", ""], migrateJobPause: ["admin", ""], migrateJobCancel: ["admin", ""], migrateJobVerify: ["admin", ""],
  migrateJobReport: ["admin", ""], migrateQueriesTranslate: ["admin", ""], migrateDashboardsImport: ["admin", ""],
  mintExtensionToken: ["self", "extension bound token for the caller only; read and write scope at most, never admin; needs the kv grant (X32.2)"],
  listAccessTypes: ["scope", "catalog of resource types, no object data"],
  listAccessGroups: ["admin", "tenant wide"], getAccessGroup: ["admin", ""], listAccessRoles: ["admin", ""], getAccessRole: ["admin", ""], listAccessRoleTemplates: ["admin", ""], listAccessBindings: ["admin", ""],
  createAccessGroup: ["admin", "session only (R50-04); audited before commit"], updateAccessGroup: ["admin", "session only; local groups only"], deleteAccessGroup: ["admin", "session only; last administrator guard"],
  addAccessGroupMember: ["admin", "session only; escalation refused for roles the actor lacks"], removeAccessGroupMember: ["admin", "session only; last administrator guard"],
  putAccessRole: ["admin", "session only; escalation refused"], deleteAccessRole: ["admin", "session only; last administrator guard"],
  putAccessBinding: ["admin", "session only; escalation refused; no ghost principals"], deleteAccessBinding: ["admin", "session only; last administrator guard"],
  getResourceAccess: ["resource", "needs visible on the object; 404 otherwise; the ACL only for a caller who may share"],
  setResourceGrant: ["resource", "session only (R50-04); needs share; never above the granter's own level; principals must exist; everyone capped by the type and the workspace policy; 409 dashboard_provisioned for a provisioned document unless a provisioning request (R180-03); audited"],
  removeResourceGrant: ["resource", "session only (R50-04); needs share; 409 dashboard_provisioned for a provisioned document unless a provisioning request (R180-03); audited"],
  // workflows (X41.2a): the core.workflow type; execute is its own action, never implied by write or admin (S-062)
  listWorkflows: ["resource", "filtered by the engine: only workflows the caller may see"], createWorkflow: ["resource", "caller becomes owner; definition validated; no credentials or URLs; audit before commit"],
  validateWorkflow: ["scope", "no storage, no data access"], getWorkflow: ["resource", "needs read; 404 otherwise"], updateWorkflow: ["resource", "needs write; If-Match version; stale delegations"],
  deleteWorkflow: ["resource", "needs manage; cancels runs in progress"], listWorkflowRuns: ["resource", "reader of the workflow sees all runs, others their own"],
  startWorkflowRun: ["resource", "needs execute (never implied); session or the run scope (R55-02); identity, quotas and parameters checked; audit before the run exists"],
  getWorkflowRun: ["resource", "starter or reader; 404 otherwise; output redacted and bounded"], getWorkflowStepOutput: ["resource", "same; paged, redacted"],
  cancelWorkflowRun: ["resource", "starter or writer of the workflow"], listWorkflowDelegations: ["resource", "needs read on the workflow"],
  createWorkflowDelegation: ["resource", "session only; needs write; version and hash required, bound to what was shown (409 if the workflow or a called one changed); needs read on each called workflow, capped at the creator's scopes, expiring; dryRun previews the ceiling"], revokeWorkflowDelegation: ["resource", "session only; needs write; cancels runs using it"],
  // service identities (X35.3a, X35.3b): the core.serviceidentity type with the use action; session only, none open to service credentials (S-087)
  listServiceIdentities: ["resource", "filtered by the engine (owner, grant, administrator); metadata only, no credential or hash"], createServiceIdentity: ["resource", "session only; create needs the admin scope; step-up at standard and strict, four eyes at hardened (fail closed until X32.3, X37.4); scopes from the service set; datasources required, null refused; audit before commit"],
  getServiceIdentity: ["resource", "needs read; 404 otherwise"], updateServiceIdentity: ["resource", "session only; needs write; widening needs admin, held scopes and step-up; null datasources refused"],
  setServiceIdentityState: ["resource", "session only; needs write; revoke is final and immediate; enable needs the strength of a widening"], listServiceIdentityCredentials: ["resource", "needs read; kid, dates and use only, never a secret or a hash"],
  disableServiceIdentity: ["resource", "needs write; the safe direction, no step-up; a person or their token, never a service principal; an MCP write tool with approval"],
  revokeServiceIdentity: ["resource", "needs write; final and immediate; a person or their token; an MCP write tool with approval"],
  getServiceIdentityBinding: ["resource", "needs read on the identity; 404 otherwise; the hash is the content hash of what was approved"],
  bindServiceIdentity: ["resource", "session only; needs use on the identity and write on the subject; step-up at standard and strict (refused while none exists), four eyes at hardened (501); ceiling cut by the binder's rights; hash computed by the server"],
  reviewServiceIdentityBinding: ["resource", "session only; same approval as bind; refuses a changed hash; never widens"],
  unbindServiceIdentity: ["resource", "session only; needs write on the subject; removes authority only, no step-up"],
  listReports: ["resource", "filtered by the engine (owner, grant, administrator); metadata only, never the data of a run"],
  createReport: ["resource", "needs the write scope; a person or their token, never a service principal; name and description are plain text; the source is resolved with the caller's own rights"],
  getReport: ["resource", "needs read; 404 otherwise"],
  updateReport: ["resource", "needs write; the version must be the stored one; a change of source, format or options changes the content hash, which sends the job that runs the report back to review"],
  deleteReport: ["resource", "session only; needs delete; removes every artifact"],
  listReportRuns: ["resource", "needs read; metadata of the stored files only"],
  getReportArtifact: ["resource", "session only; raw attachment (type fixed by the format, nosniff, no-store); needs read on the report now (a revoked grant ends access); audited before any byte is sent; never a service principal; not an MCP tool"],
  getReportRun: ["resource", "session only; the link page of a delivered report: metadata only; needs read now, a run the caller cannot see is 404; the first open of a person is recorded as a hash"],
  listReportDeliveries: ["resource", "needs write on the report; per recipient state of one run (the recipients are named here, so it is not a read right)"],
  listReportRecipientApprovals: ["resource", "needs write on the report; live approvals of external addresses"],
  approveReportRecipient: ["admin", "session only; admin permission and read on the report; step-up at standard and strict (fail closed while it is not wired), refused at hardened; days capped by the level; audited before commit with a hash of the address; guarded under access:admin in ctx.api"],
  revokeReportRecipientApproval: ["admin", "session only; admin permission; ends the approval at once; audited before commit; guarded under access:admin in ctx.api"],
  listAlertGroups: ["resource", "filtered by the engine (owner, grant, administrator)"],
  createAlertGroup: ["resource", "creating needs the write scope; the identity must be an active one with purpose alert and the caller needs use on it; a new group waits for approval"],
  getAlertGroup: ["resource", "needs read; 404 otherwise"], updateAlertGroup: ["resource", "needs write; a new identity (use checked) or interval needs a new approval, the approved version keeps evaluating"],
  deleteAlertGroup: ["resource", "needs delete; removes rules, instances and authorization records; history stays until retention"],
  approveAlertGroup: ["resource", "session only; needs write on the group, use on the identity and query on the rules' data sources; step-up at standard and strict, four eyes at hardened (fail closed until X32.3, X37.4); refuses a changed hash"],
  listAlertRules: ["resource", "filtered by the engine (owner, grant, administrator)"],
  createAlertRule: ["resource", "needs write on the group and the write scope; query on the data source now (R72-05); labels only from the registry; no recipient, channel or URL field exists; waits for the approval of its group"],
  getAlertRule: ["resource", "needs read; 404 otherwise"], updateAlertRule: ["resource", "needs write; query on the data source; a changed query goes to review while the approved version runs"],
  deleteAlertRule: ["resource", "needs delete; history stays until retention"],
  listAlertInstances: ["resource", "needs read on the rule; label values only with query on the rule's data source"],
  listFiringAlerts: ["resource", "lists only the firing instances of rules the caller may read (read on each rule); no label values"],
  getAlertHistory: ["resource", "needs read on the rule; values and label values only with query on the rule's data source, otherwise masked"],
  ackAlertInstance: ["resource", "needs write on the rule; a flag on a firing alert, mutes nothing"],
  pauseAlertGroup: ["resource", "needs write on the group; a reason and an end within the level maximum (C23); only an active group; audited"],
  resumeAlertGroup: ["resource", "needs write on the group"],
  listAlertSilences: ["resource", "filtered by the engine (owner, grant, administrator)"],
  createAlertSilence: ["resource", "creating needs the write scope; write on every selected rule (the scope is computed and hashed); broad needs an alert admin with step-up; reason, end and the level maximum (C23); rights read again when applied"],
  getAlertSilence: ["resource", "needs read; 404 otherwise"], expireAlertSilence: ["resource", "needs delete; the row stays 30 days"],
  createSystemSilence: ["admin", "session only; an administrator with step-up; at most four hours; audited as alerting.system.silence"],
  clearSystemSilence: ["admin", "session only; an administrator"],
  getAlertPolicy: ["admin", "administrators only; banner only when none was saved"], listAlertPolicyVersions: ["admin", "administrators only"],
  putAlertPolicy: ["admin", "session only; an administrator with step-up; use on each channel, recipients on its allowlist; versions kept; audited with hashes"],
  dryRunAlertPolicy: ["admin", "session only; an administrator; stores nothing; rule ids, states and receiver ids only"],
  listNotifyChannels: ["resource", "filtered by the engine (owner, grant, administrator); metadata and health, never a secret"],
  createNotifyChannel: ["resource", "session only; create needs the admin scope; step-up at standard and strict, four eyes at hardened (fail closed until X32.3, X37.4); the host is checked against the platform policy at create and again at every send; audit before commit"],
  getNotifyChannel: ["resource", "needs read; 404 otherwise"], updateNotifyChannel: ["resource", "session only; needs write; a change of host, settings or recipients sends the channel to review (it stops sending); step-up"],
  deleteNotifyChannel: ["resource", "session only; needs delete; refused while the routing policy uses it; removes the secret"], setNotifyChannelSecret: ["resource", "session only; needs write; write only, never returned or audited; a URL secret must name the channel's own host; step-up"],
  setNotifyChannelState: ["resource", "session only; needs write; disable is the safe direction, enable needs step-up"], reviewNotifyChannel: ["resource", "session only; needs write; refuses a changed hash; step-up"],
  testNotifyChannel: ["resource", "session only; needs use (never implied by write or admin); fixed message with no data; 5 an hour per person, 20 per workspace"],
  sendNotification: ["resource", "needs the notify:send scope (never implied, not even by admin) and use on the channel; a channel the caller may not use reads as unknown; closed template and typed variables, no free text, no host; refusals are codes"],
  getNotifyDelivery: ["resource", "the sender, or read on the channel; 404 otherwise; status codes only, never the body or a provider response"],
  issueServiceIdentityCredential: ["resource", "session only; off unless serviceidentity.credentials; needs write, admin and step-up; secret shown once, never replayed from the idempotency cache; audit row names the kid only"],
  // scheduler (X35.2a, X35.2b): the core.job type; execute is its own action; the trigger is anonymous by design and authenticated by its signature
  triggerScheduler: ["signed-trigger", "no cookie or bearer; HMAC envelope of a vault held per tenant and provider key; tenant from the key; single use; time must be a real occurrence; limits by source address (failures only), then global, then per key after the MAC (SCHEDULER 5); identical 401 for every refusal"],
  revokeTriggerKey: ["admin", "session only; audited before commit; no step-up (it only removes authority)"],
  rotateTriggerKey: ["admin", "session only; step-up at standard and strict; secret returned once; audited before commit"],
  listJobs: ["resource", "filtered by the engine"], createJob: ["resource", "caller becomes owner; kind, parameters, schedules validated; no secrets; workflow.run needs execute on the workflow; audit before commit"],
  getJob: ["resource", "needs read; 404 otherwise"], runJob: ["resource", "needs execute on the job (never implied); stored version and parameters only; class man key with the person id; rate limited"],
  getJobRun: ["resource", "needs read on the job; 404 otherwise"],
  listJobRuns: ["resource", "needs read on the job; 404 otherwise; paged, newest first"], cancelJobRun: ["resource", "needs execute on the job; cancels a waiting or running run; a finished run is unchanged"],
  approveJob: ["resource", "needs write; session only; step-up at standard and strict, four eyes at hardened (fail closed); the hash shown must match; workflow jobs need execute of author and approver; identity kinds need a live binding; audited before commit"],
  pauseJob: ["resource", "needs write; reason required; the pause has a level bound and ends by itself; audited"], resumeJob: ["resource", "needs write; authority checked again; audited"],
  mcp: ["tools", "read to connect; each tool re-checks its own scope and approval"],
};

export function operations(file = "api/openapi.yaml") {
  const L = fs.readFileSync(file, "utf8").split("\n");
  const ops = []; let path = null, cur = null, inPaths = false;
  for (const l of L) {
    if (/^paths:/.test(l)) { inPaths = true; continue; }
    if (/^components:/.test(l)) inPaths = false;
    if (!inPaths) continue;
    let a = l.match(/^  (\/\S*):/); if (a) { path = a[1]; continue; }
    a = l.match(/^    (get|post|put|patch|delete):/);
    if (a) { cur = { method: a[1].toUpperCase(), path, id: "", scope: "", check: "", explicit: false, mcp: false, approval: false, public: false }; ops.push(cur); continue; }
    if (!cur) continue;
    let b;
    if ((b = l.match(/operationId:\s*(\S+)/))) cur.id = b[1];
    if ((b = l.match(/x-nebula-scope:\s*(\S+)/))) { cur.scope = b[1]; cur.explicit = true; }
    if ((b = l.match(/x-nebula-authz:\s*\{\s*check:\s*([\w-]+)/))) cur.check = b[1];
    if (/x-nebula-mcp/.test(l)) { cur.mcp = true; if (/requiresApproval: true/.test(l)) cur.approval = true; }
    if (/security:\s*\[\]/.test(l)) cur.public = true;
  }
  for (const o of ops) if (!o.scope) o.scope = o.public ? "none" : o.method === "GET" ? "read" : "write";
  return ops;
}

export function table(ops) {
  const rows = ["| Method and path | operationId | Scope | Scope source | MCP | Resource level check | Note |", "|---|---|---|---|---|---|---|"];
  for (const o of ops) {
    const note = (RESOURCE[o.id] || ["", ""])[1], kind = o.check || "MISSING"; // the rule lives in the spec (x-nebula-authz), the note here
    rows.push(`| ${o.method} \`${o.path}\` | ${o.id} | ${o.scope} | ${o.public ? "public" : o.explicit ? "explicit" : "DEFAULT"} | ${o.mcp ? (o.approval ? "tool, approval" : "tool") : "no"} | ${kind} | ${note} |`);
  }
  return rows.join("\n");
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const ops = operations();
  if (process.argv.includes("--check")) {
    const miss = ops.filter((o) => !RESOURCE[o.id] || !o.check || RESOURCE[o.id][0] !== o.check).map((o) => o.id);
    if (miss.length) { console.error("operations without an audit entry or whose x-nebula-authz differs from it: " + miss.join(", ")); process.exit(1); }
    console.log(`all ${ops.length} operations are in the audit`);
  } else console.log(table(ops));
}
