# Reporting: scheduled reports and exports (design, X35.1, built in X35.6)

Design only. ADR: `docs/adr/0009-scheduler-and-service-identities.md`. Scheduler: `docs/SCHEDULER.md`. Identity: `docs/SERVICE-IDENTITIES.md`. Threats: `docs/SECURITY-DESIGN-REVIEW.md` section 7f (S-086, S-091, S-092) and R47-08.

## 1. Scope and order

1. **First (X35.6a to c): CSV and JSON** of a saved query or of the panels of a dashboard, scheduled or on demand, delivered as an authenticated link or through a notification channel.
2. **Later (X35.6d): PNG and PDF**, only after the renderer isolation design in section 8 has had its own security review. Until then the format is not offered.
Not in scope: interactive embeds, public report links, spreadsheets with formulas, mail merge.

## 2. Model

Resource type `core.report` (owned, shared through the normal Share dialog, X36.5):

```
Report {
  id "rp_...", tenant, name, owner (author, accountable), description
  source        { type: "savedQuery"|"dashboard", id, version, contentHash }   the content hash is part of the job's binding hash (R72-06)
  format        csv | json              (png, pdf later)
  parameters    typed values from an enum list in the source (no free text, R64-04 rule)
  options       { columns allow list, rowCap (<= level ceiling), timeRange (relative only), tz, locale for numbers? no: raw values only }
  delivery      { mode: link | attachment, recipients[], subject template, body template }   see 4
  schedule      -> a core.job of kind report.run (the report holds jobId; the job holds the identity binding)
  retention     { artifacts days (<= level ceiling), keep last N }
  version, state (draft | active | paused | pending_review)
}
Artifact { id "ra_...", reportId, runId, format, bytes, sha256, rows, createdAt, expiresAt, storage ref (encrypted at rest) }
```

**The source content is inside the hash (R72-06, S-096).** The binding hash of the report job includes the content hash of the exact source version: the saved query text and parameters, or for a dashboard every panel query and its datasource (so adding a panel, changing a query or a datasource reference changes the hash). "Latest" is allowed only as "resolve to latest, then `pending_review` until a person re-approves that hash"; an unpinned run never executes content nobody approved. Someone who may edit the saved query or dashboard therefore cannot change what runs under the identity's and the author's rights, or who receives it, without a re-approval that shows them the diff. Test RPT-1: edit the saved query after approval: the next trigger is `denied`, the job is `pending_review`.

**Names and text are plain (R72-16, S-104).** A report name and description are plain text, 3 to 80 characters (description 500), no control characters or newlines, no markup, no URL scheme text; subjects use the template `Report: <name>` with the name escaped per channel, so a report cannot be named as a phishing message in the tenant's own sender voice. Test RPT-3 variant: names with newlines, links and look alike characters are refused or neutralized.

The report is a definition; the job is the schedule and the binding. Editing recipients, source, columns or format changes the job hash and sends it to `pending_review` (SERVICE-IDENTITIES 6), exactly like changing a job.

## 3. Run pipeline (job kind `report.run`)

1. Trigger accepted and authorized (SCHEDULER 9). Effective principal = identity scopes intersected with kind needs, the job ceiling **and the report author's live rights** (R47-08: content never exceeds what the author could see). If the author is gone, disabled or lost `read` on the source, the run is `denied` and the report goes `pending_review`.
2. Resolve the source at the pinned version (its content hash must equal the approved one, else `denied`). A dashboard is expanded to its panel queries; each query is executed **through the query engine** (`core/server/queryengine`, X42) as the run principal: datasource allowlist, row restrictions, masking and field restrictions, cost guard and row cap all apply; no raw datasource credential is involved, no connector call outside the choke point. A restricted or masked field stays restricted (S-076 applies to every position).
3. Render CSV or JSON in process (pure Go, no external program): streaming writer with the row cap, byte cap (default 10 MiB, ceilings by level) and time cap; values are written as data, never as markup.
4. **CSV safety**: UTF-8 with BOM option off by default, RFC 4180 quoting, and formula injection defense for **every cell and every column header** (headers come from query field names and are attacker influenced, R72-16): a cell or header whose first character is `=`, `+`, `-`, `@`, tab or carriage return (after skipping leading whitespace and control characters, and for the full width and look alike forms of those characters) is prefixed with a single quote (documented, option `rawNumbers` keeps real numeric columns unprefixed because they carry no text); JSON output is an array of objects with a stable column order and a `meta` object (report id and version, run id, generated at, rows, truncated flag, source hash).
5. Redaction: the output passes the `report` profile of the X43 redaction engine for secrets (floor rules only: credentials never ship in a report; it is not a PII scrubber, that is masking at the query engine). A hit fails the run closed with `redacted_secret` and does not store the artifact.
6. Store the artifact (encrypted at rest with the tenant key, retention below), write the history row, then deliver (section 4). Delivery is a separate effect with an effect record `(tenant, jobId, runKey, "deliver", recipientHash)`, so a retry does not send twice.

