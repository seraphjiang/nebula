// Playwright configuration of the UI harness. Run through `npm run test:ui:e2e` (see docs/TESTING.md).
//   (default)           builds the real binary and starts it on an ephemeral loopback port, test mode on
//   BASE_URL=https://x  tests that target instead; nothing is built or started
//   NEBULA_UI_HEADED=1  watch the browser
import { defineConfig, devices } from "@playwright/test";
import { existsSync, readdirSync, mkdirSync, writeFileSync } from "node:fs";
import { homedir, tmpdir } from "node:os";
import { join } from "node:path";
import { artifactDir, reportDir, root } from "./env.mjs";

// Playwright finds its own browser build. When the cache only holds another Chromium revision (offline boxes), use
// the newest one there, as the older e2e suite does. NEBULA_CHROMIUM overrides everything.
function chromiumPath() {
  if (process.env.NEBULA_CHROMIUM) return process.env.NEBULA_CHROMIUM;
  const cache = process.env.PLAYWRIGHT_BROWSERS_PATH ?? join(homedir(), ".cache/ms-playwright");
  if (!existsSync(cache)) return undefined;
  const dirs = readdirSync(cache).filter((d) => /^chromium-\d+$/.test(d)).sort();
  const p = dirs.length && join(cache, dirs[dirs.length - 1], "chrome-linux64/chrome");
  return p && existsSync(p) ? p : undefined;
}
// Deterministic text layout: Chromium sees only the fonts in tests/harness/fonts (DejaVu), through a private fontconfig,
// so the dev box, a CI runner and a container all lay text out the same and the baselines are portable.
// NEBULA_UI_SYSTEM_FONTS=1 uses the machine's own fonts instead (baselines will not match).
function fontEnv() {
  if (process.env.NEBULA_UI_SYSTEM_FONTS) return process.env;
  const dir = join(root, "tests/harness/fonts"), work = join(tmpdir(), "nebula-ui-fontconfig");
  mkdirSync(work, { recursive: true });
  const conf = join(work, "fonts.conf");
  const alias = (f, t) => `<alias binding="same"><family>${f}</family><prefer><family>${t}</family></prefer></alias>`;
  writeFileSync(conf, `<?xml version="1.0"?><!DOCTYPE fontconfig SYSTEM "fonts.dtd"><fontconfig>
<dir>${dir}</dir><cachedir>${work}/cache</cachedir>
${["sans-serif", "system-ui", "ui-sans-serif", "Arial", "Helvetica", "Roboto", "Segoe UI"].map((f) => alias(f, "DejaVu Sans")).join("")}
${["monospace", "ui-monospace", "Consolas", "Menlo", "Liberation Mono"].map((f) => alias(f, "DejaVu Sans Mono")).join("")}
${["serif", "ui-serif", "Georgia", "Times New Roman"].map((f) => alias(f, "DejaVu Serif")).join("")}
</fontconfig>`);
  return { ...process.env, FONTCONFIG_FILE: conf };
}
const exe = process.env.NEBULA_UI_BUNDLED_CHROMIUM ? undefined : chromiumPath();
const ci = !!process.env.CI;
// Slow-machine headroom: scripts/test.mjs sets NEBULA_TEST_SLOW (default 2 for a full run) so the test and expect timeouts follow the box, never the assertions.
const slow = Math.max(1, Number(process.env.NEBULA_TEST_SLOW) || 1);
// Traces, videos and screenshots can contain request headers. NEBULA_UI_ARTIFACTS=off disables them (use it when a
// remote run authenticates with real credentials and the reports are shared).
const artifacts = process.env.NEBULA_UI_ARTIFACTS !== "off";

export default defineConfig({
  testDir: join(root, "tests"),
  testMatch: ["ui/**/*.spec.mjs"],
  outputDir: artifactDir,
  globalSetup: join(root, "tests/harness/global-setup.mjs"),
  snapshotPathTemplate: "{testDir}/ui/__snapshots__/{testFileName}/{arg}-{projectName}{ext}", // no platform suffix: fonts are pinned (see fontEnv), so one baseline set
  fullyParallel: true,
  workers: process.env.NEBULA_UI_WORKERS ? Number(process.env.NEBULA_UI_WORKERS) : ci ? 2 : undefined,
  retries: process.env.NEBULA_UI_RETRIES ? Number(process.env.NEBULA_UI_RETRIES) : ci ? 2 : 0,
  forbidOnly: ci,
  timeout: 45_000 * slow,
  expect: {
    timeout: 8_000 * slow,
    // Tolerant: anti-aliasing and font hinting differ between machines. Real layout changes are far above this.
    toHaveScreenshot: { maxDiffPixelRatio: 0.03, threshold: 0.25, animations: "disabled", caret: "hide" },
  },
  reporter: [
    ["list"],
    ["junit", { outputFile: join(reportDir, "ui-e2e.xml") }], // scripts/ci reads every reports/*.xml
    ["html", { outputFolder: join(reportDir, "ui-html"), open: "never" }],
  ],
  use: {
    headless: !process.env.NEBULA_UI_HEADED,
    trace: artifacts ? "retain-on-failure" : "off",
    video: artifacts ? "retain-on-failure" : "off",
    screenshot: artifacts ? "only-on-failure" : "off",
    actionTimeout: 10_000,
    launchOptions: { executablePath: exe, args: ["--no-sandbox"], env: fontEnv() },
  },
  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"], viewport: { width: 1280, height: 800 } } }],
});
