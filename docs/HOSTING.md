# Hosting Nebula behind a reverse proxy and a load balancer

Public URL: `https://<public-host><proxy-prefix>/`

Placeholders used in this document (this repository never records real values; keep yours in a private file outside the repo, for example `~/.config/nebula/hosting-local.md`):

| Placeholder | Meaning |
|---|---|
| `<public-host>` | public host name of the load balancer |
| `<proxy-prefix>` | URL prefix the app is mounted under, for example `/nebula` |
| `<proxy-port>`, `<nebula-port>` | ports of the front proxy and of Nebula (Nebula listens on loopback only) |
| `<repo>` | the checkout or install directory |
| `<config-dir>` | directory with the Nebula config file and secret files |

## Which build to deploy
Three distributions are built and released (`docs/RELEASING.md`): `nebula-core-<os>-<arch>` (the platform alone, install extensions from your registry or center), `nebula-allinone-<os>-<arch>` (every shipped extension available at the first start, no network) and the Extension Center pack `nebula-extensions-<version>.tgz` (a signed static registry you can host, or unpack and name in `extensions.bootstrap_tree`). Check each against the release's `SHA256SUMS`. The container images follow the same split (`--target core`, `--target allinone`). Everything else on this page is the same for all of them.

## One server per data directory
A server takes an exclusive lock on `<data dir>/.server.lock` (next to `store.db`) before it opens any database, and keeps it until it exits; the kernel drops it when the process ends however it ends, so a crash or `kill -9` leaves nothing stuck and an old lock file never blocks. A second server on the same directory waits up to `server.data_lock_wait` (default 10 s; `NEBULA_DATA_LOCK_WAIT`), which is what makes `systemctl restart` work while the old process is still exiting, and then exits with code 2 and a message that names the directory and the process id the lock file carries (look it up with `ps -p <pid>`; Nebula never signals it). Two servers on one directory would get database busy errors and both write the audit chain, which is why this is not optional. The command line tools that read or write through the databases (`nebula auth unlock`, `nebula audit verify`, `nebula ext ...`) take no lock and work beside a running server; `nebula audit reseal` needs the lock and refuses while a server runs. A smoke start of a new binary uses a copy of the data (`scripts/predeploy-smoke.sh`): the copy has its own lock file, so it starts beside the live server. A symlinked or relative data directory reaches the same lock. No lock is taken on Windows (stop the server first).

## How a request flows
```
browser -> load balancer (OIDC login, adds x-amzn-oidc-identity and x-amzn-oidc-data)
        -> front proxy :<proxy-port>
        -> reverse proxy route (needs the identity header; adds the shared secret + X-Forwarded-User)
        -> nebula 127.0.0.1:<nebula-port> (server.base_path = <proxy-prefix>, trusted-proxy auth)
```
- Authentication belongs to the load balancer. Nebula trusts identity only on requests that carry the shared secret (`<config-dir>/proxy.secret`, mode 600, read by both processes). It listens on loopback only and refuses to start in proxy mode on any other address.
- Nebula accepts paths with or without the `<proxy-prefix>` and generates URLs with it.
- Everyone who comes through the proxy lands in one tenant (`auth.proxy_tenant`, default `demo`). Admin is an allowlist: only identities listed in `auth.admins` are admins. An empty list means nobody is admin (proxied users get read, query and agent only, and the server logs a warning at start). Only `--dev` keeps the old everyone-is-admin behaviour for local work.
- The proxy route is a small reverse proxy in the front proxy application. It must drop client supplied `X-Nebula-Proxy-Secret` and `X-Forwarded-User` headers, stream request and response bodies, and forward the `x-amzn-oidc-data` header. Keep a backup of any file you edit there so you can roll back.

## Configuration

Everything is configuration (see `docs/CONFIG.md`; `nebula config show` prints the effective values). A minimal file `<config-dir>/nebula.yaml`:

```yaml
server:
  addr: 127.0.0.1:<nebula-port>
  base_path: <proxy-prefix>
  extensions_dir: <repo>/extensions
auth:
  proxy_secret_file: <config-dir>/proxy.secret
  # admins: [alice@example.com]
extensions:
  allow_unsigned: true   # test site only
```

## Real login next to the proxy (identity module + trusted-proxy auth)

Hosted deployments can run both authenticators at once: the load balancer's login for people who come through the proxy, and the identity module for local accounts, roles, API tokens and cookie sessions. Turn it on with `identity.enabled: true` (flag `--auth`) in addition to the proxy settings:

```yaml
server:
  addr: 127.0.0.1:<nebula-port>
  base_path: <proxy-prefix>
store:
  db: <data-dir>/nebula.db          # the identity module keeps users and sessions beside it
auth:
  proxy_secret_file: <config-dir>/proxy.secret
  proxy_tenant: <proxy-tenant>
  admins: [admin@example.com]       # allowlist for the admin role of proxied users
  alb_signer: arn:aws:elasticloadbalancing:<region>:<account-id>:loadbalancer/app/<name>/<id>   # optional, recommended
identity:
  enabled: true
  tenant: <local-tenant>            # tenant for local login and the first local admin
```

