# Nebula

[![ci](https://github.com/seraphjiang/nebula/actions/workflows/ci.yml/badge.svg)](https://github.com/seraphjiang/nebula/actions/workflows/ci.yml)
[![tests](https://seraphjiang.github.io/nebula/badges/tests.svg)](https://seraphjiang.github.io/nebula/)
[![coverage](https://seraphjiang.github.io/nebula/badges/coverage.svg)](https://seraphjiang.github.io/nebula/)
[![perf budgets](https://seraphjiang.github.io/nebula/badges/perf.svg)](https://seraphjiang.github.io/nebula/perf.html)


Requirements: [docs/REQUIREMENTS.md](docs/REQUIREMENTS.md).

Lightweight, extension-first platform for visualization, analytics, observability and search over agentic systems. The core only runs and manages extensions. Features ship as extensions loaded at runtime, with no core rebuild. See [docs/PLAN.md](docs/PLAN.md).

Status: M0 (design and public contracts). See docs/PLAN.md, docs/INTERFACES.md, docs/DEV-AND-TEST.md. Run `npm install && npm test`.

CI and public results: [docs/CI.md](docs/CI.md). Performance and load tests: [docs/PERF.md](docs/PERF.md) (`npm run perf:smoke`).
Start here: [docs/GETTING-STARTED.md](docs/GETTING-STARTED.md) (install, first run, first query and dashboard), [docs/EXTENSION-GUIDE.md](docs/EXTENSION-GUIDE.md) (write, test, sign and install an extension) and [docs/API-GUIDE.md](docs/API-GUIDE.md) (authentication, tokens, errors, pagination, rate limits).
Developer tools extension (requests, commands, page context, performance, config, theme): [docs/DEVTOOLS.md](docs/DEVTOOLS.md).

## Architecture

Diagrams made with [Archify](https://github.com/tt-a1i/archify) (Apache-2.0) from typed JSON sources in `docs/diagrams/src/`. Each diagram is a looping animation here (the static SVG shows instead when you prefer reduced motion) and links to its live interactive version on [GitHub Pages](https://seraphjiang.github.io/nebula/diagrams/) (all seven on one page, light and dark, hover and focus); the raw single-file HTML and PNG fallbacks are in `docs/diagrams/`. How to rebuild them: [docs/diagrams/README.md](docs/diagrams/README.md).

### 1. System architecture

<a href="https://seraphjiang.github.io/nebula/diagrams/#h-01-system"><picture><source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="docs/diagrams/img/01-system-dark.svg"><source media="(prefers-reduced-motion: reduce)" srcset="docs/diagrams/img/01-system-light.svg"><source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/img/01-system-dark.webp"><img alt="System architecture: Browser shell, core server, stores, extension host, datasources, agent gateway and the sandbox origin." src="docs/diagrams/img/01-system-light.webp"></picture></a>

*Browser shell, core server, stores, extension host, datasources, agent gateway and the sandbox origin.* [Open the live diagram](https://seraphjiang.github.io/nebula/diagrams/#h-01-system), [interactive HTML](docs/diagrams/01-system.html), [static PNG](docs/diagrams/img/01-system-light.png), [source](docs/diagrams/src/01-system.json).

The browser shell talks to one Go core server over REST and MCP. Inside the core, every call is checked by authentication and authorization, state lives in per-module SQLite files, a vault and a hash-chained audit store, and extensions are installed and run by the extension host (web code in the browser, server code in a WASM host). Connectors reach datasources through a network guard, and the agent gateway reaches model providers only after redaction.

### 2. Data flow: a query from the UI

<a href="https://seraphjiang.github.io/nebula/diagrams/#h-02-dataflow-query"><picture><source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="docs/diagrams/img/02-dataflow-query-dark.svg"><source media="(prefers-reduced-motion: reduce)" srcset="docs/diagrams/img/02-dataflow-query-light.svg"><source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/img/02-dataflow-query-dark.webp"><img alt="Data flow: a query from the UI: One query from the browser to a datasource and back, with the places it can be refused." src="docs/diagrams/img/02-dataflow-query-light.webp"></picture></a>

*One query from the browser to a datasource and back, with the places it can be refused.* [Open the live diagram](https://seraphjiang.github.io/nebula/diagrams/#h-02-dataflow-query), [interactive HTML](docs/diagrams/02-dataflow-query.html), [static PNG](docs/diagrams/img/02-dataflow-query-light.png), [source](docs/diagrams/src/02-dataflow-query.json).

A query request is authenticated, then authorized for the query scope and the datasource, then its text is validated for the chosen language. The connector reads the datasource secret from the vault, dials only addresses the operator allows, and returns a typed frame that the API sends back. The secret never leaves the server and the tenant always comes from the credential.

### 3. Data flow: extension install and admission

<a href="https://seraphjiang.github.io/nebula/diagrams/#h-03-dataflow-install"><picture><source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="docs/diagrams/img/03-dataflow-install-dark.svg"><source media="(prefers-reduced-motion: reduce)" srcset="docs/diagrams/img/03-dataflow-install-light.svg"><source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/img/03-dataflow-install-dark.webp"><img alt="Data flow: extension install and admission: From choosing an extension to it appearing on the next page load, with the three refusal points." src="docs/diagrams/img/03-dataflow-install-light.webp"></picture></a>

*From choosing an extension to it appearing on the next page load, with the three refusal points.* [Open the live diagram](https://seraphjiang.github.io/nebula/diagrams/#h-03-dataflow-install), [interactive HTML](docs/diagrams/03-dataflow-install.html), [static PNG](docs/diagrams/img/03-dataflow-install-light.png), [source](docs/diagrams/src/03-dataflow-install.json).

A package is fetched from a source, its digest and signature are verified, and its code is scanned before anything is stored. The dependency plan is shown to an administrator, who approves the permissions and the plan. Only then is the package stored and enabled for the tenant, and the next page load lists it in the import map.

### 4. Interface dependencies

<a href="https://seraphjiang.github.io/nebula/diagrams/#h-04-interfaces"><picture><source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="docs/diagrams/img/04-interfaces-dark.svg"><source media="(prefers-reduced-motion: reduce)" srcset="docs/diagrams/img/04-interfaces-light.svg"><source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/img/04-interfaces-dark.webp"><img alt="Interface dependencies: The public interfaces and which one is derived from or built on which." src="docs/diagrams/img/04-interfaces-light.webp"></picture></a>

*The public interfaces and which one is derived from or built on which.* [Open the live diagram](https://seraphjiang.github.io/nebula/diagrams/#h-04-interfaces), [interactive HTML](docs/diagrams/04-interfaces.html), [static PNG](docs/diagrams/img/04-interfaces-light.png), [source](docs/diagrams/src/04-interfaces.json).

The OpenAPI file is the single source for the REST routes, scopes and MCP tools. Extension authors build against the manifest schema, the SDK context and the UI kit, and reach the server only through the same REST surface. First-party extensions use these interfaces exactly like third parties; Go-side seams (modules, connectors, sources, query languages) add behavior without editing the server.

### 5. Security design and interfaces

<a href="https://seraphjiang.github.io/nebula/diagrams/#h-05-security"><picture><source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="docs/diagrams/img/05-security-dark.svg"><source media="(prefers-reduced-motion: reduce)" srcset="docs/diagrams/img/05-security-light.svg"><source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/img/05-security-dark.webp"><img alt="Security design and interfaces: Trust boundaries, authentication, policy engine and sharing, security levels, admission, sandbox tokens, redaction and audit." src="docs/diagrams/img/05-security-light.webp"></picture></a>

*Trust boundaries, authentication, policy engine and sharing, security levels, admission, sandbox tokens, redaction and audit.* [Open the live diagram](https://seraphjiang.github.io/nebula/diagrams/#h-05-security), [interactive HTML](docs/diagrams/05-security.html), [static PNG](docs/diagrams/img/05-security-light.png), [source](docs/diagrams/src/05-security.json).

Every request is authenticated into a principal and tenant, then decided by one policy engine (credential ceiling, type gate, roles, owner, grants, deny by default) under the floors of the site security level, which can only be raised. Third-party browser code runs in a sandboxed frame with no network and gets only an extension-bound token for storage. Extensions are admitted by signature, scan and level check, outbound calls pass a network guard, model calls pass a redaction step, and decisions and changes are written to an append-only audit chain.

### 6. Micro-frontend framework

<a href="https://seraphjiang.github.io/nebula/diagrams/#h-06-microfrontend"><picture><source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="docs/diagrams/img/06-microfrontend-dark.svg"><source media="(prefers-reduced-motion: reduce)" srcset="docs/diagrams/img/06-microfrontend-light.svg"><source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/img/06-microfrontend-dark.webp"><img alt="Micro-frontend framework: How the shell boots, builds the import map, and mounts each extension into a closed shadow root." src="docs/diagrams/img/06-microfrontend-light.webp"></picture></a>

*How the shell boots, builds the import map, and mounts each extension into a closed shadow root.* [Open the live diagram](https://seraphjiang.github.io/nebula/diagrams/#h-06-microfrontend), [interactive HTML](docs/diagrams/06-microfrontend.html), [static PNG](docs/diagrams/img/06-microfrontend-light.png), [source](docs/diagrams/src/06-microfrontend.json).

A boot script freezes built-ins, fetches the list of enabled extensions and builds an import map with the shared packages and one entry per extension. The shell mounts each extension into its own closed shadow root and hands it an SDK context. A strict page policy limits requests to the same origin, and third-party visualization packs are routed to a sandboxed frame instead.

### 7. Extension framework

<a href="https://seraphjiang.github.io/nebula/diagrams/#h-07-extension-framework"><picture><source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="docs/diagrams/img/07-extension-framework-dark.svg"><source media="(prefers-reduced-motion: reduce)" srcset="docs/diagrams/img/07-extension-framework-light.svg"><source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/img/07-extension-framework-dark.webp"><img alt="Extension framework: Authoring, sources, admission, dependency planning, per-tenant state and the runtimes extensions run in." src="docs/diagrams/img/07-extension-framework-light.webp"></picture></a>

*Authoring, sources, admission, dependency planning, per-tenant state and the runtimes extensions run in.* [Open the live diagram](https://seraphjiang.github.io/nebula/diagrams/#h-07-extension-framework), [interactive HTML](docs/diagrams/07-extension-framework.html), [static PNG](docs/diagrams/img/07-extension-framework-light.png), [source](docs/diagrams/src/07-extension-framework.json).

An extension is a package with a manifest that declares what it contributes, what it may do and what it depends on. Packages come from catalogs, directories, uploads or registries, are admitted and planned, and are approved by an administrator before they run. Once enabled they contribute pages, commands, datasource types, visualizations and tools, and run in the shell realm, a sandbox frame or a WASM host depending on the kind and trust.

## License

Apache License 2.0, see [LICENSE](LICENSE).
