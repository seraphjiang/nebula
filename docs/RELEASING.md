# Distributions and releases

Nebula ships in three distributions. Each is built on every CI run and every one is attached to every release (DIST-1). This page says what each is, who should pick which, how to verify what you downloaded, and how a release is cut.

| Distribution | Files | What it is |
|---|---|---|
| **Core** (vanilla kernel) | `nebula-core-<os>-<arch>`, image target `core` | The platform alone: no extension packages, none in the registry. It is what `tests/vanilla` runs. Platforms: linux and darwin, amd64 and arm64. |
| **All-in-one** | `nebula-allinone-<os>-<arch>`, image target `allinone` | The core plus every shipped extension, as a signed extension tree compiled into the binary. At start the tree is verified and the packages are put into the extension directory, with no network. |
| **Extension Center pack** | `nebula-extensions-<version>.tgz`, `nebula-extensions.pub` | The same tree as a static registry: every `.nebulaext` package, `hashes.json`, signatures, the signed `index.json` with attestations, `SHA256SUMS`, a README and `verify.sh`. |

Next to them: one `SHA256SUMS` over everything, and one SPDX SBOM per distribution (`nebula-core.spdx.json`, `nebula-allinone.spdx.json`, `nebula-extensions.spdx.json`).

## Who picks which
- You run Nebula and install extensions yourself, or from a registry or center you trust: **core**.
- You want a working product without a network (an air gapped host, a demo, a first try): **all-in-one**. Every shipped extension is available in the store at once. Installing one for a workspace and granting its permissions stays the administrator's decision, as always (`nebula provision` can do it from a file); the all-in-one does not grant anything by itself.
- You host a registry or center for other servers, or want the packages as files: the **pack**. Put it on any static host (S3 included) and add it as a source of type `center` or `registry` with the key from `nebula-extensions.pub` pinned. `nebula serve --profile center` can serve it as the first party catalog. A core server can also bootstrap from the unpacked pack (below).

## What ships in the all-in-one and the pack
The list is `scripts/dist/extensions.json`; `tests/unit/dist.test.mjs` fails when an extension directory is in neither list. Shipped: access, alerting, center, dashboards, datasources, devtools, explorer, feedback, help, jobs, metrics, migrate, migrate-adapters, the three notify channels, sample-data, search, trace and the three visualization packs. Not shipped, with the reason in the file: `hello-ext` (the worked example that `nebula ext new` copies), `explore` (a developer example), `agent-sample` (a developer sample), `points-owner` and `points-contributor` (samples used by the dependency tests).

## The tree and its trust
One key signs the packages (the minisign comment binds id and version), the attestations and the index. The index also carries `build`: `{label, version, keyId}`.
- `label: "release"`: the key came from the repository secret `NEBULA_RELEASE_SIGNING_KEY`. Only a release build has it.
- `label: "ci-ephemeral"`: a throwaway key made for that one build (every ordinary CI run and every local `make dist`). It proves the files are intact, nothing more. `nebula ext tree verify` says `NOT A RELEASE`, `--require-release` refuses it, and a server that bootstraps from it logs a warning with the key id.

Pinning is yours: the public key you pin comes from the release page (`nebula-extensions.pub`) or from your own channel, never from the tree you are checking. The server refuses a tree that is not signed by the pinned key, whose serial is older than the last one it installed (a replay or downgrade), or whose same serial has other bytes.

## Verify what you downloaded
```
sha256sum -c SHA256SUMS                                  # the files you have (others are reported missing)
tar -xzf nebula-extensions-<version>.tgz
sh nebula-extensions-<version>/verify.sh                 # every file against the tree's own SHA256SUMS; needs only sha256sum
nebula ext tree verify nebula-extensions-<version> --index-key nebula-extensions.pub --require-release
```
The last line checks the index signature, every package signature bound to its id and version, every attestation, the size and sha256 of every package, and `hashes.json` and `SHA256SUMS` against every file of the tree in both directions. A changed package, a changed index, a swapped `index.pub`, an extra file and a signature moved to another version are each refused (`core/server/disttree`, `cmd/nebula/dist_test.go`).

