# Security scan baseline (X29.2)

The state of the repository when the static scanner was introduced (`docs/SECURITY-SCANNING.md`). Rule set `1.29b4d277e3`, 574 files scanned in the repository pass, plus every extension in `extensions/` scanned as admission scans it (built bundle, first-party allowlist). Reproduce with:

```
npm run build:ext
node scripts/security-scan.mjs --only repo -v        # the repository
node scripts/security-scan.mjs --only ext            # each extension as admission sees it
nebula scan repo --format json                       # every finding, including low and info
```

**Result: 0 critical, 0 high, 0 medium (the two H-9 findings are gone, see below; the visualization packs' manifests are allowlisted or known); 169 low and 36 info findings listed below as groups; 68 findings covered by justified allowlist entries.** `npm run test:security` keeps it that way: a new finding at high or above fails the build.

## What was fixed (trivial true positives)

- `core/server/migratesvc/service.go` `setJSON` spliced a column name into an `UPDATE`. All seven callers pass constants, so it was not exploitable, but a future caller with request data would have been an SQL injection. The function now accepts only the five known column names and ignores anything else.
- The scanner found no secrets (its one `SEC-ASSIGNED` hit is the name of a header constant, allowlisted), no private keys, no cloud tokens, no `go.sum` conflicts and no unhashed or non-registry npm entries.
- `MAN-PERM-*`, `JS-*` and `CSS-*` rules found nothing at high in any built extension bundle other than the one development-only cookie read below.

## Reviewed and allowlisted (`security/scan-allowlist.json`, 52 file entries, 64 findings)

| Rule | Path | Justification |
|---|---|---|
| `GO-CMD-INJECTION` | `cmd/nebula-bench/load.go` | Load driver: the binary and script paths come from the operator's command line, never from a request or a tenant. |
| `GO-CMD-INJECTION` | `cmd/nebula-bench/shell.go` | Load driver: the binary and script paths come from the operator's command line, never from a request or a tenant. |
| `GO-CMD-INJECTION` | `cmd/nebula/ext_test_cmd.go` | Runs the operator's own node binary and the test kit CLI located next to the repository; no request data reaches it. |
| `GO-CMD-INJECTION` | `core/dev/exec.go` | Developer supervisor (nebula dev): it runs build tools named by the developer's own configuration, loopback only, never in serve. |
| `GO-CMD-INJECTION` | `core/dev/proc.go` | Developer supervisor (nebula dev): it runs build tools named by the developer's own configuration, loopback only, never in serve. |
| `JS-COOKIE` | `extensions/devtools/web/src/index.ts` | Reads the non-secret dev-mode marker cookie (nebula-dev=1) set by `nebula dev`; the extension is development only and never touches session cookies (HttpOnly). |
| `HTML-ACTIVE` | `shell/index.html` | The shell's own page: one same-origin boot script (CSP script-src 'self' plus the nonce-less import map written by boot.js); not extension content. |
| `GO-SSRF-UNGUARDED` | `cmd/nebula-bench/load.go` | Command line client: it connects to the URL the operator typed; it is not a server code path and has no tenant input. |
| `GO-SSRF-UNGUARDED` | `cmd/nebula-devdata/sinks.go` | Command line client: it connects to the URL the operator typed; it is not a server code path and has no tenant input. |
| `GO-SSRF-UNGUARDED` | `cmd/nebula/ext_remote.go` | Command line client: it connects to the URL the operator typed; it is not a server code path and has no tenant input. |
| `GO-SSRF-UNGUARDED` | `cmd/nebula/healthcheck.go` | Command line client: it connects to the URL the operator typed; it is not a server code path and has no tenant input. |
| `GO-SSRF-UNGUARDED` | `core/dev/supervisor.go` | Developer supervisor probing its own loopback child process. |
| `GO-SSRF-UNGUARDED` | `core/provision/client.go` | Client side of nebula provision: talks to the base URL the operator passed. |
| `GO-SSRF-UNGUARDED` | `core/server/agent/anthropic.go` | Model provider adapter: base URL comes from operator or vault configuration, validated by the provider resolver (AGENT-EXPERIENCE). Dial level guard is tracked as H-3 in docs/SECURITY-SCANNING.md. |
| `GO-SSRF-UNGUARDED` | `core/server/agent/mcpclient.go` | External MCP servers: URL is checked against the operator host allowlist (checkMCPURL) but the client has no dial level guard and is not wired to netguard (cmd/nebula leaves Config.HTTPClient nil). Tracked as H-3 in docs/SECURITY-SCANNING.md; expires so it is revisited. |
| `GO-SSRF-UNGUARDED` | `core/server/agent/openai.go` | Model provider adapter: base URL comes from operator or vault configuration, validated by the provider resolver. Dial level guard is tracked as H-3 in docs/SECURITY-SCANNING.md. |
| `GO-SSRF-UNGUARDED` | `core/server/auth/oidc.go` | Identity provider endpoints from operator configuration (OIDC issuer); no tenant or request input. |
| `GO-SQL-INJECTION` | `core/server/auth/oidc.go` | Query text is assembled only from constant fragments and constant column lists; every value is a bound parameter (reviewed for X29.2). |
| `GO-SQL-INJECTION` | `core/server/auth/proxy.go` | Query text is assembled only from constant fragments and constant column lists; every value is a bound parameter (reviewed for X29.2). |
| `GO-SQL-INJECTION` | `core/server/auth/service.go` | Query text is assembled only from constant fragments and constant column lists; every value is a bound parameter (reviewed for X29.2). |
| `GO-SSRF-UNGUARDED` | `core/server/connector/cloudwatch/client.go` | Fixed AWS host built from a region that must match a strict pattern (regionRE); redirects are not followed. |
| `GO-SSRF-UNGUARDED` | `core/server/connector/datadog/client.go` | Fixed Datadog host chosen from a closed list of sites (the tenant cannot supply a host); redirects are not followed. |
| `GO-SSRF-UNGUARDED` | `core/server/connector/netguard/netguard.go` | This is the network guard itself: it builds the guarded client. |
| `GO-SQL-INJECTION` | `core/server/datasource/health.go` | Query text is assembled only from constant fragments and constant column lists; every value is a bound parameter (reviewed for X29.2). |
| `GO-SQL-INJECTION` | `core/server/feedback/service.go` | Query text is assembled only from constant fragments and constant column lists; every value is a bound parameter (reviewed for X29.2). |
| `GO-SSRF-UNGUARDED` | `core/server/httpapi/albjwt.go` | Key fetch from the operator configured load balancer region endpoint; no request input. |
| `SEC-ASSIGNED` | `core/server/httpapi/proxyauth.go` | The match is the name of the proxy secret header (a constant), not a secret value. |
| `GO-SQL-INJECTION` | `core/server/migratesvc/service.go` | Query text is assembled only from constant fragments and constant column lists; every value is a bound parameter (reviewed for X29.2). |
| `GO-SSRF-UNGUARDED` | `core/server/registry/registry.go` | Registry client: callers inject the guarded client (extsrc env.HTTP = netguard); the default is used only by operator registries and tests. |
| `GO-SQL-INJECTION` | `core/server/sampledata/service.go` | Query text is assembled only from constant fragments and constant column lists; every value is a bound parameter (reviewed for X29.2). |
| `GO-SSRF-UNGUARDED` | `core/server/telemetry/telemetry.go` | OTLP exporter to the operator configured endpoint; no tenant input. |
| `GO-UNSAFE` | `core/server/wasmhost/guest/guest.go` | wasip1 guest ABI: unsafe.Pointer is how a Go guest passes buffers to host functions; it runs inside the WASM sandbox, not in the server. |
| `GO-SSRF-UNGUARDED` | `core/server/wasmhost/hostfuncs.go` | The WASM host's own client: its dialer refuses private, loopback and CGNAT addresses and redirects are not followed. |
| `JS-STORAGE` | `extensions/_shared/src/journey.ts` | Short lived navigation trail (signal names and routes, no data) in sessionStorage. Origin storage is shared with other extensions (ISOLATION limit 3); move to ctx.storage when it exists, tracked as H-4. |
| `JS-STORAGE` | `extensions/_shared/src/links.ts` | One-shot pivot marker (destination route and a timestamp) in sessionStorage; no data values. Move to ctx.storage when it exists (H-4). |
| `MAN-PERM-DATASOURCE-ALL` | `extensions/dashboards/nebula.json` | First-party data page that must query whichever data source the person picks; the approval dialog shows it and tenants can run it as opt-in. |
| `MAN-CORE-CLAIM` | `extensions/datasources/nebula.json` | First-party required core extension of this repository (the only ones allowed to set coreExtension). |
| `JS-STORAGE` | `extensions/datasources/web/src/app.tsx` | Remembers the last chosen data source type (a UI convenience, not sensitive). Move to ctx.storage when it exists (H-4). |
| `JS-STORAGE` | `extensions/devtools/web/src/app.tsx` | Remembers a trace template string typed by the developer in a development only extension (H-4). |
| `MAN-PERM-DATASOURCE-ALL` | `extensions/explore/nebula.json` | First-party data page that must query whichever data source the person picks; the approval dialog shows it and tenants can run it as opt-in. |
| `MAN-PERM-DATASOURCE-ALL` | `extensions/explorer/nebula.json` | First-party data page that must query whichever data source the person picks; the approval dialog shows it and tenants can run it as opt-in. |
| `MAN-CORE-CLAIM` | `extensions/feedback/nebula.json` | First-party required core extension of this repository (the only ones allowed to set coreExtension). |
| `MAN-PERM-PAGE` | `extensions/feedback/nebula.json` | First-party feedback extension: the screenshot and page context are its function; the shell asks for a gesture and shows a notice for every call (R36-01). |
| `JS-OBFUSCATION-DECODE` | `extensions/feedback/web/src/image.ts` | Decodes a data: URL of the screenshot the person just took into bytes for upload; the decoded data is never executed. |
| `MAN-PERM-DATASOURCE-ALL` | `extensions/metrics/nebula.json` | First-party data page that must query whichever data source the person picks; the approval dialog shows it and tenants can run it as opt-in. |
| `MAN-PERM-DATASOURCE-ALL` | `extensions/migrate/nebula.json` | First-party data page that must query whichever data source the person picks; the approval dialog shows it and tenants can run it as opt-in. |
| `MAN-PERM-DATASOURCE-ALL` | `extensions/sample-data/nebula.json` | First-party data page that must query whichever data source the person picks; the approval dialog shows it and tenants can run it as opt-in. |
| `MAN-PERM-DATASOURCE-ALL` | `extensions/search/nebula.json` | First-party data page that must query whichever data source the person picks; the approval dialog shows it and tenants can run it as opt-in. |
| `MAN-PERM-DATASOURCE-ALL` | `extensions/trace/nebula.json` | First-party data page that must query whichever data source the person picks; the approval dialog shows it and tenants can run it as opt-in. |
| `JS-IMPORT-DYNAMIC` | `shell/app.ts` | This is the extension loader: it imports module URLs the server listed in /v1/boot (same origin, content addressed), and the shell's lazy chunks. |
| `JS-IMPORT-DYNAMIC` | `shell/boot.js` | This is the extension loader: it imports module URLs the server listed in /v1/boot (same origin, content addressed), and the shell's lazy chunks. |
| `JS-OBFUSCATION-DECODE` | `shell/views/commands.ts` | Decodes a package the person chose to install (base64 from the install command input) into bytes for upload; never executed. |

Reading the list: the `GO-SSRF-UNGUARDED` entries are the honest list of server-side HTTP clients that do not use `netguard`. Most are operator-configured endpoints or command line tools; three need work and are tracked as **H-3** in `docs/SECURITY-SCANNING.md` (the MCP client, which expires on 2027-03-31 so it is revisited, and the two model provider adapters). The `JS-STORAGE` entries are **H-4** (no `ctx.storage` yet). The ten `MAN-PERM-DATASOURCE-ALL` and `MAN-PERM-PAGE` findings are first-party data pages and the feedback extension, whose permissions the approval dialog shows.

## Open medium findings (not allowlisted)

| Rule | Where | What | Action |
|---|---|---|---|
| `JS-SHELL-REACH` (was 2 hits) | `extensions/dashboards/web/src/viz-adapter.tsx` | **Fixed (H-9, X29 security fix).** Dashboards no longer attaches a root of its own; `VizHost` (kit) creates a closed root per type instance and keeps it. See `docs/SECURITY-SCANNING.md` H-9 for what this closes and what stays open until the sandboxed frame. |

## Not allowlisted: low and info findings (listed, not blocking)

| Rule | Count | What it is | Action |
|---|---|---|---|
| `GO-PATH-VARIABLE` | 134 | file system calls with a non-constant path (config paths, test helpers, build tools) | None needed: none of the paths come from requests (the request-derived variant, `GO-PATH-TRAVERSAL`, has 0 findings). Reviewers sample it per pass. |
| `GO-SQL-DYNAMIC` | 19 | `Query` with a variable query text | The variables are built from constant fragments (see the eight `GO-SQL-INJECTION` entries for the same pattern); revisit if `GO-SQL-INJECTION` ever fires at high. |
| `MAN-CSP-MISSING`, `MAN-ISOLATION-SHADOW` | 18 + 18 | every extension has no CSP of its own and runs in the shell realm | By design today; the architecture fix is **H-1**. |
| `JS-BLOB-URL` | 6 | `URL.createObjectURL` for file downloads (dashboards, feedback, migrate, sample-data exports) | Revoked after use is the rule; none is imported or framed. |
| `JS-NET-FETCH` | 2 | global `fetch` in the devtools extension (same-origin health probes) | Use `ctx.api.fetch` when devtools next changes. |
| `GO-CMD-EXEC` | 1 | `exec.Command("go", "build", ...)` in `cmd/nebula-bench` | Constant command in a developer tool. |
| `GO-WEAK-HASH` | 1 | `crypto/sha1` in `core/migrate/dashboards/model.go` | Used to derive deterministic ids from imported dashboards, not for security. |
| `DEP-GO-PSEUDO` | 1 | `github.com/remyoudompheng/bigfft` is pinned to a pseudo-version (an indirect dependency of the SQLite driver) | Upstream's choice; follow `modernc.org/sqlite` updates. |
| `DEP-NPM-SCRIPT` | 1 | `esbuild` has an install script (it fetches its platform binary) | Build tool, dev dependency only; CI installs with the lock file's integrity hashes. |
| `MAN-PERM-AGENT` | 1 | `extensions/search` asks for `agent:invoke` | Shown in the approval dialog. |

## Gaps in what the scanner covers today

- **No vulnerability data ships.** `core/secscan/advisories.json` is empty by design; known-vulnerable dependency detection works only when an operator supplies an advisory file (`--advisories`). Until a mirror is chosen and wired into CI, run `govulncheck ./...` and `npm audit` where the network allows and record the result in the pass report. `gosec`, `govulncheck` and `npm audit` were not available in the environment this was built in, so no wrapper for them exists.
- **WebAssembly is not analysed** (H-7).
- **Obfuscation is detected by shape, not by meaning.** A determined author gets past regexes (H-1); the answer is isolation, not more rules.
- **Test code is not scanned** (`*_test.go`, `tests/`, fixtures): the hostile fixture of the isolation test lives there on purpose and is the scanner's acceptance test (`TestScannerCatchesTheHostileFixture`).
- **`scripts/` and `docs/`** are scanned for secrets and dependency files only.

## Update: H-9 fix

`viz:render` is now a known permission (`MAN-PERM-UNKNOWN` no longer fires for the three first-party packs) and `MAN-CORE-CLAIM` for `viz-basic`, `viz-controls` and `viz-text` is allowlisted like the other first-party core extensions. Repository pass after the fix: 0 critical, 0 high, 0 medium, 169 low, 36 info, 68 allowlisted. `JS-ROOT-CLIMB` has no hit in first-party code.
