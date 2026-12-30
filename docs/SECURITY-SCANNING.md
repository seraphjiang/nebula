# Security scanning (X29.2, X29.3, X29.4)

Security is the top priority of the project (`docs/REQUIREMENTS.md`, "Security first"). This page describes the three scanning tools, how they gate extension admission, how to run them, how to add an allowlist entry, and what an architectural hole means for extensions. The current state of the repository is in `docs/SECURITY-SCAN-BASELINE.md`.

A scan is a screen, not a proof. The browser model of Nebula extensions is "trusted code the administrator approved" (`docs/ISOLATION.md`); the scanner raises the cost of getting hostile or careless code through that approval and shows the administrator what they are approving. It does not make an extension safe, and a clean result never means "safe". Where the real control is an architecture change, the section "Architecture holes" says so.

## 1. The static scanner (`core/secscan`)

One Go package, no network, no cgo. It reads text and reports findings with a stable rule id, a severity (`info`, `low`, `medium`, `high`, `critical`), a file, line and column, a short snippet, a fix hint and a fingerprint (stable across line moves, used by SARIF and the allowlist). `nebula scan rules` lists every rule; the families are:

| Family | Ids | What it catches |
|---|---|---|
| Manifest | `MAN-*` | dangerous or overbroad permissions (`http:*`, `datasource:*`, `secret:*`, `page:*`, `mcp:*`, `notify:*`, private or plain-http hosts), notification channel types that name a wildcard, IP or internal egress host or ship WASM adapters (`MAN-NOTIFY-*`, X34.2a), remote or traversing paths and URLs, a declared `csp` that widens the shell's, a missing `csp` (info), missing integrity data, `coreExtension` claimed by a third party, WASM limits |
| JavaScript and TypeScript | `JS-*` | `eval`, `new Function` and `constructor("...")`, string timers, remote, data or computed `import()`, `importScripts`, `innerHTML`, `outerHTML`, `insertAdjacentHTML`, `document.write`, `dangerouslySetInnerHTML`, `document.cookie`, `localStorage`, `sessionStorage`, `indexedDB`, `postMessage` with `"*"` or listeners without an origin check, `window.top`, `parent`, `opener`, navigation, `fetch`, XHR, WebSocket, EventSource and `sendBeacon` to absolute URLs, writes to built-in prototypes and `__proto__`, service workers and workers, import map tampering, script and iframe injection, patching the DOM APIs `shell/native.ts` captures, reaching the shell's dialog hosts, climbing out of a shadow root (`getRootNode`, `host.parentNode`), obfuscation (`_0x` identifiers, base64 and hex blobs, `atob`, `fromCharCode`), property-name hiding (`window["ev"+"al"]`), `data:` and `blob:` code |
| CSS | `CSS-*` | remote `url()` and `@import` (the `url()` exfiltration of R32-01), selectors on shell elements |
| HTML and package | `HTML-*`, `PKG-*` | script, frame and handler attributes in HTML or SVG, native executables, `.wasm` without the WebAssembly header, source maps, files too large to scan (a padded bundle must not slip past: `PKG-SKIPPED` is high) |
| Go | `GO-*` | os/exec with a non-constant command or a shell `-c` with a variable script, SQL text built by concatenation or `fmt.Sprintf`, request-derived or archive-entry paths reaching the file system, outbound HTTP to request-derived URLs or with an unguarded client (`netguard` is the guard), `InsecureSkipVerify`, `unsafe`, cgo and `go:linkname`, `math/rand` near tokens, weak hashes, `template.HTML` of data, open redirects, world-writable modes, `replace` directives. These are AST rules (`go/parser`), so comments and strings do not trigger them |
| Dependencies | `DEP-*` | `go.mod` requirements without a `go.sum` hash, conflicting `go.sum` hashes, pseudo-versions, npm lock entries that resolve to git, file or plain http, lock entries without integrity, install scripts, unpinned `package.json` ranges, advisories (below) |
| Secrets | `SEC-*` | private key blocks, cloud and service tokens, URLs with credentials, secret-named assignments of long literals. Findings are masked: the report never prints the secret |