## 4. Delivery and recipients

- **Default mode `link`**: the notification carries a link to the artifact page (`/reports/<id>/runs/<runId>`), not the data. Opening it requires a signed in person (or an API credential) who holds `read` on the report resource **now** (access can be revoked after the mail left) and the download is audited. Recipients are therefore people who can already sign in: named users or groups. Adding a recipient who lacks `read` on the report is a share action (the Share dialog line appears in the same step: "Priya will also be able to read this report. Share?").
- **Mode `attachment`**: the file is attached to the message. Allowed only if the admin policy `reports.attachments` is on (default off at `standard` and above, allowed at `open`), only to recipients on the allowlist (below), size at most the channel's cap, and never at `hardened`. The audit row carries the artifact hash and the recipient hash, not the address.
- **Recipient allowlist** (tenant policy `reports.allowed_domains`, `reports.allowed_recipients`; **both default to empty**, so no external recipient exists without an admin approval, R72-16): a recipient is an internal user, a group, or an email on an allowlisted domain. **External recipients** (not in the allowlist) need an admin approval per recipient and report (step-up at `standard` and `strict`, four eyes at `hardened`, where external is not allowed at all); the approval has an expiry (at most the identity ceiling of the level) and shows in the Access admin queue. Wildcards, recipient parameters taken from query results and templated recipient addresses are refused (a result row cannot choose who receives data). Maximum 25 recipients per report.
- **Channels** are X34 notification channel extensions: egress sinks under the S-024 rules (named hosts through the guarded dialer, credential injection by host, no redirects, redaction, audit with hash, third party off by default). Report delivery uses the same send interface as alerts (`notify.Send(ctx, channel, message)`); the report never holds a channel credential. Subject and body templates are plain text with a closed variable set (report name, run time, row count, link); no code, no markup injection (escaped per channel).
- **Acknowledgement** (X36.7): the link page records first open per recipient (hash of user id), shown in report history; a missing acknowledgement can raise a follow up notification after N hours (optional).
- **Send test**: only to the author, only a sample of at most 20 rows, as the author (not the identity), audited.

## 5. Identity

The report job is bound to a service identity (preset "Run reports": `read`, `query`, datasources picked for this report). Alternatively, as the creator through a delegation record (shared implementation with workflows). The default and recommendation is the service identity, because the author's own login may be MFA bound and a report should not stop when a person takes leave; the author's live rights still cap the content (section 3 step 1), which is the price of the rule "never more than the author could see". An identity bound to many reports sees their union only through each report's own ceiling, not as a pool.

## 6. History and retention

Report history: per run the state, start and finish, rows, bytes, hash, artifact link (while retained), recipients count and delivery state per recipient (sent, failed, link opened), the identity and the binder, trigger source, errors in plain words. Retention: artifacts 30 days at `open` and `standard`, 14 at `strict`, 3 at `hardened` (then link only, artifact deleted after the last recipient acknowledged or the cap), history rows follow SCHEDULER 7. Deleting a report deletes its artifacts. Artifacts are never indexed by Search and never exported by the migration tool.

## 7. API, MCP

`GET/POST /v1/reports`, `GET/PUT/DELETE /v1/reports/{id}`, `POST /v1/reports/{id}/runs` (run now, `execute`), `GET /v1/reports/{id}/runs`, `GET /v1/report-runs/{id}/artifact` (authz `read`, audited, `Content-Disposition: attachment`, `X-Content-Type-Options: nosniff`, content type fixed by format), `POST /v1/reports/{id}/recipients/approve` (admin, step-up). MCP read tools: `list_reports`, `get_report`, `list_report_runs` (metadata only, never the data); write tools (run now, pause) need approval and the taint rule; recipients and identity binding are session only. Agents never receive artifact bytes through a tool unless the user opens the report in the panel (then the content is untrusted `AiData` like any other data).

## 8. PNG and PDF renderer (not built before its own review, X35.6d)

