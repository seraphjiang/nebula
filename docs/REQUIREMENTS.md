# Nebula: requirements (initial doc)

Source of truth for what was asked. Everything you shared is here, first as structured requirements and then verbatim in the appendix. Design responses live in [PLAN.md](PLAN.md), [INTERFACES.md](INTERFACES.md) and [DEV-AND-TEST.md](DEV-AND-TEST.md). Items marked *(assumption)* are mine and still need your confirmation.

## 1. Vision
Rebuild OpenSearch Dashboards (OSD) under a new name, **Nebula**: a web app for **visualization, analytics, observability and search** for the **agentic world**. OSD's architecture is too old and too heavy.

## 2. Goals
1. **Very fast build.** Bundling is easy and close to the build, not a separate heavy step.
2. **Extensions without rebuilding the core.** An extension can be imported with no rebuild of the Nebula source and no re-bundle. (Today an OSD plugin must be rebuilt together with all of OSD and its dependencies.)
3. **Extension independence.** An extension has its own CSS, modules and dependencies, and must not impact the core or other extensions.
4. **Everything is an extension, like VS Code.** All key features are extensions. None of them are part of the core.
5. **AI-native backend.** Good, AI-friendly schemas and APIs. MCP support out of the box.
6. **AI-native frontend experience.**
7. **Extension app store.** An admin installs extensions. A consumer (user) enables approved extensions if they want to.
8. **Public interfaces from day 1,** with a good interface and API definition, for both build time and run time (the web API).
9. **Fully testable from day 1.** UI tests run local or remote, headless, with authentication.
10. **Dev server mode** with automatic change detection and rebuild of only what is needed, and a small gap between the dev and the distribution builds.
11. **Telemetry mode** for debugging, profiling and OpenTelemetry tracing, working on the actual running web app.

## 3. Core scope (platform capabilities only)
The core contains only the platform needed to run and manage extensions:
- Extension runtime: run, manage, install, enable
- Navigation (core navigation)
- Web sandbox
- Connect to data sources
- Manage credentials
- Integration with other web services
- Configure agents and MCP
- OAuth support
- Login out of the box

**Data sources to support:** OpenSearch, Prometheus, S3, CloudWatch, ClickHouse, Datadog.

## 4. Technical requirements
- Micro-frontend architecture.
- Support modern UI frameworks, for example shadcn.
- Backend language: Rust or Go. *(Decided: Go.)*
- Extensions load as prebuilt ES modules through import maps and a manifest. *(Decided.)*
- Extensions may have server-side code, sandboxed. *(Decided: WASM.)*
- Deployment: self-hosted, as a single binary or Docker image. *(Decided.)*
- Tenancy: multi-tenant with RBAC. *(Decided.)*
- Auth: local login, OIDC and OAuth, SAML later. *(Decided.)*
- Sample extensions in v1: Explore, Dashboards, Search. *(Decided.)*
- Eventually run in a **multi-tenant environment in AWS cloud for different customers**. You asked whether Go supports tenant isolation well. Answer: isolation comes from architecture (silo deployments, row-level security, per-tenant KMS keys, tenant in request context) and not from the language. See PLAN.md.

## 5. AI-native requirements
**Backend**
- AI-friendly schema and API: typed operations with JSON Schema, one definition that generates REST, OpenAPI and MCP.
- MCP server out of the box. Core can also use external MCP servers and agents.

**Frontend**
- The agent is a first-class UI user: copilot panel, command palette, "ask about this", view context shared with the agent, agent-callable UI actions, generative UI from a safe catalog, approvals.

## 6. Extension store
- Admin can install extensions.
- Users can enable approved extensions if they want.
- Further design: registries, signing, policies, revocation, audit (see PLAN.md).

## 7. Public interfaces (day 1)
- **Build time:** manifest, SDK, UI kit, CLI.
- **Run time:** REST API (OpenAPI), MCP, agent event stream.
- Both with good interface and API definitions.

## 8. Testing and development
- Test is key. Full testable test suite from day 1.
- All UI tests can run **locally or remotely**, in **headless mode**, and **with authentication**.
- **Dev server mode:** if any file changes (browser, extension or backend code), it decides automatically whether a rebuild is needed, which parts to rebuild, and assembles again.
- Dev compiled version and distribution version should differ as little as possible.
- Dev version supports a **telemetry mode** for debugging and **profiling**, and can enable **OpenTelemetry tracing**, for the actual running web app.