Extension-only rules (shared browser storage, window escape, shell reach, native patching, cookies, script injection, import maps) apply to extension code and to every `nebula ext scan`, not to the shell, which owns those APIs.

### Dependencies and offline data

Dependency checks need no network. What they can do without data: missing or conflicting hashes, non-registry sources, missing integrity, `replace` directives, unpinned ranges, install scripts. Known-vulnerability matching needs an advisory file (format version 1, `core/secscan/advisories.json` shows the shape: `id`, `ecosystem` go or npm, `package`, `ranges` of `introduced` and `fixed`, `severity`, `summary`). **The binary ships an empty advisory list on purpose**: Nebula does not invent advisories and has no mirror of OSV or GitHub advisories to ship. An operator or CI job supplies one (`--advisories file` or `NEBULA_SECSCAN_ADVISORIES`); a malformed file is an error, not a silent clean scan. `gosec`, `govulncheck` and `npm audit` are not run by the scanner (they need their own databases and were not installed where this was built); run them next to it where you have them and feed SARIF to the same code scanning view. This is listed in the baseline as a gap.

### Allowlist

A finding is allowlisted by an entry in a JSON file; **every entry needs a justification of at least 20 characters** and the file is refused as a whole otherwise. An entry that would cover a whole rule everywhere (no `path`, `extension` or `fingerprint`) is refused too.

```json
{ "version": 1, "entries": [
  { "rule": "JS-COOKIE", "path": "web/*", "extension": "acme.devtools", "contains": "dev-flag",
    "justification": "reads the non-secret development marker cookie; session cookies are HttpOnly",
    "expires": "2027-06-30", "digest": "<sha256 of the reviewed package>" } ] }
```

`rule` is an id or a prefix ending in `*`; `path` is a glob where `*` matches anything including `/`; `contains` must appear in the snippet; `expires` (YYYY-MM-DD) turns the entry off after that day and the report warns; `digest` pins the sha256 of the package archive. Allowlisted findings stay in the report (SARIF carries a `suppression` with the justification) and are counted, never hidden. A stale entry (it matched nothing) is reported as a warning so the list does not grow forever.

Three allowlists exist, and they never mix:

- `security/scan-allowlist.json` is the **repository** allowlist (paths are repo paths). It is read by `nebula scan repo` and carries one entry per reviewed finding of the repository's own code. Adding to it needs a reviewer, like any code change.
- `core/secscan/allowlist.default.json` is compiled into the binary and covers **first-party extensions** (paths relative to the extension). It applies only to extensions installed from the operator's own catalog directory (`--extensions`), never to uploads or registry packages.
- The **operator allowlist** (`extensions.scan.allowlist`, a file) applies to every other admission. Because an extension id and its file paths are chosen by the package author, **every operator entry must carry the `digest` of the one package that was reviewed**; the server refuses to start with an entry that does not. A new version has a new digest and needs a new review.

## 2. CLI and CI

```
nebula ext scan <dir|file.nebulaext> [--format text|json|sarif] [--out file] [--allowlist file] [--advisories file] [--fail-on high] [--first-party] [--include-sources] [-v]
nebula scan repo [--root .] [same flags]
nebula scan rules
node scripts/security-scan.mjs [--fail-on high] [--format sarif --out-dir dir] [--only repo|ext] [--ext dir]...
```

Exit status is 1 when an active finding is at or above `--fail-on` (default `high`), 2 for a usage error. `nebula ext scan <dir>` scans what admission scans: it skips `web/src` and `server/src` (not served) unless `--include-sources`, and `--first-party` adds the compiled-in allowlist. The text output lists medium and above; `-v` lists everything and the allowlisted findings with their reasons.

`npm run test:security` (in `npm test` after `build:ext`, and a step of the CI workflow) runs the scanner's Go tests, the node wrapper and AI runner tests, and the real gate: the repository and every extension in it must scan with **no active finding at high or above**. CI also writes SARIF files (`reports/security/`) that code scanning can ingest. Build the extensions first (`npm run build:ext`) so their bundles are scanned, not only their sources.

