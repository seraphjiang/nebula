# API guide

The REST API is described by one file, [api/openapi.yaml](../api/openapi.yaml). The server also serves it as `/openapi.json`, and the routes, scopes, permission checks and MCP tools are all derived from it. This guide is the short path through it: authentication, tokens and tenants, errors, pagination, idempotency and rate limits. The curl calls were run against a real server (`bin/nebula serve --auth ...`, see [docs/GETTING-STARTED.md](GETTING-STARTED.md)); `tests/unit/docs-guides.test.mjs` checks that every route named here exists in the spec and that the table in section 7 is the one the spec generates.

Contents: [1. Basics](#1-basics) · [2. Sessions and tokens](#2-sessions-and-tokens) · [3. Scopes, roles and tenants](#3-scopes-roles-and-tenants) · [4. Errors](#4-errors) · [5. Pagination, idempotency and dry runs](#5-pagination-idempotency-and-dry-runs) · [6. Rate limits](#6-rate-limits) · [7. Reference table](#7-reference-table)

## 1. Basics

- Base URL: the server address (`http://localhost:8210`), plus the `server.base_path` prefix when a proxy mounts it below the root.
- JSON in, JSON out. Paths start with `/v1/`; the sign-in routes are `/auth/*`.
- `GET /healthz` answers `{"status":"ok"}` without credentials. Everything else needs one.
- Every response carries `X-Request-Id` and `X-Nebula-Correlation`, and a W3C `Traceresponse`. Quote the request id when you report a problem; it is also in the error body and in the audit log.
- The spec version is in `info.version` of `GET /openapi.json` (`0.1.0`).

## 2. Sessions and tokens

People sign in; scripts and agents use API tokens. Both end up as a **principal**: a user, a tenant, roles and scopes.

**Sign in** (the shell does this for you). `POST /auth/login` sets two cookies, `nebula_session` (HttpOnly) and `nebula_csrf`, and returns the CSRF token:

```bash
curl -s -c cookies.txt -X POST http://localhost:8210/auth/login -H 'content-type: application/json' \
  -d '{"username":"admin","password":"correct-horse-battery-1"}'
```

```
{"csrfToken":"<csrf-token>","expiresAt":"2026-12-31T04:53:46.010881784Z","roles":["admin"],"scopes":["admin"],"user":{"id":"u_dd24255ac3d0c140","tenant":"default","username":"admin"}}
```

A request that carries the session cookie and changes something must also send the CSRF token in the `X-CSRF-Token` header. Use the same host name for the cookie jar and the requests (`localhost` against `127.0.0.1` sends no cookie). `GET /v1/auth/me` returns who you are.

**Create a token.** `POST /v1/tokens` is made with a session, never with another token (`token_cannot_mint`). The secret is shown once and stored only as a hash:

```bash
curl -s -b cookies.txt -H "X-CSRF-Token: $CSRF" -X POST http://localhost:8210/v1/tokens \
  -H 'content-type: application/json' \
  -d '{"scopes":["read","query","write"],"datasources":["ds_486e064479db5f03"],"ttlSeconds":3600,"label":"scripts"}'
```

```
{"id":"tk_712437535e4c6d8f","token":"nbl_<43 characters, shown once>","label":"scripts","scopes":["query","read","write"],"datasources":["ds_486e064479db5f03"],"createdAt":"2026-12-30T04:53:54.534940491Z","expiresAt":"2026-12-30T05:53:54.534940491Z","revoked":false,"owner":"u_dd24255ac3d0c140"}
```

- `scopes`: any of `read`, `write`, `admin`, `query`, `agent`, `run`, and never more than you have yourself.
- `datasources` is an allowlist of data source ids. **Empty means none**, and there is no wildcard.
- `ttlSeconds`: 60 to 7,776,000 (90 days), default 3600; the server may enforce a lower maximum.
- `GET /v1/tokens` lists yours (admins add `all=true`), `POST /v1/tokens/{id}/rotate` replaces the secret, `DELETE /v1/tokens/{id}` revokes it.

**Use a token** on every call:

```bash
curl -s http://localhost:8210/v1/datasources -H "Authorization: Bearer $TOKEN"
```

A static token file (`serve --tokens-file`, mode 0600, token to principal) exists for service deployments such as the Docker compose file. Behind a trusted reverse proxy the proxy authenticates people instead ([docs/HOSTING.md](HOSTING.md)). Service identities and their credentials: [docs/SERVICE-IDENTITIES.md](SERVICE-IDENTITIES.md).

## 3. Scopes, roles and tenants

Every operation in the spec names the scope it needs (`x-nebula-scope`) and the check it applies (`x-nebula-authz`, for example `admin`, `self`, `owner-or-admin` or `allowlist`). A token that lacks the scope gets `403 insufficient_scope`; the hint names the scope it needs:

```
{"code":"insufficient_scope","message":"this operation needs the 'admin' scope","hint":"Use a token that has the admin scope.", ...}
```

- **Tenants.** The tenant always comes from the credential. No request field or header names a tenant, so a token can only reach its own tenant's data.
- **Roles** (`admin`, `editor`, `viewer`, and custom ones under `/v1/auth/roles`) decide what a person can do; a token is further limited by its own scopes and data source allowlist. The decision order and the rules for sharing are in [docs/AUTHORIZATION.md](AUTHORIZATION.md) and [docs/SHARING.md](SHARING.md).
- **Querying** is always read only, row capped, time limited and cost guarded, whatever the scope ([docs/QUERY-ENGINE.md](QUERY-ENGINE.md)).

## 4. Errors

Every failure has the same JSON body, with a stable machine readable `code`, a human `message`, a `hint` that says how to fix it, and ids for support:

```bash
curl -s -X POST http://localhost:8210/v1/datasources -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H 'content-type: application/json' -d '{"name":"x"}'
```

```
{"code":"validation_failed","message":"the request is invalid","hint":"Fix the listed fields; see details and /openapi.json.","details":[{"issue":"missing property 'type'"}],"requestId":"1a00a0c3c8d47584","correlationId":"c_dzjyheqadohmzttx2ilayvi7a4"}
```

| Status | `code` | Meaning |
|---|---|---|
| 401 | `unauthenticated` | No credential, or it is wrong, expired or revoked. Hint: send `Authorization: Bearer <token>`. |
| 403 | `insufficient_scope` and other `forbidden` codes | The credential is valid but may not do this. |
| 404 | `not_found` | No such resource, or not yours. |
| 409 | codes per resource (for example `dependencies_required`) | The request conflicts with the current state. |
| 422 | `validation_failed` | The body, query or path is invalid; `details` lists the issues. |
| 429 | `rate_limited` | Too many calls; see `Retry-After`. |
| 500 | `internal` | Not your fault; quote `requestId`. |
| 503 | for example `provider_unsupported` | A part of the server is not configured. |

Branch on `code` and the HTTP status, show `message` and `hint` to people. New codes can appear; treat an unknown code like its status class. The full list of error codes of an operation is in its spec entry (`default: Error`).

## 5. Pagination, idempotency and dry runs

**Lists** return `{"items": [...], "nextCursor": ...}`. Pass `limit` (1 to 200, default 50) and send the `nextCursor` back as `cursor`; `null` means the last page. Cursors are opaque.

```bash
curl -s 'http://localhost:8210/v1/datasources?limit=2' -H "Authorization: Bearer $TOKEN"
```

```
{"items":[{"id":"ds_486e...","name":"demo", ...},{"id":"ds_3dc2...","name":"demo-b", ...}],"nextCursor":"2"}
```

```bash
curl -s 'http://localhost:8210/v1/datasources?limit=2&cursor=2' -H "Authorization: Bearer $TOKEN"
```

```
{"items":[{"name":"demo-c", ...},{"name":"idem", ...}],"nextCursor":null}
```

**Idempotency.** Creating calls accept an `Idempotency-Key` header (up to 128 characters). Repeating the call with the same key returns the first result instead of creating a second resource:

```bash
curl -s -X POST http://localhost:8210/v1/datasources -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H 'Idempotency-Key: demo-key-1' -H 'content-type: application/json' -d '{"name":"idem","type":"static"}'
```

Run it twice: both answer `201` with the same `id`.

**Dry run.** `?dryRun=true` on the operations that support it validates the request and returns what would be created (`"id":"dry-run"`) without changing anything.

## 6. Rate limits

Calls that are expensive or sensitive are limited per person. Over the limit the server answers `429 rate_limited` with a `Retry-After` header in seconds, and the hint repeats it. Creating or rotating tokens is limited to 10 per minute per user:

```
HTTP/1.1 429 Too Many Requests
Retry-After: 60
{"code":"rate_limited","message":"too many tokens were created or rotated; the limit is 10 per minute","hint":"Retry after the time in the Retry-After header.", ...}
```

Wait at least `Retry-After` seconds, then retry; do not retry in a tight loop. The agent's MCP proxy, the manual datasource health refresh and a few more operations have their own limits, named in their spec entries.

## 7. Reference table

Generated from `api/openapi.yaml` for the operations under the `auth`, `datasources` and `query` tags: method and path, the scope it needs and the check it applies. `UPDATE_DOCS=1 node --test tests/unit/docs-guides.test.mjs` rewrites it.

<!-- api-table:start -->
| Method | Path | Scope | Check | What it does |
|---|---|---|---|---|
| GET | `/v1/datasources` | read | allowlist | listDatasources |
| POST | `/v1/datasources` | admin | admin | createDatasource |
| GET | `/v1/datasources/health` | query | allowlist | Stored connection health of the tenant's datasources (last probe result per datasource) |
| POST | `/v1/datasources/health/refresh` | admin | admin | Probe the tenant's datasources now (the admin's "Check connections") |
| GET | `/v1/datasources/{id}` | read | allowlist | getDatasource |
| PATCH | `/v1/datasources/{id}` | admin | admin | Change name, config, secrets or the default flag. The merged result is validated against the type's schemas |
| DELETE | `/v1/datasources/{id}` | admin | admin | deleteDatasource |
| POST | `/v1/datasources/{id}/test` | query | allowlist | testDatasource |
| GET | `/v1/datasource-types` | read | scope | Datasource types available to this tenant, with schemas, capabilities, query languages and the tenant's datasource count and default |
| GET | `/v1/datasource-types/{type}` | read | scope | One datasource type. Includes JSON Schemas for config, credentials and native query |
| GET | `/v1/datasources/{id}/schema` | query | allowlist | List what a datasource knows about itself (databases, tables or indices, fields, metric names, labels, label values), one bounded page at a time |
| POST | `/v1/datasources/{id}/query` | query | allowlist | Run a query. Always read-only and cost-limited |
| POST | `/v1/query` | query | allowlist | Run a PPL, PromQL or SQL query on a datasource. Always read-only and cost-limited; frames come back with a declared shape (table, timeseries, trace) |
| POST | `/v1/query/analyze` | read | scope | Validate, normalize, explain and complete query text without running it |
| POST | `/v1/query/explain` | query | allowlist | Explain a query and what came of it in plain words, with the query text as it would be sent |
| GET | `/v1/query-languages` | read | scope | Query languages the server understands (ppl, promql, sql) and which datasource types have a built-in route for each |
| GET | `/v1/tokens` | read | owner-or-admin | List your tokens (admins can pass all=true for the tenant). Secrets are never returned |
| POST | `/v1/tokens` | read | self | Create a scoped, short-lived token for an agent or script |
| POST | `/v1/tokens/{id}/rotate` | read | owner-or-admin | Replace one of your active tokens with a new secret (same scopes, datasources, label and lifetime); the old secret stops working at once |
| DELETE | `/v1/tokens/{id}` | read | owner-or-admin | Revoke a token (own tokens; admins can revoke any token of the tenant) |
| GET | `/v1/auth/me` | read | self | The authenticated principal (user, roles, scopes, datasource allowlist) |
| GET | `/v1/auth/roles` | read | scope | List built-in and custom roles |
| PUT | `/v1/auth/roles/{name}` | admin | admin | Create or replace a custom role that maps to scopes and datasource grants (admin) |
| DELETE | `/v1/auth/roles/{name}` | admin | admin | Delete a custom role (admin) |
| GET | `/v1/auth/group-mappings` | admin | admin | List identity-provider group to role mappings (admin) |
| PUT | `/v1/auth/group-mappings` | admin | admin | Map an identity-provider group to a role (admin) |
| DELETE | `/v1/auth/group-mappings` | admin | admin | Remove a group to role mapping (admin) |
| GET | `/v1/auth/users` | admin | admin | List users of the tenant (admin) |
| POST | `/v1/auth/users` | admin | admin | Create a local user (admin) |
| PATCH | `/v1/auth/users/{id}` | admin | admin | Change roles, disable or reset the password of a user (admin; clearing a lock is POST .../unlock) |
| DELETE | `/v1/auth/users/{id}` | admin | admin | Remove a person and erase what Nebula stores about them (admin, confirm with your own password) |
| POST | `/v1/auth/users/{id}/unlock` | admin | admin | Clear another person's sign-in lock and confirmation counter (admin, confirm with your own password) |
<!-- api-table:end -->

Everything else (extensions, store, alerting, scheduler, reports, workflows, migration, feedback, agent, MCP) is in the spec; browse it with any OpenAPI viewer, or `curl -s http://localhost:8210/openapi.json`.
