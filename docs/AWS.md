# Nebula on AWS: multi-tenant designs

Status: design plus a sketch. Read the "What exists today" table first, because several parts of the recommended path need code that is not built yet.

## What exists today (this repo)

| Piece | State |
|---|---|
| Single static binary, distroless image, `nebula healthcheck` | Built and tested (see `Dockerfile`, `Makefile`). Two image targets: `core` (the platform alone, default) and `allinone` (with every shipped extension, no network needed at start); see `docs/RELEASING.md` |
| ALB OIDC integration (`--proxy-secret-file` + `--alb-signer`, signed `x-amzn-oidc-data` check) | Built (see `docs/HOSTING.md`) |
| Tenant from `tenant.PrincipalFrom(ctx)`, tenant-scoped store calls | Built. In memory or SQLite only |
| Proxy auth maps every user to ONE tenant (`--proxy-tenant`) | Built. So proxy auth is a silo mechanism today |
| Multi-tenant auth: `--tokens-file` (token -> tenant) | Built, static tokens only |
| Postgres store with RLS (M3.4), vault and KMS envelope encryption (M4.1), scoped tokens | NOT built (backlog) |
| Egress allowlist / SSRF guard for connectors | NOT built. Network-level controls below are the only protection |
| OpenTelemetry request traces (`--telemetry`) | Built (OTLP/HTTP JSON, no metrics or logs signal yet) |
| Control plane (tenant provisioning, routing) | NOT built |

Consequences, stated plainly:
- Today only the silo design is deployable. Pool needs the Postgres RLS store and per-request tenant mapping from the OIDC token, neither of which exists.
- `deploy/aws/silo.yaml` runs on SQLite on an encrypted EBS volume, one task. It is a sketch to show the shape, not a durable production setup. Durable state on Fargate wants the Postgres store.
- `--proxy-secret-file` only reads a file and proxy mode only listens on loopback. On Fargate that forces the nginx sidecar plus an init container (below). A `--proxy-secret-env` flag and a non-loopback mode that still demands the signed ALB token would remove both. That is a small follow-up, not done here.

## Silo vs pool

| | Silo (stack or account per customer) | Pool (shared stack, row-level isolation) |
|---|---|---|
| Isolation | Strong: separate IAM, KMS, network, database. Blast radius is one customer | Logical only: one bug in a query or in tenant mapping leaks across customers |
| Noisy neighbour | None | Needs quotas and per-tenant rate limits |
| Cost per tenant | High floor (ALB, NAT, DB, task) | Low marginal cost |
| Compliance fit | Easy to evidence (separate account, own keys, own region) | Harder: auditors ask how RLS is proven |
| Ops | N stacks to patch and upgrade. Needs automation (control plane) | One stack |
| Data residency / delete | Pick region, delete the stack | Selective deletes, per-tenant keys needed for crypto-shredding |
| Nebula readiness | Works now | Needs M3.4, M4.1 |

Recommendation: offer both tiers behind the same image. Start with silo for any customer with sensitive data or contractual isolation. Add pool only for small customers once the Postgres RLS store has cross-tenant tests in CI. Hybrid is normal: a pooled default tier, silo upgrade path, same control plane.

## Recommended path

```
                      Internet
                         |
            Route 53 -> WAF -> ALB (TLS 1.3, authenticate-oidc)
                         |   x-amzn-oidc-data (signed by ALB)
        private subnets  v
   +------------------ ECS Fargate task (awsvpc) ------------------+
   |  proxy (nginx :8080)  -> adds shared secret, X-Forwarded-User   |
   |        | 127.0.0.1                                              |
   |  nebula :8210 (--proxy-secret-file --alb-signer --admins)       |
   +---------|-------------------------|-----------------------------+
             | HTTPS only              | HTTPS only
     RDS Postgres (target)        S3 (VPC endpoint)    KMS    Secrets Manager
     encrypted with tenant KMS    tenant bucket        tenant key   CloudWatch Logs
```

