# Provisioning

`nebula provision` makes a running server match a declarative file: which extensions are installed, approved and with what policy, which data sources exist, and which dashboards exist (G7.1). It is a client of the public `/v1` API only (no new endpoint), so authentication, scopes, validation, tenant isolation and audit apply unchanged. This is the G7 slice of `docs/REFERENCES.md` (extensions, data sources and dashboards; correlations come later).

```
nebula provision --url https://<public-host>/<base-path> --token-file /path/to/admin.token --file provision.yaml [--dry-run]
```

Run it after every deploy (the file is the source of truth for what must be installed). Run it with `--dry-run` first to see the plan.

## Flags

| Flag | Meaning |
|---|---|
| `--url` | Base URL of the server including the base path (`docs/HOSTING.md`). Plain `http` is accepted only for loopback unless `--allow-insecure-http`. Redirects are never followed (the token is not forwarded). |
| `--token-file` | File with an admin API token, mode 0600 (same rule as the other secret files). The token is never accepted on the command line or printed. |
| `--file` | The provisioning file. |
| `--dry-run` | Reads the server, prints the plan, changes nothing. Secret references are still resolved, so a missing variable fails the dry run too. |
| `--allow-all-requested` | Required for `grantPermissions: all-requested`. |
| `--rotate-secrets` | Re-send `secretRef` values for data sources that already match. |

Exit codes: `0` done, nothing to do, or dry run; `1` the plan or an apply step failed (nothing is applied when planning fails); `2` usage or invalid file; `3` the token was rejected or is not an admin.

## The file

```yaml
version: 1
sources:                        # optional: subscribe the tenant to extension sources (addRegistry); nothing is installed from them
  - name: acme-center
    type: center
    settings:
      url: "https://center.example.com/center/v1/"
      indexKey: "untrusted comment: minisign public key ...\nRW..."   # the center's public key, pinned here; mandatory, never fetched
      namespaces: ["acme."]     # id prefixes this tenant grants the center; mandatory, never nebula.
extensions:
  - id: nebula.explorer
    version: "0.1.0"            # optional: must equal what is installed or offered; provisioning never changes versions
    policy: default-on          # blocked | opt-in (default) | default-on | required
    grantPermissions: [kv]      # or: all-requested (needs --allow-all-requested)
    allowUnsigned: false        # only honoured when the server's policy allows unsigned extensions
datasources:
  - name: metrics               # the identity: matched by name
    type: prometheus
    default: true
    config: { baseUrl: "https://prometheus.example.com:9090", authType: bearer }
    secretRef:
      bearerToken: { env: PROMETHEUS_TOKEN }     # or { file: /path/to/secret }
dashboardsMode: all-or-none     # optional: all-or-none (default) or per-entry, see Dashboards below
dashboards:
  - id: team-overview           # an entry is a Nebula dashboard document, schema version 2 (docs/adr/0012-dashboard-format.md), inline ...
    name: Team overview
    timeRange: { from: now-1h, to: now }
    panels:
      - { id: notes, title: Notes, viz: { type: nebula.viz.markdown, options: { text: "Owned by the platform team" } }, queries: [], x: 0, y: 0, w: 12, h: 4 }
    schemaVersion: 2
  - file: dashboards/payments.json   # ... or a JSON export (bare dashboard or the nebula.dashboard envelope), relative to this file
```

Unknown keys are errors. A literal secret in `secretRef` is an error (the message never repeats it). `deploy/provision.example.yaml` is a generic starting point.

## Behaviour

