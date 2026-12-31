# Getting started

From nothing to a signed-in admin, a data source, a first query and a first dashboard. Every command below was run against a real server built from this repository (version `0.1.0-dev`); the outputs shown are what it printed. `tests/unit/docs-guides.test.mjs` checks that the npm scripts, `nebula` subcommands and flags, API routes and UI labels these guides mention still exist.

Contents: [1. Get the binary](#1-get-the-binary) · [2. First run and the setup token](#2-first-run-and-the-setup-token) · [3. Sign in](#3-sign-in) · [4. Turn on the first extensions](#4-turn-on-the-first-extensions) · [5. Add a data source](#5-add-a-data-source) · [6. Run a first query](#6-run-a-first-query) · [7. Build a first dashboard](#7-build-a-first-dashboard) · [Where next](#where-next)

## 1. Get the binary

Nebula is one static Go binary. The browser shell is embedded in it, so build the shell first.

From a checkout (needs Go and Node.js):

```bash
npm install
npm run build:shell
make build
bin/nebula version
```

`make build` writes `bin/nebula` (static, `CGO_ENABLED=0`, no VCS stamping; `make dist` cross-builds the core, all-in-one and Extension Center pack distributions with `SHA256SUMS`, `docs/RELEASING.md`). `bin/nebula version` prints `nebula 0.1.0`.

First-party extensions (data sources, Explorer, Dashboards, and so on) are built separately and live in `extensions/`:

```bash
npm run build:ext
```

With Docker (a distroless, non-root image; the Makefile and `docker-compose.yml` are the source of truth, these two commands were not re-run when this page was written):

```bash
make compose-init
docker compose up --build
```

`make compose-init` creates `./data` and `./secrets/tokens.json` (mode 0600, one random admin token that is never printed). The compose file publishes port 8210 on host loopback only and starts `serve --tokens-file`, so the first-run setup below does not apply to it: you sign in to the API with the token in `secrets/tokens.json`. See [docs/AWS.md](AWS.md) and [docs/HOSTING.md](HOSTING.md) before exposing a server to a network.

## 2. First run and the setup token

Start the server with its own login (`--auth`), a database file, and the extensions directory:

```bash
bin/nebula serve --auth --auth-insecure-cookies --allow-unsigned --db ./nebula.db --extensions ./extensions
```

- `--auth` turns on the identity module: local accounts, sessions, roles and API tokens.
- `--auth-insecure-cookies` drops the `Secure` cookie flag so sign-in works over plain `http://localhost`. Use it on loopback only; behind TLS leave it out.
- `--allow-unsigned` lets an administrator install the unsigned extensions of a source checkout. A release build installs signed packages and does not need it ([docs/EXTENSION-SOURCES.md](EXTENSION-SOURCES.md)).
- `--db` is the SQLite file. Without it everything lives in memory and is lost on restart.

The server listens on `127.0.0.1:8210` by default (`--addr` changes it; `NEBULA_ADDR` too). When no user exists it prints a one time setup token:

```
nebula: first-run setup. No users exist. Create the admin with:
  POST /auth/setup  {"token":"<setup-token-printed-at-start>","username":"...","password":"..."}
  The token is valid once and only until this process stops.
```

Check that it is up:

```bash
curl -s http://localhost:8210/healthz
```

```
{"status":"ok"}
```

`bin/nebula healthcheck` does the same from the binary (the Docker image uses it). Every setting is a flag, an environment variable or a key in a config file: [docs/CONFIG.md](CONFIG.md), and `bin/nebula config show` prints the effective values.

## 3. Sign in

Open `http://localhost:8210`. A server with no users shows the first-run setup page: enter the **Setup token** from the log, choose a username and a password, and you are the first administrator of the first tenant (`default`).

The same step from a terminal:

```bash
curl -s -X POST http://localhost:8210/auth/setup -H 'content-type: application/json' \
  -d '{"token":"<the setup token>","username":"admin","password":"correct-horse-battery-1"}'
```

```
{"id":"u_dd24255ac3d0c140","roles":["admin"],"username":"admin"}
```

The token works once. Sign in at the same address (browser) or with `POST /auth/login`; the API guide shows the session and the CSRF header ([docs/API-GUIDE.md](API-GUIDE.md#2-sessions-and-tokens)).

## 4. Turn on the first extensions

The core only runs extensions; everything you see in the shell is one. A fresh server has none switched on. In the shell open **Store** (administrator), choose an extension, review the permissions it asks for, and approve it. The three you need for the rest of this page are **Data sources**, **Explorer** and **Dashboards**.

The same from the API, as an administrator token in `$TOKEN` ([docs/API-GUIDE.md](API-GUIDE.md#2-sessions-and-tokens) shows how to create one):

```bash
curl -s -X PUT http://localhost:8210/v1/store/policy -H "Authorization: Bearer $TOKEN" \
  -H 'content-type: application/json' -d '{"allowUnsigned":true}'
curl -s -X POST http://localhost:8210/v1/extensions -H "Authorization: Bearer $TOKEN" \
  -H 'content-type: application/json' -d '{"id":"nebula.datasources","allowUnsigned":true}'
curl -s -X PATCH http://localhost:8210/v1/extensions/nebula.datasources -H "Authorization: Bearer $TOKEN" \
  -H 'content-type: application/json' -d '{"policy":"default-on","grantPermissions":["agent:contribute"]}'
```

`PUT /v1/store/policy` is the tenant switch for unsigned packages (it only works when the operator allowed it with `--allow-unsigned`). The install starts **blocked**; the `PATCH` is the approval: it sets who can use the extension (`default-on` means everyone) and grants exactly the permissions it declared in its manifest. Repeat the last two calls for `nebula.explorer` (permissions `datasource:*`, `kv`, `journey:emit`, `agent:contribute`) and `nebula.dashboards` (`datasource:*`, `kv`, `access:share`, `journey:emit`). The next page load lists them in the navigation. What each permission means: [docs/AUTHORIZATION.md](AUTHORIZATION.md).

## 5. Add a data source

In the shell open **Data sources** and choose **Add a data source**. Pick a type, give it a name, fill in the address and credential, and use the connectivity test. Secrets go into the vault and are never shown again.

For a first look without any external system, the built-in `static` type returns generated data:

```bash
curl -s -X POST http://localhost:8210/v1/datasources -H "Authorization: Bearer $TOKEN" \
  -H 'content-type: application/json' -d '{"name":"demo","type":"static"}'
```

```
{"id":"ds_486e064479db5f03","name":"demo","type":"static","capabilities":["query","test"],"queryLanguages":[],"default":true,"config":{},"createdAt":"2026-12-30T04:53:49Z"}
```

`POST /v1/datasources/{id}/test` answers `{"ok":true}`. Real systems come as connectors: OpenSearch (PPL and SQL), Prometheus (PromQL), ClickHouse, CloudWatch, Datadog and S3. Outbound calls only reach addresses the operator allows ([docs/CONFIG.md](CONFIG.md), `connectors.*`).

## 6. Run a first query

In **Explorer** choose the data source, write a query and press **Run** (Ctrl or Cmd + Enter). From the API the same query is one call. A token only sees the data sources on its own allowlist, so use one that lists yours (`$QUERY_TOKEN`, created as in the API guide with `"datasources":["ds_486e064479db5f03"]`):

```bash
curl -s -X POST http://localhost:8210/v1/datasources/ds_486e064479db5f03/query \
  -H "Authorization: Bearer $QUERY_TOKEN" -H 'content-type: application/json' \
  -d '{"query":{"mode":"generate","rows":3}}'
```

```
{"frames":[{"name":"series","fields":[{"name":"time","type":"time"},{"name":"value","type":"number","labels":{"series":"demo"}}],"values":[["2026-01-01T00:00:00Z","2026-01-01T00:01:00Z","2026-01-01T00:02:00Z"],[10,17,24]],"meta":{"executedQuery":"generate rows=3"}}]}
```

The answer is typed frames (a table, a time series or a trace), always read only, row capped and cost limited. For PPL, PromQL and SQL data sources `POST /v1/query` takes `{"datasource": "...", "language": "ppl", "text": "..."}` and `GET /v1/query-languages` lists the languages. Details: [docs/QUERY-ENGINE.md](QUERY-ENGINE.md) and [docs/EXPLORER.md](EXPLORER.md).

## 7. Build a first dashboard

In **Dashboards** choose **New dashboard**, then **Add panel**: pick a data source and a visualization, write the query, check the live preview and save. Panels share one time range; the layout can be edited with the keyboard. Dashboards can be shared with people and groups, exported and imported as JSON, and started from a template ([docs/VISUALIZATIONS.md](VISUALIZATIONS.md), [docs/SHARING.md](SHARING.md), [docs/SAMPLE-DATA.md](SAMPLE-DATA.md)).

## Where next

- Write an extension: [docs/EXTENSION-GUIDE.md](EXTENSION-GUIDE.md).
- Script against the API: [docs/API-GUIDE.md](API-GUIDE.md); the contract is [api/openapi.yaml](../api/openapi.yaml), also served at `/openapi.json`.
- Develop on Nebula itself with live rebuilds: `bin/nebula dev` ([docs/DEV-AND-TEST.md](DEV-AND-TEST.md)).
- Run it for real: [docs/HOSTING.md](HOSTING.md), [docs/AWS.md](AWS.md), [docs/SECURITY-LEVELS.md](SECURITY-LEVELS.md).
