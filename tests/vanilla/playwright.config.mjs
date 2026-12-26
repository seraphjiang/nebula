// The vanilla suite: Nebula core alone, no extensions. Same harness (fixtures, error gate, axe, roles) as tests/ui, a server
// that starts with an empty extension directory. Run: npm run test:vanilla
import { defineConfig } from "@playwright/test";
import { join } from "node:path";
import base from "../harness/playwright.config.mjs";
import { reportDir, root } from "../harness/env.mjs";

export default defineConfig({
  ...base,
  testMatch: ["vanilla/**/*.spec.mjs"],
  globalSetup: join(root, "tests/vanilla/global-setup.mjs"),
  reporter: [["list"], ["junit", { outputFile: join(reportDir, "vanilla-e2e.xml") }]],
  snapshotPathTemplate: "{testDir}/vanilla/__snapshots__/{testFileName}/{arg}-{projectName}{ext}",
});
