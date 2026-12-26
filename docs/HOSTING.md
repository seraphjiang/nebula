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