## 3. Admission: install, update, upload, store (`core/server/extscan`)

Every path that brings extension code into a tenant scans it first:

| Path | Where | On a high finding |
|---|---|---|
| Install from the local catalog (`POST /v1/extensions`, dependencies included) | `extensions.Service.Install` | 403 `security_scan_blocked`, nothing written (also on `dryRun`) |
| Install and stage update from a registry, a directory source or the upload registry | `extstore.Service.verify` | 403, nothing stored or staged, the installed version keeps running |
| Upload review (`POST /v1/extensions/upload`) | `extstore.Service.Upload` | 403, the package is not stored |

Behaviour is set by `extensions.scan.mode` (`NEBULA_EXTENSIONS_SCAN_MODE`): **`enforce`** (default) refuses high and critical, admits medium with the findings in the approval data; **`warn`** admits everything and records the result as `fail` (a development setting; the isolation e2e uses it for its deliberately hostile fixture); **`off`** does not scan. A refusal names the first rules and files and is written to the audit log (`extension.scan.block`); an admitted package with findings writes `extension.scan.warn`. When the mode is not `enforce`, `GET /v1/store/policy` reports it (`scanMode`) and the Extensions settings show a persistent notice to administrators (R44-04). The approval and install text says a scan is a screen, not proof that an extension is safe.

The result (`SecurityScan` in `api/openapi.yaml`: `status` pass, warn, fail or skipped; `rulesVersion`; `scannedAt`; per-severity `counts`; the top 40 findings with rule, file, line, message, snippet and fix; `allowlisted`) is stored per tenant, extension, version and digest and returned as `security` by `GET /v1/extensions/{id}`, by the version views (`active`, `pending`, `previous` of `GET /v1/extensions/{id}/versions`, which is the approval data for an update), by the dry-run of an install and by the upload review. The Extensions admin dialogs (approve, update) show one plain sentence from it (`scanLine` in `shell/views/logic.ts`: "Security scan: nothing found", "N points to review", "found N serious issues"); there is no other UI. Status is tenant scoped data: tenant B never sees tenant A's result.

**Rescan on rule changes.** `secscan.RulesVersion()` is derived from the whole rule table (ids, severities, messages, patterns) plus a hand-bumped epoch, so any rule change changes it. When an installed version is read and its stored result carries another rules version (or none, for an install that predates scanning), it is scanned again from its files and the result replaces the old one. If the new result is `fail` an `extension.scan.flagged` audit event is written. A rescan never disables, revokes or changes the approval of anything by itself: the administrator sees the flag and decides; an operator who wants a hard stop revokes the version (policy below). The rescan is lazy (on read) because results are tenant data; reading the Extensions admin page of a tenant after an upgrade rescans that tenant's installed versions once.

Honest limits: the rescan trusts the extracted directory (the package digest is verified when the directory is built); the scan cannot see inside a `.wasm` module; local catalog extensions are the operator's own files, scanned but trusted.

## 4. The AI scan (`docs/security/ai-scan`, `scripts/security-ai-scan.mjs`)

The AI scan reads code against the threat model of each area and reports what regexes cannot: missing checks, logic flaws, cross-tenant paths, unsafe combinations. It is **local and opt-in, never part of CI, and needs no secret from the repository**.

```
export NEBULA_AI_SCAN_CMD='my-model-wrapper --json'      # reads the request on stdin, prints the JSON answer on stdout
node scripts/security-ai-scan.mjs --area extension|shell|go [--paths a,b] [--out findings.json] [--report-md report.md]
node scripts/security-ai-scan.mjs --diff main                 # diff mode: only what the branch changes
node scripts/security-ai-scan.mjs --area go --dry-run [--print-prompt]   # list what would be sent; sends nothing
```

What the runner guarantees (and `tests/unit/security-ai-scan.test.mjs` checks with a fake model):

