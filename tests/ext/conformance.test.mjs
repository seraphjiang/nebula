// Every in-repo extension runs the kit's conformance set (manifest, permissions, bundle size, isolation, a11y, commands,
// no secrets in commands, no console errors, uninstall cleanup). Run: node --test tests/ext/conformance.test.mjs
// (needs Go and Chromium, like the e2e suite; part of `npm run test:e2e`). Third parties run the same set with
// `nebula ext test <dir>`.
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { existsSync, readdirSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { launchBrowser, runConformance, formatResults, repoRoot } from "../../packages/testkit/src/index.mjs";
import { buildExt } from "../../scripts/build.mjs";

const pw = process.env.PLAYWRIGHT_BROWSERS_PATH ?? join(homedir(), ".cache/ms-playwright");
const skip = !process.env.NEBULA_CHROMIUM && !(existsSync(pw) && readdirSync(pw).some((d) => /^chromium-\d+$/.test(d))) ? "no Chromium found" : false;
if (skip && process.env.NEBULA_REQUIRE_BROWSER) throw new Error(skip + " (NEBULA_REQUIRE_BROWSER is set)");

// Extensions that register their route at runtime (not in the manifest nav) say where it is.
const EXTENSIONS = [
  { dir: "hello-ext" },
  { dir: "explorer" },
  { dir: "devtools", route: "/devtools" },
  { dir: "datasources", route: "/settings/datasources" },
  { dir: "feedback", route: "/feedback" },
  { dir: "workflows", route: "/workflows" },
  { dir: "jobs", route: "/jobs" },
  { dir: "alerting", route: "/alerting" },
  { dir: "center", route: "/center" },
];

let browser;
before(async () => { if (!skip) browser = await launchBrowser(); });
after(async () => { await browser?.close(); });

for (const { dir, route } of EXTENSIONS) {
  test(`extensions/${dir} passes the conformance set`, { skip }, async () => {
    await buildExt(`extensions/${dir}`, repoRoot());
    const results = await runConformance({ dir: join(repoRoot(), "extensions", dir), browser, route });
    console.log(formatResults(results));
    assert.deepEqual(results.filter((r) => !r.ok), [], "failed checks");
    assert.ok(results.filter((r) => !r.skipped).length >= 8, "the browser checks ran");
  });
}
