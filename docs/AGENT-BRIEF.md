# Brief for parallel build agents

Nebula = rebuild of OpenSearch Dashboards for the agentic world. Read `README.md`, `docs/PLAN.md`, `docs/INTERFACES.md`, `docs/REQUIREMENTS.md` first (10 min), then your area in `docs/BACKLOG.md`.
Go 1.27 backend (`core/server/...`), TypeScript frontend, `api/openapi.yaml` is the single source of truth (REST, scopes, MCP tools derive from it).

## Rules
1. Work only in your own git worktree/branch. Do not edit `docs/BACKLOG.md` (the coordinator does). Report branch name + final commit hash.
2. Put new code in NEW files/packages. Seams already exist:
   - `httpapi.Module{Name, Handlers (operationId -> Handler), Routes, Authenticators}` in `core/server/httpapi/module.go`. Add your operations to `api/openapi.yaml` ONLY at your marker (`# >>> paths:<area>` and `# >>> schemas:<area>`). Every new operation needs `x-nebula-scope`, `x-nebula-mcp` where an agent should call it, `Idempotency-Key`/`dryRun` on writes, error shape `apierr`. Remove your ops from `httpapi.Planned` only if listed; do not edit other areas' entries.
   - `cmd/nebula/modules.go`: register a serve module from an `init()` in your own `cmd/nebula/wire_<area>.go` (add flags + build your `httpapi.Module`).
   - `store.OpenModuleDB(dir, name, migrations)` gives your module its own SQLite file with migrations. Do not touch the core `ext`/`user_pref` tables.
   - `core/server/connector` defines the data-source connector interface and registry.
   - Tenant isolation: always take tenant from `tenant.PrincipalFrom(ctx)`, never from request input. Add a cross-tenant test for anything stored.
3. Tests are mandatory and must be real (no assert-true tests). Run `go vet ./...`, `gofmt -l .` (must be empty) and `npm test` before your final commit; fix everything red. If `node_modules` is missing in your worktree: `ln -s <main-checkout>/node_modules node_modules`. Prove important guards with a quick mutation (break the guard, see the test fail, restore).
4. Never commit when the suite is red. Commit message: `<TASK-ID> short summary` + trailer `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`. Several commits are fine.
5. Safety: never print or commit secrets. Do not touch the neighbouring host-app checkout. Do not kill or restart any process you did not start (port 8210 Nebula and 8200 host-app are NOT yours). Only use ephemeral loopback ports for your own tests and stop them. No systemd units, no cron, no installing system packages, no pip into other projects' venvs. No network calls to real third-party services in tests: use httptest fakes. Never bind anything but 127.0.0.1.
6. Do not add new Go dependencies without need; if you do, keep them pure Go (no cgo) and run `go mod tidy`.
7. Final reply (short): what is built, files, how it is tested, anything left undone or any contract change other areas must know about, branch + commit hash.
8. Keep `AGENTS.md` (repo root) accurate: every change that touches architecture, commands, npm scripts, directory layout or conventions must update `AGENTS.md` in the same commit. `tests/unit/agents-doc.test.mjs` fails when it names a path or npm script that does not exist.