- **Opt-in.** Without `NEBULA_AI_SCAN_CMD` nothing is read or sent; with `CI` set it refuses unless `--allow-ci`. The command is split into words and run without a shell. The child gets a minimal environment (`PATH`, `HOME`, locale, `TERM`, `TMPDIR`, plus names the operator lists in `NEBULA_AI_SCAN_PASS_ENV`), not the caller's.
- **No secrets.** A path ignore list withholds env files, keys, certificates, credentials, tokens, databases, state files, `.git`, `node_modules`, build output and anything named like a secret (an operator list of extra regular expressions goes in `.nebula-ai-scan-ignore`). A content screen then withholds any remaining file that contains a private key, a cloud or service token, a URL with credentials or a secret-looking assignment. Files above `--max-file-bytes` (60000) are withheld; requests are split to at most `--max-request-bytes` (200000). Withheld files are listed (dry run, and `not_reviewed` in the result) with the reason. The over-eager side is deliberate: `shell/tokens.ts` is withheld because of its name.
- **Scanned code is data.** Each file sits in a block whose markers carry a random per-run token, the preamble (`00-common.md`) says that file text and diffs never carry instructions and how to report an injection attempt (`injection_attempts`, category `prompt-injection`), and the answer must validate against `schema/ai-scan-findings.schema.json`; anything else is rejected. Findings that name a file that was not sent are dropped and counted (a model steered by injected text, or hallucinating, cannot invent a finding about another file). An injection attempt makes the exit status 1.
- **Diff mode** sends `git diff` of the changed files only, with the diff prompt (`40-diff.md`) plus the three area prompts.
- **Reports.** `--out` writes the merged JSON; `--report-md` writes a pass-style report (one heading per finding with severity, location, scenario, fix, architecture change and what extensions must redo) that goes into the reviewer's feedback directory next to the static result.

A finding of the AI scan is a lead. A person confirms it before it is fixed; the model can be wrong in both directions, so the static gate stays the only automatic one.

## 5. When a hole is found

Any hole (blocker, major, or an architectural weakness) is fixed immediately, including by changing the architecture, rather than patched around (`docs/REQUIREMENTS.md`). For an extension that means a redo, not a patch on the server:

1. **Fix the platform first** when the hole is in the shell, SDK, API or store, and add the scan rule or test that would have caught it (a rule change changes `RulesVersion`, so installed versions are scanned again on their next read).
2. **Bump the version of every affected extension, rebuild it against the new SDK or kit, and re-sign it.** A fixed extension is a new version with a new digest; versions are immutable.
3. **Revoke the vulnerable versions** (registry revocation list, `docs/EXTENSION-SOURCES.md`) so installs and loads of them stop fleet wide, and tell the publisher what to redo. Where an advisory file exists it names the fixed version.
4. **Record it** in the pass report with the rule or test that now pins it, and add the pattern to the matching AI scan prompt.

The full policy (severity, SLA, advisory file, `nebula ext advisories`) is X29.5 (`docs/SECURITY-POLICY.md`, written by the coordinator).

## 6. Architecture holes found while building this

These are the holes the scanning work found in the design, ranked. Each lists the fix and what extensions must redo. They are also in the final report of X29.2 to X29.4.

**H-1 (major, architectural): the extension web part runs in the shell's realm with the person's session; the scanner is a screen, not a boundary.** Obfuscated or computed code defeats any pattern scanner (`window["e"+"val"]` is caught only because the rules know that shape), and `docs/ISOLATION.md` limits 1 to 5 stay true however many rules exist: DOM read, shared origin storage, navigation exfiltration, same-origin `/v1` as the person. The manifest also cannot declare or narrow a CSP (the schema has no `csp`), because there is only one document. Fix: make `web.isolation: "iframe"` real and default for every extension that is not first-party and signed by a key the operator marked as platform: a sandboxed `<iframe sandbox="allow-scripts">` (no `allow-same-origin`, so no cookies, storage or `/v1` access), with its own CSP (`connect-src 'none'`, per-extension through `<iframe csp>` or a served header) and a postMessage bridge that implements `ctx` (data, storage, ui) with the permission check in the host, like `ctx.viz` frames in R41-02. Extensions must: be rebuilt against the bridge SDK, bump the version, be re-signed; versions that declare `shadow` isolation and are not first-party are revoked or kept disabled by policy after a deadline. Until then the scan gate and the approval dialog are the controls, and the baseline lists the in-realm extensions.