Requirements the future design must meet before any rendering ships; each is a test:
1. A **separate process**, started per render, with the isolation of the process executor (WORKFLOWS 6.6: new session, no network namespace, pid and user namespaces, Landlock with no filesystem access beyond a private temp, seccomp, rlimits, memory and time caps), as a different uid at `hardened`.
2. **Token less**: it holds no cookie, bearer, session or service credential. It receives a **signed one time data feed**: the control plane renders the dashboard's data (already queried as the run principal) into a bundle, serves it on a unix socket or file descriptor valid for that render only (single use, 60 s, bound to run id), and the page can read nothing else.
3. **Egress free**: no network at all; any request to a non feed origin is blocked and fails the render; no DNS; fonts and the viewer bundle are local files. SSRF and file read (`file://`, `chrome://`) are blocked by process isolation and by flags.
4. Fixed viewport and scale, size and page count caps, wall clock cap, output sniffed and size checked, then stored like any artifact. The renderer's stderr is never logged raw.
5. The data feed contains only what the pipeline of section 3 produced (restrictions and masking already applied); the renderer applies no authorization itself.
6. A chaos set: renderer killed mid render, hostile dashboard content (script, iframe, big image, infinite layout), zip bomb style images, slow loris on the feed, the process tries a network connect or a read of `/proc/self/environ` (must find nothing).
Format selection `png`/`pdf` stays hidden (`reports.render` off, not even a config key) until that review is done.

## 9. Ties

- **X34**: delivery uses the notification channels; alert rules may attach "send the report" actions only by referencing a report resource the rule's identity holds `use` on, never by embedding data; an alert's evaluation and a report's schedule are both jobs, so quotas and pause rules are shared.
- **Home**: a tile "Reports" (last run per report, failures, paused with remaining time, pending review) and "Jobs". **Help**: topic "Scheduled reports" and a tour (create a report, pick recipients, see the history). **Sample data**: two sample reports (disabled until a datasource and identity exist).
- **Access**: reports and their recipients appear in "who can see what"; external approvals are an admin queue.

## 10. Tests (RPT-*)

- RPT-1 content bound (also the R72-05 variants: an `export.run` artifact refused to a reader who could not run the query; an alert authored by a viewer on an admin only datasource is `denied`): report as an identity with `query` on datasource A and B, author with only A: the output holds only A; author demoted mid schedule: next run `denied`, report `pending_review`; restricted and masked fields stay so (oracle case from QUERY-ENGINE 8.2).
- RPT-2 recipients: external without approval refused at create and at the run (policy changed after approval); approval expired; templated or result derived recipients refused; recipient without `read` on the report cannot open the link although it was mailed; revoke `read` and the link dies.
- RPT-3 CSV injection corpus (OWASP list, unicode look alikes, leading whitespace variants) in a datasource value: output cells neutralized; JSON is valid with hostile strings; embedded newlines and BOM handled; golden files.
- RPT-4 caps: rowCap, byte cap, time cap, truncated flag, artifact retention and deletion, report delete deletes artifacts.
- RPT-5 secrets: canary secret in a query result is caught by the report redaction profile (run fails closed, no artifact); the delivery effect record prevents double send on retry and on trigger replay; channel credentials never in the report row.
- RPT-6 pipeline isolation: no code path from `report.run` to a connector except the query engine (a test that fails if the kind imports a connector); service credential (issued) cannot download artifacts of reports it was not bound to.
- RPT-7 chaos: kill between artifact store and delivery (delivered once after retry), channel down (retries then `failed`, the artifact stays, history says why), storage full, 1000 reports due in the same minute (queue bounded, fairness), large result set memory bounded (streaming, RSS check).
- RPT-9 CSV headers: a query field named `=cmd|' /C calc'!A0` (and tab, CR and full width variants) is neutralized in the header row; default allowlists are empty (a fresh tenant cannot add an external recipient without the approval queue).
- RPT-8 renderer (X35.6d): the list of section 8.

## 11. Choices made while building X35.6a (2026-12-29)

