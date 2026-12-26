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
- Tenant for everyone who comes through the proxy: `demo` (in-memory, resets on restart). Without `NEBULA_ADMINS`, everyone the ALB lets through is an admin of that tenant. Fine for a test site with no data.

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
- H6: before the vault (M4) or WASM uploads (M5), restrict admin to an allowlist and use real login.
- H7 (built, not switched on): add `--alb-signer <ALB ARN>` to the nebula command. Nebula then requires the ALB's signed `x-amzn-oidc-data` token (ES256, key fetched from `public-keys.auth.elb.<region>.amazonaws.com`, pinned to your ALB's ARN), checks expiry, and requires the forwarded user to equal the signed subject. A forged identity header is then useless even if port 8200 is reachable directly. The host-app proxy already forwards the token header. `NEBULA_ADMINS` then matches the signed email or subject.