## 9. Open questions
- Is "Nebula" final? (Check for naming and trademark collisions.) *(open)*
- Language for server-side extension authors: TinyGo, Rust or AssemblyScript? *(open)*
- Dashboards: import OSD saved objects, or define a new format? *(open)*
- Go is not installed on the build box. *(blocking M1)*

## Appendix: your messages, verbatim
> let's do one project, i want to rebuild a new osd we should call different name for agentic world web app for visualzation, analaytic and obserabilty and search. osd achitecture is too older and heavy. we need to rebuild. make build very fast, and bundle easy and close to build. make extendsion could be import without rebuild osd source code. or without rebundle. (today, plugin need to rebuild with all osd and osd dependencies), plugig could have its own css/ module, dependiesn, but shoudl not impact osd. all he key feature will dedvelip as plugin/extesion like vs code. it should not be part of core osd. core osd only contains platform capaoblity to run manage extension. navigation core. web sanbox. connect to datasource, manage cresential , integration with other webserice, configure agent, mpc, suport oauth , support login out of box. support connect to opensarch , promisues, s3, clw, clienthose, datadog. the technical support micro-frontend, and support model ui framework e.g. shadcn, let's plan and create a local git repo, ask me any qusiton to plan

> Answers to my planning questions: stack = "Rust/Go backend + TS frontend"; extension loading = "Prebuilt ESM bundles + import maps + manifest"; server-side extensions = "Yes: sandboxed server-side extensions"; scope = "Single binary or Docker image, self-hosted", "Multi-tenant with RBAC", "Auth: OIDC/OAuth + local login, SAML later", "Include sample extensions: Explore, Dashboards, Search".

> build for ai native, e.g. provide all ai frienly good schema api. provide mcp support out of box. does go support tenant isolation well. we will eventual run in multille tenent evnironkent in aws cloud for differnt cx

> ai native backend, ai experience native on frontend

> we should be able to have extension app store. allow admin to isntall extension, allow consume/user to enable approved extension if they want.

> there should be public frontend interface for both buld time user, and run time webapi since day 1 with good interace and api definiton.

> from environment practice, test is key, we have full testable tset since daay. especially, all ui test could be run local or remote. test cuould be run i headless mode. it could support authenticaiton. there should be a dev server mode. if any file (browser, extension, backend code) it will automatica decinde if need to rebuild, which to rebuld and assumble again. the dev compiled version and distro version should be less differnce . dev version could support telemey mode, which support help debugging. and profiling. it could alos enable open telemetry trace. for actual web running.

> where is folder for project, have you created ? let's call it nebula , put all i shared into initial doc

### Added 2026-12-26: design decoupling, automation and AI context (verbatim)
> for design make sure, we could change the experience without impact logic. ealiser, make theme easy to decouple with core logic. every ui action could be automate without real ui input. but trigged by some playwright or browoswer mcp. make sure page provide context for ai to action as well test ai agent to action

