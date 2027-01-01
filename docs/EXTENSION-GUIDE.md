# Extension guide

An extension is a package with a manifest. It adds pages, commands, data source types, visualizations, agent tools and more to Nebula without rebuilding the core. First-party features (Explorer, Dashboards, Alerting, ...) are built exactly the same way; read `extensions/*/` for real ones. This guide builds a small one from scratch, then covers what you need to ship it.

The example lives in [docs/examples/hello-extension](examples/hello-extension), and the code blocks marked with a file name below are checked against those files by `tests/unit/docs-guides.test.mjs`, which also builds the example and validates its manifest. The commands were run on a real server (see [docs/GETTING-STARTED.md](GETTING-STARTED.md)).

Contents: [1. The worked example](#1-the-worked-example) · [2. The manifest](#2-the-manifest) · [3. Permissions and grants](#3-permissions-and-grants) · [4. Calling the host (the SDK)](#4-calling-the-host-the-sdk) · [5. The shared kit](#5-the-shared-kit) · [6. A server side part](#6-a-server-side-part) · [7. Build, sign, install](#7-build-sign-install) · [8. Testing](#8-testing) · [9. Rules that keep it safe](#9-rules-that-keep-it-safe)

## 1. The worked example

Three files make an extension: `nebula.json`, a web entry, and a stylesheet.

`nebula.json` says who it is, what it adds and what it may do:

```json file=docs/examples/hello-extension/nebula.json
{
  "id": "acme.hello-guide",
  "name": "Hello (guide example)",
  "version": "0.1.0",
  "publisher": "acme",
  "description": "The worked example of docs/EXTENSION-GUIDE.md: one page that says who is signed in and keeps a counter in the extension's own storage.",
  "engines": { "nebula": "^0.1.0", "sdk": "^0.1.0" },
  "web": { "entry": "web/index.js", "styles": ["web/index.css"], "isolation": "shadow" },
  "contributes": {
    "nav": [{ "id": "hello-guide", "title": "Hello guide", "route": "/hello-guide", "icon": "sparkles" }]
  },
  "permissions": ["kv"]
}
```

`web/src/index.ts` is the code. `activate` is called once when the extension is enabled for the person; everything it registers is cleaned up when it is disabled:

```ts file=docs/examples/hello-extension/web/src/index.ts
import { defineExtension } from "@nebula/sdk";

// The worked example of docs/EXTENSION-GUIDE.md: a route, the signed-in person, and a counter kept with ctx.storage (permission "kv").
export default defineExtension({
  activate(ctx) {
    ctx.ui.registerRoute({
      path: "/hello-guide",
      mount({ root, signal }) {
        const wrap = document.createElement("section");
        wrap.className = "hg";
        const h = document.createElement("h1");
        h.textContent = "Hello from " + ctx.extension.id;
        const who = document.createElement("p");
        who.setAttribute("data-testid", "hg-who");
        who.textContent = `Tenant ${ctx.tenant.id}.`;
        const count = document.createElement("p");
        count.setAttribute("data-testid", "hg-count");
        const btn = document.createElement("button");
        btn.textContent = "Count one more visit";
        let n = 0;
        const show = () => { count.textContent = `Visits counted: ${n}`; };
        ctx.storage.get<number>("user", "visits").then((v) => { n = v ?? 0; show(); }).catch(() => show());
        btn.addEventListener("click", async () => {
          n += 1; show();
          await ctx.storage.set("user", "visits", n);
        }, { signal });
        wrap.append(h, who, count, btn);
        root.append(wrap);
        return { dispose: () => wrap.remove() };
      },
    });
    ctx.log.info("activated");
  },
});
```

`web/src/style.css` is the stylesheet (it ends up in `web/index.css`). It only uses the `--nb-*` design tokens, which pass through the shadow root:

```css file=docs/examples/hello-extension/web/src/style.css
.hg { padding: var(--nb-space-4, 16px); font: inherit; color: var(--nb-fg); }
.hg h1 { font-size: var(--nb-text-lg, 1.25rem); margin: 0 0 8px; }
```

And `tsconfig.json` extends the repository's extension config so the SDK types are found:

```json file=docs/examples/hello-extension/tsconfig.json
{
  "extends": "../../../tsconfig.ext.json",
  "include": ["web/src"]
}
```

Build and type check it from the repository root:

```bash
node scripts/build.mjs ext docs/examples/hello-extension
npx tsc -p docs/examples/hello-extension --noEmit
```

```
index.css         4742 B    1626 B gzip
index.js           839 B     478 B gzip
```

`index.js` is 0.8 KB because `@nebula/sdk`, `preact` and `@nebula/ui` are not in it: the shell serves them once through the import map ([section 5](#5-the-shared-kit)).

### Start from a scaffold

You do not have to type the example in. `nebula ext new` writes it for you under your own name (the code above, a manifest with your id, a `package.json`, a `tsconfig.json`, a conformance test stub and a `.gitignore` that keeps keys and packages out of git). It never overwrites: the directory must be missing or empty.

```bash
nebula ext new hello-world --publisher acme
cd hello-world
nebula ext validate
nebula ext build
nebula ext validate
```

```
created extension acme.hello-world in hello-world (7 files)
next: cd hello-world && nebula ext build && nebula ext validate && nebula ext pack . --out hello-world.nebulaext
guide: docs/EXTENSION-GUIDE.md
error: web.entry names web/index.js, which does not exist (the source is there: run nebula ext build first)
error: web.styles names web/index.css, which does not exist
index.css         4742 B    1626 B gzip
index.js           863 B     485 B gzip
ok  acme.hello-world@0.1.0  manifest, permissions, referenced files, secrets and packaging checked
```

`validate` checks the manifest against the schema, that every permission exists, that every file the manifest names is there (and is a regular file inside the directory), that no secret would travel in the package (key and `.env` files, private key blocks, bearer tokens, the dev server's tokens; it names the file and the kind, never the text), and that the directory can be packed. It lists every problem, not only the first. The exit code is 0 when valid, 1 when something is wrong and 2 when it was used wrongly or the directory cannot be read, so it fits a script or CI step. `build` runs the repository's own esbuild path (`scripts/build.mjs ext`) after the same preflight as the repository's build, so a missing or wrong esbuild binary is one plain line; it needs a Nebula checkout (module nebula.dev/nebula, never the extension itself; found from the current directory, or set `NEBULA_REPO`) and Node.js, because the Go binary carries no bundler. `nebula ext dev` runs a throw away local server (this binary in `--dev` mode on a loopback port, `--allow-unsigned`) with the extension installed, enabled and granted its own permissions, prints the address, and builds again when `web/src` changes; The server gets its own empty database and config and a short allowlisted environment, never your `NEBULA_*` settings. Its well-known dev tokens are accepted from any program of any user on this machine while it runs; Ctrl-C or SIGHUP stops it and deletes the temporary data, and if `nebula ext dev` is killed with SIGKILL the server is stopped by the kernel (Linux) and the temporary directory named in the start message stays.

## 2. The manifest

The schema is [schema/extension.manifest.schema.json](../schema/extension.manifest.schema.json) (editors can validate `nebula.json` against it). The keys:

| Key | What it is |
|---|---|
| `id`, `name`, `version` | Required. The id is `<publisher-namespace>.<name>`, lower case, at most 80 characters (an extension installed under a longer id keeps loading and its administrators get a notice); the `nebula.` namespace belongs to the project. |
| `publisher`, `description`, `license`, `homepage`, `repository`, `icon`, `screenshots`, `categories`, `keywords` | Shown in the Store and the install review. |
| `engines` | Semver ranges of the host it works with: `nebula` (required), `sdk`, `viz`, `ui`. |
| `web` | `web.entry` (the ES module), `web.styles`, `web.isolation` (`shadow`: a closed shadow root; `iframe`: the sandboxed frame, for an extension whose `contributes` holds only `nav` pages under `/pages/<id>`, `panels` and `commands`, see below), `web.bundledEntry` (a self contained twin used when the shared kit is out of the `engines.ui` range). |
| `server` | A sandboxed WASM part: `server.wasm` and its `server.limits` ([section 6](#6-a-server-side-part)). |
| `contributes` | What it adds, see below. |
| `permissions` | What it may do ([section 3](#3-permissions-and-grants)). |
| `activationEvents` | When its web code is loaded (G5.1). Absent or `["*"]`: at boot, as always. Otherwise on the first event listed: `onRoute:/path` (that page or one under it opens and no route answers it yet), `onCommand:<id>` (that command is chosen; the id must be declared under `contributes.commands` as `{"id", "title"}` and be the extension's own id or start with `<id>.`; the palette lists it from the manifest), `onDatasourceType:<type>` (a data source of that type is selected). Up to 16. Use it only when everything the extension adds is reached by those events: its top bar buttons, home widgets, panels and agent actions exist only after it has loaded. An extension that provides extension points always loads at boot. An install is refused when a command id in `contributes.commands` is not the extension's own id or under `<id>.` (first-party extensions are exempt), when a navigation route is not a plain path (letters, digits and `._~:*{}-` per segment, no `..`, `?`, `#`, backslash or space), or when an `onRoute:` is not at or below one of the extension's own navigation routes. Two installed extensions cannot declare the same command id or navigation route (routes are compared without the trailing slash, empty segments, parameter names and case: `/reports/:id/` is `/reports/:a`); the second install is refused with `surface_clash`, also while the first is not loadable. A page may not overlap another installed extension's page (the same page, its parent or child, or a fixed address under a `:parameter` page) and may not be `/`; routes may not contain `*`, `{` or `}`; a command id may not lie in the namespace of an installed extension with a longer id; an `onRoute:` must be at or below one of the extension's own pages. A navigation id is in the extension's own namespace or a name nobody else uses (installed navigation and command ids, the first-party catalog's navigation ids; an id two manifests both declare is trusted for neither). Third-party pages are held against the first-party extensions' pages whether or not those are installed. The code registers a page only at or under one of the extension's own declared `contributes.nav` pages. The code of an extension may register only ids in its own namespace (the longest extension id owns an id), ids its manifest declares, and pages no other extension declares. An extension installed before these rules keeps loading: the shell ignores a command it registers outside its namespace (unless its manifest declares it) and an `onRoute:` its pages do not cover, and logs a warning. When several deferred extensions list the same `onRoute:` prefix, all of them load. |
| `dependencies`, `provides` | Other extensions it needs, and extension points it offers ([docs/EXTENSION-POINTS.md](EXTENSION-POINTS.md)). |

`contributes` has one key per kind of thing, and each is declared here and implemented in code: `contributes.nav` (pages in the navigation), `contributes.routes` (plain paths of pages the code registers that are not navigation entries: a detail page, a redirect from an old address), `contributes.topbar`, `contributes.help` (topics, [docs/HELP.md](HELP.md)), `contributes.datasourceTypes`, `contributes.visualizations` ([docs/EXTENSIONS-VIZ.md](EXTENSIONS-VIZ.md)), `contributes.notifications` ([docs/NOTIFICATIONS.md](NOTIFICATIONS.md)), `contributes.detectors`, `contributes.queryLanguages`, `contributes.mcpTools`, `contributes.commands`, `contributes.agentActions`, `contributes.agentComponents`, `contributes.agent`, `contributes.agentContext`, `contributes.settings` (typed settings with tenant, user or datasource scope, validated and stored by the server, read with `ctx.settings` and the `settings` permission: [docs/INTERFACES.md](INTERFACES.md) 2h) `contributes.objects` (typed objects with a schema, stored in the extension's own storage and shared like a dashboard: [docs/INTERFACES.md](INTERFACES.md) 2k; needs `kv`) and `contributes.points`. The agent keys are explained in [docs/AGENT-EXPERIENCE.md](AGENT-EXPERIENCE.md); `contributes.agent.safeActions` lists the agent actions that may run without a click, and the install review shows them.

### Which bundled extensions are first-party, and why it matters for the ids you register (X25.p39-1)

The server calls an extension first-party (`firstParty` in `GET /v1/boot`, `Extension.firstParty`) only when two things hold (`firstPartyEntry` in `core/server/extensions/service.go`): its manifest claims `"coreExtension": true` with an id that starts with `nebula.`, **and** provenance confirms the claim: the entry is the one loaded from the server's own extension directory (`Catalog.IsLocal`), or its package is signed with a first-party key or comes from the operator's registry. The claim alone is never enough. Today the extensions that set `coreExtension` are the ones a workspace cannot work without (access, center, datasources, feedback, help, jobs, workflows and the three visualization packs). The bundled apps (alerting, dashboards, explorer, metrics, trace, search, migrate, sample data, devtools and the samples) do not set it, so they are **not** first-party on any deployment, local directory or store; that is intended, they run under the rules a third party runs under, which is also how we know the rules can be lived with. A core extension installed through the store without a first-party key or registry is not first-party either.

What this changes for your code: a first-party extension may register any navigation, command or panel id; everyone else only ids in its own namespace (the extension id and a dot, the longest installed extension id owns an id) or ids its manifest declares under `contributes.nav` or `contributes.commands`. Anything else is not registered, with a console warning, and the page or command is silently missing. So register `nebula.<name>.nav` for a navigation entry that the code registers conditionally (devtools, feedback and help do), or declare a fixed entry in `contributes.nav` (the manifest entry wins over the registered one of the same id, so a title that changes at run time belongs to a namespaced id). Pages follow the same line: the code registers a page only at or under a page the manifest declares (a `contributes.nav` route or a `contributes.routes` path); there is no exemption for bundled extensions. Ids in the namespaces the platform keeps (`nebula.` and `core.`, and the bare words) are refused in a third party's manifest at install (whether or not an extension uses them yet) and never registered by its code; only an extension the server marks reserved (the boot payload's `reserved`, from the operator's catalog or a first-party signature) registers ids there, its own or declared ones. `tests/ext/registered-ids.test.mjs` reads the code of every bundled extension and fails when an id it registers is neither declared nor in its namespace, or a page is not at or under a declared page. **Known limit:** page names are not in a reserved space, so a future first-party page name cannot be kept free: a third party that holds `/foo/new` makes the later install of a first-party `nebula.foo` (`/foo/:id`) fail with a 409 that names that extension, and the administrator removes it first. Do not widen the first-party rule to make such a symptom disappear: provenance decides.

### Pages and panels in the sandboxed frame (`web.isolation: "iframe"`, G3.1)

A third-party extension that declares `web.isolation: "iframe"` never runs in the shell's realm: its code runs in a sandboxed frame with no network, no cookie and no storage of the origin, and gets a small `ctx`: `ctx.ui.registerRoute`, `ctx.ui.registerCommand`, `ctx.ui.registerPanel`, `ctx.api.call(operationId, {params, query, body})` (only operations its granted permissions open) and `ctx.storage`. Build it as one self contained ES module (`nebula ext build --bundle-kit`). The manifest may contribute only:

- `nav`: pages under `/pages/<your id>` (at most 8);
- `commands`: `{id, title, when?}` (at most 8), run by the shell while one of your pages is open;
- `panels` (slice 3): `{id, title, slot: "sidebar"}` (at most 4), shown in the agent side panel. Register each in `activate` with `ctx.ui.registerPanel({ id, mount })`; `mount` gets a closed root, the theme and an abort signal, and **no route** (a panel sits beside whatever page is open and that page's address is not yours to read). The shell takes the title from the manifest, adds "(third-party)" and draws a line naming your extension above the frame. The id is lowercase, not under `nebula.` or `core.`, and the title follows the navigation title rules. Commands do not run from a panel.

Everything the frame did not declare is refused inside it (`registerRoute`, `registerPanel` or `registerCommand` of an id the manifest does not list, or after `activate` returned). `docs/ISOLATION.md` has the full rules.

## 3. Permissions and grants

Declare the fewest permissions that work. Nothing runs with a permission the administrator did not grant: installing an extension starts it **blocked**, the install review lists what it asks for in plain words, and approving it grants exactly those permissions. An update that asks for more is held until it is approved again.

Common permissions (the schema has the full pattern list):

| Permission | Lets the extension |
|---|---|
| `kv` | Use its own storage, `ctx.storage` (per person or per tenant). `kv:read:<extension-id>` reads another extension's storage, read only. |
| `datasource:*` or `datasource:<id>` | Query data sources through `ctx.data`. |
| `http:<host>` | Call that host from the page or the server part. Nothing else is reachable. |
| `agent:invoke`, `agent:contribute` | Ask the agent a question; add tools, context, renderers and actions to the agent sidebar. |
| `page:capture`, `page:context` | Take a picture of, or describe, the page (each use needs a person's click). |
| `events:<topic>`, `secret:<name>`, `mcp:<server>` | Publish or read an event topic, use a named secret, call an external MCP server. |
| `settings` | Read the settings it declares in `contributes.settings` and change the ones it may, `ctx.settings` (a person changes their own `user` scope values; tenant and datasource values only when an administrator uses it). |
| `notify:send`, `alerts:read`, `alerts:write`, `alerts:silence`, `access:share`, `journey:emit` | The notification, alerting, sharing and telemetry APIs. |

The host enforces them where the call is made (the SDK guards, then the server again), and a call that lacks the permission fails with a clear message. `ctx.permissions` tells the code what it holds, so it can hide a control instead of failing. The model is in [docs/AUTHORIZATION.md](AUTHORIZATION.md) and [docs/ISOLATION.md](ISOLATION.md).

## 4. Calling the host (the SDK)

`activate(ctx)` gets the context. The members you will use first:

| Member | Use |
|---|---|
| `ctx.extension`, `ctx.tenant`, `ctx.user`, `ctx.permissions` | Who and where. The tenant and user come from the credential. |
| `ctx.ui` | `registerRoute`, `registerNav`, commands, dialogs, toasts. A route mounts into your shadow root and returns a disposable. Fields are type-checked (string id, route starting with `/` up to 200 characters, finite `order`, function `run`/`mount`, known panel `slot` and notify `level`); a third party lists at most 24 nav entries and 8 panels. The manifest's own `contributes.nav` has the same caps (R197-01): at most 24 entries; `id` 64, `title` 120, `section` 60 and `route` 200 characters; and a manifest file is at most 256 KB. Install refuses a manifest over them; one that is already installed still loads with the nav clamped (extra entries dropped, long text clipped) and a log line. The shell applies the same caps again when it draws the sidebar. |
| `ctx.api.fetch(path)` | The REST API as the signed-in person. The path must be a `/v1/...` route; the API guide ([docs/API-GUIDE.md](API-GUIDE.md)) lists them. |
| `ctx.storage` | `get`, `set`, `delete`, `list` in scope `"user"` or `"tenant"` (permission `kv`). |
| `ctx.settings` | `get`, `set`, `onChange` for the values of `contributes.settings` (permission `settings`; the server validates and decides who may write a scope). |
| `ctx.objects` | The typed objects of the kinds in `contributes.objects` (permission `kv`): `kinds`, `list`, `get`, `set`, `delete`, and `export(kind)` / `import(kind, bundle, {scope, replace, dryRun})` for a JSON bundle of a kind (G10.2; `docs/INTERFACES.md` 2k). The server checks every object against the kind exactly as for a single write; one invalid object refuses the whole page; a dry run reports without writing. An export takes `{after, limit}` and answers `next` when more follows; a bigger import goes in pages, each a request of its own, and a dry run of a later page takes `{carry}` with the earlier `created` and `createdBytes`. An extension writes and imports only its own kinds and reads another's with `kv:read:<id>`. |
| `ctx.data` | Query data sources (permission `datasource:*`). |
| `ctx.agent`, `ctx.events`, `ctx.points`, `ctx.time`, `ctx.help`, `ctx.notify`, `ctx.alerts`, `ctx.log` | The agent sidebar, event topics, extension points, the shared time range, help topics, notifications, alerting, logging. |

The types are the documentation: `packages/sdk/src/index.ts`. The SDK host (`packages/sdk/src/host.ts`) also refuses calls the manifest does not allow before they leave the page, for example an `http:` host that is not listed or a write to an administrator route.

## 5. The shared kit

The shell serves **one** copy of `preact`, `preact/hooks`, `preact/jsx-runtime` and the `@nebula/ui` kit (`@nebula/ui`, `/data`, `/charts`, `/palette`, `/viz`) as content hashed files, and maps them to every extension through the import map. So an extension imports them like normal packages and its bundle holds only its own code:

```ts
import { Button, Card } from "@nebula/ui";
import { useState } from "preact/hooks";
```

`scripts/build.mjs ext <dir>` marks those imports external; `tests/ext/sharedkit.test.mjs` fails if any first-party bundle carries its own copy again. An extension that must be self contained builds with `--bundle-kit` (about 25 KB gzip more); give it `web.bundledEntry` and `engines.ui` to fall back to it when the kit version does not match. Rendering stays isolated: your page is in a closed shadow root, your styles cannot leak out and the shell's cannot leak in, only the `--nb-*` tokens pass through ([docs/THEMING.md](THEMING.md), [docs/ISOLATION.md](ISOLATION.md)).

## 6. A server side part

Some work cannot live in the browser (a background computation, an outbound call with a secret). An extension can ship a **WASM** module that the core runs in a sandbox: a memory and time limit, no filesystem, outbound calls only to the `http:<host>` entries of its manifest, and storage through the host. Routes appear under `/v1/x/<extension-id>/...`, authenticated and permission checked by the core.

```json
"server": { "wasm": "server/ext.wasm", "limits": { "memoryMb": 32, "timeoutMs": 2000 } }
```

The server refuses a manifest whose limits are above its ceilings at install (by default 256 MB of memory, 30 s per call, 32 calls at once and 4096 KB per response; the operator sets `wasm.max_memory_mb`, `wasm.max_timeout`, `wasm.max_concurrent` and `wasm.max_response_kb`). Ask for what the extension needs: the message names the limit that is too high, and nothing is lowered for you. Outbound calls from the part (`http.fetch`) go through the same network guard as every connector: a name that resolves to a private, loopback, metadata or transition address (NAT64, 6to4) is refused when it is dialled, and redirects are never followed.

`extensions/hello-ext/server/` is the smallest real one (Go, `GOOS=wasip1`; `server/build.sh` builds `ext.wasm`; it echoes a body, counts in storage and shows the host refusing an unlisted host). The sandbox rules are in [docs/ISOLATION.md](ISOLATION.md) and the wasm host in `core/server/wasmhost`.

## 7. Build, sign, install

From the repository checkout, with the example built (`nebula` is the binary from [docs/GETTING-STARTED.md](GETTING-STARTED.md), `bin/nebula` after `make build`):

```bash
nebula ext keygen --out acme
nebula ext pack docs/examples/hello-extension --key acme.key --out hello.nebulaext
nebula ext verify hello.nebulaext --trust acme.pub
nebula ext scan docs/examples/hello-extension
```

```
key id EC900B28C8BCC673
public key RWRzxrzIKAuQ7DWsHURSkUReSAw2R7di+Iim9O43CTsJmQc5bbqLohIT
hello.nebulaext  3390 bytes  sha256 ab6d68395cef97a7a6b762e28c9d12802e9f826b6c54d1e9a4ed34783160e5a9  (6 files)
hello.nebulaext.minisig  signed by key EC900B28C8BCC673
ok  acme.hello-guide@0.1.0  6 files  sha256 ab6d68395cef97a7a6b762e28c9d12802e9f826b6c54d1e9a4ed34783160e5a9
signature ok  key EC900B28C8BCC673
nebula-secscan  rules 1.24c87ace6b  target docs/examples/hello-extension  4 files

0 critical, 0 high, 0 medium, 1 low, 2 info; 0 allowlisted
```

`pack` validates first (nothing is packed from a directory that has problems), then makes a deterministic `.nebulaext` (the same inputs always give the same bytes) and, with `--key`, a minisign signature `hello.nebulaext.minisig` beside it. Signing is also a command of its own, for a key that lives on another machine than the build:

```bash
nebula ext sign hello.nebulaext --key acme.key
NEBULA_SIGN_KEY="$(cat acme.key)" nebula ext sign hello.nebulaext
```

```
hello.nebulaext.minisig  signed acme.hello-guide@0.1.0 with key EC900B28C8BCC673
```

The key is read from a file that only you can read (a key file that group or others can read is refused, with the `chmod 600` to run) or from `NEBULA_SIGN_KEY`; it is never printed, and a text that is not a key is refused without being shown. To send the package to a server for review, `nebula ext publish` (a dry run unless you add `--yes`):

```bash
NEBULA_TOKEN=$TOKEN nebula ext publish hello.nebulaext --to https://nebula.example.com
NEBULA_TOKEN=$TOKEN nebula ext publish hello.nebulaext --to https://nebula.example.com --yes
```

```
acme.hello-guide@0.1.0  3390 bytes  sha256 ab6d68395cef97a7  signature=true
  to https://nebula.example.com/v1/extensions/upload
  token from NEBULA_TOKEN: set
dry run: nothing was sent. Add --yes to publish.
```

`publish` sends to the server's upload registry (the same call as `nebula ext upload`); the package waits for an administrator to approve it. It refuses an unsigned package unless you pass `--unsigned`, and it will not send the token over plain `http` to anything but a loopback address. The token comes from `NEBULA_TOKEN`, never from a flag, and is never printed. Publishing to the Extension Center ([docs/EXTENSION-CENTER.md](EXTENSION-CENTER.md)) is not part of this command yet. `scan` is the static security scan every package passes at install ([docs/SECURITY-SCANNING.md](SECURITY-SCANNING.md)).

An administrator trusts the publisher's public key once, then installs the signed package and approves it. `$TOKEN` is an admin API token ([docs/API-GUIDE.md](API-GUIDE.md#2-sessions-and-tokens)):

```bash
curl -s -X POST http://localhost:8210/v1/store/trust -H "Authorization: Bearer $TOKEN" \
  -H 'content-type: application/json' -d '{"publicKey":"RWRzxrzIKAuQ7DWsHURSkUReSAw2R7di+Iim9O43CTsJmQc5bbqLohIT","label":"acme"}'
NEBULA_TOKEN=$TOKEN nebula ext install --server http://localhost:8210 --file hello.nebulaext --sig hello.nebulaext.minisig --grant kv
curl -s -X PATCH http://localhost:8210/v1/extensions/acme.hello-guide -H "Authorization: Bearer $TOKEN" \
  -H 'content-type: application/json' -d '{"policy":"default-on","grantPermissions":["kv"]}'
```

```
acme.hello-guide@0.1.0  sha256 ab6d68395cef97a7  signed=true  permissions=[kv]
installed acme.hello-guide@0.1.0 from upload (starts blocked: approve it to let users enable it)
```

The `PATCH` answers `"state":"enabled"`, and the next page load lists the extension in the import map and the navigation. An unsigned package installs only when the operator started the server with `--allow-unsigned` and the tenant policy allows it (`PUT /v1/store/policy`); a `.minisig` file next to the package is always checked. For catalogs, registries and the Extension Center that publish and review packages see [docs/EXTENSION-SOURCES.md](EXTENSION-SOURCES.md) and [docs/EXTENSION-CENTER.md](EXTENSION-CENTER.md).

While you develop an extension of your own, `nebula ext dev` (above) serves it from a local server; for work on Nebula itself, `nebula dev` rebuilds and reloads on every file change with development tokens on loopback ([docs/DEV-AND-TEST.md](DEV-AND-TEST.md)).

## 8. Testing

`@nebula/testkit` (`packages/testkit`) starts a real server, installs and approves your extension, signs in as each role, opens the page in a browser and runs the **conformance checks**: the manifest validates, the permissions are the fewest needed, the bundle is within its budget, the page does not leak styles or touch the shell (isolation), there are no serious accessibility findings, the commands it offers take no secrets, there are no console errors, and uninstalling leaves nothing behind. The example has its run script:

```js file=docs/examples/hello-extension/test/conformance.mjs
// Conformance checks of @nebula/testkit on the example: the manifest, the permissions, the bundle size, the page in a real browser
// (accessibility, isolation), the commands it offers, and that uninstalling leaves nothing behind. Run from the repository root:
//   node scripts/build.mjs ext docs/examples/hello-extension && node docs/examples/hello-extension/test/conformance.mjs
import { runConformance } from "../../../../packages/testkit/src/index.mjs";
import { fileURLToPath } from "node:url";
import { dirname, resolve } from "node:path";

const dir = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const results = await runConformance({ dir, route: "/hello-guide", a11y: { failOn: ["serious", "critical"] } });
for (const r of results) console.log(`${r.ok ? (r.skipped ? "skip" : "ok  ") : "FAIL"} ${r.check}${r.errors?.length ? ": " + r.errors.join("; ") : ""}`);
process.exit(results.every((r) => r.ok || r.skipped) ? 0 : 1);
```

```
ok   manifest
ok   permissions
ok   bundle-size
ok   isolation
ok   a11y
ok   commands
ok   no-secrets-in-commands
ok   no-console-errors
ok   uninstall-cleanup
```

It needs Chromium for Playwright (the same browser the repository's UI tests use). The same checks run for an extension outside the repository when `@nebula/testkit` and `playwright-core` are installed next to it (`nebula ext test` calls them). The kit also gives you the pieces to write your own tests: `startServer`, `loginAs`, `installAndApprove`, `openExtension`, `runCommand`, `runAgent` and a scripted model (`script`) for agent flows, plus the scheduler, notification and detector conformance helpers. The repository's own extension tests (`tests/ext/`, `tests/ui/`) show how they are used.

## 9. Rules that keep it safe

- Ask for the fewest permissions; an extension that asks for `datasource:*` or `http:*` gets read as one that wants everything.
- Never put a secret in a command input, a log line or a stored value; secrets belong to the vault and to `secret:<name>`.
- Text from the data, the agent or another user is text: set `textContent`, never `innerHTML`.
- Do not reach outside your shadow root, and do not add styles to the page head.
- Agent actions that change something must wait for a click. Only list an action in `contributes.agent.safeActions` when it is read only; the install review shows the list to the administrator.
- Keep the bundle small: tests under `tests/ext/size.test.mjs` hold the first-party budgets, and the conformance check holds yours.