- **Where it lives.** `core/server/report` (store, service, `report.run` handler, `Module()` for the routes), wired in `cmd/nebula/wire_xreports.go` (sorts before `wire_xscheduler.go`, which registers the handler and `Options.Reports`). The scheduler reaches the report only through the interface `scheduler.ReportTargets` (`ScheduleTarget`, `MayRun`).
- **Hash.** A report job is `{kind: report.run, params: {reportId}}`. The content hash of the report (the source resolved as the owner sees it: every query with datasource, text and parameters, plus format, columns, row cap, time range, BOM) is stored in the job as its target hash and is inside `HashJob`, `BindingHash` and the mint hash. Edit the report and the live hash differs: the next trigger is denied `binding_changed`, the job is `pending_review`, and approval is made for the new hash. A rename or description change does not change it. Test RPT-1 (`scheduler/reports_test.go`, `report/service_test.go`).
- **Rights.** Create and approve need the author (and the approver) to hold `read` on the report now (`MayRun`, the person's own rights, not a credential's); the same check runs at every trigger (denied `read_lost` or `person_gone`, job to review). In the run, the principal is the identity's run principal with scopes and datasources intersected with the author's current ones (never unrestricted), no roles. A failed live check also moves the report to `pending_review`.
- **Query path.** The handler calls `datasource.Service.RunQuery`, the same function POST /v1/query uses (query engine when on). A test fails the build if the package imports a datasource, a connector subpackage or the vault, or uses a connector name other than the frame types.
- **Caps** by level (`DefaultLimits`): rows 1,000,000 / 100,000 / 50,000 / 10,000 at open / standard / strict / hardened; bytes 50 / 10 / 5 / 2 MiB (default 10, 5, 2 at standard, strict, hardened); time 2 minutes; retention 30 / 30 / 14 / 3 days, at most 30 artifacts per report. The query is asked for one row more than the cap, so a cut result is known. Whole rows only.
- **CSV.** CRLF, RFC 4180 quoting, no BOM by default. Header cells and every string cell are prefixed with `'` when the first character after leading whitespace and control characters is `=`, `+`, `-`, `@`, tab or CR, or a full width or look alike form of those. Real numbers (Go numeric types) are written as numbers; `rawNumbers` is on by default.
- **JSON.** `{"meta": {...}, "rows": [ {...} ]}` with the keys in column order (a repeated name gets `_2`), NaN and infinity as null, invalid UTF-8 replaced. Strings are data, not prefixed.
- **Secrets.** Sink `report` of the redaction engine: floor rules only, a hit in any header or cell fails the run `redacted_secret` before anything is stored.
- **Artifacts.** Sealed with AES-256-GCM under a key derived per tenant from a master secret in the vault (`reports-artifact-key`), bound to the artifact id. One artifact per run key (a retry finds it). Download needs `read` on the report now, writes the audit row first (no row, no download), and is never offered to a service principal or as an MCP tool.
- **Names.** 3 to 80 characters (description 500), no control, format or bidirectional characters, no `<` or `>`, no `://`, `javascript:`, `data:` or `mailto:` (RPT-3 variant).

## 12. Choices made while building X35.6b (2026-12-29)

- **Shape.** A report may carry `delivery: {channel, recipients[]}` (at most 25; kinds `user` and `email`; no wildcards, templates, lists or values taken from a result). The delivery is in the content hash, so adding a recipient is a change of the job that needs a new approval. No recipients: one message to the channel (a channel that posts to a room). Mode is `link` only; `attachment` and group recipients are not built.
- **Who may be a recipient.** `user`: exists in the workspace and holds `read` on the report now (not at create, when the report has no id yet: the first Update and every run check it). `email`: on `reports.allowed_domains` (exact domain, no subdomains) or `reports.allowed_recipients` (both empty by default, `SubsetIsStricter`, so a looser value needs the gate of the security floor), or approved for this report. At create and update a refused recipient is a 422 `recipient_not_allowed` with the reason in the detail (`external_not_approved`, `external_not_allowed` at hardened, `recipient_unknown`, `no_read`, `address_invalid`). The channel itself still applies its own recipient list (NOTIFICATIONS), so the two lists must both allow.
- **Approvals.** `POST /v1/reports/{id}/recipients/approve` (session, admin permission, read on the report, step-up at standard and strict which fails closed until X32.3 is wired, refused at hardened). Days are capped by `notify.LevelLimitsFor(level).ExternalRecipientMaxDays` (90, 30, 7). The audit row carries a hash of the address, not the address. Revoke needs no step-up. The ctx.api guard puts both under `access:admin`. The "Access admin queue" screen is 6c.
- **Send.** `deliver` runs after the file is stored. Per recipient an effect record `(tenant, run key, recipient hash)` is claimed first (`INSERT OR IGNORE`), then `notify.SendCore(tenant, "report:<id>", report.ready, key "rpt:<runKey>:<hash>")`. States: `pending` (send errored or the channel was busy: the run returns the transient `delivery_pending` and is retried; the file is found by its run key), `sent` (queued in the channel), `failed` with a reason (final). The recipients are checked again at the run (policy shrank, approval expired, read lost, channel `use` lost by the author: no send, reason in the history). Variables of the message: report name, row count, own path link; never data.
- **Link and acknowledgement.** The message links to `/reports/<id>/runs/<runId>`, a page of the Jobs extension that calls `GET /v1/report-runs/{runId}` (read now, 404 otherwise, no data) and offers the download. The first open of a person is stored as a hash of the id; the delivery list shows `opened` for `user` recipients (the hash is the same as the recipient hash). A download is audited before the first byte and also counts as an open.
- **Raw download.** `GET /v1/report-runs/{runId}/artifact` answers the file: type fixed by the format, `Content-Disposition: attachment`, `nosniff`, `no-store`, CSP `default-src 'none'; sandbox`. The spec marks it `x-nebula-raw-response: true` (`spec.Operation.Raw`), and the handler returns an `httpapi.Streamed` only after every check passed. Still session only, never a tool.
- **Not built.** Mode `attachment`, group recipients, send test, follow up when nothing was opened, retention shortened by acknowledgement at hardened.