Interpretation: (1) look and feel (themes, layout density, components' appearance) lives in a replaceable theme layer; swapping or editing a theme never touches logic or tests of behaviour. (2) Every UI action is available as a programmatic command (stable ids, typed inputs) so Playwright, a browser MCP server or the in-app agent can run it without clicking or typing into the real controls. (3) Each page publishes machine-readable context (what page this is, its state, the actions available now, their input schemas, and the data on screen) plus good semantic markup, so an AI can act without guessing. (4) There are tests where an AI agent (scripted model, and a real browser-MCP style loop) completes tasks using only that context and those commands.


## Data experience request (2026-12-26, verbatim)

> we need to support explorer, trace and metric, you could create local opensearch domain, prometheus, clickhosue and any other database storage to help to provide data to frontend. we need to support store credential to connect, so need to add key to encryt credetnial in storage. build all multiple datasource experience. . we need to support visualziation with ppl and promt ql support. these ideally each datasource type should be an new extensio, the interface should be part of core nebula.

Interpretation: a local dev data stack (OpenSearch, Prometheus, ClickHouse, plus others as useful) seeded with logs, traces and metrics; credentials stored encrypted with a managed key (envelope encryption, rotation); the core defines the datasource-type and query-language interfaces; each datasource type and each experience (Explorer for logs, Trace, Metrics) ships as an extension; PPL and PromQL (and SQL) query support with visualization.

## Layout request (2026-12-26, verbatim)

> negivate bar, could hide/expend. for the main page. it support left/right split, each session could be hide/expend and resize.

Interpretation: the navigation bar can be hidden and expanded; the main page supports a left/right split, and each pane (section) can be hidden, expanded and resized. Like all UI actions these are commands (see M2e), persisted per user, keyboard accessible, themable.

## Agent sidebar request (2026-12-26, verbatim)

> right side bar could be agent side bar. it could maxizme. agent core experienc should be part of code while many feature should define interface and extended by extension.

Interpretation: the right-hand sidebar is the agent sidebar; it can be maximized (and restored, hidden, resized like any pane, see M2f). The core agent experience (conversation, context, tool calls, approvals, history) ships in core; features are defined as interfaces (agent tools, context providers, message/result renderers, actions, slash commands, side-panel views) that extensions implement.

## Reference projects (2026-12-26, verbatim)

> take opensaerch-dashaords as referene(for feature, don't copy their legacy and heavy design if no good), do take vscode's hot extension/sandbox as reference. take grafana 's extension and any other opensource project as reference)

Interpretation: OpenSearch Dashboards is the feature reference (not its legacy or heavy design); VS Code is the reference for hot-loadable extensions and sandboxing (extension host, activation events, contribution points, workspace trust, webview isolation); Grafana is the reference for plugin and extension points (plugin types, app plugins, extension points/links, provisioning, plugin signing); other open-source projects (Backstage, Kibana, Perses, Jaeger UI, Superset, Headlamp, etc.) as useful. Tracked in docs/REFERENCES.md.

## Migration request (2026-12-26, verbatim)

> build a migraton tool that could migrate from splunk , or client house , promtheus and opensearch based on open telemetry schema. also support migate visualizaton, and query.

Interpretation: a migration tool (CLI and API, later an extension UI) that moves data from Splunk, ClickHouse, Prometheus and OpenSearch, normalised to the OpenTelemetry schema (logs, traces, metrics; semantic-convention field names); and migrates visualizations/dashboards and saved queries (SPL, PromQL, Lucene/DSL/PPL, ClickHouse SQL) into Nebula's formats and query languages, with a report of what could and could not be converted.

> these migration adn each type also are  extension

Interpretation (2026-12-26): the migration tool itself is an extension, and each migration source/target type (Splunk, ClickHouse, Prometheus, OpenSearch, and any later one) and each query/dashboard translator is its own extension too. The core defines only the interfaces (migration source, sink, translator, dashboard importer) and the engine seam, like datasource types and query languages.

## Extension sources and upload (2026-12-26, verbatim)

> for extension, it support load extension from local file. or specific s3 store. with menifihested file defined in file. admin user culd upload , it will upload to server (sndbox , version controled, or s3)

Interpretation: extensions can be installed from (1) a local file/package on the machine or uploaded by the admin through the UI/API, (2) a specific S3 store/bucket (a registry defined by a manifest/index file), and (3) the built-in catalog. The package carries its manifest. An admin upload lands in the server's extension storage: sandboxed, version-controlled (every version kept, rollback), or in S3 as the storage backend. Signing/trust, permissions review and dependency checks apply to every source.

## Core extensions are not bundled (2026-12-26, verbatim)

> if core extension is necesary to run all key feature, still manage code in our repo, but build and distribute will not bundle, it alaywas need to update. after server loaded.

Interpretation: extensions that the key features need (Explorer, Metrics, Trace, Dashboards, datasource types, ...) stay in this repo and are versioned with it, but the server binary/image does not embed them. They are built and distributed as separate signed packages, and the server installs and updates them after it has started, from a configured source (registry, S3, local directory). A fresh server is usable (shell, login, settings) and reports which required extensions are still being installed; updates keep arriving without a server release.

## Example data extension (2026-12-26, verbatim)

> great, could we create a example data extension, that could install open telemetry example data

Interpretation: an extension (like OSD's sample data) that an admin can use to install, refresh and remove OpenTelemetry example data (logs, traces, metrics for a small demo system) into a chosen datasource (OpenSearch, ClickHouse, Prometheus), so a new workspace has something to explore; clearly labelled, removable, idempotent, written only to an explicitly selected datasource.

## UX bar (2026-12-26, verbatim)

> dont' just create poc , raise the bar for ux. build most elegant ux you can , right now is not good enough.

Interpretation: production-grade, elegant UX across the shell and the first-party extensions (Explorer, Metrics, Trace, Settings, Home, sign-in): a coherent design language, polished typography, spacing and density, purposeful motion, excellent empty/loading/error states, keyboard-first flows with a command palette, responsive layouts, dark and light that both look designed, and visual QA by screenshot review. Proof-of-concept looks are not acceptable.

## UX flow and information design (2026-12-27, verbatim)

> im stll not happy about user experience both static (layout, density) and interaction how we design the ux flow. e.g. explorere, what are the main secsion. how we want to present data. how we want to simplify the user select and input. give default.

Interpretation: beyond visual polish, redesign the interaction model and information architecture per experience (starting with Explorer, then Metrics, Traces and the cross-signal flow): the few main sections and their order, how results are presented (what the eye lands on first, density), how selection and input are simplified (smart defaults, remembered choices, one primary action, progressive disclosure of advanced options), and the end-to-end flow from landing to first useful answer to the next question.

## Time range scope (2026-12-27, verbatim)

> not all page need time range, but could be resued component? how could we design a core extension? or we could it core module? or just core modle extension. ? rest of suggestion is good

Interpretation: time range is opt-in per page, built as a reusable component; the rest of the six X24 recommendations are accepted. Decision recorded in X24.0.

## Standing UX design review (2026-12-27, verbatim)

> we need add one more ux design review, that go through and explore every featurea, and evaluate static ux and cacluate information desity and naviaton effort, easy to find , easy to config easy to add data or easy to switch to correlate feature. if use it to improve feature. raise the bar

Interpretation: a standing, independent UX review role (separate from the code and security reviewer). It walks every feature in a real browser, scores static UX, measures information density and navigation effort (clicks, steps, time to reach a feature or finish a task), and rates findability, configuration, adding data and switching between correlated features. Its findings feed fix lanes; the bar is raised each pass.

## UX review cadence (2026-12-27, verbatim)

> have ux review every 4 hours, and add feaedback to report and backlog

Interpretation: the standing UX review runs every 4 hours; each pass appends to docs/UX-REVIEW-3.md and its accepted findings go to docs/BACKLOG.md (X25), then fix lanes.

## UX review evidence (2026-12-27, verbatim)

> make sure take screen for ui bug or short video for ux flow issue

Interpretation: every UI bug in a review has a screenshot, every UX flow issue has a short video clip; both are referenced from the report and the backlog entry.

## Feedback extension (2026-12-27, verbatim)

> add feedback extension , allow to one click take screen, share the page context, and allow to paste from clipbaord as feedback, and submit to admin

Interpretation: a feedback extension. One click captures the current screen, the page context can be attached (with the same disclosure and redaction rules as the agent), an image can be pasted from the clipboard, and the feedback is submitted to the tenant admins, who triage it in an inbox.

## Release versions x.y.z (user request, 2026-12-27)
> 增加版本迭代x.y.z

Nebula releases carry a semantic version x.y.z (major breaks a public interface, minor adds, patch fixes). One source: the `VERSION` file; `node scripts/version.mjs bump patch|minor|major|x.y.z [--tag]` updates `VERSION`, `package.json`, the OpenAPI `info.version` and `CHANGELOG.md` and can tag `vX.Y.Z`; `make` and Docker builds stamp it into the binary (`nebula version`, `/healthz`).

## Visualizations and dashboards as extensions (user request, 2026-12-27)
> i didn't see any dashboards, could you fgure out how to create different type of vvsiuzliation. we ned to feature parity all from osd. besure udesign as extension . interface should be core. but visualizatgion type should not be core, it could be move to seperate repo any type and disable.

Decisions: (1) the visualization interface (what a type receives and renders, its options and editor schema, how it is discovered and chosen) is core, in `@nebula/sdk`; (2) every visualization type is an extension: none ships inside core, each can live in its own repo, be installed, disabled, or removed per tenant, and dashboards must degrade gracefully when a type is missing or disabled; (3) feature parity with all OpenSearch Dashboards visualization types (see the parity matrix in docs/adr/0002); (4) the deployed site must show real dashboards out of the box (sample data plus ready-made dashboards).
Nebula releases carry a semantic version x.y.z (major breaks a public interface, minor adds, patch fixes). One source: the `VERSION` file; `node scripts/version.mjs bump patch|minor|major|x.y.z [--tag]` updates `VERSION`, `package.json`, the OpenAPI `info.version` and `CHANGELOG.md` and can tag `vX.Y.Z`; `make` and Docker builds stamp it into the binary (`nebula version`, authenticated `GET /v1/version`; `/healthz` shows it only with `server.health_version`).

## Security first: design review, static scan, AI scan (user request, 2026-12-27)
> for design agent, add one more resonbilty to review security of design, and write secuirty scan code . we could introduce static scan. as well as ai scan. ensure scurity is top prioxiy. if any hole, fix mmdiatel include reachietecutre, and ask extension to redo

Decisions: (1) security is the top priority, above features and UX; (2) the design agent also reviews every design for security (threat model per design: trust boundaries, data flows, abuse cases) before implementation lanes start; (3) security scan code lives in the repo: a static scanner (extension manifests and bundles, shell, Go, dependencies; runs in `npm test` and CI, at extension install/update/admission, and as `nebula ext scan`) and an AI scan (a prompt pack and runner that reads code or diffs against the threat model and the checklist; local and opt-in, never needs a secret in CI); (4) any hole found (blocker, major, or an architectural weakness) is fixed immediately, including by changing the architecture, and affected extensions are told to redo (version bump, rebuild, re-sign, revocation of vulnerable versions) rather than patched around.

## Help extension and quick tour videos (user request, 2026-12-27)
> for migration, explorer, metric, trace, plase record quick tour video . add help extension. each page could link to their help page/section. and with video to show demo .

Decisions: a `nebula.help` extension owns the help pages; the core only offers the contribution point (extensions contribute their own topics, nothing in core names a page); each page links to its help topic and section; Migration, Explorer, Metrics and Traces each get a recorded quick tour video (short, captioned, no autoplay, same-origin media, regenerated by a script against fake data so tours stay current).

## Parallel test runner (user request, 2026-12-27)
> having waway test could run per group in pareell. design test runner framewwork to spped up testing

Decisions: tests are declared as groups (contract, typecheck, unit, kit, views, ext, go, e2e, ui, vanilla, security, ...) with their needs (build artifacts, ports, CPU weight); a runner schedules independent groups in parallel on isolated build outputs and ports, can run a chosen group or only the groups affected by a change, shards the slow ones, prints one summary with timings, and keeps the serial chain available as the reference. Same coverage, same gate: nothing merges or deploys unless the full set is green.

## Reference for help videos and tutorials (user request, 2026-12-27)
> take this as refeence when make tech help video or tutroisal https://github.com/tt-a1i/archify

Archify (Apache-2.0, an Agent Skill that turns ideas, plans and codebases into single-file interactive diagrams and explainers; Story mode with timeline, captions and step-by-step presenting; 1080p 60 fps WebM/MP4 export; typed JSON source validated before output replaces the previous file; reduced-motion support; light/dark). Used as a style and pipeline reference only: no code is copied and the skill is not installed.

## Trace and span replay, structured user-action telemetry, AI model extensions (user request, 2026-12-27)
> add based on trace / span , replay feature. this might need to define more well structured span/tracke/log that could include url.param, what action user take, what is expected result. design this, and use ourself as example. the reply feature, might need to run a nested iframe feature to replay. if this need ai support (lets build inteface for ai）so we could confirm and hook up. that mean we need a new type of integration exsion, ai model extension. that could be used for other extension. e.g. ai chat, and this replay. root cause analysis.

Decisions (to be confirmed in the design, X33.1): (1) a well-structured span, trace and log convention for user journeys (route and url params, the action taken, the expected result, the observed result), which Nebula itself emits for its own pages as the worked example (dogfooding, privacy-safe and opt-in per telemetry mode); (2) a replay feature that rebuilds a user journey from a trace in a nested, sandboxed iframe (the X32.2 sandbox rules apply: opaque origin, own CSP, no ambient authority); (3) the AI part is an interface first: a new extension kind, the AI model extension (a provider of models and tools behind a core interface in `@nebula/sdk`), usable by other extensions (AI chat, replay, root cause analysis), so a person can confirm the interface and hook a model up; no model is hard-coded and every use is permissioned, audited and approval-gated; (4) security first (X29): design security review before building.

## Alerting, anomaly detection and notifications (user request, 2026-12-27)
> let's also add other oberablity feature liket alerting extension, anomany detection, notification to backlog

Decisions (to be confirmed in the design, X34.1): each is an extension on core interfaces, not core code: an alerting extension (rules over any datasource, states, history, silences), an anomaly detection extension (baselines and detectors over metrics, logs and traces; may use the AI model extension interface from X33 but must also work with plain statistics), and notification channels as extensions (email, webhook, chat tools) behind one core notification interface with permissions, audit, secrets in the vault and egress limits. Security first (X29): design security review before building; rules and channels are tenant scoped. R47-08: notification channels are data egress sinks (webhook targets are SSRF: guarded dialer, no redirects, no internal ranges; templates cannot execute code or inject markup into email or chat; named egress hosts, redaction, audit with hash, third party off by default), and silences and rule pauses need RBAC, a time limit and audit.

## Job scheduler interface and implementation, service identities, reporting (user request, 2026-12-27)
> add job scheduler inteface , and our implementation. as one extension. but open to let admin to turn on/off. or choose different implemntation. e.g. dedicate job schdule capabiilty to an cloud job like cloudwatch eventbrigh, or cloud cron. there should inteface / extension for backend user/role or service usr/rolel who is used as identify to runjob other than login identity. those user role's credential could be managed by credential/user management. that permisst encored credentiliak .it support authorization . job scheduler could be used for aleting and reporting. add reorting extension if not planed yet.

Decisions (to be confirmed in the design, X35.1): (1) a core job scheduler interface in `@nebula/sdk` and the server (job definitions, schedules, runs, history, retries, concurrency and rate limits, audit); (2) Nebula's own implementation ships as one extension (in-process scheduler) that an admin can turn on or off, and other extensions can implement the same interface, for example a cloud scheduler (CloudWatch Events/EventBridge, a cloud cron) so scheduling can be handed to a cloud service; the admin chooses the implementation per tenant; (3) service identities: backend users or roles (service principals) that run jobs with their own identity, not the login identity of whoever created the job; their credentials are managed by credential and user management (vault), the permissions encode what the credential may do, and every job run is authorized against it (least privilege, audited, revocable, no ambient authority); (4) the scheduler is used by alerting (X34) and by a new reporting extension (scheduled reports and exports from dashboards and queries, delivered through the notification channels); (5) security first (X29): design security review before building. Run-as delegation rules (R47-02, required in X35.1 with S-numbers): (a) binding a job to a service identity needs an explicit grant `serviceidentity:use:<id>` held by the creator plus admin step-up, and the same for rebinding or widening; the job kind declares the scopes it needs and the effective scope is the intersection of the identity's scope and the job kind's scope, never wider than what the binder may delegate (otherwise scheduling is a confused deputy escalation); a change to the job definition triggers re-authorisation. (b) A job outlives its creator, so it pauses pending review when the creator is removed or loses the role; jobs have an expiry and a last-reviewed date. (c) A cloud scheduler extension only sends signed, tenant bound, single use triggers (nonce or idempotency key) that carry a job id and run id and never a credential; it never receives or holds the service credential and cannot run a job the tenant did not define; missed-run catch-up is bounded. (d) The service credential is checked server side on every use (revocable at once, not a self-contained token valid until expiry), is stored in the vault, rotation is audited, it is bound to a tenant and is not usable as a login or by the extension bridge. (e) Per tenant quotas, concurrency and wall-clock limits; run history audits the identity, the creator and the trigger source. (f) Notification and report rules from X34 and R47-08 apply (see the X34 and X35 backlog lines and docs/SECURITY-DESIGN-REVIEW.md section 7b).

## Authorization for every API, sharing and an easy access control UI (user request, 2026-12-27)
> we need to have good authorization for all the api. we need to have a easy access control ui by admin . who(user, or group) cuould acess (visiable, read, write, delete, shared, admin) , what resource. make it realize easy to manage by admin. but follow opensearouch security policy protical  if any.  each user could based on that. add adttional access . e.g. my dashboards defalt to owner by me only, i could add readloy  to other, or group, or all.

Decisions (to be confirmed in the design, X36.1): (1) every API operation is authorized by a central, deny-by-default check (the existing `x-nebula-scope` model extended to resource level), with a test that fails when a route has no authorization rule; (2) access is expressed as who (user or group, plus service identities from X35) by what (resource type, id, or pattern) with levels visible, read, write, delete, share and admin; (3) an admin UI that makes this easy to manage (matrix of who by what, groups, role templates, a simulator that answers "can X do Y on Z", audit of changes); (4) follow the OpenSearch Security model where it exists (roles, role mappings, action groups, tenants, document-level and field-level security, backend roles) so migration from OpenSearch Dashboards is natural, and document where we differ; (5) per-user sharing on top: a resource (a dashboard, saved query) defaults to owner only, the owner can add read-only or write access for other users, groups, or all; (6) security first (X29): design security review before building; tenancy and the AI/scheduler/service-identity features use the same model.

User answers on the X36 design (2026-12-27): no explicit deny entries in v1 (allows only, union of role and object grants); the owner may share edit access with everyone by their own choice (the design recommended read-only for everyone unless an admin policy enables edit, the user chose otherwise, so ADR 0004 and docs/SHARING.md must be amended: everyone-can-edit is an owner choice, with an admin policy that can still forbid it); /openapi.json and /llms.txt require a credential by default (`api.public_docs` off in production); existing data keeps today's behaviour at migration (dry run and a test that fails if any decision becomes more permissive).

## Security levels, policy engine, testing from day one, searchable access control (user request, 2026-12-27)
> add onemore action control searchable. evaluate all these for valueble and compliexity ,. ensure have security review, and add all testing automation since day 1. all extension need to follow auth design. if need re-implmeent per security design to obey. there might be a chose of site admin to decide what level security eature to enable. it should be one way door, e.g. enable all for everyone no restict, then once upgrade and enable more restrict feature/level. it could not downgrae. ensure a read good security polciy design be able to effective evaluate all request. if need add cache to avoid overload,. but ensure it could invdate if olicy changed .

Interpretation (the wording is terse; ASSUMPTIONS, to be confirmed by the user in X37.1): (1) "one more action control searchable" means an access control and action search: admins (and users, for their own resources) can search "who can do what on which resource", and can search the grants, the action catalog and the history of access changes (`docs/ACCESS-SEARCH.md`). (2) "these" means the new X33 (journeys, replay, AI models), X34 (alerting, anomaly detection, notifications), X35 (scheduler, service identities, reporting) and X36 (authorization, sharing, access control UI) features; they are evaluated for value and complexity (`docs/EVALUATION-X33-X36.md`). (3) "enable all for everyone with no restriction" means the first level, `open`, keeps today's behaviour (nothing new is restricted, authentication and tenant isolation stay); it does not mean everybody becomes an administrator. (4) "one way door" means a site's security level can only be raised (`docs/SECURITY-LEVELS.md`, `docs/adr/0005-security-levels-and-policy-engine.md`). (5) "a real good security policy design that evaluates every request, with a cache that can invalidate" is the policy evaluation engine (`docs/POLICY-ENGINE.md`). (6) "testing automation since day 1" is a definition of done for every task (`docs/TESTING-SECURITY.md`). (7) "all extensions follow the auth design, re-implement if needed" is the extension conformance rule and the re-implementation list (`docs/POLICY-ENGINE.md` section 9).
## Permission tests for all APIs and performance tests (user request, 2026-12-27)
> do we have permission test for all api? if not please add performance test. we need to know rps, latency , page load time.

Decisions (X38): (1) a permission matrix test generated from `api/openapi.yaml` and the MCP tool list runs every operation against the real binary as anonymous, viewer, editor, admin, tokens below and at the exact scope, an admin of another tenant and a revoked token, and fails when an operation has no authorization rule (`x-nebula-authz`, interim form of X36.2c); (2) the performance suite measures RPS, latency percentiles and error rate for every read endpoint and the main write endpoints at 1, 8 and 32 clients, page load time for every page of the shell in headless Chromium (cold and warm, 1440 and 390 wide), and the cost of the per-request authorization path, and publishes them as tables in `docs/perf/` with generous budgets.
## General tutorial-video skill (user request, 2026-12-27)
> the way you build tutorial video is good, could you create an genearl skill and add to repo and share me the link. i like the dot when click and subtitle. list all dependencies. and how.

Delivered as the Agent Skill `skills/tutorial-video/` (`SKILL.md`, `README.md`): tour format with validator, a Playwright recorder with a gliding dot, click ripple and burned captions, WebVTT, transcript, story JSON and poster outputs, optional ffmpeg post-processing, a demo page and tests. Nebula's own `scripts/record-tours.mjs` is unchanged (it keeps its own tour format and boots the real binary).

Review pass 48 notes (X37, R48-06 to R48-10): the bundle level stamp is advisory and never changes the site level (a stamp above the site is refused or goes through the raise flow; only the host restore CLI adopts a stamp); the recovery token is single use, bound to the minting operator, and cannot add an admin at `strict` or `hardened` without two tokens and the level's step-up and four eyes; four eyes is keyed on the target level and raises go one step at a time; the first start writes `security.level.initial` and a data directory with a missing level record refuses to start; the public `/healthz` says only `degraded`.

## Observability density and standard monitoring (user request, 2026-12-28)
> for obserability we need to increase information density that means less space, margin, more structure and close foramted log, same size of metric. btw, do we have a standard otel metric for otel example or k8s system we should monitor

Task X39: raise information density on the observability pages (Explorer logs, Metrics, Traces, Dashboards): less padding and margin, more structure, compact formatted log rows (timestamp, level, service, message columns with structured fields), metric tiles of one uniform size. Task X40: standard monitoring sets for the OpenTelemetry example and for Kubernetes and hosts (OTel semantic conventions and the Prometheus equivalents), as ready-made dashboard templates with sample data.

## Workflow extension, query engine extension, end to end trace and log with redaction (user request, 2026-12-28)
> could we add new workfflow extension. that could let user to edit a workflow. like define query, run query get data, write data into index or dataset, build, refresh visualization, metric, dashbords or repot based on that. it could rerun by human. it support some paramter, it support api programmin, and it support mcp to agent ffrienlty. work flow could run as login, and run as service user/role. suport hook up to job extension. something like step function but design for ur user case. it could support confiure timeout, max runtime, and run in sandbox with memry protection and retry. loop. decision. sequence, and parallel run. run in sanbox without crash is key. if need , we could also delegate this to another remote service, or container of serverless to exection. that means, we don't run this process in same process or main thread, we are open to run diffrerent thread.  commuincate with rcp . and support async as well sync execution model. async could have a api to return partial result and progress. btw, we should have a backend query engine extension to proxy/federate/unition/recaualte/do acess control for query access non meta data (stored in other database , datasouce, or access through othe api) if current extenstion doesnt' design for this, let's ensure have query engine engine to implement the interace then allow all extension 's backend to follow and migrate to .  visualzaition, and log/trace, could on top this to add another computing/aggresion/enrich for this. we need to have a way to enable trace/log end to end. (in dev debug mode, full information request/reponse, and trace/span), in prod , be able to do redaction to remove pii, and sesitive info.

Tasks: X41 workflow extension (editor, steps query, write to index or dataset, build and refresh visualization, metric, dashboard or report; human rerun; parameters; API; MCP; run as the logged in user or as a service identity (X35); job scheduler hook (X35); step-function style with sequence, parallel, loop, decision, retry, timeout and max runtime; sandbox with memory protection; out of process execution over RPC with optional remote or container or serverless executors; sync and async models with a progress and partial result API). X42 backend query engine extension (proxy, federate, union, recalculate, access control for non metadata data in other databases, datasources or APIs; a public interface that every extension backend follows and migrates to; visualization and log/trace compute, aggregation and enrichment build on it). X43 end to end trace and log across the stack: dev debug mode keeps full request and response and trace/span; production redacts PII and sensitive data.

## Extension Center (user request, 2026-12-29)
> build a extension center (like app store), that provide extension signup, review, approve, and publish, version contorl, and discover and distribtuion. nebula could run only this entension and make it avaiable to other nebular instance. if other nebular admin configure to subscribe and trust one nebubla with extension center (this is also a extension enabled) like any npm registry, or ubunto software ware center. admin then could choose what to enable. simplify the enxtension install

> if we already build that is great, see if any feature gap, or make it extenesion as well.

Task X45: gap analysis against the existing registry client, store, upload, signing, scanner and bootstrap work (M1b, M2c, X15 to X17, `docs/EXTENSION-SOURCES.md`), then an Extension Center built as an extension.