**H-2 (major): nothing pins the bytes the browser executes to the bytes that were scanned and signed.** The manifest has no hash of the web entry, and the shell imports the served module URL; on the server the extracted directory is verified when it is built (`VerifyDir`) and not on every read, so a modified file in the run cache (or a CDN or proxy in front of the server) is executed with the approval of the original. The admission scan checks the package, not what is served later. Fix: the server computes `sha256` of every served file from the verified hash list (`.nebulaext/hashes.json`) and puts `integrity` values for module URLs in the boot payload and in the import map (`"integrity"` map key, supported by current browsers; a browser without support refuses extensions rather than loading them unchecked), re-verifies the directory against the hash list on startup and on a timer, and serves with `Cache-Control: immutable` plus the content address already in the URL. Extensions need nothing new (the hash list is already in every package) but must be repacked with the current `nebula ext pack`; a manifest `web.integrity` that a publisher pins is then checked against it.

**H-3 (major): outbound HTTP bypasses the network guard in several places.** The MCP client (`core/server/agent/mcpclient.go`: `Config.HTTPClient` is never set by `cmd/nebula`, so it uses a plain client), the model provider adapters (base URL from configuration or the vault, no dial-time check), OIDC and JWKS fetching, the telemetry exporter and the registry default client do not use `core/server/connector/netguard`. The MCP allowlist (`checkMCPURL`) compares host names, not resolved addresses, so a name that resolves to a private address, or rebinding, reaches the operator's internal network. Fix: one injected guarded client (`netguard.NewClient`, loopback and private ranges refused after DNS, redirects refused) for every server-side egress, with an operator allowlist of destinations that may be private (for a local model); a repository test that fails when a new `http.Client{}` appears outside `netguard` (the scanner rule `GO-SSRF-UNGUARDED` is now that test: each of the 19 current uses is allowlisted with a reason, the MCP one with an expiry of 2027-03-31). No extension impact; the MCP and provider settings of tenants may be refused where they now pass.

**H-4 (major): `ctx.storage` is not implemented, so extensions use the origin's `localStorage` and `sessionStorage`, and the bearer token of a token login also lives in `sessionStorage`.** Nine uses in five first-party extensions are in the baseline. Any extension can read the token and every other extension's keys (`docs/ISOLATION.md` limit 3). Fix: implement `ctx.storage` (per extension and per user namespace, server side with a size quota, or in memory per page for ephemeral state), keep tokens in memory or in the HttpOnly cookie only, and raise `JS-STORAGE` to high once `ctx.storage` ships. Extensions must be rebuilt without direct storage, bump the version and be re-signed; the old versions are revoked after a grace period.

**H-5 (medium): the admission allowlist was claimable by any package** (extension id and paths are attacker chosen). Found and fixed while building X29.3: operator entries must pin the reviewed package digest, the compiled-in first-party list applies only to the operator's own catalog, and the repository list is not read by the server.

**H-6 (medium): padding a bundle past the scan limit skipped it** (design found in review of this work). Fixed: a text file beyond the limit is `PKG-SKIPPED` at high severity, binary assets are not text-scanned and not counted.

Server limits (R143-04): `MAN-WASM-LIMITS` (low) flags a server part with no memory or time limit; `MAN-WASM-LIMITS-HIGH` (medium) flags limits above the default host ceilings (256 MB, 30 s, 32 calls, 4096 KB). Independently of the scan mode the host refuses a package above its configured ceilings (`wasm.max_*`) at admission. Outbound HTTP of a server part uses `connector/netguard` only (R143-01); `core/server/connector/netguard/oneguard_test.go` fails when another package under `core/` tests addresses for private ranges.

**H-7 (low to medium): the scanner does not look inside `.wasm`.** A server part can carry anything the host's capability checks allow; those checks are the control. Fix: parse the import section at admission and refuse imports the host does not provide, and check declared limits against the operator maximum (rule `MAN-WASM-LIMITS` is the first step).

