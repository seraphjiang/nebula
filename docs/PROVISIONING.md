# Provisioning

`nebula provision` makes a running server match a declarative file: which extensions are installed, approved and with what policy, and which data sources exist. It is a client of the public `/v1` API only (no new endpoint), so authentication, scopes, validation, tenant isolation and audit apply unchanged. This is the G7 slice of `docs/REFERENCES.md` (extensions and data sources; dashboards and correlations come later).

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
```

Unknown keys are errors. A literal secret in `secretRef` is an error (the message never repeats it). `deploy/provision.example.yaml` is a generic starting point.

## Behaviour

- **Idempotent.** The plan compares the file with `GET /v1/extensions`, `/v1/store/extensions` and `/v1/datasources`. Items that match print `=`, changes print `+`. A second run prints `no changes: the server already matches the file`.
- **Sources (X45.3b).** Created with `POST /v1/store/registries` when the name does not exist; subscribing never installs anything (install later with `nebula ext install --registry <name> <id> --trust-signer <key id>` after `nebula center review`). A source that exists must already have the type and the file's settings; one with another pinned key or other namespaces is an error and is never replaced silently (remove it first). For `type: center` the file must carry `indexKey` and `namespaces`; `allowUnsignedIndex` and `revokeNamespaces` are operator settings and refused here.
- **Extensions.** Not installed: install (starts blocked), then one `PATCH` that grants and sets the policy. Installed: only the missing grants and a different policy are changed. An extension that is not offered by the store is an error naming it.
- **Permissions are never widened by accident.** The server only lets an extension leave `blocked` when every requested permission is granted. A file that lists fewer, with a policy other than `blocked`, fails at planning time naming the missing permissions. Granting something the extension does not request fails too. `all-requested` is an explicit flag so a file alone cannot approve permissions a later version adds. Grants cannot be revoked through the API: a server that has more than the file says gets a `!` warning (uninstall and reinstall to narrow).
- **Data sources.** Created when the name does not exist (secrets resolved from the references and sent once, write-only). When one exists the non-secret `config` of the file must be contained in the server's (server defaults are ignored) and `default: true` must hold; otherwise it is updated. The server never returns secrets, so secrets of an existing data source that did not change are not re-sent (that would not be idempotent); changing `config` re-sends them because the API drops credentials when the connection target changes, and `--rotate-secrets` forces it. A type cannot change.
- **Secrets.** Only references (`env`, `file`) are allowed. Values are read at apply time, sent in the request body and never printed, logged or put in error messages (only the reference name is). The requests carry `X-Nebula-Source: provision`.
- **Order and failure.** Everything is planned (reads only) before anything changes; apply then runs in file order and stops at the first failure, so a rerun continues where it stopped.

## In a deploy

```
bin/nebula serve ... &            # or the container
nebula provision --url "$NEBULA_URL" --token-file /run/secrets/nebula-admin --file provision.yaml
```

The tests (`cmd/nebula/provision_test.go`) start the real binary and cover install, approval, rerun, dry run, drift, a missing extension, a wrong or non-admin token, permission narrowing, unresolvable and literal secrets, and a base path.

## Scoped API tokens (M3.4)

`nebula provision --token-file F` takes any token that holds the `admin` scope. Prefer a short-lived scoped token over a long-lived admin credential:

1. Create one (Settings, API tokens, or `POST /v1/tokens {"scopes":["admin"],"ttlSeconds":3600,"label":"provision"}` with your session). The secret `nbl_...` is shown once; write it to a file with mode 0600.
2. Run `nebula provision --url ... --token-file F --file provision.yaml`.
3. Rotate with `POST /v1/tokens/{id}/rotate` (old secret stops at once) or revoke with `DELETE /v1/tokens/{id}`.

Rules (tested in `core/server/auth/tokens_test.go`): a token carries a subset of its creator's scopes and datasources, never more (`403 scope_escalation` / `datasource_escalation`); a token cannot mint or rotate tokens; it never outlives its creator's access (disabled user, reduced role, tenant fixed by the stored row); lifetime is capped by `identity.token_max_ttl` (a tenant may lower it for itself); tokens of users who come from an identity provider (OIDC, trusted proxy) live at most `identity.external_token_ttl` (default 24h) and stop working when the provider has not vouched for the owner (login or proxied request) within that window, so deprovisioning upstream takes effect within it; creation and rotation are limited by `identity.token_rate` per user per minute and `identity.token_max_active`; only the SHA-256 of the secret is stored; `lastUsedAt` is updated about once a minute; create, rotate, revoke and refused attempts are written to the audit log (`token.*`, no secrets). Over MCP only `listTokens` (read only) and `revokeToken` (needs approval) are tools; creating and rotating are deliberately not, so a secret never enters a model's context.
## Required core extensions (X19.1)

An extension whose manifest sets `"coreExtension": true` is part of every deployment although it ships separately from the binary (today `nebula.datasources`, the data source management page, `nebula.help`, which requests only `help:viewer`, and `nebula.feedback`, which requests the permissions `page:capture`, `page:context` and `agent:contribute`, `docs/FEEDBACK.md`). The store listing (`GET /v1/store/extensions`) flags it with `core: true`. `nebula provision` adds every flagged extension that the file does not mention, installed with policy `default-on` and the permissions it requests (the datasources extension requests none); one that is already default-on or required is left alone, and an entry in the file always wins (to pin the version or block it). Signatures are checked as for any install: on a server that does not allow unsigned packages, sign the extension packages (X17.5); `--allow-unsigned-core` is for dev and unsigned deployments. `nebula dev` does the same for the dev tenant when the server is up, and the Playwright harness installs them with `installCoreExtensions` (tests/harness/server.mjs). The vanilla suite (`tests/vanilla`) deliberately installs nothing, so it shows the fallback ("Install the Datasources extension").