## Offline bootstrap of a core server
```
extensions.bootstrap_tree     = /opt/nebula-extensions-<version>        # the unpacked pack
extensions.bootstrap_key_file = /etc/nebula/nebula-extensions.pub       # the key you pinned
```
(env: `NEBULA_EXTENSIONS_BOOTSTRAP_TREE`, `NEBULA_EXTENSIONS_BOOTSTRAP_KEY`.) The all-in-one does the same with the tree compiled into it, whose `index.pub` is inside the binary, so the binary is its trust anchor: check it against `SHA256SUMS` first. At start, before the extension directory is read, each extension's newest version is put in `<extensions dir>/<id>`. Rules (`core/server/disttree`):
- A tree that does not verify installs nothing and is logged as an error; the server still starts with what it has.
- An index with a lower serial than the last one installed, or the same serial with other bytes, is refused. A version lower than the one in place is never installed, even from a newer tree.
- A directory you made yourself (not put there by a tree) is never touched.
- A managed directory that was edited is restored from the verified package on the next start.
- Nothing is installed for a workspace and no permission is granted (that is `extensions.bootstrap` of X17.2, not built).
- A key file, tree directory or parent directory (up to the data directory when the tree is inside it, otherwise up to the root; sticky directories such as /tmp are fine) that its group or everyone can write, or that is owned by an account other than the server's own and root (its owner can rewrite it whatever its mode; R162-01), or a symlinked tree that points into such a place, is refused: ERROR in the log with the path and the reason, nothing installed, the server still starts, and administrators read one plain sentence under `notes` in `GET /v1/config` (the unauthenticated `/healthz` stays a status word and says nothing about a rejected tree, R162-02).
- The highest serial seen is also kept in `.nebula-tree-floor` beside the database (in the home directory when there is none), so deleting `<extensions dir>/.nebula-tree.json` does not make an older tree acceptable. What is left: someone who can write the data directory can delete that file too, but that person can already replace the database and the vault.

## Build locally
```
npm ci && npm run build:shell && npm run build:ext     # the binaries embed the shell; the extensions need their bundles
make dist VERSION=0.1.0                                 # dist/: everything, with a throwaway key
make dist-core | dist-center | dist-allinone | dist-sbom   # one distribution
make smoke-dist                                         # start, /healthz, SIGTERM; core lists none, all-in-one lists all; the pack verifies; tampering is refused
```
`make dist` used to build `dist/nebula-<os>-<arch>`; those files are now `nebula-core-<os>-<arch>` (same bytes, same flags) and `nebula-allinone-<os>-<arch>` is new. The build stops with a message when the shell is not built (a binary without it shows a placeholder page). `RELEASE=1` refuses a throwaway key. Build time of the extra distributions is a few seconds of Go compile per platform.

Images: `docker build --target core -t nebula:local .` (the default target) and, after `make dist-tree` and `dist/.host/nebula ext tree stage dist/tree cmd/nebula/allinone/tree`, `docker build --target allinone -t nebula:allinone .` (the top of the `Dockerfile` has the steps). Measured on amd64: core 51.5 MB, all-in-one 57 MB uncompressed. CI builds both targets for both architectures without pushing.

## How a release is cut
1. Bump `VERSION` and run `node scripts/version.mjs bump ...`; the tag must be `v<VERSION>` (`node scripts/version.mjs check`).
2. The repository secret `NEBULA_RELEASE_SIGNING_KEY` must exist: the text of a key made with `nebula ext keygen` (the `.key` file; keep the `.pub` for the release page and for operators). Only the `release` job reads it, never the `build` job, never a pull request. The job fails before building when it is empty, so a release is never signed with a throwaway key.
3. Push the tag. The `release` job rebuilds all three distributions in one place with `make dist RELEASE=1`, checks that the pack verifies as a release against its own `nebula-extensions.pub`, runs `make smoke-dist`, and `gh release create` attaches the binaries, the tarball, the key, the three SBOMs and `SHA256SUMS`.
4. Rotate the key by making a new one, replacing the secret and publishing the new `.pub`; operators pin the new key (a signed rotation statement in the index, S-004, is the next step for fleets).

## What is not done yet
- Image publishing (needs registry credentials) and attaching OCI tarballs to the release: the images are built in CI and not pushed. The sizes above make a tarball of about 20 MB per image and architecture plausible; the next step is `docker buildx build --output type=oci` in the release job.
- The store does not yet show a source's `build.label`: a registry whose index says `ci-ephemeral` is not marked in the UI or in `listRegistries` (the label is in the signed index, the CLI, the bootstrap log and `.nebula-tree.json`).
- `extensions.bootstrap` (X17.2: install and enable required extensions for a workspace with a policy) and the update channel (X17.3).
- The SBOM lists the Go modules of each binary and the extension packages; the npm packages bundled into the shell and the extensions are not listed.