- **Idempotent.** The plan compares the file with `GET /v1/extensions`, `/v1/store/extensions` and `/v1/datasources`. Items that match print `=`, changes print `+`. A second run prints `no changes: the server already matches the file`.
- **Sources (X45.3b).** Created with `POST /v1/store/registries` when the name does not exist; subscribing never installs anything (install later with `nebula ext install --registry <name> <id> --trust-signer <key id>` after `nebula center review`). A source that exists must already have the type and the file's settings; one with another pinned key or other namespaces is an error and is never replaced silently (remove it first). For `type: center` the file must carry `indexKey` and `namespaces`; `allowUnsignedIndex` and `revokeNamespaces` are operator settings and refused here.
- **Extensions.** Not installed: install (starts blocked), then one `PATCH` that grants and sets the policy. Installed: only the missing grants and a different policy are changed. An extension that is not offered by the store is an error naming it.
- **Permissions are never widened by accident.** The server only lets an extension leave `blocked` when every requested permission is granted. A file that lists fewer, with a policy other than `blocked`, fails at planning time naming the missing permissions. Granting something the extension does not request fails too. `all-requested` is an explicit flag so a file alone cannot approve permissions a later version adds. Grants cannot be revoked through the API: a server that has more than the file says gets a `!` warning (uninstall and reinstall to narrow).
- **Data sources.** Created when the name does not exist (secrets resolved from the references and sent once, write-only). When one exists the non-secret `config` of the file must be contained in the server's (server defaults are ignored) and `default: true` must hold; otherwise it is updated. The server never returns secrets, so secrets of an existing data source that did not change are not re-sent (that would not be idempotent); changing `config` re-sends them because the API drops credentials when the connection target changes, and `--rotate-secrets` forces it. A type cannot change.
- **Dashboards (G7.1).** Matched by `id`. Each entry is the dashboard document itself or `{file: path}`; a file is read relative to the provisioning file's directory, must stay inside it (no absolute path, no `..`) and is a regular file of at most 256 KiB. Every entry is checked **when the file is read**, before the server is contacted, by the strict write-path validator (`core/server/dashformat`, the same as `nebula dashboard validate`): unknown keys, unknown enum values, a `$ref`, duplicate keys, prototype keys (`__proto__`, `constructor`, `prototype`), depth over 32, size over 256 KiB, more than 200 panels, duplicate panel ids or variable names, and ids that repeat inside the file are all refused. A refusal names the entry by position and, when it has a plain id, by that id (`dashboards[2] id ops`, or the file name)  and, per problem, the JSON path and the rule; it never repeats a value of the document (a query can hold a credential). At most 500 dashboards per file.
  - **Where it is written.** Through the public storage API of the Dashboards extension (`PUT /v1/ext-storage/nebula.dashboards/tenant/dashboards:<id>`, the managed key, the same call the editor makes for a workspace dashboard), with the rights of the token: no new endpoint, no access to the store. A provisioned dashboard is a workspace dashboard: everyone in the tenant reads it, admins change it. The document is stored bare (an exported envelope is unwrapped) and as written: the run adds no `updatedAt`, put one in the document if the list should show a date.
  - **Idempotent.** The stored document is read (`GET`) and compared as JSON (key order and number spelling do not matter) ignoring the top level `updatedAt`, which the editor sets on every save. A match prints `= dashboard <id>: up to date`; a second run says `no changes`.
  - **Dry run diff.** `--dry-run` (and the plan of every run) prints `+ dashboard ops: create (3 panels)` or `+ dashboard ops: update: changed panels[0].title, added panels[3], removed variables[1]`. A diff names paths only (at most 12, then "and N more"), never values. Nothing is written.
  - **The server is asked before anything changes.** For every create or update the plan rehearses the write with `?dryRun=true`, which answers as the write would, access decision included. A document the token may not change (a dashboard someone else owns and shared for reading, a full store) fails the plan with `the server would refuse the write: ...`, and nothing is applied. A private dashboard of another person with the same id is a different document and is never read, changed or listed (provisioned dashboards are workspace documents, theirs sits under its own key).
  - **All or none (default) or per entry.** `dashboardsMode: all-or-none` (the default): one invalid entry, or one write the server would refuse, stops the whole file: exit 2 for an invalid entry (at read time, like any invalid file), exit 1 for a refusal found while planning, and nothing at all is applied, datasources and extensions included. `dashboardsMode: per-entry`: invalid or refused dashboard entries are printed as `x dashboard <entry>: <path>: <rule>`, skipped, the rest is applied, and the run exits 1 at the end. Apply still stops at the first failing request (a rerun continues).
  - **Not in the file yet.** Removing an entry does not delete the dashboard (provisioning never deletes); the `provisioned` mark and read-only editing are G7.2; correlations are G7.3.
- **Who may see a provisioned dashboard or typed object is fixed too (R180-03).** `PUT` and `DELETE /v1/resources/{type}/{id}/grants` on a provisioned workspace document are answered `409 dashboard_provisioned` (also as a dry run) for someone who holds the share right, unless the request is a provisioning request; a run of `nebula provision` that finds the content equal but the workspace read access gone lists `sharing: give the workspace read access back` and puts it back (a file declares no other sharing; an everyone grant of another level stays). A person without the share right gets the engine's own answer, not a hint about the mark.
- **Provisioned objects are read-only for everyone else (G7.2).** A data source or a dashboard that `nebula provision` creates (or changes, which takes it over: a data source or workspace dashboard made by hand and then named in the file) carries `provisioned: true` in `GET /v1/datasources[/{id}]` and in the storage item of the dashboard (`GET /v1/ext-storage/.../{key}`), so a screen can show a read-only badge. An ordinary request to change or delete it, including one by an administrator and including `?dryRun=true`, is answered `409 datasource_provisioned` or `409 dashboard_provisioned` with a hint to change the provisioning file and run `nebula provision`. Making another data source the default of its type is refused too while a provisioned one holds the default. The mark is a property of the stored record, never a field of a request body or of the dashboard document, and no ordinary request can set or lift it.
  - **Who may provision.** The server accepts `X-Nebula-Source: provision` only on a request made by an administrator (scope `admin`) with a credential that is not bound to an extension; for anyone else the header is ignored, so it gives a reader, a writer or an extension nothing. The CLI sends it on every request. Only dashboards written as workspace documents (scope tenant) are marked; a provisioning request for a personal document does not mark it. Audit rows of such requests carry the source `provision`.
  - **Ruling on release.** There is no endpoint that clears the mark. A provisioned object stays managed until it is deleted, and the only deletion is an administrator's request that sends `X-Nebula-Source: provision` (a deliberate act with an admin token, for example `curl -X DELETE -H 'X-Nebula-Source: provision' ...`; the same request can edit it). Provisioning itself never deletes, so an entry removed from the file leaves the object in place and read-only until it is deleted this way. This keeps the rule simple (the file or an explicit provisioning-marked request is the only writer) and avoids a second path that an extension or a stolen session could use to unlock managed objects.