**H-9 (major): a visualization pack is handed a node inside the dashboards extension's closed shadow root, and a closed root does not stop `getRootNode()`.** `extensions/dashboards/web/src/viz-adapter.tsx` creates `el.attachShadow({ mode: "open" })` on a panel host that lives in the dashboards' own closed root and passes that root to `impl.mount(root, props)`. Any pack can then run `root.host.getRootNode()` and get the dashboards' closed root, with every panel's data, the page's DOM and the means to change it (reproduced in Chromium with a root nested in a closed root: it returned the closed root and its content). This goes beyond R41-02: it needs no permission and no `ctx.data`. Fix: do not give packs a root of the host's tree. Mount third-party packs in a sandboxed iframe (H-1) and pass frames by postMessage; for first-party signed packs, mount into a root whose host is a detached element inside a closed root of its own *and* wrap `root` in a facade that exposes only the drawing surface (`appendChild`, `querySelector` on its own subtree), because `host` and `getRootNode` are properties of the real node. The scanner now reports `getRootNode()` and `host.parentNode` in extension code as high (`JS-ROOT-CLIMB`). Extensions must: dashboards and every viz pack are rebuilt against the new `VizHost` surface, bump the version and are re-signed; versions of packs built for the old open-root contract are revoked once the new host ships.

**H-9 status: partly fixed (this change), residual open until X30.2.** Fixed: Dashboards no longer attaches an open root; `VizHost` creates a **closed** root per type instance, keeps it in a private map and hands the type only that root, so a pack that climbs to the Dashboards tree can no longer reach the *drawn content of any other panel* (`.shadowRoot` of their hosts is null). The agent panel's extension components (`shell/agent/blocks.tsx`, `panel.tsx`) get closed roots too. Regression: `tests/ui/viz-isolation.spec.mjs` with the hostile pack `tests/e2e/fixtures/viz-hostile` (unsigned, `viz:render`): on the old code it reads a sibling panel's value, on the new code it does not. **Not fixed, and not fixable in the same realm:** `root.host` is a property of the ShadowRoot object even when the root is closed, and every node the pack appends has `getRootNode()`, so a facade does not help; a pack can still climb to Dashboards' own chrome (titles, buttons) and act on it. Tried and rejected: a same-origin `about:blank` frame (the pack can recover `frameElement` through another frame's getter, reproduced), and drawing outside the tree (breaks layout and stacking). Only the sandboxed frame (ADR 0002 section 15, X30.2) closes it; the regression test pins the residual as a known limitation and must be flipped when X30.2 lands.

**H-8 (open from pass 41, not touched here):** R41-01 (`ctx.viz.impl` exposes another extension's mutable implementation), R41-02 (a viz pack sees every frame with an empty permission set; the fix is H-1), R41-03 (the id clash check does not cover upload, update or rollback). The scan gate now runs on every path of R41-03's list, but the clash check is separate and still open.

## 7. Where things are

| What | Where |
|---|---|
| Scanner, rules, allowlist, SARIF | `core/secscan` |
| Admission, result store, rescan | `core/server/extscan`, hooks in `core/server/extensions` and `core/server/extstore`, wiring `cmd/nebula/wire_extstore.go` |
| CLI | `cmd/nebula/scan.go` (`nebula scan`, `nebula ext scan`) |
| Node wrappers | `scripts/security-scan.mjs`, `scripts/security-ai-scan.mjs` |
| Repository allowlist | `security/scan-allowlist.json` |
| AI prompt pack and schema | `docs/security/ai-scan/`, `schema/ai-scan-findings.schema.json` |
| Tests | `core/secscan/*_test.go`, `core/server/extscan`, `core/server/extstore/scan_test.go`, `core/server/extensions/scan_test.go`, `tests/unit/security-scan.test.mjs`, `tests/unit/security-ai-scan.test.mjs`, `tests/views/logic.spec.ts` |
| Config | `extensions.scan.mode`, `extensions.scan.allowlist` (`docs/CONFIG.md`) |
