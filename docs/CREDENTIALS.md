# Credential encryption (vault)

Datasource credentials (passwords, API keys, tokens, client keys) are the only secrets users hand to Nebula. They are stored encrypted, never returned by the API, and never written to logs or audit records.

## Model: envelope encryption

```
master key (KEK)  --wraps-->  data key (DEK, one per secret)  --AES-256-GCM-->  secret
```

- Every secret (`datasource/<id>` in the tenant's namespace) gets its own random 256-bit DEK on every write.
- The secret is sealed with AES-256-GCM under the DEK. Tenant and secret name are bound in as additional authenticated data, so a ciphertext copied to another name or tenant fails to open.
- The DEK is stored next to the ciphertext only wrapped by the master key, together with the **id of the master key** that wrapped it (`secrets.wrapped_dek`, `secrets.key_id` in `vault.db`). The wrap is bound to tenant and secret name as well.
- Plaintext secrets and DEKs exist only in process memory: unwrapped DEKs are cached for `vault.dek_cache_ttl` (default 30s, bounded by `vault.dek_cache_size`), zeroed on eviction, and the whole cache is cleared on every write, delete and rotation. Set the TTL to 0 to disable it.
- Any tampering (ciphertext, wrapped key, key id, row moved) makes the read fail closed with an error that contains no key material.
- Rows written by older versions (one data key per tenant) are still readable and move to the per-secret format on the next write, `nebula keys rotate --reencrypt`, or tenant key rotation.

## Where the master key comes from

Resolution order (first match wins):

1. `vault.provider` set to a registered KMS provider (see below).
2. `vault.master_key` (env `NEBULA_VAULT_MASTER_KEY`): base64 of 32 random bytes. Marked secret: redacted in `nebula config show`, the config API and logs. Put it in the environment or a secret manager, not in a file that is committed. Key id is `env-` plus 12 hex digits of its SHA-256.
3. The key file `vault.key_file` (env `NEBULA_VAULT_KEY_FILE`). If unset: an existing `<server.home>/vault.key`, else the file `nebula keys init` created in the user's config directory (`$XDG_CONFIG_HOME/nebula/vault.key`), else a new `<server.home>/vault.key` on a fresh install. The file is JSON, mode 0600 (a file readable by group or others is refused), holds the keyring (current key plus retired ones), and is never in git.

`nebula serve` refuses to start when the key file is missing but the vault already holds credentials (a fresh key could not open them). Restore the file from backup or set `vault.master_key`.

**Back up the master key separately from the database.** Losing it loses every stored credential.

## Operator commands

```
nebula keys init [--vault-key-file F]   create the key file (0600) if absent; never overwrites
nebula keys init --print                print a new base64 master key for vault.master_key; writes nothing
nebula keys status  --db FILE           master key ids and how many credentials each wraps (no key material)
nebula keys rotate  --db FILE [--reencrypt] [--prune]
```

Rotation with a key file: `nebula keys rotate` adds a new master key (the old one stays in the ring so nothing breaks mid way), re-wraps every DEK under it, and prints usage. `--prune` then removes master keys that wrap nothing. `--reencrypt` additionally replaces every DEK and ciphertext (use it if a DEK may have leaked; plain master key rotation does not touch ciphertext).

Rotation with a configured key: set the new `vault.master_key`, move the old one to `vault.previous_master_keys`, run `nebula keys rotate`, check `nebula keys status` shows only the new id, then remove `vault.previous_master_keys`. Start `nebula serve --vault-rotate-master` does the same re-wrap at startup.

## KMS (provider seam, not built in)

`vault.KeyProvider` is the seam (`Wrap`, `Unwrap`, `CurrentKeyID`). `vault.NewKMSProvider(client, keyID)` adapts any KMS that implements the two-method `vault.KMSClient` (`Encrypt`/`Decrypt` with an encryption context). The AWS KMS adapter is about 20 lines around `kms.Encrypt` and `kms.Decrypt` and is deliberately not linked into this binary (no SDK dependency). A build that wants it registers it:

```go
vault.RegisterProvider("aws-kms", func(o vault.Options) (vault.KeyProvider, error) {
    return vault.NewKMSProvider(myAWSClient(), o.KMSKeyID)
})
```

and sets `vault.provider: aws-kms`, `vault.kms_key_id: <key arn or alias>`. Encryption context sent to KMS is `{tenant: <id>, secret: <first 128 bits of SHA-256 of the name>}`: bounded, printable, and the secret name is not disclosed to CloudTrail. Rotation = new key id (or KMS automatic rotation, which needs nothing here) then `nebula keys rotate`. Until a provider is registered, `vault.provider: aws-kms` fails startup with a message that points here.

## What is guaranteed (and tested)

No plaintext in `vault.db` (including WAL), API responses, logs or datasource audit events; datasource errors are scrubbed of secret values; tenants cannot read, move or replace each other's secrets; tamper, wrong master key and moved rows fail closed; master key rotation keeps data readable; a failed re-encryption rolls back completely; readers racing rotation always see consistent data.

## Credentials are bound to their target (R9-01)
A stored secret is only ever sent to the target it was given for. `PATCH /v1/datasources/{id}` that changes the connection part of `config` (any field except limits such as `timeoutSeconds`, `pageSize`, `maxResponseBytes`, `allowedAddressRanges`, and fields whose configSchema property says `"x-nebula-endpoint": false`; unknown fields of extension types count as part of the target) does not carry the stored secrets over. With fresh `secrets` in the same request, only those are used. Without them: if the new settings need credentials the update is refused (`422 credential_required`, nothing changes); otherwise the stored secrets are deleted and the answer says `credentialsDropped: true`. This stops "change the URL, then press Test" from sending a stored token to a host the caller controls. A type can mark a property `"x-nebula-endpoint": true` to be explicit.

## Where credentials are entered (X19.1)
Data source credentials are typed into the add and edit form of the required core extension `nebula.datasources` (`extensions/datasources`, page `/settings/datasources`). The fields sit in a `data-nebula-redact` container, are write-only (never prefilled, an empty field keeps the stored value, a checkbox removes it) and are sent only by the form's own request. The extension's commands (`ext.nebula.datasources.*`) have no field for credentials: automation that sends one is rejected, `askPerson: true` opens the form prefilled (kept in the extension's memory, never in the URL or browser storage) with a banner, and the credential inputs stay disabled until the person confirms the address the credentials will be sent to. The server API (`/v1/datasources`, vault, redaction, audit) is unchanged and stays in core.

## Outbound OAuth integrations and webhooks (M6.3)

Package `core/server/integrations`, routes `/v1/integrations*` and `/v1/webhooks*` (admin scope), public callback `GET /integrations/oauth/callback`. Operator key `integrations.redirect_base` (public https base of this server; the callback `<base>/integrations/oauth/callback` is registered with each provider exactly; empty means authorization code integrations cannot start).

**OAuth integrations.** An administrator registers a named integration: flow (`authorization_code` with PKCE S256, or `client_credentials`), provider `authUrl` and `tokenUrl` (https, no credentials, no fragment), `clientId`, `clientSecret` (write only, vault secret `integrations/<name>/client`), scopes. A new integration is **disabled and granted to nobody**: the administrator enables it and names `allowedRoles` or `allowedUsers`; the administrator role is not an implicit grant. Changing the flow, endpoints, client, secret or scopes drops the stored tokens (a refresh token never follows a changed endpoint).
- `POST /v1/integrations/{name}/authorize` returns the provider URL. The state (256 bit random) is stored as a hash with the tenant, the administrator, the PKCE verifier and the exact redirect URI, single use, expires in 10 minutes, at most 20 open per workspace. The answer is a secret response (never replayed from the idempotency cache).
- The callback is public and trusts only the state: unknown, replayed or expired states answer 400 with a fixed text (no parameter is echoed); a valid state is burned before the code is exchanged (a failed exchange needs a new authorization); the redirect URI must equal what the operator configures now; the tenant comes from the state, never from the request; the answer is a 303 to a fixed local address, `Cache-Control: no-store`, `Referrer-Policy: no-referrer`. Completing a flow only attaches tokens to the workspace of the administrator who started it, so a forged callback cannot fix a state on anyone.
- Tokens (`integrations/<name>/token`: access, refresh, expiry) live only in the vault. No API answer, audit row or log line holds a token, a code, a secret or a token endpoint response body; only HTTP statuses and fixed reason codes are kept.
- Server side features get a token only through `Service.Token(ctx, name)`: the integration must exist in the caller's workspace, be enabled, and the caller (the signed-in person or the run principal in ctx) must hold an allowed role or be an allowed user. Refresh and refusals are audit rows (`integration.refresh`, `integration.use`). Refresh is serialized per integration.
- Audit actions: `integration.put`, `.authorize`, `.callback`, `.refresh`, `.use` (refusals), `.test`, `.revoke`, `.delete`.
- Every outbound call (token endpoint) uses the netguard client: no private, loopback or link-local address, no redirects, timeout, 64 KiB response cap.

**Webhooks.** A named target with an https URL (same URL rules, checked again by the network guard on every delivery), event types (`a.b`, a prefix `a.*`, or `*`), an optional signing secret (16 to 4096 characters, vault secret `webhooks/<name>`, write only; if it cannot be read a delivery is retried, never sent unsigned). The URL is shown masked (`https://host/***`) everywhere it leaves the server, because Slack, Discord and Teams hooks carry the credential in the path; a PUT always sends the full URL. Server code queues events with `Service.Emit(ctx, type, data)` (or `EmitFor` with a known tenant); the payload is wrapped in `{id, type, time, data}`, run through the redaction library's credential floor and capped (64 KiB; an oversize event is logged as `too_large` and not sent). A worker sends due deliveries; under `server.no_effects` nothing is queued or sent.
- Request headers: `X-Nebula-Event`, `X-Nebula-Delivery`, `X-Nebula-Timestamp` (unix seconds) and, with a secret, `X-Nebula-Signature: v1=<hex HMAC-SHA256(secret, timestamp + "." + body)>`. Every attempt has a fresh timestamp and signature. A receiver verifies the signature and rejects timestamps outside its window (`integrations.Verify` is the reference, window 5 minutes recommended).
- Retries: 5xx, 408, 429, timeouts and connection errors are retried up to 5 attempts in total with the schedule 10 s, 1 min, 5 min, 30 min (the last repeats), then `dead`. Other 4xx, any 3xx (redirects are never followed) and a refusal by the network policy are final (`failed`). Response bodies are read to 4 KiB at most and discarded.
- Delivery log `GET /v1/webhooks/{name}/deliveries`: status, attempts, HTTP status class result, body size and a digest that is HMAC-SHA256 under a per workspace random key (not an unkeyed hash), never the body or the secret. The stored body is deleted when a delivery is final; finished rows are kept 30 days.

## Audit of datasource changes, queries and agent security events (R142-01, R142-02)

These events are rows of the platform audit log (`GET /v1/audit`: hash chained, append only, filtered to the caller's tenant, admin only), next to the structured log lines, which stay.

| Action | When | Failure rule |
|---|---|---|
| `datasource.create`, `datasource.update`, `datasource.delete` | the change | the row is written before the change commits; if it cannot be written the change is refused (503 `audit_unavailable`) |
| `datasource.query` | every query call (outcome `ok`, or `failed` for an invalid query or a run error) | best effort, logged loudly if lost |
| `datasource.query.denied` | token allowlist denial (also on the language path, where the caller sees 404; at most 20 rows per principal and minute, the next minute's row counts what was left out), cost guard or rate denial | never dropped on purpose; the row is written before the 403 or 429 is returned |
| `datasource.test` | the connection test | as a query row |
| `queryengine.query` | every request through the query engine (modes `engine` and `shadow` of `POST /v1/query`) | as a query row |
| `agent.model_egress`, `agent.provider_key_set`, `agent.provider_key_deleted`, `agent.approval_*`, `agent.mcp_server_put`, `agent.mcp_server_delete`, `agent.mcp_proxy` | the event | copied from agent.db when the row is written; `model_egress`, provider key set and delete, MCP server put and delete and `approval_resolved` fail closed (no row, no change: 503 `audit_unavailable`); a lost copy of any other kind is logged as `agent audit row lost` |

A row carries the actor, tenant, datasource id and type, source (`rest`, `mcp`, `agent`, `automation`), the authentication method and token id when a token was used, the row count, duration and result. It never carries the query text (a query may hold a secret or personal data) but only `queryHash` (first 12 hex digits of its sha256) and `queryLen`, never a credential or a provider key (only the vault secret name), and MCP server URLs are cut to scheme, host and path. Shadow runs, health refreshes and the agent's `model_call`, `tool_call` and `session_created` rows are not copied (they would multiply the volume without a change of trust; agent.db keeps them).

Volume: one row per query call, bounded by the per tenant and per token rate budget of the cost guard (`datasource.guard.*`); a dashboard refresh writes one row per panel query, and a request through the query engine adds one `queryengine.query` row. They are ordinary audit rows and follow audit retention. Nothing is backfilled: rows before this change exist only in the log.
