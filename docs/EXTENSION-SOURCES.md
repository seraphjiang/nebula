# Extension sources, upload and package storage

Where extension packages come from, how they are trusted, and where installed packages are kept. Requirement: `docs/REQUIREMENTS.md` (Extension sources and upload). Interfaces: `docs/INTERFACES.md`, code: `core/server/extsrc`, install flow: `core/server/extstore`.

## 1. What existed before X16 (audit)
- `core/server/pkg`: the `.nebulaext` format with strict, hostile-input-safe reading (kept as is, plus a per entry compression ratio check and `VerifyDir`).
- `core/server/sign`: minisign verification and a keyring. The signature's trusted comment binds `id` and `version`.
- `core/server/registry`: client for a static registry (`index.json` over http, https or a directory) with ETag revalidation, serial based replay protection, sha256 and size checks, revocations.
- `core/server/extstore`: install, update (staged, permission approval), rollback, revocation, trusted keys, audit, all hard wired to `registry.Client` and a single extracted directory per version.
- Gaps closed by X16: no upload, no S3, no source or storage abstraction, no integrity check of what is loaded after install, rollback depended on the extracted directory surviving.

## 2. Package format
A `.nebulaext` is a deterministic tar.gz: `nebula.json` (the manifest, validated against `schema/extension.manifest.schema.json`), the extension files, and `.nebulaext/hashes.json` with the sha256 and size of every other file. Only regular files, clean relative paths, no duplicates (case insensitive), limits on file count, per file size, total size and compression ratio. The signature is a separate minisign file `<name>.nebulaext.minisig` whose trusted comment is `nebula id=<id> version=<version>`. Build and check with `nebula ext pack|verify`.

## 3. Registry index format (local directory or S3 prefix)
```
<root>/index.json
<root>/index.json.minisig                         (required when registry.index_key_file is set)
<root>/<id>/<version>/<id>-<version>.nebulaext
<root>/<id>/<version>/<id>-<version>.nebulaext.minisig
```
`index.json`: `{"schema":1,"serial":N,"extensions":[{"id","name","description","publisher","categories","keywords","versions":[{"version","permissions":[],"sha256","size","url?","publishedAt?"}]}],"revoked":[{"id","version|*","reason"}]}`. `serial` increases with every publish; a client never accepts a lower serial, nor the same serial with other bytes. A `url` is relative to the root and cannot leave it. For S3 the root is `s3://<bucket>/<prefix>`: upload the same tree with any tool. The registry is read only for Nebula (no write credentials needed or wanted).

## 4. Source types
| type | settings | who may configure | trust |
|---|---|---|---|
| `registry` | `url` (http, https, directory), `refreshSeconds` | http(s): tenant or operator; directories: operator | signature against tenant trusted keys |
| `s3` | `bucket`, `prefix`, `region`, `endpoint`, `credentialsRef`, `refreshSeconds` | tenant or operator | as above; index replay protection |
| `localdir` | `path` (must be inside `extensions.local_dirs`) | operator only (auto created as `dir-<name>` per entry of `extensions.local_dirs`) | as above |
| `builtin` | none | operator only | `builtin` (operator shipped) |
| `uploads` | none | always present as registry `upload`, per tenant | as above |
| `center` | `url` (https for tenants), `indexKey` (mandatory), `namespaces` (mandatory, id prefixes), `refreshSeconds`; `revokeNamespaces` operator only | tenant or operator | pinned index key (no trust on first use, never fetched from the center, `allowUnsignedIndex` is refused); a version is visible only with a valid center attestation under that key; ids outside `namespaces` are refused (dependency confusion); the package signer must be listed by the center for the id's namespace and still be trusted by the installer, so signer pins and rotation statements apply as for any registry |

The index also carries `keys` (key id to public key for the keys it lists in `namespaces`). The install request may carry `trustSigner` (a key id): that key, and only a key the center lists for the id's namespace, is accepted for this install and added to the tenant's trusted keys after every check passed. `reviewRegistryExtension` returns the dialog payload; `nebula center inspect` reads a center's public tree as a subscriber would.

Subscribing to a center installs nothing and enables nothing: the source only lists. `CenterSource.Review` builds the payload for the one install dialog (permissions in words, signer fingerprint, scan result, dependencies) by running the same checks as an install without storing anything. The operator ring `registry.index_key_file` never stands in for a center's key.

`GET /v1/store/registry-types` returns the JSON Schema of each type. Platform sources come from configuration (`--registry name=URL`, `extensions.sources`, `extensions.local_dirs`); tenant sources from `POST /v1/store/registries` and are stored per tenant. A tenant cannot shadow a platform name or use operator-only types or file paths. The first platform source is the default for installs that name none.

Credentials: settings never contain a secret, only `credentialsRef`. Tenant registries: `vault:extsrc/<name>` into the tenant's vault, written (write only) with `PUT /v1/store/registries/{name}/credentials`, deleted with the registry. Operator sources: `env:<VAR>` (JSON) or `file:<path>` (mode 0600). A tenant cannot name `env:`, `file:` or another vault family.

SSRF: every http and S3 request goes through `netguard.NewClient`: operator allowlist `connectors.allowed_address_ranges`, metadata and link-local never reachable, no redirects, no proxies. Loopback registries need an explicit operator allowance.

