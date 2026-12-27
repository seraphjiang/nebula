# Searchable access control (design, X37.1)

Design only. Interpretation of the request "add one more action control searchable" (assumption, `docs/REQUIREMENTS.md`): one place where an admin, and a user for their own things, can search "who can do what on which resource", search the stored grants, the action catalog, and the history of access changes. Engine: `docs/POLICY-ENGINE.md`; model: `docs/AUTHORIZATION.md`; admin UI: `docs/AUTHORIZATION.md` section 9. It is part of the access extension (`nebula.access`, X36.4) and the core API (`/v1/access/*`).

## 1. Four searches (one query model)

| Search | Question | Source |
|---|---|---|
| Effective access | "Who can write dashboard X?", "What can Alice do on datasources?", "Who can use service identity S?" | `Explain` over principals x resources (uncached evaluator), restricted by the candidate set below |
| Grants | "Everything shared with group Ops", "All `everyone` write grants", "Grants made by Bob last week" | `authz_grants`, `authz_resources`, role bindings |
| Action catalog | "Which operations need `core.datasource:write`?", "Which MCP tools are write actions on journeys?", "Which actions can role X perform?" | generated from `x-nebula-authz` in the spec and registered extension types (the same data as `docs/AUTHORIZATION-AUDIT.md`) |
| History | "What changed on dashboard X?", "Who raised the level?", "All role changes by anyone in March", "denials of principal P" | `authz_history`, audit store, decision log (denies) |

## 2. Query model

```
POST /v1/access/search     (also GET with the same parameters for links)
{ "mode": "effective" | "grants" | "actions" | "history",
  "subject":  { "kind": "user|group|service|everyone", "id": "...", "match": "exact|prefix", "expand": "direct|groups" },
  "resource": { "type": "...", "id": "...", "idPrefix": "...", "owner": "...", "space": "...", "name": "text" },
  "action":   { "level": "visible|read|write|delete|share|admin", "name": "core.datasource:query", "atLeast": true },
  "via":      ["owner","acl","role","parent","group","service","everyone"],
  "when":     { "from": "...", "to": "...", "grantedBy": "...", "source": "ui|api|migration|import" },
  "sort": "...", "limit": 50, "cursor": "..." , "explain": false }
```
Filters combine with AND; arrays with OR. `effective` mode needs at least one of subject or resource so it never means "everything"; it evaluates candidates from the grants and bindings tables (principals and resources that have any path) and then confirms each with `Explain`, so the answer is exactly what `Can` would say. `explain: true` adds the reason chain ("Alice, member of Ops, which has Can view granted by Bob on 3 March"). A free text box maps to `name`, subject names and ids, and action names; saved searches are per user (private resources of type `core.access.search`, shareable like any resource).

Result row: subject, resource (type, id, name only if the caller may see it), level or action, via, granted by and when, source, and for history the before and after of the change. Counts are capped ("100 or more"). Cursor pagination with a stable sort; never offset; a cursor is bound to the caller and expires in 10 minutes.

## 3. Who may search what (RBAC of the search itself, S-054)

| Caller | May search |
|---|---|
| A person (default) | `grants` and `effective` for resources they own or hold `share` on ("Who has access to my things"); `effective` for themselves ("what can I see"); the action catalog read only; history of their own resources |
| `access-admin` and tenant `admin` (`core.access:search`) | all four for the tenant, including other principals' effective access (simulator semantics) |
| `auditor` | history and grants read only; `effective` for others needs `core.access:simulate` (granted separately) |
| Service identity, extension, agent | only if `core.access:search` is granted explicitly; an agent's tool is `search_access` (read), results are marked untrusted data (names are attacker controlled text) and fall under the taint rule |
| Other tenants | never (tenant from the credential; cross tenant test) |

Every result is filtered by what the caller may see (a person never learns that a resource they cannot see exists, even through a grant that names it); an unknown or invisible resource id returns the same empty result as an absent one (no oracle). Effective search for another principal is the simulator and is `adminAccess: audited`.

## 4. Audit, limits, export

- Each search writes an audit event: caller, mode, filters (ids hashed where the type is sensitive), result count, duration; not the result rows. Searches over other principals' effective access are also listed in the History of that principal for admins.
- Rate limit per caller (default 30 per minute, 5 for `effective` over others) and cost limit (max candidates 10 000 per query; beyond that the query must be narrowed, with a message saying how). Time limit 5 s.
- **Export** (CSV and JSON lines, `POST /v1/access/search/export`, async job, cap 50 000 rows, expires after 24 h, downloaded once with the same caller): needs `core.access:export`, step-up from `strict` (C15), four eyes at `hardened`; the export is itself audited with row count and filter hash and carries a watermark header (tenant, time, caller). The exported file contains names, so it is data to protect: no email delivery by default, `adminAccess: audited`.
- No new search index in v1: SQL over indexed authz tables (indexes on `(tenant, principal)`, `(tenant, type, id)`, `(tenant, granted_at)`); FTS5 on names is an option if measured slow (budget: 100 ms for a grants search on 100 000 grants).

## 5. UI and MCP

UI: an "Access" page search bar with the four modes as tabs, filter chips, a "why" expander (the explain chain), saved searches, export, empty states in plain language, results link to the resource's Share dialog or the admin matrix. The command palette gets "Who can access..." for the current page's resource. MCP tools (read only, `x-nebula-mcp`): `search_access`, `explain_access` (one request), `search_access_history`, `list_actions`; none writes; results are capped at 50 rows.

## 6. Tests

T11 of `docs/TESTING-SECURITY.md`: results equal brute force over `Explain` on random worlds; a viewer, a group member and a foreign tenant admin get exactly their scope; invisible resources produce no signal; cursor stability and expiry; export caps, step-up at `strict`, audit rows; fuzz of the query parser; the action catalog equals `x-nebula-authz` in the spec (generated, like the audit doc).

## 7. Value and cost

Value 3 of 5 (admins ask "why can Bob see this" daily; it is also the evidence for auditors); complexity 2 to 3 of 5 because it is read only over tables that exist. Cut for v1: free text over resource content, cross resource graph views, and AI explanation (the explain chain is deterministic text).
