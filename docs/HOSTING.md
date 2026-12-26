# Hosting the test site under host-app

Public URL: `https://nebula.example.com/host-app/nebula/`

## How a request flows
```
browser -> ALB (OIDC login, adds x-amzn-oidc-identity) -> host-app :8200
        -> app/nebula_proxy.py (needs the identity header; adds shared secret + X-Forwarded-User)
        -> nebula 127.0.0.1:8210 (--base-path /host-app/nebula, trusted-proxy auth)
```
- Auth is the ALB's. Nebula trusts identity only on requests that carry the shared secret (`~/.config/nebula/proxy.secret`, mode 600, read by both processes). It listens on loopback only and refuses to start in proxy mode on any other address.
- Nebula accepts paths with or without the `/host-app/nebula` prefix and generates URLs with it.
- Tenant for everyone who comes through the proxy: `demo` (in-memory, resets on restart). Admin is an allowlist (H6): only identities listed in `--admins` / `NEBULA_ADMINS` (comma-separated emails or subjects) are admins. **An empty list means nobody is admin**: everyone the ALB lets through gets `read`, `query` and `agent` only, and the server logs a warning at start. The one exception is `--dev`, where an empty list keeps the old behaviour (everyone is admin) for local work; with a list, the list always wins, also in `--dev`. With `--alb-signer`, entries match the signed email or subject; without it they match the forwarded user header (which is only as trustworthy as the port-8200 exposure, see H7).

## What was changed in host-app (not under git there)
| File | Change |
|---|---|
| `app/nebula_proxy.py` | New. Reverse proxy for `/host-app/nebula/*` and `/nebula/*`. Streams request and response, drops client-supplied `X-Nebula-Proxy-Secret` and `X-Forwarded-User`. |
| `app/main.py` | +9 lines after `app.include_router(agent_api.router)`: guarded import and `include_router`. A failure logs "nebula proxy disabled" and never stops the service. |
| `app/main.py.bak-before-nebula-proxy` | Backup of the original `main.py`. |

Rollback: `cp app/main.py.bak-before-nebula-proxy app/main.py`, delete `app/nebula_proxy.py`, restart `host-app`.
The existing 19 host-app tests pass with the change.

## Run
```
cd /home/nebula/wss/nebula && npm run build
./bin/nebula serve --addr 127.0.0.1:8210 --base-path /host-app/nebula \
  --extensions ./extensions --proxy-secret-file ~/.config/nebula/proxy.secret --allow-unsigned
```
`deploy/nebula.service` is a ready unit file for a boot-persistent service. It is not installed.

host-app was restarted on 2026-12-26 (with the owner's go-ahead; no jobs or agent runs were active) and now serves the route.

## Verified
Live on localhost:8200 after the restart: existing API unchanged (38 download records intact); `/host-app/nebula/*` returns 401 without the identity header and proxies correctly with it.

In-process against the real proxy code with a simulated `x-amzn-oidc-identity` header: 401 without it, install/approve/boot/MCP/openapi flows, spoofed secret and user headers replaced, a 2 MiB body streamed upstream, and nebula's 422/404/413 errors passed through. Nebula refuses direct requests without the secret (401).

## Not verified
- Through the public URL (needs the ALB login).
- That the ALB listener rule routes `/host-app/nebula/*` to this host. If the rule is `/host-app/api/*` only, add the nebula path.
- That port 8200 is reachable only from the ALB. It listens on 0.0.0.0. The proxy checks only that the identity header is present, so anyone who can reach 8200 directly could forge it (see H7).

## Follow-ups (backlog)
- H6 (done in code): admin is now an allowlist, see above. Set `NEBULA_ADMINS` on the hosted service before first use of it, otherwise nobody can install extensions. Real login is available with `--auth` (below); switch the hosted site over before the vault (M4) or WASM uploads (M5) go on it.
- H7 (built, not switched on): add `--alb-signer <ALB ARN>` to the nebula command. Nebula then requires the ALB's signed `x-amzn-oidc-data` token (ES256, key fetched from `public-keys.auth.elb.<region>.amazonaws.com`, pinned to your ALB's ARN), checks expiry, and requires the forwarded user to equal the signed subject. A forged identity header is then useless even if port 8200 is reachable directly. The host-app proxy already forwards the token header. `NEBULA_ADMINS` then matches the signed email or subject.

## Identity module (`--auth`, M3)
Runs next to, or instead of, trusted-proxy auth. Own database `<db dir>/auth.db` (use `--db` or users vanish on restart).

- **First run, no default password.** When the default tenant has no users, the server prints a one-time setup token to stdout. `POST <base>/auth/setup {"token","username","password"}` creates the first admin; the token works once and dies with the process (and after 10 wrong guesses). Passwords: 12 to 256 characters, stored as argon2id.
- **Login.** `POST <base>/auth/login {"username","password"}` (JSON only) sets `nebula_session` (HttpOnly, Secure, SameSite=Lax, Path = base path) and `nebula_csrf`. Only hashes of session ids are stored; each login issues a fresh id and revokes the one presented. Sessions expire after 24 h, or 4 h idle. Cookie-authenticated writes (anything but GET/HEAD/OPTIONS) must send the `nebula_csrf` value as `X-CSRF-Token` and a same-origin `Origin`; bearer tokens need neither. `--auth-insecure-cookies` (implied by `--dev`) drops `Secure` for plain-http loopback.
- **Lockout.** 5 failed logins per tenant and username lock it for 15 minutes (unknown names too, so the answer never reveals which accounts exist); an admin can unlock with `PATCH /v1/auth/users/{id} {"unlock":true}`. Additionally 30 login attempts per client address per minute. Behind a reverse proxy all clients share the proxy's address, so the per-address limit is coarse there.
- **Roles.** `admin` (all), `editor` (read, write, query, agent), `viewer` (read, query), plus custom roles (`PUT /v1/auth/roles/{name}`: scopes and datasource grants, `*` = all). `approve:auto` is never implied; grant it explicitly.
- **Tokens.** `POST /v1/tokens` returns a token once (`nbl_...`, stored as SHA-256). It carries scopes (at most the caller's), a datasource allowlist (omitted = none), and a TTL of 60 s to 24 h. It is capped by the owner's current role, dies with a disabled owner, and cannot create tokens. `GET /v1/tokens`, `DELETE /v1/tokens/{id}`.
- **OIDC.** `--oidc-issuer --oidc-client-id [--oidc-client-secret-file] --oidc-redirect-url <public base>/auth/oidc/callback`. Authorization code with PKCE (S256), state and nonce, RS256/ES256 ID tokens verified against the issuer's JWKS (alg none and HMAC refused). Users are keyed by issuer and subject and never merged with local accounts by email. Groups come from `--oidc-groups-claim` and map to roles with `PUT /v1/auth/group-mappings`; mappings apply on every request. New users get `--oidc-default-role` (viewer).
- **Tenants.** Local login: `--auth-tenant-domain host=tenant` by request Host, else `--auth-tenant`. OIDC: `--oidc-tenant-claim` (a login without the claim is refused), else the email domain (verified emails only), else the Host rule. An authenticated request always takes its tenant from the session or token, never from the request.
- SAML is not implemented.
