# Changelog

Versions are x.y.z (semantic): major breaks a public interface, minor adds, patch fixes. Source: the VERSION file; `node scripts/version.mjs bump patch|minor|major|x.y.z [--tag]`.

## 0.1.0 (2026-12-27)

- First tracked release: extension-first core, data experience (Explorer, Metrics, Traces), migration, feedback, shell security, UX passes 1 to 3.

## Unreleased

### Security

- NEBULA-SA-2026-0001 (S-001, blocker): extension files under `/ext/` are no longer served to anonymous callers or to tenants that did not install them, only a list of non-document file types is served, and every response carries a sandbox CSP, `nosniff` and `Cross-Origin-Resource-Policy`. Packages with `.html`, `.svg`, `.xml` or `.pdf` under `web/` are refused at install. Authors with such files must rebuild, bump and re-sign.
- S-001 follow-ups: authenticated `/ext/` responses are private to the browser; worker and service worker loads from `/ext/` are refused and the shell CSP is `worker-src blob:`.
- S-003 (major, partial): the storage API checks the calling extension (`X-Nebula-Ext`), keeps writes in the caller's namespace, allows cross-extension reads only with `kv:read:<id>` for keys marked `shared`, and audits them. This is a guard rail until extension-bound tokens (X32.2); the issue is not closed.
- S-005 (major, partial): revocations are sticky (a registry dropping an entry does not lift it), are honoured only from the first-party key, the operator advisory key, the pinned publisher key or a registry inside the namespaces the operator granted it, and registries over the network need operator index keys.
- S-009 (major): dependency installs run the revocation gate and the install checks; revoked or blocked visualization packs never own an id or alias.
- S-015 (minor): every JSON Schema compiler denies external references.
- S-019 (minor): a server without `--dev` refuses to start with the development unsigned default.
