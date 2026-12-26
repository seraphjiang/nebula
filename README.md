# Nebula

[![ci](https://github.com/OWNER/REPO/actions/workflows/ci.yml/badge.svg)](https://github.com/OWNER/REPO/actions/workflows/ci.yml)
[![tests](https://OWNER.github.io/REPO/badges/tests.svg)](https://OWNER.github.io/REPO/)
[![coverage](https://OWNER.github.io/REPO/badges/coverage.svg)](https://OWNER.github.io/REPO/)
[![perf budgets](https://OWNER.github.io/REPO/badges/perf.svg)](https://OWNER.github.io/REPO/perf.html)

<!-- OWNER and REPO are placeholders, see docs/CI.md -->

Requirements: [docs/REQUIREMENTS.md](docs/REQUIREMENTS.md).

Lightweight, extension-first platform for visualization, analytics, observability and search over agentic systems. The core only runs and manages extensions. Features ship as extensions loaded at runtime, with no core rebuild. See [docs/PLAN.md](docs/PLAN.md).

Status: M0 (design and public contracts). See docs/PLAN.md, docs/INTERFACES.md, docs/DEV-AND-TEST.md. Run `npm install && npm test`.

CI and public results: [docs/CI.md](docs/CI.md). Performance and load tests: [docs/PERF.md](docs/PERF.md) (`npm run perf:smoke`).

## License

Apache License 2.0, see [LICENSE](LICENSE).