How a request is authenticated, in order: the proxy authenticator (needs `X-Nebula-Proxy-Secret`), then bearer API tokens, then the cookie session. The first that recognises the request wins, so a browser cookie never turns into a proxy identity and a forged identity header without the secret is ignored.

What a proxied identity becomes:
- A stored user in tenant `auth.proxy_tenant`, created on first sight and keyed by the identity (the signed token subject when `auth.alb_signer` is set, otherwise `X-Forwarded-User`). Admins see it under `GET /v1/auth/users` and can assign roles or disable it. A disabled user is refused even though the proxy vouches for them. API tokens it creates are capped by its roles.
- Roles are the union of the baseline (read, query, agent; new proxied users also get the stored built-in role `member` with the same scopes, so their API tokens stay within their caps), the stored roles, and roles mapped from groups. Group names come from the optional `X-Forwarded-Groups` header (comma separated) that the proxy sets after dropping any client supplied copy; map them with `PUT /v1/auth/group-mappings`. A role that came from a group disappears with the next request that no longer carries the group.
- `auth.admins` is the source of truth for the admin role of proxied users: being listed grants it on the next request, being removed revokes it. Roles you assigned by hand other than admin are kept.
- A proxied identity never merges with a local account that has the same name; the stored name is disambiguated.

Local login and cookie sessions work behind the base path: the session cookie is scoped to `<proxy-prefix>/`, writes need the CSRF header and a same-origin `Origin`. Behind TLS terminated at the load balancer keep cookies `Secure` (the default); only set `identity.insecure_cookies` for plain http on loopback. Add the public origin to `identity.trusted_origins` if the browser's `Origin` differs from the `Host` Nebula sees. The first local admin is created with the one time token printed at start (`POST <proxy-prefix>/auth/setup`); do that before exposing the route, or keep the local login route closed at the proxy and use proxied admins only.

### OAuth for MCP clients

With `oauth.enabled: true` and `oauth.issuer: https://<public-host>/<proxy-prefix>` (the public base URL, never derived from a request), Nebula is an OAuth 2.1 authorization server for MCP clients, following the MCP authorization specification:

- `GET <proxy-prefix>/.well-known/oauth-authorization-server` and `/.well-known/oauth-protected-resource` publish the metadata; 401 responses carry `resource_metadata="..."` so a client can discover it. The path-suffixed forms (RFC 8414) work too. If the proxy only forwards `<proxy-prefix>/*`, also forward the root `/.well-known/oauth-*` paths or rely on clients that try the prefixed forms.
- `POST /oauth/register` is open dynamic client registration for public clients (no client secrets). Redirect URIs must be https, loopback http (any port) or a private-use scheme listed in `oauth.allowed_schemes`; fragments, credentials, wildcards and `javascript:`/`data:`/`file:` are refused. Registration is rate limited and capped by `oauth.max_clients`.
- `GET /oauth/authorize` needs PKCE with `S256` (plain and missing challenges are refused), shows a small HTML consent page that works without the web shell (sign in with a local account or SSO first, or with the proxy identity), and redirects with a one-minute single-use code plus `iss`. A redirect URI that does not match a registered one is never redirected to.
- `POST /oauth/token` redeems the code with the PKCE verifier for an ordinary scoped Nebula token (`oauth.token_ttl`, default 1h, hot reloadable). It never exceeds the user's own scopes, appears in `GET /v1/tokens` and can be revoked there. Redeeming a code twice revokes the token issued from it. There are no refresh tokens: the client repeats the authorization after expiry.
- Tokens, codes and consent forms are tied to the tenant and user that approved; a form shown to one user cannot be completed by another session.

`nebula config init --out <config-dir>/nebula.yaml` writes a commented starter file for every setting with placeholders only; `nebula serve --print-config-template` prints the same text.

## Run
```
cd <repo> && npm run build
./bin/nebula serve --config <config-dir>/nebula.yaml
```
`deploy/nebula.service.template` is a systemd unit template with documented `@PLACEHOLDER@` variables for a boot-persistent service. It is not installed by anything in this repository.

## Hardening
- Make sure the front proxy port is reachable only from the load balancer. The proxy route checks only that the identity header is present, so anyone who can reach the port directly could forge it.
- Pin the load balancer: set `auth.alb_signer` to its ARN. Nebula then requires the load balancer's signed `x-amzn-oidc-data` token (ES256, key fetched from the load balancer's regional public key endpoint, pinned to your ARN), checks expiry, and requires the forwarded user to equal the signed subject. A forged identity header is then useless even if the port is reachable. `auth.admins` then matches the signed email or subject.
- Before storing credentials in the vault or running uploaded extensions, restrict admin to an allowlist (`auth.admins`) and use real login.
- Check that the load balancer listener rule routes `<proxy-prefix>/*` to this host.
