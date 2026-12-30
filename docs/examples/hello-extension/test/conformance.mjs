// Conformance checks of @nebula/testkit on the example: the manifest, the permissions, the bundle size, the page in a real browser
// (accessibility, isolation), the commands it offers, and that uninstalling leaves nothing behind. Run from the repository root:
//   node scripts/build.mjs ext docs/examples/hello-extension && node docs/examples/hello-extension/test/conformance.mjs
import { runConformance } from "../../../../packages/testkit/src/index.mjs";
import { fileURLToPath } from "node:url";
import { dirname, resolve } from "node:path";

const dir = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const results = await runConformance({ dir, route: "/hello-guide", a11y: { failOn: ["serious", "critical"] } });
for (const r of results) console.log(`${r.ok ? (r.skipped ? "skip" : "ok  ") : "FAIL"} ${r.check}${r.errors?.length ? ": " + r.errors.join("; ") : ""}`);
process.exit(results.every((r) => r.ok || r.skipped) ? 0 : 1);