- **Compute:** ECS Fargate, one service per tenant in silo; in pool a small autoscaled service. Image is distroless, non-root, read-only root filesystem, `cap_drop ALL`.
- **Identity:** ALB `authenticate-oidc` against the customer's IdP (Cognito, Okta, Entra). Nebula pins the ALB ARN (`--alb-signer`) and requires the signed token, so a forged `X-Forwarded-User` is useless even from inside the VPC. Always set `--admins`; without it every user is an admin.
- **Database:** RDS Postgres, Multi-AZ, encrypted with the tenant key, in private subnets, security group open only to the task. Target design. The sketch uses EBS + SQLite because there is no Postgres driver yet.
- **KMS per tenant:** one customer-managed key per tenant (silo: per account; pool: per tenant in the shared account, with key policy limiting use to a per-tenant IAM role assumed by Nebula for that tenant's calls). It encrypts RDS, S3 objects, EBS, Secrets Manager and the vault's data keys (envelope encryption, M4.1). Deleting the key is the crypto-shred for offboarding.
- **S3:** one bucket (silo) or prefix per tenant with a bucket policy plus IAM session tags / prefix-scoped role (pool). Block public access, TLS-only policy, versioning, SSE-KMS with bucket keys.
- **Logs and metrics:** CloudWatch Logs (JSON from `slog`), 90 days retention default, longer for audit. Container Insights for CPU/memory.

## Networking and SSRF egress controls

Nebula connectors and extensions fetch URLs the tenant configures. That is an SSRF surface, and the instance metadata service, the VPC's databases and other tenants' endpoints are the prizes. There is no in-process egress guard yet, so enforce at the network layer:

1. Tasks run in private subnets with `AssignPublicIp: DISABLED`. Egress only through NAT or VPC endpoints.
2. Task security group egress: TCP 443 only (as in the template). No 169.254.0.0/16 can be reached on 443 anyway, but see 3.
3. Fargate task metadata and credentials are served on 169.254.170.2 / `ECS_CONTAINER_METADATA_URI_V4`. A SSRF that can reach it steals the task role. Mitigate in layers: keep the task role minimal (the template scopes it to the tenant bucket and key), and run an egress filter.
4. Egress filter: route private subnets through AWS Network Firewall (or a Squid/Envoy forward proxy) with a domain allowlist per tenant (SNI-based), deny RFC 1918, link-local and metadata ranges, and log denies. Per-tenant allowlists are what make connectors safe.
5. Resolve-then-connect checks in the connector layer (reject private, loopback and link-local results after DNS, pin the resolved IP, re-check on redirects). Backlog item for the connector package; not present today.
6. Security groups of databases accept only the Nebula task security group. No `0.0.0.0/0` anywhere except the ALB 443 listener, which should be narrowed (`AlbIngressCidr`) for private tenants.
7. Add AWS WAF managed rule groups on the ALB (rate-based rule per IP, common rule set).

## Secrets

- OIDC client secret, proxy shared secret, per-tenant LLM keys: Secrets Manager encrypted with the tenant key. Inject with the ECS `Secrets` field (execution role only), never as plain `Environment`.
- The proxy secret is generated by the stack (`GenerateSecretString`). Rotate by updating the secret and forcing a new deployment (both containers read it at start).
- Nothing secret in the image, the task definition's `Environment`, the repo or logs. Nebula already refuses secret files that are group/world readable.
- Tenant-supplied credentials (data source passwords) belong in the vault (M4.1) with envelope encryption under the tenant KMS key, not in Secrets Manager entries per credential (cost and quota).

## Amazon OpenSearch: a domain and a Serverless collection (X46.1)

The `opensearch` data source type signs requests with SigV4 for both AWS products. Set `authType` to `sigv4`, `region`, and `service`:

| | Domain (`service: es`) | Serverless collection (`service: aoss`) |
|---|---|---|
| Endpoint | `https://<domain-endpoint>` (the endpoint shown in the AWS console) (or the VPC endpoint) | `https://<collection-endpoint>` (the endpoint shown in the AWS console) |
| API | the full OpenSearch API | a subset: no root info call, no cluster APIs; some `_cat` calls or options may be missing |
| Access | IAM policy on the domain, optionally fine grained access control | a **data access policy** that lists the signing identity for the collection and its indices, and a **network policy** that lets this server in |
| Connection test | `GET /` (version check) | the index list (`_cat/indices`), then `_mapping` when that is not offered; any 2xx passes, an empty collection answers with an empty list |
| Index list | `_cat/indices` with sizes and counts | the collection's own `_cat/indices` columns; when it is not offered the names come from `_mapping` and the frame carries a warning |

A refusal from a collection names the data access policy and the network policy as the first things to check, and an API a collection does not offer is reported as "a subset of the OpenSearch API", with the upstream's own words kept. These responses are modelled on the documented behavior in `core/server/connector/opensearch/aoss_test.go`; this repository could not reach a live collection, so the first run against a real one may still find another difference.

**Sample data.** The sample data writer (`docs/SAMPLE-DATA.md`) signs its writes the same way, for both products, with the same stored keys or server identity and the same gates (`opensearch.WriteAuth`; there is no second signer). A write identity needs write permission: on a domain an IAM or fine grained access control role that may create indices and use `_bulk`; on a collection a data access policy that lists it for the collection and index patterns `otel-*` with create and write permissions. A read only identity is refused with the plain 403 text and a hint to use `writeDatasourceId`. Not verified against a real account: the collection behavior (no refresh parameter, no index settings, no document ids) follows the AWS documentation and the fake store of `core/server/sampledata/sigv4_service_test.go`.

**Keys.** By default the datasource stores `awsAccessKeyId`, `awsSecretAccessKey` and optionally `awsSessionToken` as secrets. **Role credentials.** With `awsCredentials: "environment"` the datasource signs with the server's own AWS identity instead, resolved like the AWS SDKs do: the `AWS_*` environment variables, then a web identity token (`AWS_WEB_IDENTITY_TOKEN_FILE` with `AWS_ROLE_ARN`, as on EKS service accounts; STS `AssumeRoleWithWebIdentity` on the regional endpoint), then the container credentials endpoint (`AWS_CONTAINER_CREDENTIALS_RELATIVE_URI`, ECS and Fargate), then the EC2 instance role (IMDSv2 only, never v1). It is **off by default**, because it lends the server's IAM permissions to a workspace. It needs all of these (p73a, R159-01), checked when the datasource is saved and again on every call, before any credential is read:

0. no stored keys in the same datasource: saving environment credentials together with stored `awsAccessKeyId`, `awsSecretAccessKey` or `awsSessionToken` is refused with 422 (p75a); remove the keys first.
1. the operator switch `connectors.allow_aws_environment_credentials`;
2. the workspace listed in `connectors.aws_environment_tenants` (empty: no workspace, so the switch alone lends nothing);
3. `awsIdentityLabel` in the datasource equal to the operator's `connectors.aws_environment_identity`, the name of the lent role (empty: refused). Audit rows of create, update, test and query for that datasource carry it as `awsIdentity`;
4. a `baseUrl` that is `https`, on the default port, and whose host is an AWS OpenSearch endpoint for the datasource's own region and service (`<name>.<region>.<service-domain>`: one name label, then the region, then the service domain shown for the domain or collection in the AWS console, and the China partition forms in a `cn-` region), or matches a pattern in `connectors.aws_environment_hosts` (an exact name or `*.suffix`, never an IP address; empty: the AWS endpoints only).

The connection refuses loopback, unspecified, multicast and link-local addresses whatever name resolved to them (the check is on the address that is dialed, so a changed DNS answer cannot turn an allowed name into the server itself, even where the operator allowed loopback for something else), and redirects are never followed. A request that fails any of this gets no signature: the key id and session token never leave the server for such a host. What the switch still lends: any domain or collection in the opted-in workspaces' region that the role can read, so grant the server's role only what those workspaces may read, and list that role in the collection's data access policy. Stored keys together with `environment` are refused. If the server cannot find its own credentials the editor sees one plain sentence; the detail (which sources were tried and why each failed) is in the server log at WARN. The calls go to fixed addresses only (the two link-local metadata addresses and the regional STS endpoint for the configured region, the region checked against the AWS region pattern); the connector's own client keeps blocking those addresses for any datasource URL. Credentials are cached until five minutes before they expire, a failed lookup is held for 15 seconds, and no key, token or role name is logged or returned. Not supported: `AWS_CONTAINER_CREDENTIALS_FULL_URI`, shared credentials files and profiles.

## Backup and recovery

- RDS: automated backups with PITR (35 days), deletion protection, final snapshot, copy snapshots to a second region via AWS Backup if the tenant needs DR. Test restores quarterly.
- S3: versioning on, lifecycle for noncurrent versions, optional cross-region replication (replica key per region).
- SQLite sketch: EBS snapshots via AWS Backup (daily). Verify what happens to a Fargate-managed EBS volume when the task stops; I have not tested it in this repo and treat state on it as non-durable until verified. This is the main reason to build the Postgres store before any real deployment.
- Config as code: the stack is the recovery plan for everything else. RTO is stack create time (~10 minutes) plus restore.

## Observability (OpenTelemetry)

- `nebula serve --telemetry --otlp-endpoint http://localhost:4318` exports one server span per request via OTLP/HTTP JSON to `<endpoint>/v1/traces`. Attributes: method, normalized route (ids collapsed to `:id`, no query string), status code, `nebula.tenant`. No user ids, IPs, headers or bodies. `--telemetry-no-tenant` drops the tenant too. Incoming W3C `traceparent` is honored. Export failures never affect requests (queue is bounded; dropped spans are counted).
- Run the AWS Distro for OpenTelemetry (ADOT) collector as another container in the task (localhost:4318) forwarding to X-Ray / CloudWatch / the customer's backend. Not in the sketch template.
- Not built yet: metrics and log signals, per-operation (operationId) span names, spans inside handlers and store calls.
- Alarms to create: ALB 5xx, target unhealthy count, task restarts, RDS CPU/connections/storage, KMS `Decrypt` anomalies, denied egress count, auth failures (401 spike).
- Audit log: separate log group with long retention and a subscription filter to S3 object lock for tenants that need tamper-evidence.

## Tenant onboarding (silo, automatable)

1. Create the customer record in the control plane (planned): tenant id, region, IdP details, admin emails.
2. Create or vend an AWS account (Control Tower / Organizations) in the right OU, with SCPs: deny leaving the region, deny disabling CloudTrail/GuardDuty, deny public S3.
3. Create the ACM certificate and DNS name (`<tenant>.example.com`).
4. Store the OIDC client secret in Secrets Manager in that account.
5. Deploy `deploy/aws/silo.yaml` with the tenant parameters (`aws cloudformation deploy`), pinning the image by digest.
6. Smoke test: `GET /healthz` via the ALB, an OIDC login, an admin-only call from an admin and from a non-admin, a cross-tenant token rejected.
7. Hand over: URL, admin list, runbook. Record tenant, stack id, key ARN in the control plane.
8. Offboarding: export data, schedule key deletion (7-30 day window), delete the stack (S3 bucket is retained by `DeletionPolicy`, empty and delete it deliberately), close or recycle the account.

Pool onboarding (future): create tenant row, KMS key and role, S3 prefix policy, OIDC claim-to-tenant mapping, quotas; the cross-tenant test suite must pass in CI before the tier is enabled.

## Threat model

| # | Threat | Where | Mitigation | Residual / status |
|---|---|---|---|---|
| T1 | Cross-tenant data read via bug or missing tenant filter | Pool store | Tenant only from `PrincipalFrom(ctx)`; RLS in Postgres; mandatory cross-tenant tests; silo for sensitive tenants | RLS store not built. Pool not ready |
| T2 | Forged identity header reaches Nebula | Task network | Shared secret set only by sidecar, `--alb-signer` signed token check, SG allows only ALB, loopback listener | Secret travels in a header over loopback inside one task |
| T3 | ALB bypass (direct access to task IP) | VPC | Task SG ingress from ALB SG only; no public IP; signed token required | Anyone with VPC network access plus the secret could still skip OIDC unless signed token enforced. Always set `--alb-signer` |
| T4 | SSRF from connectors to metadata, VPC, other tenants | Egress | Private subnets, 443-only egress, Network Firewall allowlist, minimal task role | No in-process guard yet. Egress allowlist is mandatory before enabling connectors |
| T5 | Stolen task role credentials | Task role | Role limited to tenant bucket and key, short-lived creds, GuardDuty | Blast radius is one tenant in silo |
| T6 | Malicious extension / WASM | Runtime | Signed extensions, per-tenant approval, WASM limits (M5) | M5 not built. Unsigned extensions only with `--allow-unsigned` (never set in prod) |
| T7 | Admin escalation (everyone admin) | Auth | Mandatory `--admins` (template requires it) | Real RBAC from IdP groups is backlog (H6) |
| T8 | Secrets leak via logs, env, image | Config | ECS `Secrets`, Secrets Manager, no secrets in `Environment`, request logs omit headers and bodies | The init container briefly holds the secret as env; it exits |
| T9 | Telemetry leaks PII or tenant data | Observability | Spans carry only normalized route, status, tenant; tested for leaks; `--telemetry-no-tenant` | Operators must not add high-cardinality attributes |
| T10 | Data loss | State | Backups, versioned S3, deletion protection | EBS/SQLite sketch not durable until verified; build Postgres |
| T11 | Supply chain (image, deps) | Build | Reproducible `-trimpath` build, SHA256SUMS, an SBOM per distribution (docs/RELEASING.md), signed extension tree, govulncheck, distroless, pin image digest | Base images in CI are tag-pinned, not digest-pinned. Pin GitHub Actions by SHA for stricter setups |
| T12 | DoS / noisy neighbour | Edge | WAF rate rules, body limit in nginx, ALB desync mitigation, per-tenant quotas (backlog) | Quotas not built |
| T13 | Key compromise / offboarding residue | KMS | Per-tenant key, rotation on, key deletion = crypto-shred | Requires all tenant data encrypted under that key (RDS, S3, EBS, vault) |

## The sketch: `deploy/aws/silo.yaml`

One CloudFormation template for a single silo: KMS key (rotation on), versioned SSE-KMS S3 bucket with TLS-only policy, ALB with `authenticate-oidc`, Fargate service (init, nebula, nginx sidecar), encrypted gp3 EBS volume, log group, least-privilege roles.

Validation: passes `cfn-lint` 1.64 (schema and reference checks). It has NOT been deployed, so runtime behaviour is unverified, in particular: the ECS-managed EBS volume lifecycle, the nginx envsubst template wiring, the busybox init command, that the ALB ARN from `!Ref Alb` is accepted by `--alb-signer`, and Fn::Sub resolution of the Secrets Manager dynamic reference. Treat it as a starting point. Not covered: RDS, WAF, Network Firewall, ADOT collector, Route 53, Backup plans, multi-account vending.

## Install and update with one command

For a ready-made install and update path in Helm, CloudFormation, Terraform and CDK (one instance, persistent encrypted volume, snapshot before update), see [IAC.md](IAC.md) and the `iac/` folder.
