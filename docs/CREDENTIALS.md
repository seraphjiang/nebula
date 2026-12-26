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