## 5. Trust and signing per source
Every package, whatever its source, takes the same path in `extstore.verify`: revocation check, digest equals what the source listed, `Source.Verify` (signature against the tenant's trusted keys and bound to this id and version), unsigned policy, `pkg.Read` limits, manifest id and version equal the request. A bad or unknown-key signature is never overridden. Unsigned packages need all of: the operator ceiling `extensions.allow_unsigned`, the tenant policy (`setStorePolicy`), and `allowUnsigned` on the request; an update may not replace a signed install with an unsigned one. `builtin` is trusted as operator provided. Index signatures (`registry.index_key_file`) and replay protection apply to registries and S3. Revocations come from platform sources only and apply fleet wide.

## 6. Upload
`POST /v1/extensions/upload` (admin scope, multipart: `package`, optional `signature`; `?dryRun=true` validates only). Streamed with a size cap (`extensions.upload.max_bytes`, 413 beyond), `.nebulaext` name and gzip magic checked, `extensions.upload.max_concurrent` slots server wide (429 `too_many_uploads`), per tenant quota (`extensions.upload.quota_bytes`, `quota_versions`; oldest uploads that no install references are pruned and audited, else 413 `upload_quota_exceeded`), `extensions.upload.enabled`. The package is fully validated (zip slip, links, bombs, manifest, signature, revocation) and returned as a review: permissions, dependencies, signature and signer, installed version, downgrade flag, warnings. It is stored in the tenant's `upload` registry and audited (`extension.upload`); it is not installed. Install with `installRegistryExtension` and `registry: "upload"`, which re-verifies everything. Versions are immutable: the same id and version with other content is 409 `version_exists`. CLI: `nebula ext install --file`, `nebula ext upload`.

## 7. Storage layout
Run cache (disposable): `<home>/store/<id>/<version>-<sha256[:16]>/`. Package store (source of truth, every version kept, integrity checked on every read): `local`: `<home>/packages/<id>/<version>-<sha256>.nebulaext[.minisig]`; `s3`: the same keys under the configured prefix. Uploads live in a per tenant namespace of the same store (`_ns/t-<hash>/...`). On startup, approve and rollback a version is read from the package store, its sha256 and signature-independent structure checked, and the run cache is compared byte for byte (`pkg.VerifyDir`); a missing or edited directory is rebuilt, a package that fails its digest is not loaded and the operator is warned. Installs older than this feature have no stored copy and keep using their directory. Select the backend with `extensions.storage.type` (`local`, `s3`) and `extensions.storage.settings`.

## 8. Operator checklist
Keep `extensions.allow_unsigned` off outside dev (server code of an extension runs on the shared host); set `extensions.registries.tenant_enabled=false` to forbid tenant registries; list only trusted directories in `extensions.local_dirs`; allow S3 endpoints through `connectors.allowed_address_ranges` only when they are private.

## 9. Signer pinning, rotation statements and index keys (X45.0)
Signer pin: the first signed install of an id pins the key that signed it (per tenant, table `signer_pins`; existing installs were backfilled from their active version). An update must be signed by the pinned key. A different key, even another key the tenant trusts, is refused with 403 `signer_changed`. Two ways forward: (1) the registry index lists a rotation statement for the id in `rotations` (`from`, `to`, `expires`, `signature`), signed by the old key (the pin) over `nebula-key-rotation\n<id>\n<from>\n<to>\n<expires>` with trusted comment `key-rotation`; it is valid only for that id and those keys, at most 365 days ahead, at most 8 per extension, and the old key must still be trusted by the tenant; (2) an admin passes `acceptSigner` (the new key id) on the stage request, which accepts exactly that key for this update. The pin moves on approval, not on staging; if the pin changed in between, approval fails with 409 `signer_pin_changed`. The version info says how the signer was accepted (`signerVia`: first, same, rotation, admin). A pending version whose signer key was confirmed at staging carries `trustsKey`: approving it also adds that key to the keys trusted for every source of the workspace (R93-09); the approval dialog says so and the `store.trust.add` audit row names the scope ("all sources"). An unsigned install pins nothing; the first signed version pins. Uninstalling keeps the pin; a fresh install of the id pins again (documented reset, so a legitimate publisher change after uninstall works). Not done yet: key scopes by id pattern and namespaces (X45.0d).

Index keys: a registry that is not a local directory (http(s), s3) must have its index signed. The key comes from the source setting `indexKey` (public minisign key; tenants may set it for their own registries) or the operator `registry.index_key_file`. With neither, the source refuses to refresh (`index signature keys are required`). `allowUnsignedIndex` stays an operator and development switch; tenants cannot set it. Platform sources in `extensions.sources` without a key fail at start, naming the source.

Migration for existing registries: add `indexKey` to each network registry or s3 source (platform or tenant) and sign the index (`index.json.minisig`); until then tenant sources already stored without a key show the refresh error in the Store and keep their already installed extensions, but offer no new versions. Platform sources without a key now stop the server at start with a message naming the source.

## Audit rows of local installs, policy and the user switch, and the store search (M2.7)

Each of these writes exactly one audit row per call, with tenant and actor taken from the signed-in person, the extension id as the target, and a detail of ids, versions and permission names only (never a manifest, a file or a secret): `extension.install` (version, granted permissions, the dependency plan; also the plan refusals), `extension.policy` (policy, pinned version, granted permissions, `alsoChanged`; a pin or a grant alone is audited too), `extension.enable-mine` and `extension.disable-mine` (the person is the actor; `alsoEnabled`, `dependents`, `cascade`). A refusal is a row too: outcome `denied` for 401 and 403, `failed` for the rest (not found, validation, unmet dependencies). A dry run stores nothing and writes no success row. Registry operations keep their own rows (`extension.update.stage` and the others, EXTENSION-SOURCES 4).

`searchStore` lists the local catalog and, for an administrator (the right that lists registries, `listRegistries`), what the registries the tenant can install from offer: each entry names its `registry`, an id the local catalog already has is listed once as the local entry, the first registry that offers an id wins, the latest version is the highest one that is not revoked with the permissions that version asks for, and an unreachable registry is left out of the answer. Everyone else sees the local catalog only. The search reads registry listings; it downloads and installs nothing.
