# Nebula

[![ci](https://github.com/seraphjiang/nebula/actions/workflows/ci.yml/badge.svg)](https://github.com/seraphjiang/nebula/actions/workflows/ci.yml)
[![tests](https://seraphjiang.github.io/nebula/badges/tests.svg)](https://seraphjiang.github.io/nebula/)
[![coverage](https://seraphjiang.github.io/nebula/badges/coverage.svg)](https://seraphjiang.github.io/nebula/)
[![perf budgets](https://seraphjiang.github.io/nebula/badges/perf.svg)](https://seraphjiang.github.io/nebula/perf.html)


Requirements: [docs/REQUIREMENTS.md](docs/REQUIREMENTS.md).

Lightweight, extension-first platform for visualization, analytics, observability and search over agentic systems. The core only runs and manages extensions. Features ship as extensions loaded at runtime, with no core rebuild. See [docs/PLAN.md](docs/PLAN.md).

Status: M0 (design and public contracts). See docs/PLAN.md, docs/INTERFACES.md, docs/DEV-AND-TEST.md. Run `npm install && npm test`.

CI and public results: [docs/CI.md](docs/CI.md). Performance and load tests: [docs/PERF.md](docs/PERF.md) (`npm run perf:smoke`).
Developer tools extension (requests, commands, page context, performance, config, theme): [docs/DEVTOOLS.md](docs/DEVTOOLS.md).

## License

Apache License 2.0, see [LICENSE](LICENSE).