- **Secrets.** Only references (`env`, `file`) are allowed. Values are read at apply time, sent in the request body and never printed, logged or put in error messages (only the reference name is). The requests carry `X-Nebula-Source: provision`.
- **Order and failure.** Everything is planned (reads only) before anything changes; apply then runs in file order and stops at the first failure, so a rerun continues where it stopped.

## In a deploy

```
bin/nebula serve ... &            # or the container
nebula provision --url "$NEBULA_URL" --token-file /run/secrets/nebula-admin --file provision.yaml
```

The tests (`cmd/nebula/provision_test.go`) start the real binary and cover install, approval, rerun, dry run, drift, dashboards (`cmd/nebula/provision_dashboards_test.go`, `core/provision/dashboards_test.go`), a missing extension, a wrong or non-admin token, permission narrowing, unresolvable and literal secrets, and a base path.

## Scoped API tokens (M3.4)

`nebula provision --token-file F` takes any token that holds the `admin` scope. Prefer a short-lived scoped token over a long-lived admin credential:

1. Create one (Settings, API tokens, or `POST /v1/tokens {"scopes":["admin"],"ttlSeconds":3600,"label":"provision"}` with your session). The secret `nbl_...` is shown once; write it to a file with mode 0600.
2. Run `nebula provision --url ... --token-file F --file provision.yaml`.
3. Rotate with `POST /v1/tokens/{id}/rotate` (old secret stops at once) or revoke with `DELETE /v1/tokens/{id}`.

Rules (tested in `core/server/auth/tokens_test.go`): a token carries a subset of its creator's scopes and datasources, never more (`403 scope_escalation` / `datasource_escalation`); a token cannot mint or rotate tokens; it never outlives its creator's access (disabled user, reduced role, tenant fixed by the stored row); lifetime is capped by `identity.token_max_ttl` (a tenant may lower it for itself); tokens of users who come from an identity provider (OIDC, trusted proxy) live at most `identity.external_token_ttl` (default 24h) and stop working when the provider has not vouched for the owner (login or proxied request) within that window, so deprovisioning upstream takes effect within it; creation and rotation are limited by `identity.token_rate` per user per minute and `identity.token_max_active`; only the SHA-256 of the secret is stored; `lastUsedAt` is updated about once a minute; create, rotate, revoke and refused attempts are written to the audit log (`token.*`, no secrets). Over MCP only `listTokens` (read only) and `revokeToken` (needs approval) are tools; creating and rotating are deliberately not, so a secret never enters a model's context.
## Required core extensions (X19.1)

An extension whose manifest sets `"coreExtension": true` is part of every deployment although it ships separately from the binary (today `nebula.datasources`, the data source management page, `nebula.help`, which requests only `help:viewer`, and `nebula.feedback`, which requests the permissions `page:capture`, `page:context` and `agent:contribute`, `docs/FEEDBACK.md`). The store listing (`GET /v1/store/extensions`) flags it with `core: true`. `nebula provision` adds every flagged extension that the file does not mention, installed with policy `default-on` and the permissions it requests (the datasources extension requests none); one that is already default-on or required is left alone, and an entry in the file always wins (to pin the version or block it). Signatures are checked as for any install: on a server that does not allow unsigned packages, sign the extension packages (X17.5); `--allow-unsigned-core` is for dev and unsigned deployments. `nebula dev` does the same for the dev tenant when the server is up, and the Playwright harness installs them with `installCoreExtensions` (tests/harness/server.mjs). The vanilla suite (`tests/vanilla`) deliberately installs nothing, so it shows the fallback ("Install the Datasources extension").
