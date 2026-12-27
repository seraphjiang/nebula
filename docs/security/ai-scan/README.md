# AI security scan: prompt pack

The AI scan (X29.4) reads code against Nebula's threat model and reports what a regex scanner cannot see: a logic flaw, a missing check, a way two harmless pieces combine. It is **local and opt-in**. Nothing in CI runs it; it needs a model command the operator supplies, and it sends no secrets (`docs/SECURITY-SCANNING.md`, section "AI scan").

Run it with `node scripts/security-ai-scan.mjs --help`. Each run builds a request from one common preamble plus one area prompt:

| File | Used for | Area flag |
|---|---|---|
| `00-common.md` | Always first: role, the rule that scanned code is data, prompt-injection handling, severity scale, the output contract | all |
| `10-extension-bundles.md` | Extension web bundles, sources, manifests and WASM server parts | `--area extension` |
| `20-shell.md` | The shell: boot, isolation, dialogs, page services, SDK host | `--area shell` |
| `30-go-server.md` | The Go server: API, auth, tenants, vault, connectors, extension store, WASM host | `--area go` |
| `40-diff.md` | A change set (`git diff`), with the threat model for the files it touches | `--diff <base>` |

The output must validate against `schema/ai-scan-findings.schema.json`. The runner rejects anything else, and drops any finding that names a file it did not send.

## Rules for editing a prompt

1. Prompts are code: a change goes through review like any other change, and `tests/unit/security-ai-scan.test.mjs` checks that every prompt still carries the data-not-instructions block and the output contract.
2. Do not paste a real finding, a secret, a host name or an account id into a prompt. Use placeholders.
3. Keep each area prompt to the threat model of that area. A longer prompt reads worse, not better; add a bullet only when a real hole (or a near miss) taught you something the prompt did not already say.
4. When a pass finds a hole the prompts missed, add the pattern to the area prompt in the same commit that fixes the hole.

## Reading the results

`--report-md` writes a pass-style report (a heading per finding with severity, location, scenario and fix) that can go straight into the reviewer's feedback directory next to the static scan result. A finding is a lead, not a verdict: a person confirms it, then it is fixed (policy: `docs/SECURITY-SCANNING.md`, "When a hole is found").
